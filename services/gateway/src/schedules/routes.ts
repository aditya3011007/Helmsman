import { Router } from 'express';
import { z } from 'zod';
import { CronExpressionParser } from 'cron-parser';
import { requireAuth } from '../auth/middleware.js';
import {
  createSchedule,
  deleteSchedule,
  getScheduleForUser,
  listSchedulesForWorkflow,
  updateSchedule,
  type CatchupPolicy,
  type ScheduleRow,
} from '../db/schedules.js';
import { getRedis } from '../redis/client.js';

/**
 * Sprint 7 / S07-04 — schedules CRUD.
 *
 *   POST   /workflows/:wfId/schedules     create
 *   GET    /workflows/:wfId/schedules     list
 *   GET    /schedules/:id                 read one
 *   PATCH  /schedules/:id                 partial update
 *   DELETE /schedules/:id                 delete
 *
 * On every mutation (create / patch / delete) the gateway PUBLISHes
 * on helmsman:schedules:changed so the engine-side cron Scheduler
 * picks up the change with sub-second latency (subscriber lands in
 * the same story). The publish is best-effort — Postgres remains
 * the SoT; the scheduler's periodic re-sync would catch up
 * eventually if a publish is missed.
 */
export const schedulesRouter = Router();
schedulesRouter.use(requireAuth);

export const workflowSchedulesRouter = Router({ mergeParams: true });
workflowSchedulesRouter.use(requireAuth);

/** Stable channel name — engine subscribes via cron.SchedulesChangedChannel. */
const ChannelSchedulesChanged = 'helmsman:schedules:changed';

const uuidSchema = z.string().uuid();
const catchupPolicySchema = z.enum(['skip_missed', 'run_once']);

const createBodySchema = z.object({
  cron_expr: z.string().min(1).max(200),
  catchup_policy: catchupPolicySchema.optional().default('skip_missed'),
});

const patchBodySchema = z.object({
  cron_expr: z.string().min(1).max(200).optional(),
  enabled: z.boolean().optional(),
  catchup_policy: catchupPolicySchema.optional(),
}).refine(
  (v) => v.cron_expr !== undefined || v.enabled !== undefined || v.catchup_policy !== undefined,
  { message: 'at least one field must be supplied' },
);

function parseCronExprOrNull(expr: string): Date | null {
  try {
    const interval = CronExpressionParser.parse(expr);
    return interval.next().toDate();
  } catch {
    return null;
  }
}

function wfIdFromParams(params: unknown): string | null {
  if (typeof params !== 'object' || params === null) return null;
  const raw = (params as Record<string, unknown>).wfId;
  if (typeof raw !== 'string') return null;
  return uuidSchema.safeParse(raw).success ? raw : null;
}

function publishChange(scheduleId: string, log?: { warn?: (o: unknown, m?: string) => void }): void {
  // Fire-and-forget — Postgres is SoT.
  getRedis()
    .publish(ChannelSchedulesChanged, scheduleId)
    .catch((err: unknown) => {
      log?.warn?.({ err, scheduleId }, 'schedules:changed publish failed');
    });
}

function serialize(row: ScheduleRow) {
  return {
    id: row.id,
    workflow_id: row.workflow_id,
    cron_expr: row.cron_expr,
    enabled: row.enabled,
    next_fire_at: row.next_fire_at,
    last_fire_at: row.last_fire_at,
    catchup_policy: row.catchup_policy,
  };
}

// ─── workflow-scoped: POST + GET list ─────────────────────────────────────

workflowSchedulesRouter.post('/', async (req, res) => {
  const wfId = wfIdFromParams(req.params);
  if (!wfId) return res.status(404).json({ error: 'not_found' });

  const body = createBodySchema.safeParse(req.body);
  if (!body.success) {
    return res.status(422).json({
      error: 'validation_failed',
      fields: Object.fromEntries(body.error.issues.map((i) => [i.path.join('.'), i.message])),
    });
  }

  const nextFire = parseCronExprOrNull(body.data.cron_expr);
  if (!nextFire) {
    return res.status(422).json({
      error: 'invalid_cron_expr',
      message: 'Could not parse cron expression',
    });
  }

  const created = await createSchedule({
    workflowId: wfId,
    userId: req.user!.id,
    cronExpr: body.data.cron_expr,
    catchupPolicy: body.data.catchup_policy as CatchupPolicy,
    nextFireAt: nextFire,
  });
  if (!created) return res.status(404).json({ error: 'not_found' });

  publishChange(created.id, req.log);
  res.status(201).json({ schedule: serialize(created) });
});

workflowSchedulesRouter.get('/', async (req, res) => {
  const wfId = wfIdFromParams(req.params);
  if (!wfId) return res.status(404).json({ error: 'not_found' });

  const schedules = await listSchedulesForWorkflow(req.user!.id, wfId);
  res.json({ schedules: schedules.map(serialize) });
});

// ─── id-scoped: GET / PATCH / DELETE ──────────────────────────────────────

schedulesRouter.get('/:id', async (req, res) => {
  const idCheck = uuidSchema.safeParse(req.params.id);
  if (!idCheck.success) return res.status(404).json({ error: 'not_found' });

  const sch = await getScheduleForUser(req.user!.id, idCheck.data);
  if (!sch) return res.status(404).json({ error: 'not_found' });

  res.json({ schedule: serialize(sch) });
});

schedulesRouter.patch('/:id', async (req, res) => {
  const idCheck = uuidSchema.safeParse(req.params.id);
  if (!idCheck.success) return res.status(404).json({ error: 'not_found' });

  const body = patchBodySchema.safeParse(req.body);
  if (!body.success) {
    return res.status(422).json({
      error: 'validation_failed',
      fields: Object.fromEntries(body.error.issues.map((i) => [i.path.join('.'), i.message])),
    });
  }

  // If cron_expr is changing, recompute next_fire_at server-side so
  // the scheduler reading the next-changed row sees a fresh schedule.
  let nextFire: Date | undefined;
  if (body.data.cron_expr !== undefined) {
    const computed = parseCronExprOrNull(body.data.cron_expr);
    if (!computed) {
      return res.status(422).json({
        error: 'invalid_cron_expr',
        message: 'Could not parse cron expression',
      });
    }
    nextFire = computed;
  }

  const updated = await updateSchedule(req.user!.id, idCheck.data, {
    cronExpr: body.data.cron_expr,
    enabled: body.data.enabled,
    catchupPolicy: body.data.catchup_policy,
    nextFireAt: nextFire,
  });
  if (!updated) return res.status(404).json({ error: 'not_found' });

  publishChange(updated.id, req.log);
  res.json({ schedule: serialize(updated) });
});

schedulesRouter.delete('/:id', async (req, res) => {
  const idCheck = uuidSchema.safeParse(req.params.id);
  if (!idCheck.success) return res.status(404).json({ error: 'not_found' });

  const deleted = await deleteSchedule(req.user!.id, idCheck.data);
  if (!deleted) return res.status(404).json({ error: 'not_found' });

  // The id-only payload tells the engine subscriber "if you're
  // tracking this schedule, drop it" — same channel, same shape.
  publishChange(idCheck.data, req.log);
  res.status(204).end();
});
