-- Sprint 6 / S06-03: add `error_class` to node_runs so the worker can
-- persist the typed error taxonomy (ADR-017) alongside the raw error
-- message. Empty string when the row succeeded — joining on this
-- column lets dashboards + the Sprint-9 UI group failures by cause
-- (http_5xx, network, timeout, config, template, cancelled, etc.).
--
-- Like 02-worker-id.sql before it, this migration only fires on a
-- fresh Postgres volume. Existing dev volumes need either
--   `make clean && make up && make seed`
-- (wipes everything) OR a manual one-off:
--   docker compose exec -T postgres psql -U helmsman -d helmsman \
--     -f /docker-entrypoint-initdb.d/03-sprint-6-meta.sql

ALTER TABLE node_runs
  ADD COLUMN IF NOT EXISTS error_class text NOT NULL DEFAULT '';

-- Index supports the Sprint-9 UI's "group runs by failure class"
-- view; cheap on the sub-million-row scale we care about.
CREATE INDEX IF NOT EXISTS node_runs_error_class_idx
  ON node_runs (error_class)
  WHERE error_class <> '';

-- Extend the node_runs.status CHECK constraint with the Sprint-6
-- `delayed` and `cancelled` statuses. Sprint 6 S06-05 (action.delay)
-- uses `delayed` between re-deliveries; S06-06 uses `cancelled` when
-- a run is cancelled by the user. Both are non-terminal-running
-- statuses the worker recognises.
ALTER TABLE node_runs DROP CONSTRAINT IF EXISTS node_runs_status_check;
ALTER TABLE node_runs ADD CONSTRAINT node_runs_status_check
  CHECK (status = ANY (ARRAY[
    'pending'::text, 'running'::text, 'success'::text,
    'failed'::text, 'skipped'::text, 'delayed'::text,
    'cancelled'::text
  ]));
