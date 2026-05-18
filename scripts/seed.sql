-- Helmsman demo seed data.
-- Re-runnable: deterministic UUIDs + ON CONFLICT make this idempotent.

BEGIN;

-- ─── Demo user ─────────────────────────────────────────────────────────────
-- Fixed UUID so we can reference it from the workflow row below. The bcrypt
-- hash is produced server-side by pgcrypto (extension enabled in 01-schema.sql)
-- so the script has no external dependency on a bcrypt CLI.
INSERT INTO users (id, email, password_hash)
VALUES (
  '00000000-0000-0000-0000-000000000001'::uuid,
  'demo@helmsman.local',
  crypt('helmsman-demo-dev-only', gen_salt('bf', 10))
)
ON CONFLICT (email) DO NOTHING;

-- ─── Demo workflow ─────────────────────────────────────────────────────────
INSERT INTO workflows (id, user_id, name)
VALUES (
  '00000000-0000-0000-0000-0000000000a0'::uuid,
  '00000000-0000-0000-0000-000000000001'::uuid,
  'Demo: fetch JSON and pass it through'
)
ON CONFLICT (id) DO NOTHING;

-- ─── First version of the demo workflow ────────────────────────────────────
-- Minimal 2-node DAG: a manual trigger feeding an HTTP GET. Exercises the
-- §10.6 schema (nodes / edges / position / config / templating) end-to-end
-- without depending on any engine code (engine lands in Sprint 4).
INSERT INTO workflow_versions (id, workflow_id, version, dag_json)
VALUES (
  '00000000-0000-0000-0000-0000000000b0'::uuid,
  '00000000-0000-0000-0000-0000000000a0'::uuid,
  1,
  $${
    "nodes": [
      {
        "id": "n1",
        "type": "trigger.manual",
        "position": {"x": 80, "y": 120},
        "config": {}
      },
      {
        "id": "n2",
        "type": "action.http",
        "position": {"x": 360, "y": 120},
        "config": {
          "method": "GET",
          "url": "https://httpbin.org/json",
          "headers": {}
        }
      }
    ],
    "edges": [
      {"source": "n1", "target": "n2"}
    ]
  }$$::jsonb
)
ON CONFLICT (workflow_id, version) DO NOTHING;

COMMIT;
