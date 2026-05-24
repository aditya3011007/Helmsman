-- Sprint 7 / S07-01: webhook-trigger schema additions.
--
-- Three additive columns. No new tables — `webhooks` and `runs` already
-- exist from 01-schema.sql. Webhook + schedule schema is split across
-- migrations #04 (this file) and #05 (Sprint 7 / S07-04, schedules-side
-- columns) so each story's migration sha256 stays stable under
-- scripts/apply-pending-migrations.sh.
--
-- Application path:
--   • Fresh volume → Postgres entrypoint runs this automatically.
--   • Existing dev volume → `make migrate` picks it up by checksum.
-- All ADD COLUMN IF NOT EXISTS so the script's first-run bootstrap
-- (which re-applies every file to record its sha256) is safe.

-- ─── runs.trigger_payload ──────────────────────────────────────────────────
-- Holds the inbound payload that started the run. Webhooks store
-- {body, headers, query}; scheduled fires (Sprint 7 / S07-03) store
-- {scheduled_at, schedule_id, cron_expr}; manual runs leave this null
-- (the trigger.manual executor falls back to its constructor binding
-- for back-compat with `engine run --input ...`).
ALTER TABLE runs
  ADD COLUMN IF NOT EXISTS trigger_payload jsonb;

COMMENT ON COLUMN runs.trigger_payload IS
  'Trigger-emitted payload, surfaced to trigger.* executors via NodeView.TriggerPayload (Sprint 7).';

-- ─── webhooks.created_at ──────────────────────────────────────────────────
-- 01-schema.sql defined webhooks without a creation timestamp; needed
-- for stable list ordering and for the "webhook age" telemetry view.
ALTER TABLE webhooks
  ADD COLUMN IF NOT EXISTS created_at timestamptz NOT NULL DEFAULT now();

-- ─── webhooks.last_triggered_at ───────────────────────────────────────────
-- Populated best-effort on each successful POST /hooks/:token. Powers
-- the "webhook health" list in the gateway UI (Sprint 9+) without
-- requiring a join through runs.
ALTER TABLE webhooks
  ADD COLUMN IF NOT EXISTS last_triggered_at timestamptz;
