import { Router } from 'express';
import type { Request, Response } from 'express';
import { z } from 'zod';
import { requireAuth } from '../auth/middleware.js';
import { getRedis } from '../redis/client.js';
import { getRunForUser, isCancellable, transitionRunToCancelling } from '../db/runs.js';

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
