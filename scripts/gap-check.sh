#!/usr/bin/env bash
# Gap-detection scan: fails CI if placeholder text or empty source files slip in.
# Looks for placeholder patterns inside committed source under services/ and packages/.
# Exits non-zero if any finding is detected so CI can gate on it.

set -u

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

found=0

# 1. Placeholder text patterns. .gitkeep, MEMORY/.helm files, and node_modules excluded.
if command -v rg >/dev/null 2>&1; then
  PATTERN='TODO|FIXME|not implemented|Coming soon|panic\("todo"\)|panic\("not implemented"\)'
  matches=$(rg --line-number --hidden \
    --glob '!**/node_modules/**' \
    --glob '!**/.git/**' \
    --glob '!**/.next/**' \
    --glob '!**/dist/**' \
    --glob '!**/build/**' \
    --glob '!.gitkeep' \
    --glob 'services/**' --glob 'packages/**' \
    -e "$PATTERN" 2>/dev/null || true)
else
  matches=$(grep -RIn --exclude-dir=node_modules --exclude-dir=.next \
    --exclude-dir=dist --exclude-dir=build \
    -E 'TODO|FIXME|not implemented|Coming soon' \
    services packages 2>/dev/null || true)
fi

if [ -n "$matches" ]; then
  echo "✗ Placeholder text found:"
  echo "$matches"
  found=1
fi

# 2. Zero-byte files under services/ and packages/ (excluding .gitkeep + tooling dirs).
empties=$(find services packages \
  \( -type d \( -name node_modules -o -name dist -o -name coverage -o -name .next \) -prune \) -o \
  \( -type f ! -name '.gitkeep' -size 0 -print \) 2>/dev/null || true)
if [ -n "$empties" ]; then
  echo "✗ Empty source files:"
  echo "$empties"
  found=1
fi

if [ $found -eq 0 ]; then
  echo "✓ No gaps detected."
fi

exit $found
