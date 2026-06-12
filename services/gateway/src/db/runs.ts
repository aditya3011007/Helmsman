import { maybeOne, query, tx } from './query.js';
import type { Dag } from '@helmsman/shared-types';

/**
 * Sprint 6 / S06-06: thin run query layer for the cancel endpoint.
 *
 * Runs are owned by workflows which are owned by users — the JOIN
 * enforces user-scope without a runtime extra query. Status values
 * mirror the engine-side store/types.go RunPending/RunRunning/etc.
 * constants; the cancel endpoint only needs to know "is this run in
 * a state that's still cancellable".
 */
export interface RunRow {
  id: string;
  workflow_id: string;
  version_id: string;
  status: string;
  trigger_type: string;
  started_at: Date | null;
  finished_at: Date | null;
  error: string | null;
}

/** Cancellable = not yet terminal. */
const TERMINAL_RUN_STATUSES = new Set(['success', 'failed', 'cancelled']);
export function isCancellable(status: string): boolean {
  return !TERMINAL_RUN_STATUSES.has(status);
}

/**
 * Look up a run by ID, scoped to the supplied user (via the
 * workflows.user_id join). Returns undefined when the run doesn't
 * exist OR isn't owned by the user — caller MUST treat both as 404,
 * never distinguish (avoids ID-enumeration leaks).
 */
export async function getRunForUser(
  userId: string,
  runId: string,
): Promise<RunRow | undefined> {
  return maybeOne<RunRow>(
    `SELECT r.id, r.workflow_id, r.version_id, r.status, r.trigger_type,
            r.started_at, r.finished_at, r.error
       FROM runs r
       JOIN workflows w ON w.id = r.workflow_id
      WHERE r.id = $1 AND w.user_id = $2`,
    [runId, userId],
  );
}

/**
 * Sprint 7 / S07-01: create the run skeleton for a non-CLI trigger
 * (webhook today; scheduled fire in S07-03). Mirrors the engine-side
 * store.CreateRun shape: one runs row (status='running', started_at=now())
 * + one node_runs row per DAG node (status='pending', attempt=1), all
 * in one tx. The engine's dispatcher consumer (S07-03) will pick up
 * the run_id from `helmsman:runs:pending` and start the dispatcher
 * against this skeleton — so the work this function does mirrors what
 * `engine run <id>` would do, minus the in-process dispatcher.Start.
 *
 * trigger_payload is stamped as raw JSON; the worker reads it
 * verbatim into NodeView.TriggerPayload (S07-02).
 */
export interface CreateRunSkeletonParams {
  workflowId: string;
  versionId: string;
  triggerType: 'manual' | 'webhook' | 'schedule';
  triggerPayload: unknown;
  dag: Dag;
}

export async function createRunSkeleton(
  params: CreateRunSkeletonParams,
): Promise<{ runId: string }> {
  return tx(async (client) => {
    const runRes = await client.query<{ id: string }>(
      `INSERT INTO runs (workflow_id, version_id, status, trigger_type, started_at, trigger_payload)
       VALUES ($1, $2, 'running', $3, now(), $4::jsonb)
       RETURNING id`,
      [
        params.workflowId,
        params.versionId,
        params.triggerType,
        JSON.stringify(params.triggerPayload),
      ],
    );
    const runId = runRes.rows[0]!.id;

    for (const node of params.dag.nodes) {
      await client.query(
        `INSERT INTO node_runs (run_id, node_id, node_type, status, attempt)
         VALUES ($1, $2, $3, 'pending', 1)`,
        [runId, node.id, node.type],
      );
    }
    return { runId };
  });
}

/**
 * Transition `runs.status` to 'cancelling' if and only if the run is
 * currently in a cancellable status. Returns true when the transition
 * happened, false when the run was already terminal (the SQL UPDATE
 * affected 0 rows). The compare-and-set is atomic at the row level.
 *
 * The gateway publishes on helmsman:run:cancel AFTER this returns
 * true — running them in the same transaction would couple Redis
 * availability to Postgres tx commit, which is brittle. The worker's
 * canceller is the SoT for "is a run actively being cancelled".
 */
export async function transitionRunToCancelling(runId: string): Promise<boolean> {
  return tx(async (client) => {
    const res = await client.query(
      `UPDATE runs
          SET status = 'cancelling'
        WHERE id = $1
          AND status NOT IN ('success', 'failed', 'cancelled', 'cancelling')`,
      [runId],
    );
    return (res.rowCount ?? 0) > 0;
  });
}

// ─── Sprint 9 / S09C-02: run listing + detail for the frontend Runs view ─────

export interface RunListItem {
  id: string;
  workflow_id: string;
  workflow_name: string;
  status: string;
  trigger_type: string;
  started_at: Date | null;
  finished_at: Date | null;
}

/** List the user's runs, newest-first, paginated. User-scoped via workflow ownership. */
export async function listRunsForUser(
  userId: string,
  limit: number,
  offset: number,
): Promise<RunListItem[]> {
  return query<RunListItem>(
    `SELECT r.id, r.workflow_id, w.name AS workflow_name, r.status,
            r.trigger_type, r.started_at, r.finished_at
       FROM runs r
       JOIN workflows w ON w.id = r.workflow_id
      WHERE w.user_id = $1
      ORDER BY r.started_at DESC NULLS LAST, r.id DESC
      LIMIT $2 OFFSET $3`,
    [userId, limit, offset],
  );
}

export interface NodeRunRow {
  id: string;
  node_id: string;
  node_type: string;
  status: string;
  attempt: number;
  started_at: Date | null;
  finished_at: Date | null;
  error: string | null;
  error_class: string | null;
  // Per-node I/O (Sprint 10 / S10-05). Columns already exist (Sprint 4) — no
  // migration. jsonb comes back as parsed JS values from `pg`.
  input_json: unknown;
  output_json: unknown;
}

/**
 * The DAG JSON for a run's pinned version (Sprint 10 / S10-03) — used to lay
 * out the live run canvas. Keyed by the run's version_id so the canvas shows
 * exactly the graph that executed, even if the workflow has since changed.
 */
export async function getRunVersionDag(versionId: string): Promise<unknown | undefined> {
  const row = await maybeOne<{ dag_json: unknown }>(
    `SELECT dag_json FROM workflow_versions WHERE id = $1`,
    [versionId],
  );
  return row?.dag_json;
}

/** The node_runs for a run, ordered for display. */
export async function getNodeRunsForRun(runId: string): Promise<NodeRunRow[]> {
  return query<NodeRunRow>(
    `SELECT id, node_id, node_type, status, attempt, started_at, finished_at,
            error, error_class, input_json, output_json
       FROM node_runs
      WHERE run_id = $1
      ORDER BY started_at ASC NULLS LAST, node_id ASC, attempt ASC`,
    [runId],
  );
}
