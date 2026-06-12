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

-- ─── Demo workflow #2: the live-execution showcase (Sprint 10 / S10-08) ──────
-- An 11-node, multi-level DAG with a 3-way fan-out and a 3-way join, paced by
-- action.delay nodes so the live canvas animates node-by-node for a few
-- seconds — the README demo-GIF subject. Uses only trigger.manual /
-- action.delay / action.transform with static mappings, so it runs all-green
-- in the demo stack with no external dependency.
INSERT INTO workflows (id, user_id, name)
VALUES (
  '00000000-0000-0000-0000-0000000000a1'::uuid,
  '00000000-0000-0000-0000-000000000001'::uuid,
  'Showcase: parallel pipeline (live demo)'
)
ON CONFLICT (id) DO NOTHING;

INSERT INTO workflow_versions (id, workflow_id, version, dag_json)
VALUES (
  '00000000-0000-0000-0000-0000000000b1'::uuid,
  '00000000-0000-0000-0000-0000000000a1'::uuid,
  1,
  $${
    "nodes": [
      {"id": "trigger",  "type": "trigger.manual",   "position": {"x": 40,   "y": 200}, "config": {}},
      {"id": "fan_a",    "type": "action.delay",      "position": {"x": 280,  "y": 40},  "config": {"delayMs": 600}},
      {"id": "fan_b",    "type": "action.delay",      "position": {"x": 280,  "y": 200}, "config": {"delayMs": 900}},
      {"id": "fan_c",    "type": "action.delay",      "position": {"x": 280,  "y": 360}, "config": {"delayMs": 1200}},
      {"id": "map_a",    "type": "action.transform",  "position": {"x": 540,  "y": 40},  "config": {"mapping": {"branch": "a"}}},
      {"id": "map_b",    "type": "action.transform",  "position": {"x": 540,  "y": 200}, "config": {"mapping": {"branch": "b"}}},
      {"id": "map_c",    "type": "action.transform",  "position": {"x": 540,  "y": 360}, "config": {"mapping": {"branch": "c"}}},
      {"id": "join",     "type": "action.transform",  "position": {"x": 800,  "y": 200}, "config": {"mapping": {"merged": true}}},
      {"id": "settle",   "type": "action.delay",      "position": {"x": 1040, "y": 200}, "config": {"delayMs": 700}},
      {"id": "finalize", "type": "action.transform",  "position": {"x": 1300, "y": 200}, "config": {"mapping": {"step": "final"}}},
      {"id": "done",     "type": "action.transform",  "position": {"x": 1560, "y": 200}, "config": {"mapping": {"done": true}}}
    ],
    "edges": [
      {"source": "trigger", "target": "fan_a"},
      {"source": "trigger", "target": "fan_b"},
      {"source": "trigger", "target": "fan_c"},
      {"source": "fan_a", "target": "map_a"},
      {"source": "fan_b", "target": "map_b"},
      {"source": "fan_c", "target": "map_c"},
      {"source": "map_a", "target": "join"},
      {"source": "map_b", "target": "join"},
      {"source": "map_c", "target": "join"},
      {"source": "join", "target": "settle"},
      {"source": "settle", "target": "finalize"},
      {"source": "finalize", "target": "done"}
    ]
  }$$::jsonb
)
ON CONFLICT (workflow_id, version) DO NOTHING;

COMMIT;
