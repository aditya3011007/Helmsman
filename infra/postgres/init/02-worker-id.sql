-- Helmsman | Sprint 5 | S05-06 — node_runs.worker_id
--
-- Adds the worker_id column to node_runs so distributed runs record
-- which worker (queue.Consumer ID) actually executed each node-attempt.
-- Useful for ops debugging ("which replica processed this node?") and
-- for the Sprint 11 SigNoz dashboards (per-worker throughput, error
-- attribution).
--
-- This script lives at infra/postgres/init/ which Postgres only
-- executes on a *clean* volume. For an existing dev volume, apply
-- manually:
--   docker compose exec -T postgres psql -U helmsman -d helmsman \
--     -f /docker-entrypoint-initdb.d/02-worker-id.sql
-- or run `make clean && make up && make seed` to start fresh.

ALTER TABLE node_runs
  ADD COLUMN IF NOT EXISTS worker_id text;

-- No index — worker_id is filter-only-on-demand. We can revisit if
-- per-worker queries become a hot path in Sprint 11.

COMMENT ON COLUMN node_runs.worker_id IS
  'Sprint 5+: queue.Consumer ID of the worker that processed this attempt. NULL for in-process runs via runner.Runner.RunInProcess (tests + Sprint 4 path).';
