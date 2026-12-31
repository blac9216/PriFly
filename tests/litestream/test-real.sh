#!/usr/bin/env bash
# Runs the tests of the named Go packages with the real Litestream, the pinned release, or the one that PRIFLY_LITESTREAM
# names. Go's own suite skips the tests that need it.
# Usage: test-real.sh PACKAGE...   Exit: 0; 2 usage; other non-zero if a test fails or is skipped, or if a package has none.
set -euo pipefail
(($#)) || { echo "usage: test-real.sh PACKAGE..." >&2; exit 2; }
cd "$(dirname "${BASH_SOURCE[0]}")/../.."
T=$(mktemp -d)
trap 'rm -rf "$T"' EXIT
PRIFLY_LITESTREAM=${PRIFLY_LITESTREAM:-$(bash scripts/live/litestream-install.sh --into "$T")}
export PRIFLY_LITESTREAM
go test -count=1 -timeout 30m -v "$@" 2>&1 | tee "$T/log" | grep -E '^(ok|FAIL|panic|--- )|^ +[A-Za-z0-9_]+\.go:'
if grep -E -- '--- SKIP|no test(s to run| files)' "$T/log"; then
  echo "FAIL a test didn't run, although the program is there" >&2
  exit 1
fi
