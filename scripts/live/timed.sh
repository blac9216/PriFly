#!/usr/bin/env bash
# Runs one signed-in harness use (harness.sh, or any other use the harness-time ledger must charge) under the
# harness-time bound, and measures it. At --limit-s seconds it sends TERM, so harness.sh's own trap runs its
# abort cleanup (stop, then inventory); it sends KILL only once --allowance-s more seconds have passed. It uses
# timeout -k ALLOWANCE LIMIT, with timeout's own signal reach: harness.sh starts each launcher call as the
# leader of its own session, so neither GNU nor uutils timeout signals a call directly. GNU timeout also
# signals its own process group, so COMMAND can see TERM twice; harness.sh's cleanup ignores a second one.
# Usage: timed.sh --limit-s L --allowance-s A --record FILE -- COMMAND [ARG...]
# FILE gets {"seconds":S,"exit":RC}: S is the wall-clock seconds from start to COMMAND's exit, rounded up,
# and RC its exit (124 once TERM was sent at the limit, 137 once KILL was sent). If this script never writes
# FILE, the caller charges the limit plus the allowance. Exit: COMMAND's exit as above; 2 usage.
set -euo pipefail
[[ $# -ge 8 && "$1 $3 $5 $7" == "--limit-s --allowance-s --record --" && "$2" =~ ^[1-9][0-9]{0,5}$ && "$4" =~ ^(0|[1-9][0-9]{0,5})$ ]] ||
  { echo "usage: timed.sh --limit-s L --allowance-s A --record FILE -- COMMAND [ARG...]" >&2; exit 2; }
LIMIT="$2" ALLOW="$4" RECORD="$6"; shift 7
t0="$(date +%s%N)"
set +e; timeout -k "$ALLOW" "$LIMIT" "$@"; rc=$?; set -e
t1="$(date +%s%N)"
ns=$((t1 - t0)); s=$(((ns + 999999999) / 1000000000))
printf '{"seconds":%d,"exit":%d}\n' "$s" "$rc" >"$RECORD"
exit "$rc"
