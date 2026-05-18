#!/usr/bin/env bash
# Helmsman reset script — DESTRUCTIVELY wipes local Helmsman state and brings
# the stack back up with a fresh schema. Affects only the helmsman docker
# compose project; other projects on the same daemon are untouched.
#
# Use when:
#   • the Postgres schema changed and you want it re-applied from
#     infra/postgres/init/*.sql
#   • Redis state needs to be cleared
#   • observability data should be discarded

set -euo pipefail

cd "$(dirname "$0")/.."

if [ "${1:-}" != "--yes" ] && [ -t 0 ]; then
  echo "This will run \`docker compose down -v\` for the helmsman project."
  echo "All local Postgres, Redis, Prometheus, Loki, and Grafana data will be lost."
  read -r -p "Continue? [y/N] " reply
  case "$reply" in
    y|Y|yes|YES) ;;
    *) echo "aborted."; exit 1 ;;
  esac
fi

echo "→ docker compose down -v"
docker compose down -v

echo "→ docker compose up -d"
docker compose up -d

echo "→ waiting for all containers to report healthy (up to 90s)"
deadline=$(( $(date +%s) + 90 ))
while [ "$(date +%s)" -lt "$deadline" ]; do
  total=$(docker compose ps --format json | grep -c '"State"' || true)
  healthy=$(docker compose ps --format json | grep -c '"Health":"healthy"' || true)
  echo "  ${healthy}/${total} healthy"
  if [ "$total" -gt 0 ] && [ "$healthy" = "$total" ]; then
    echo "✓ all healthy"
    docker compose ps
    exit 0
  fi
  sleep 3
done

echo "✗ timed out waiting for containers to become healthy" >&2
docker compose ps
exit 1
