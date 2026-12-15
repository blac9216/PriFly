#!/usr/bin/env bash
# The live-probe budget check (P1a spend rule, #385): run by live-probe.yml's budget job, which holds no
# secret and only actions: read. It admits this dispatch or refuses it. It reads one local file and contacts
# nothing; budget-runs.sh writes that file from the Actions API.
# Usage: budget.sh --rate USD --probe PROBE --hours H --issue N --runs FILE
# USD is the hourly rate live-probe.yml pins (HOURLY_RATE_USD, written with exactly four decimals).
# FILE is a JSON array with one {"name": RUN_NAME, "budget": STATE} per budget job attempt that budget-runs.sh
# counts against this calendar month (started in it, or not completed), the current attempt left out. STATE
# is the job's conclusion once it completed, otherwise its status. A job counts as passed unless its conclusion is failure, cancelled, skipped
# or timed_out, so a job still queued or running counts too. A counted job's hours come from its run name,
# which live-probe.yml writes as "live-probe PROBE Hh #ISSUE"; a counted name of any other shape refuses. A
# name without " #ISSUE" is read too: live-probe.yml's run-name was unquoted until #427, so YAML cut it at
# " #", and runs dispatched before then are named "live-probe PROBE Hh". The hours, all the sum reads, are kept.
# Each counted job is charged at the hours its run name declares, and this dispatch at its own hours, times
# the rate, whatever the run's conclusion. The rate and the cap are kept in ten-thousandths of a US dollar so
# the sums are exact. Changing the rate is a profile change (P1a).
# Output: figure lines, then ADMITTED or REFUSED. Exit: 0 admitted; 20 refused.
set -euo pipefail

CAP=200000     # USD 20, the P1a monthly instance-hour worst case, in ten-thousandths
max_hours() { case "$1" in q12) echo 4 ;; q13) echo 3 ;; rehearsal|q12-derive) echo 0 ;; *) return 1 ;; esac; }
# The least hours a paid probe can finish in, since the host shuts down and the job times out at the run's
# hours, and an unfinished run leaves its whole pre-charge standing. q12: harness.sh's 3600 s bound plus the
# 482 s cleanup allowance, plus host setup (apt, Docker, Go) and the SSH round trips, not measured: 2 hours.
# q13: publication.json's 3 x (300 s warm-up + 1800 s) = 105 minutes plus the same setup, not measured: 3
# hours, since 2 would leave 15 minutes for everything but the schedule.
min_hours() { case "$1" in q12) echo 2 ;; q13) echo 3 ;; *) echo 0 ;; esac; }
refuse() { echo "REFUSED: $*"; exit 20; }
usd() { printf '%d.%04d' $(($1 / 10000)) $(($1 % 10000)); }

[[ $# -eq 10 && "$1 $3 $5 $7 $9" == "--rate --probe --hours --issue --runs" ]] ||
  refuse "usage: budget.sh --rate USD --probe PROBE --hours H --issue N --runs FILE"
PROBE="$4" HOURS="$6" ISSUE="$8" RUNS="${10}"
[[ "$2" =~ ^(0|[1-9][0-9]{0,2})\.([0-9]{4})$ ]] || refuse "the rate must be US dollars with exactly four decimals"
RATE=$((10#${BASH_REMATCH[1]} * 10000 + 10#${BASH_REMATCH[2]}))
((RATE > 0)) || refuse "the rate must be above zero"
MAX="$(max_hours "$PROBE")" || refuse "probe must be rehearsal, q12-derive, q12 or q13"
[[ "$HOURS" =~ ^(0|[1-9][0-9]{0,2})$ ]] || refuse "hours must be a whole number without a leading zero"
[[ "$ISSUE" =~ ^[1-9][0-9]{0,8}$ ]] || refuse "issue must be an issue number"
((HOURS <= MAX)) || refuse "hours $HOURS is above the $PROBE maximum of $MAX"
MIN="$(min_hours "$PROBE")"
((HOURS >= MIN)) || refuse "a $PROBE run needs at least $MIN hours"

counted="$(jq -r '
  if type != "array" or any(.[]; type != "object" or (.name | type) != "string" or (.budget | type) != "string")
  then error("runs file shape") else . end
  | .[] | select(.budget | IN("failure", "cancelled", "skipped", "timed_out") | not) | .name' "$RUNS" 2>/dev/null)" ||
  refuse "the runs file is not an array of {name, budget} strings"
prior=0 jobs=0
while IFS= read -r name; do
  [[ -n "$name" ]] || continue
  [[ "$name" =~ ^live-probe\ (rehearsal|q12-derive|q12|q13)\ (0|[1-9][0-9]{0,2})h(\ \#[1-9][0-9]{0,8})?$ ]] ||
    refuse "a counted run's name does not read as live-probe PROBE Hh #ISSUE"
  prior=$((prior + BASH_REMATCH[2])) jobs=$((jobs + 1))
done <<<"$counted"
total=$((prior + HOURS))
echo "rate: USD $(usd "$RATE") per instance-hour (pinned in live-probe.yml)"
echo "earlier admitted this month: $jobs budget job(s), $prior instance-hour(s), worst case USD $(usd $((prior * RATE)))"
echo "this dispatch: $PROBE, $HOURS instance-hour(s), worst case USD $(usd $((HOURS * RATE)))"
echo "month worst case with this dispatch: $total instance-hour(s), USD $(usd $((total * RATE))) of the USD $(usd "$CAP") cap"
((total * RATE <= CAP)) || refuse "the month's instance-hour worst case would exceed USD $(usd "$CAP")"
echo "ADMITTED"
