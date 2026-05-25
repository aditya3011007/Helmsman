import { maybeOne, query, tx } from './query.js';

/**
 * Sprint 7 / S07-04 — schedules query layer.
 *
 * Schedules are owned transitively through workflows (schedules.workflow_id
 * → workflows.user_id). Every owner-scoped query JOINs through workflows.
 *
 * Engine-side reads (cron.Scheduler.LoadEnabledSchedules /
 * cron.Scheduler.LoadSchedule from internal/store/schedules.go) are
 * intentionally NOT user-scoped — the scheduler fires whatever's enabled,
 * regardless of which user owns it.
 */
export type CatchupPolicy = 'skip_missed' | 'run_once';

export interface ScheduleRow {
  id: string;
  workflow_id: string;
  cron_expr: string;
  enabled: boolean;
  next_fire_at: Date | null;
  last_fire_at: Date | null;
  catchup_policy: CatchupPolicy;
}

export interface CreateScheduleParams {
  workflowId: string;
  userId: string;
  cronExpr: string;
  catchupPolicy: CatchupPolicy;
  nextFireAt: Date;
}

/**
 * Create a schedule against a workflow the user owns. Ownership check
 * + INSERT share one tx so a workflow deleted concurrently can't
 * leave an orphaned schedule.
 *
 * Returns undefined when the workflow isn't owned by the user (route
 * handler maps to 404).
 */
export async function createSchedule(
  params: CreateScheduleParams,
): Promise<ScheduleRow | undefined> {
  return tx(async (client) => {
    const owned = await client.query<{ id: string }>(
      `SELECT id FROM workflows WHERE id = $1 AND user_id = $2`,
      [params.workflowId, params.userId],
    );
    if (owned.rowCount === 0) return undefined;

    const inserted = await client.query<ScheduleRow>(
      `INSERT INTO schedules (workflow_id, cron_expr, enabled, next_fire_at, catchup_policy)
       VALUES ($1, $2, true, $3, $4)
       RETURNING id, workflow_id, cron_expr, enabled, next_fire_at, last_fire_at, catchup_policy`,
      [params.workflowId, params.cronExpr, params.nextFireAt, params.catchupPolicy],
    );
    return inserted.rows[0];
  });
}

export async function listSchedulesForWorkflow(
  userId: string,
  workflowId: string,
): Promise<ScheduleRow[]> {
  return query<ScheduleRow>(
    `SELECT s.id, s.workflow_id, s.cron_expr, s.enabled, s.next_fire_at,
            s.last_fire_at, s.catchup_policy
       FROM schedules s
       JOIN workflows w ON w.id = s.workflow_id
      WHERE s.workflow_id = $1 AND w.user_id = $2
      ORDER BY s.next_fire_at ASC NULLS LAST`,
    [workflowId, userId],
  );
}

export async function getScheduleForUser(
  userId: string,
  scheduleId: string,
): Promise<ScheduleRow | undefined> {
  return maybeOne<ScheduleRow>(
    `SELECT s.id, s.workflow_id, s.cron_expr, s.enabled, s.next_fire_at,
            s.last_fire_at, s.catchup_policy
       FROM schedules s
       JOIN workflows w ON w.id = s.workflow_id
      WHERE s.id = $1 AND w.user_id = $2`,
    [scheduleId, userId],
  );
}

export interface UpdateScheduleParams {
  cronExpr?: string;
  enabled?: boolean;
  catchupPolicy?: CatchupPolicy;
  /** Optional recomputed next_fire_at — supplied by the route handler when cronExpr changes. */
  nextFireAt?: Date;
}

/**
 * Apply a partial update to a schedule the user owns. Returns the
 * updated row, or undefined when the schedule doesn't exist /
 * isn't owned.
 */
export async function updateSchedule(
  userId: string,
  scheduleId: string,
  patch: UpdateScheduleParams,
): Promise<ScheduleRow | undefined> {
  const sets: string[] = [];
  const args: unknown[] = [scheduleId, userId];
  let argIdx = 3;
  if (patch.cronExpr !== undefined) {
    sets.push(`cron_expr = $${argIdx++}`);
    args.push(patch.cronExpr);
  }
  if (patch.enabled !== undefined) {
    sets.push(`enabled = $${argIdx++}`);
    args.push(patch.enabled);
  }
  if (patch.catchupPolicy !== undefined) {
    sets.push(`catchup_policy = $${argIdx++}`);
    args.push(patch.catchupPolicy);
  }
  if (patch.nextFireAt !== undefined) {
    sets.push(`next_fire_at = $${argIdx++}`);
    args.push(patch.nextFireAt);
  }
  if (sets.length === 0) {
    return getScheduleForUser(userId, scheduleId);
  }
  const result = await query<ScheduleRow>(
    `UPDATE schedules s
        SET ${sets.join(', ')}
       FROM workflows w
      WHERE s.id = $1 AND s.workflow_id = w.id AND w.user_id = $2
      RETURNING s.id, s.workflow_id, s.cron_expr, s.enabled, s.next_fire_at,
                s.last_fire_at, s.catchup_policy`,
    args,
  );
  return result[0];
}

export async function deleteSchedule(
  userId: string,
  scheduleId: string,
): Promise<boolean> {
  const result = await query<{ id: string }>(
    `DELETE FROM schedules s
      USING workflows w
      WHERE s.id = $1 AND s.workflow_id = w.id AND w.user_id = $2
      RETURNING s.id`,
    [scheduleId, userId],
  );
  return result.length > 0;
}
