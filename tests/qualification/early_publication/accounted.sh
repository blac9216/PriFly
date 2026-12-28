#!/usr/bin/env bash
# Compares what the Q13 probe says it used, what its run daemons sent, and what the stand-in received. It prints the totals.
# A request is charged before it is sent. The daemon logs a "forwarded" line for each one that was answered, with its status
# and body bytes. If its client goes before the answer, it logs an "upstream" line instead, and the request may have arrived,
# in whole or in part (status 499, with the size it declared), or not. So the trace must equal both kinds of line, and what
# arrived must be the forwarded ones and no more than the upstream ones besides, by method, status and size. A listing is
# logged by its prefix, so keys are not compared.
# Usage: accounted.sh TRACE DAEMONS ARRIVED    (publication-trace.jsonl, the serve.log lines, the stand-in's requests.log)
# Exit: 0 they agree; 1 they don't.
set -euo pipefail
export LC_ALL=C
d="$(mktemp -d)"; trap 'rm -rf "$d"' EXIT
total() { awk '{r++} $1 == "PUT" {w++; b += $2} END {printf "{\"b\":%d,\"r\":%d,\"w\":%d}\n", b, r, w}' "$@"; }  # lines "METHOD BYTES [STATUS]"
lines() { awk -v k="$1" '$3 == k {split($6, s, "="); split($7, c, "="); print $4, s[2] (k == "forwarded" ? " " c[2] : "")}' "$2" | sort; }
awk '{print $1, $4, $3}' "$3" | sort >"$d/got"; lines forwarded "$2" >"$d/fwd"; lines upstream "$2" >"$d/gone"
used="$(jq -Ssc 'map(select(.ev | IN("run", "cmd", "group", "grant", "plan", "audit"))) | {b: (map(.bytes // 0) | add), r: (map(.requests // 0) | add), w: (map(.writes // 0) | add)}' "$1")"
echo "use: trace $used, arrived $(total "$d/got"), answered $(total "$d/fwd"), charged without an answer $(total "$d/gone")"
[[ "$used" == "$(total "$d/fwd" "$d/gone")" && -z "$(comm -23 "$d/fwd" "$d/got")" &&
  -z "$(comm -13 "$d/fwd" "$d/got" | cut -d' ' -f1,2 | sort | comm -23 - "$d/gone")" ]]
