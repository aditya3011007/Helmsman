import { maybeOne, tx } from './query.js';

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
