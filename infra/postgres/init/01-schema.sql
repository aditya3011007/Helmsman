-- Helmsman — initial Postgres schema.
-- Runs once when the postgres container's data volume is empty
-- (Postgres init-script convention: any file under /docker-entrypoint-initdb.d
-- is executed in lexical order against the freshly-created database).
--
-- Idempotency: every statement uses IF NOT EXISTS, so a manual re-run is safe.

-- ─── Extensions ────────────────────────────────────────────────────────────
CREATE EXTENSION IF NOT EXISTS vector;       -- pgvector, for AI-search embeddings (Sprint 11)
CREATE EXTENSION IF NOT EXISTS pgcrypto;     -- gen_random_uuid() for default IDs

-- ─── Reusable timestamp trigger ────────────────────────────────────────────
CREATE OR REPLACE FUNCTION helmsman_set_updated_at() RETURNS trigger AS $$
BEGIN
  NEW.updated_at := now();
  RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- ─── users ─────────────────────────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS users (
  id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  email         text NOT NULL UNIQUE,
  password_hash text NOT NULL,
  created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS users_email_lower_idx ON users (lower(email));

-- ─── workflows ─────────────────────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS workflows (
  id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id    uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name       text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS workflows_user_id_idx ON workflows (user_id);

DROP TRIGGER IF EXISTS workflows_set_updated_at ON workflows;
CREATE TRIGGER workflows_set_updated_at
  BEFORE UPDATE ON workflows
  FOR EACH ROW EXECUTE FUNCTION helmsman_set_updated_at();

-- ─── workflow_versions ─────────────────────────────────────────────────────
-- One immutable snapshot per save (versioning on PUT, ARCHITECTURE.md §5).
CREATE TABLE IF NOT EXISTS workflow_versions (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  workflow_id uuid NOT NULL REFERENCES workflows(id) ON DELETE CASCADE,
  version     integer NOT NULL,
  dag_json    jsonb NOT NULL,
  created_at  timestamptz NOT NULL DEFAULT now(),
  UNIQUE (workflow_id, version)
);
CREATE INDEX IF NOT EXISTS workflow_versions_workflow_id_idx
  ON workflow_versions (workflow_id);

-- ─── runs ──────────────────────────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS runs (
  id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  workflow_id   uuid NOT NULL REFERENCES workflows(id) ON DELETE CASCADE,
  version_id    uuid NOT NULL REFERENCES workflow_versions(id) ON DELETE RESTRICT,
  status        text NOT NULL
                CHECK (status IN ('pending','running','success','failed','cancelled','cancelling')),
  trigger_type  text NOT NULL
                CHECK (trigger_type IN ('manual','webhook','schedule')),
  started_at    timestamptz,
  finished_at   timestamptz,
  error         text
);
CREATE INDEX IF NOT EXISTS runs_workflow_id_idx ON runs (workflow_id);
CREATE INDEX IF NOT EXISTS runs_status_idx      ON runs (status);

-- ─── node_runs ─────────────────────────────────────────────────────────────
-- One row per (run, node, attempt). The uniqueness constraint backs the
-- exactly-once-per-attempt semantics described in ARCHITECTURE.md §7.
CREATE TABLE IF NOT EXISTS node_runs (
  id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  run_id       uuid NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  node_id      text NOT NULL,
  node_type    text NOT NULL,
  status       text NOT NULL
               CHECK (status IN ('pending','running','success','failed','skipped')),
  input_json   jsonb,
  output_json  jsonb,
  attempt      integer NOT NULL DEFAULT 1 CHECK (attempt >= 1),
  started_at   timestamptz,
  finished_at  timestamptz,
  error        text,
  UNIQUE (run_id, node_id, attempt)
);
CREATE INDEX IF NOT EXISTS node_runs_run_id_idx ON node_runs (run_id);
CREATE INDEX IF NOT EXISTS node_runs_status_idx ON node_runs (status);

-- ─── schedules ─────────────────────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS schedules (
  id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  workflow_id   uuid NOT NULL REFERENCES workflows(id) ON DELETE CASCADE,
  cron_expr     text NOT NULL,
  enabled       boolean NOT NULL DEFAULT true,
  next_fire_at  timestamptz
);
CREATE INDEX IF NOT EXISTS schedules_next_fire_at_idx
  ON schedules (next_fire_at) WHERE enabled;

-- ─── webhooks ──────────────────────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS webhooks (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  workflow_id uuid NOT NULL REFERENCES workflows(id) ON DELETE CASCADE,
  path_token  text NOT NULL UNIQUE,
  enabled     boolean NOT NULL DEFAULT true
);

-- ─── credentials ───────────────────────────────────────────────────────────
-- encrypted_value holds AES-GCM ciphertext; encryption key lives in env
-- (CREDENTIALS_ENCRYPTION_KEY). Encryption itself lands in Sprint 11.
CREATE TABLE IF NOT EXISTS credentials (
  id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id         uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name            text NOT NULL,
  type            text NOT NULL,
  encrypted_value bytea NOT NULL,
  created_at      timestamptz NOT NULL DEFAULT now(),
  UNIQUE (user_id, name)
);
CREATE INDEX IF NOT EXISTS credentials_user_id_idx ON credentials (user_id);
