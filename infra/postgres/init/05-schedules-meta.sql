-- Sprint 7 / S07-03: schedules-side schema additions.
--
-- Two additive columns on `schedules`. No new tables — the table
-- itself was defined in 01-schema.sql; only catchup_policy and
-- last_fire_at are needed for the cron scheduler (ADR-021 catch-up
-- semantics + the SQL-CAS-on-next_fire_at guarantee from ADR-022).
--
-- This migration is a prerequisite for S07-03 (cron scheduler) AND
-- a hard dependency of S07-04 (schedules CRUD endpoints) — both
-- read/write these columns.
--
-- Idempotency (ADD COLUMN IF NOT EXISTS) is mandatory for the
-- apply-pending-migrations.sh bootstrap path that re-applies every
-- file on first run to record sha256s.

-- ─── schedules.catchup_policy ─────────────────────────────────────────────
-- 'skip_missed' (default): on engine boot / cron-leader promotion,
-- recompute next_fire_at = cron.Next(now). Any fires that would have
-- happened during the gap are dropped.
--
-- 'run_once': if next_fire_at < now AND last_fire_at < next_fire_at,
-- fire EXACTLY ONE catch-up run, then advance. Bounded — at most one
-- catch-up regardless of gap length.
--
-- ADR-021 is the authoritative spec.
ALTER TABLE schedules
  ADD COLUMN IF NOT EXISTS catchup_policy text NOT NULL DEFAULT 'skip_missed';

-- The CHECK constraint is dropped + re-added to make the migration
-- safely re-runnable: ADD CONSTRAINT IF NOT EXISTS doesn't exist on
-- Postgres 16 (it does on 17+), so we use the DROP IF EXISTS / ADD
-- idiom that 03-sprint-6-meta.sql also uses for the node_runs status
-- CHECK widening.
ALTER TABLE schedules DROP CONSTRAINT IF EXISTS schedules_catchup_policy_check;
ALTER TABLE schedules ADD CONSTRAINT schedules_catchup_policy_check
  CHECK (catchup_policy = ANY (ARRAY['skip_missed'::text, 'run_once'::text]));

COMMENT ON COLUMN schedules.catchup_policy IS
  'ADR-021. skip_missed (default) drops fires during downtime; run_once fires exactly one catch-up.';

-- ─── schedules.last_fire_at ───────────────────────────────────────────────
-- The last `next_fire_at` value the leader actually fired on. Two
-- uses:
--   1. The `run_once` catch-up check: distinguish "ran late then
--      bounced" from "never ran" — without this column the difference
--      is unrepresentable.
--   2. Telemetry: "schedules health" dashboard (Sprint 11+) shows
--      when each schedule last fired.
--
-- Nullable — a freshly-created schedule has no last fire.
ALTER TABLE schedules
  ADD COLUMN IF NOT EXISTS last_fire_at timestamptz;
