#!/usr/bin/env bash
# Helmsman seed script — inserts one demo user and one sample workflow with a
# 2-node DAG (trigger.manual → action.http) into the running Postgres container.
#
# Idempotent: deterministic UUIDs + ON CONFLICT clauses mean repeated runs are
# safe and produce no duplicates. The script is invoked by `make seed`.

set -euo pipefail

cd "$(dirname "$0")/.."

PG_SERVICE="postgres"
PG_USER="${POSTGRES_USER:-helmsman}"
PG_DB="${POSTGRES_DB:-helmsman}"
SEED_SQL_PATH="scripts/seed.sql"

if [ ! -f "$SEED_SQL_PATH" ]; then
  echo "✗ ${SEED_SQL_PATH} missing" >&2
  exit 1
fi

# Wait briefly for Postgres to accept connections (in case the user just ran `make up`).
for attempt in 1 2 3 4 5 6 7 8 9 10; do
  if docker compose exec -T "$PG_SERVICE" pg_isready -U "$PG_USER" -d "$PG_DB" >/dev/null 2>&1; then
    break
  fi
  if [ "$attempt" -eq 10 ]; then
    echo "✗ Postgres never became ready (10 attempts × 1s). Is the stack up? Try \`make up\` first." >&2
    exit 1
  fi
  sleep 1
done

echo "→ applying ${SEED_SQL_PATH}"
docker compose exec -T "$PG_SERVICE" psql -U "$PG_USER" -d "$PG_DB" -v ON_ERROR_STOP=1 < "$SEED_SQL_PATH"

echo ""
echo "→ row counts:"
docker compose exec -T "$PG_SERVICE" psql -U "$PG_USER" -d "$PG_DB" -At -c "
  SELECT 'users             ' || count(*) FROM users
  UNION ALL SELECT 'workflows         ' || count(*) FROM workflows
  UNION ALL SELECT 'workflow_versions ' || count(*) FROM workflow_versions;"

echo ""
echo "✓ seed complete"
echo "  demo user:     demo@helmsman.local"
echo "  demo password: helmsman-demo-dev-only  (dev only; bcrypt-hashed via pgcrypto)"
