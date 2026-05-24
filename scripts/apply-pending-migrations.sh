#!/usr/bin/env bash
# Helmsman migration runner — applies infra/postgres/init/*.sql files that
# haven't been recorded in the schema_migrations tracking table, in lex order.
#
# Why this exists: Postgres' /docker-entrypoint-initdb.d only fires on a fresh
# data volume. Adding a new init/*.sql file mid-sprint and re-running
# `docker compose up -d` does NOT pick it up — you'd have to `make clean` (wipes
# the volume) or psql -f it manually. Sprint 6's BUG-003 fallout taught us that
# manual migration application is exactly the kind of step that gets forgotten
# during sprint planning. This script lets `make migrate` be the canonical way
# to pick up new SQL.
#
# Contract:
#   • Maintains `helmsman_schema_migrations(filename text primary key, sha256,
#     applied_at timestamptz)` (auto-created on first run).
#   • For each file in infra/postgres/init/*.sql (sorted), in order:
#       - If row exists with matching sha256 → skip.
#       - If row exists with different sha256 → ERROR (migration was edited
#         after being applied; manual intervention required).
#       - If no row → apply inside a transaction, then insert the row.
#   • Migrations MUST be idempotent (use IF NOT EXISTS / DROP CONSTRAINT IF
#     EXISTS / etc.) so that on first script-run against an existing volume,
#     re-applying 01/02/03 is safe — the entrypoint already ran them and they
#     are all CREATE IF NOT EXISTS or ADD COLUMN IF NOT EXISTS.
#
# Usage:
#   ./scripts/apply-pending-migrations.sh
#
# Exit codes:
#   0  all migrations applied (or already up to date)
#   1  Postgres unreachable, or a migration failed, or a checksum mismatch

set -euo pipefail

cd "$(dirname "$0")/.."

PG_SERVICE="postgres"
PG_USER="${POSTGRES_USER:-helmsman}"
PG_DB="${POSTGRES_DB:-helmsman}"
MIGRATIONS_DIR="infra/postgres/init"
TRACKING_TABLE="helmsman_schema_migrations"

if [ ! -d "$MIGRATIONS_DIR" ]; then
  echo "✗ ${MIGRATIONS_DIR} missing" >&2
  exit 1
fi

# Wait briefly for Postgres to accept connections.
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

# Helpers — wrap psql so callers don't repeat the docker-compose preamble.
psql_exec() {
  docker compose exec -T "$PG_SERVICE" psql -U "$PG_USER" -d "$PG_DB" -v ON_ERROR_STOP=1 "$@"
}

psql_query() {
  docker compose exec -T "$PG_SERVICE" psql -U "$PG_USER" -d "$PG_DB" -At -v ON_ERROR_STOP=1 -c "$1"
}

# Bootstrap the tracking table (idempotent).
psql_exec >/dev/null <<SQL
CREATE TABLE IF NOT EXISTS ${TRACKING_TABLE} (
  filename   text PRIMARY KEY,
  sha256     text NOT NULL,
  applied_at timestamptz NOT NULL DEFAULT now()
);
SQL

# Portable sha256: prefer shasum (BSD/macOS + most Linux), fall back to sha256sum.
sha_of() {
  if command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1" | awk '{print $1}'
  elif command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  else
    echo "✗ neither shasum nor sha256sum found in PATH" >&2
    exit 1
  fi
}

applied_count=0
skipped_count=0

# Lex-order is the contract: 01-, 02-, 03-, … prefix every file. Glob expansion
# in bash is lex-sorted by default; quote-protect against `set -u` if the dir
# is empty.
shopt -s nullglob
files=( "$MIGRATIONS_DIR"/*.sql )
shopt -u nullglob

if [ "${#files[@]}" -eq 0 ]; then
  echo "→ no .sql files in ${MIGRATIONS_DIR}; nothing to do."
  exit 0
fi

for path in "${files[@]}"; do
  filename="$(basename "$path")"
  checksum="$(sha_of "$path")"

  recorded="$(psql_query "SELECT sha256 FROM ${TRACKING_TABLE} WHERE filename = '$(printf '%s' "$filename" | sed "s/'/''/g")';" || true)"

  if [ -n "$recorded" ]; then
    if [ "$recorded" = "$checksum" ]; then
      echo "  · ${filename} — already applied"
      skipped_count=$(( skipped_count + 1 ))
      continue
    fi
    echo "✗ ${filename} was applied with sha256=${recorded} but on-disk file is sha256=${checksum}." >&2
    echo "  Migrations are immutable once applied. Resolution options:" >&2
    echo "    • Revert your edit so the file matches the recorded checksum, OR" >&2
    echo "    • Add a NEW migration that supersedes the change, OR" >&2
    echo "    • If you know what you're doing on a dev volume, \`make clean\` and start over." >&2
    exit 1
  fi

  echo "→ applying ${filename}"
  # Each migration applies inside a single psql session. The migration's own
  # SQL is responsible for transaction boundaries if it needs them; in practice
  # `ON_ERROR_STOP=1` aborts on the first failing statement and we never reach
  # the INSERT into the tracking table, so a half-applied migration won't get
  # marked as applied. (Postgres still wraps each statement in an implicit txn.)
  psql_exec < "$path"
  psql_exec >/dev/null <<SQL
INSERT INTO ${TRACKING_TABLE} (filename, sha256)
VALUES ('$(printf '%s' "$filename" | sed "s/'/''/g")', '${checksum}');
SQL
  applied_count=$(( applied_count + 1 ))
done

echo ""
echo "✓ migration run complete — applied ${applied_count}, skipped ${skipped_count} (already up to date)"
