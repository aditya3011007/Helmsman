import { Router } from 'express';
import type { Request, Response } from 'express';
import { z } from 'zod';
import { requireAuth } from '../auth/middleware.js';
import { getRedis } from '../redis/client.js';
import {
  getNodeRunsForRun,
  getRunForUser,
  getRunVersionDag,
  isCancellable,
  listRunsForUser,
  transitionRunToCancelling,
} from '../db/runs.js';

/**
 * Sprint 6 / S06-06: run-cancel endpoint.
 *
 *   POST /runs/:id/cancel
 *
 * Flow:
 *  1. Validate the path param + authentication.
 *  2. SELECT the run scoped to the user (404 if not theirs / doesn't exist).
 *  3. 409 if already terminal.
 *  4. Compare-and-set runs.status → 'cancelling' (atomic; 409 race
 *     guard).
 *  5. PUBLISH the run id on helmsman:run:cancel so every worker
 *     replica's subscriber relays it into the in-flight executor.
 *  6. 200 with {status:'cancelling', run_id}.
 *
 * The publish is best-effort: redis being down at publish-time leaves
 * the row in 'cancelling' which the worker will pick up on its next
 * IsCancelled check whenever it reclaims a PEL entry for the run.
 */
export const runsRouter = Router();

runsRouter.use(requireAuth);

// Channel name MUST match worker.ChannelRunCancel — part of the
// gateway↔worker contract.
const ChannelRunCancel = 'helmsman:run:cancel';

const uuidParamSchema = z.string().uuid();

// ─── GET /runs — list the user's runs (newest first, paginated) — S09C-02 ────
const listQuerySchema = z.object({
  limit: z.coerce.number().int().min(1).max(100).default(50),
  offset: z.coerce.number().int().min(0).default(0),
});

runsRouter.get('/', async (req: Request, res: Response) => {
  const parsed = listQuerySchema.safeParse(req.query);
  if (!parsed.success) return res.status(400).json({ error: 'invalid_query' });
  const { limit, offset } = parsed.data;
  const runs = await listRunsForUser(req.user!.id, limit, offset);
  res.json({
    runs: runs.map((r) => ({
      id: r.id,
      workflow_id: r.workflow_id,
      workflow_name: r.workflow_name,
      status: r.status,
      trigger_type: r.trigger_type,
      started_at: r.started_at,
      finished_at: r.finished_at,
    })),
  });
});

// ─── GET /runs/:id — single run + its node_runs — S09C-02 ────────────────────
runsRouter.get('/:id', async (req: Request, res: Response) => {
  const paramCheck = uuidParamSchema.safeParse(req.params.id);
  if (!paramCheck.success) return res.status(404).json({ error: 'run_not_found' });

  const run = await getRunForUser(req.user!.id, paramCheck.data);
  if (!run) return res.status(404).json({ error: 'run_not_found' });

  const [nodeRuns, dag] = await Promise.all([
    getNodeRunsForRun(run.id),
    getRunVersionDag(run.version_id),
  ]);
  res.json({
    run: {
      id: run.id,
      workflow_id: run.workflow_id,
      status: run.status,
      trigger_type: run.trigger_type,
      started_at: run.started_at,
      finished_at: run.finished_at,
      error: run.error,
    },
    // The DAG for the run's pinned version, so the live canvas renders the
    // exact graph that executed (Sprint 10 / S10-03).
    dag: dag ?? null,
    node_runs: nodeRuns.map((n) => ({
      id: n.id,
      node_id: n.node_id,
      node_type: n.node_type,
      status: n.status,
      attempt: n.attempt,
      started_at: n.started_at,
      finished_at: n.finished_at,
      error: n.error,
      error_class: n.error_class,
      input_json: n.input_json,
      output_json: n.output_json,
    })),
  });
});

runsRouter.post('/:id/cancel', async (req: Request, res: Response) => {
  const paramCheck = uuidParamSchema.safeParse(req.params.id);
  if (!paramCheck.success) {
    return res.status(400).json({ error: 'invalid_run_id' });
  }
  const runId = paramCheck.data;

  const run = await getRunForUser(req.user!.id, runId);
  if (!run) {
    // Don't leak existence — 404 covers both "doesn't exist" and
    // "owned by someone else".
    return res.status(404).json({ error: 'run_not_found' });
  }
  if (!isCancellable(run.status)) {
    return res.status(409).json({
      error: 'run_not_cancellable',
      message: `run is in terminal status ${run.status}`,
      status: run.status,
    });
  }

  const transitioned = await transitionRunToCancelling(runId);
  if (!transitioned) {
    // Lost a race with a peer that finalised the run between SELECT
    // and UPDATE; re-read + respond 409 with the new status.
    const fresh = await getRunForUser(req.user!.id, runId);
    return res.status(409).json({
      error: 'run_not_cancellable',
      message: 'run reached a terminal status before the cancel could be applied',
      status: fresh?.status ?? 'unknown',
    });
  }

  try {
    await getRedis().publish(ChannelRunCancel, runId);
  } catch (err) {
    // Publish failed — runs.status = 'cancelling' is already in
    // Postgres so workers will pick up the cancel via the next
    // IsCancelled check or via the runs.status sweep job (Sprint 11).
    // Log + carry on with success; the client's contract is "we
    // accepted the cancel", not "every worker received it".
    req.log?.warn({ err, runId }, 'run cancel publish failed (status already in cancelling)');
  }

  res.status(200).json({ run_id: runId, status: 'cancelling' });
});
