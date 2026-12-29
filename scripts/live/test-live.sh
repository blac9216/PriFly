#!/usr/bin/env bash
# Local proof for scripts/live/: the budget check, the budget runs list (through a gh shim), both ledgers, the
# harness-time bound, the reaper's selection, the encrypted bundle and its two keys, the manifest builder, the SSH host-key
# pin, the R2 key sets r2-mint.sh signs (#429), the Q13 probe's host wiring (#400) and age-install.sh through a curl shim (#410), each on local files;
# the three probe-host deletion lines as live-probe.yml, probe-reaper.yml and run-live.sh write them, with the
# deletion steps' env: entries and the launching step's region and group (#410), and teardown.sh through an aws
# shim (#401); the Codex sign-in's expiry, through run-live.sh (#433); run-live.sh whole, on shims for aws, ssh, curl and git (#437, #439); the paid run's P12a ledger, full and corrected, up to the runner's first ticket (#457); the host setup's apt-get calls, through a shim (#444, #448); the ledger after each exit of a stub publication.sh in rehearse.sh (#448); then one whole rehearsal (rehearse.sh) with the fake launcher and fake probe. No AWS, Cloudflare,
# R2, GitHub API, harness or credential is used. Each case asserts an exit code and a whole output line, or an exact file.
# Needs: pinned go first on PATH, jq, age and age-keygen, ssh and ssh-keygen, python3, setsid, timeout, unprivileged user and mount
# namespaces (the fake launcher's probes; see go-checks.yml), and a reaping init (on a container whose PID 1
# does not reap orphans, run this under a subreaper, or the rehearsal's writers stay as zombies and its
# harness verdict is a rejection). LIVE may name a scratch copy of scripts/live, and WF and RW of the two
# workflows (mutant pass).
# shellcheck disable=SC2016  # jq filters expand inside jq
set -euo pipefail
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
LIVE="${LIVE:-$HERE}" PROC="$HERE/../qualification/early/publication.json"
WF="${WF:-$HERE/../../.github/workflows/live-probe.yml}"  # WF may name a scratch copy too
# lowercase hex: preflight's secret heuristic refuses some mixed-case paths (#240), and rehearse.sh any upper case
work="${TMPDIR:-/tmp}/prifly-live-$(od -An -N8 -tx1 /dev/urandom | tr -d ' \n')"
[[ "$work" != *[A-Z]* ]] || { echo "FAIL: $work holds upper case; set TMPDIR"; exit 1; }
mkdir -m 700 "$work"
trap 'rm -rf -- "$work"' EXIT
fails=0
check() {  # name, want exit, got exit, want whole line ("" skips), output file
  if [[ "$3" == "$2" ]] && { [[ -z "$4" ]] || grep -qxF -- "$4" "$5"; }; then echo "ok   $1"; else
    echo "FAIL $1: exit $3 (want $2), want line: $4"; sed 's/^/     | /' "$5"; fails=$((fails + 1)); fi
}
same() {  # name, want, got
  if [[ "$2" == "$3" ]]; then echo "ok   $1"; else echo "FAIL $1: want $2, got $3"; fails=$((fails + 1)); fi
}

# --- budget.sh ---
runs() { jq -n "$1" >"$work/runs.json"; }
budget() {  # name, probe, hours, want exit, want line [, issue]
  set +e; bash "$LIVE/budget.sh" --rate "${RATE_USD-0.4032}" --probe "$2" --hours "$3" --issue "${6:-387}" --runs "$work/runs.json" >"$work/out" 2>&1; local rc=$?; set -e
  check "budget: $1" "$4" "$rc" "$5" "$work/out"
}
passed() { jq -n --argjson n "$1" --arg name "$2" --arg s "${3:-success}" '[range($n)] | map({name: $name, budget: $s})'; }
runs '[]'
budget "a rehearsal at 0 hours is admitted" rehearsal 0 0 "ADMITTED"
budget "a rehearsal costs nothing" rehearsal 0 0 "this dispatch: rehearsal, 0 instance-hour(s), worst case USD 0.0000"
budget "the rate is the one given" rehearsal 0 0 "rate: USD 0.4032 per instance-hour (pinned in live-probe.yml)"
RATE_USD=1.0005 budget "a rate with an integer part" q12 2 0 "this dispatch: q12, 2 instance-hour(s), worst case USD 2.0010"
for r in 0.403 .4032 0.40320 0.0000 '' 01.0000; do
  RATE_USD=$r budget "a malformed rate '$r' refuses" q12 1 20 "REFUSED: the rate must $([[ $r == 0.0000 ]] && echo be above zero || echo be US dollars with exactly four decimals)"
done
budget "q12 above 4 hours" q12 5 20 "REFUSED: hours 5 is above the q12 maximum of 4"
budget "q13 above 3 hours" q13 4 20 "REFUSED: hours 4 is above the q13 maximum of 3"
budget "q13 at 3 hours" q13 3 0 "ADMITTED"
budget "q13 below its 3-hour minimum" q13 2 20 "REFUSED: a q13 run needs at least 3 hours"
budget "q12 below its 2-hour minimum" q12 1 20 "REFUSED: a q12 run needs at least 2 hours"
budget "q12 at its 2-hour minimum" q12 2 0 "ADMITTED"
budget "a rehearsal above 0 hours" rehearsal 1 20 "REFUSED: hours 1 is above the rehearsal maximum of 0"
budget "q12-derive above 0 hours" q12-derive 1 20 "REFUSED: hours 1 is above the q12-derive maximum of 0"
budget "q12 at 0 hours" q12 0 20 "REFUSED: a q12 run needs at least 2 hours"
budget "hours with a leading zero" q12 04 20 "REFUSED: hours must be a whole number without a leading zero"
budget "an unknown probe" q14 1 20 "REFUSED: probe must be rehearsal, q12-derive, q12 or q13"
budget "an issue that is not a number" q12 1 20 "REFUSED: issue must be an issue number" "38 x"
runs "$(passed 45 "live-probe q12 1h #221")"
budget "45 earlier hours plus 4 is USD 19.7568, admitted" q12 4 0 "month worst case with this dispatch: 49 instance-hour(s), USD 19.7568 of the USD 20.0000 cap"
budget "45 earlier hours plus 4 admits" q12 4 0 "ADMITTED"
runs "$(passed 46 "live-probe q12 1h #221")"
RATE_USD=0.4000 budget "a month exactly at the cap is admitted (50 hours at USD 0.4000)" q12 4 0 "ADMITTED"
budget "46 earlier hours plus 4 is over the cap" q12 4 20 "REFUSED: the month's instance-hour worst case would exceed USD 20.0000"
budget "46 earlier hours plus 3 is admitted" q13 3 0 "earlier admitted this month: 46 budget job(s), 46 instance-hour(s), worst case USD 18.5472"
runs "$(passed 11 "live-probe q12 4h #221")"
budget "a run counts at its own hours: 11 earlier 4-hour runs are 44 hours" q12 2 0 "earlier admitted this month: 11 budget job(s), 44 instance-hour(s), worst case USD 17.7408"
runs "$(passed 12 "live-probe q12 4h #221")"
budget "48 earlier hours plus 2 is over" q12 2 20 "REFUSED: the month's instance-hour worst case would exceed USD 20.0000"
for s in failure cancelled skipped timed_out; do
  runs "$(passed 30 "live-probe q12 4h #221" "$s")"
  budget "a budget job that ended $s is not counted" q12 4 0 "earlier admitted this month: 0 budget job(s), 0 instance-hour(s), worst case USD 0.0000"
done
for s in in_progress queued waiting pending unknown action_required neutral; do
  runs "$(passed 1 "live-probe q13 3h #229" "$s")"
  budget "a budget job $s is counted" q12 4 0 "earlier admitted this month: 1 budget job(s), 3 instance-hour(s), worst case USD 1.2096"
done
runs '[{"name": "live-probe q12 4h #221 extra", "budget": "success"}]'
budget "a counted run whose name does not parse refuses" q12 2 20 "REFUSED: a counted run's name does not read as live-probe PROBE Hh #ISSUE"
runs '[{"name": "live-probe q12 4h", "budget": "success"}]'
budget "a counted name without its issue (run-name before #427) counts at its hours" q12 2 0 "earlier admitted this month: 1 budget job(s), 4 instance-hour(s), worst case USD 1.6128"
runs '[{"name": "live-probe q12 4h #", "budget": "success"}]'
budget "a counted name with an empty issue refuses" q12 2 20 "REFUSED: a counted run's name does not read as live-probe PROBE Hh #ISSUE"
runs '[{"name": "live-probe q12 4h ", "budget": "success"}]'
budget "a counted name with a trailing space refuses" q12 2 20 "REFUSED: a counted run's name does not read as live-probe PROBE Hh #ISSUE"
runs '[{"name": "something else", "budget": "failure"}]'
budget "an uncounted run's name is not read" q12 2 0 "ADMITTED"
runs '{"name": "live-probe q12 4h #221", "budget": "success"}'
budget "a runs file that is not an array" q12 2 20 "REFUSED: the runs file is not an array of {name, budget} strings"
runs '[{"name": "live-probe q12 4h #221"}]'
budget "a job without its budget state" q12 2 20 "REFUSED: the runs file is not an array of {name, budget} strings"

# --- live-probe.yml: the run-name budget.sh reads (#427) ---
# Unquoted, YAML cuts the run-name at " #" and the run is named without its issue, so the line must be single quoted.
same "live-probe.yml: run-name is the single-quoted 'live-probe PROBE Hh #ISSUE'" \
  "run-name: 'live-probe \${{ inputs.probe }} \${{ inputs.hours }}h #\${{ inputs.issue }}'" "$(grep '^run-name:' "$WF")"

# --- budget-runs.sh: which budget job attempts count against this month, through a gh shim ---
# The shim answers the two Actions API lists from $GH_DB as the API does: the runs list honours created>=DATE
# and pages by 100; the jobs list gives every attempt's jobs with filter=all and only the latest attempt's
# otherwise, 100 a page. A date shim fixes "now" (date -u +%s) and passes every other call to the real date.
mkdir -p "$work/bin"
cat >"$work/bin/gh" <<'G'
#!/usr/bin/env bash
echo "$*" >>"$GH_LOG"
path="" created="" page=1 all=0
for a in "$@"; do
  case "$a" in repos/*) path="$a" ;; created=\>=*) created="${a#created=>=}" ;; page=*) page="${a#page=}" ;; filter=all) all=1 ;; esac
done
if [[ "$path" == */actions/workflows/live-probe.yml/runs ]]; then
  jq -c --arg c "$created" --argjson p "$page" '{workflow_runs: ([.runs[] | select(.created_at[:10] >= $c)] | .[($p - 1) * 100:$p * 100])}' "$GH_DB"
elif [[ "$path" =~ /actions/runs/([0-9]+)/jobs$ ]]; then
  jq -c --arg id "${BASH_REMATCH[1]}" --argjson p "$page" --argjson all "$all" '(.jobs[$id] // [])
    | (if $all == 1 then . else (map(.run_attempt) | max) as $m | map(select(.run_attempt == $m)) end)
    | {jobs: .[($p - 1) * 100:$p * 100]}' "$GH_DB"
else echo "gh shim: unexpected $*" >&2; exit 9; fi
G
real_date="$(command -v date)"
printf '#!/usr/bin/env bash\nif [[ "$*" == "-u +%%s" ]]; then echo "$FAKE_NOW"; else exec %q "$@"; fi\n' "$real_date" >"$work/bin/date"
chmod +x "$work/bin/gh" "$work/bin/date"
run() { jq -nc --argjson id "$1" --arg t "$2" --arg c "$3" '{id: $id, display_title: $t, created_at: $c}'; }
job() {  # run id, attempt, status, conclusion ("-" none), started_at ("-" null) [, name]
  jq -nc --argjson id "$1" --argjson a "$2" --arg s "$3" --arg c "$4" --arg t "$5" --arg n "${6:-budget}" \
    '{name: $n, run_id: $id, run_attempt: $a, status: $s, conclusion: (if $c == "-" then null else $c end),
      started_at: (if $t == "-" then null else $t end)}'
}
db() { jq -s '{runs: .[0], jobs: (.[1:] | map({(.[0].run_id | tostring): .}) | add // {})}' >"$work/db.json"; }
BR() {  # name, now (ISO), want exit, want exact output JSON (compact), [want created>= date]
  : >"$work/gh.log"; rm -f "$work/br.json"
  set +e; env PATH="$work/bin:$PATH" GH_DB="$work/db.json" GH_LOG="$work/gh.log" FAKE_NOW="$("$real_date" -u -d "$2" +%s)" \
    GITHUB_REPOSITORY=o/r GITHUB_RUN_ID=900 GITHUB_RUN_ATTEMPT=2 bash "$LIVE/budget-runs.sh" --out "$work/br.json" >"$work/out" 2>&1
  local rc=$?; set -e
  same "budget-runs: $1" "$3 $4" "$rc $(jq -c . "$work/br.json" 2>/dev/null)"
  [[ -z "${5:-}" ]] || same "budget-runs: $1, lists runs created from $5" "$5" \
    "$(sed -n 's/.*created=>=\([0-9-]*\) .*/\1/p' "$work/gh.log" | sort -u | paste -sd,)"
}
# The window: GitHub allows a re-run up to 30 days after a run's initial run, and that re-run can wait behind
# a run in the concurrency group that is itself waiting up to 30 days for the owner's approval, so a budget
# job can start about 61 days after its run was created. budget-runs.sh lists runs from 64 days before the
# month's first day.
# 11 December (the window starts 28 September): run 7, created on 2 October, was re-run on its thirtieth day
# and its budget job started on 1 December, behind a run waiting for approval; run 11 was created on
# 30 November and admitted on 1 December behind the concurrency group; run 10 was created and admitted on
# 5 November, then re-run with "Re-run all jobs" on 3 December; run 9, created on 31 October, was re-run and
# admitted on 1 December; run 12 is November's alone; run 13 is an earlier month's run whose re-run is still
# queued and run 14's is running; run 18's re-run is waiting and run 19's pending, each with a November start
# time; run 15 completed with no start time, and run 17 with no conclusion; run 16 has a December test job but
# a November budget job; run 900 is this run, whose attempt 1 counts and whose attempt 2 (the one listing)
# does not. Run 8, created on 27 September, is outside the window and is never listed.
{
  printf '[%s]\n' "$(paste -sd, <<<"$(run 7 'live-probe q12 2h #221' 2026-10-02T10:00:00Z
    run 8 'live-probe q12 4h #221' 2026-09-27T23:59:59Z
    run 9 'live-probe q12 4h #221' 2026-10-31T23:00:00Z
    run 10 'live-probe q12 4h #221' 2026-11-05T10:00:00Z
    run 11 'live-probe q13 3h #229' 2026-11-30T23:58:00Z
    run 12 'live-probe q12 2h #221' 2026-11-20T08:00:00Z
    run 13 'live-probe q13 3h #229' 2026-11-15T08:00:00Z
    run 14 'live-probe q12 2h #221' 2026-11-16T08:00:00Z
    run 15 'live-probe q12 3h #221' 2026-12-02T08:00:00Z
    run 16 'live-probe q12 4h #221' 2026-11-25T08:00:00Z
    run 17 'live-probe q13 3h #229' 2026-12-04T08:00:00Z
    run 18 'live-probe q13 3h #229' 2026-11-10T08:00:00Z
    run 19 'live-probe q12 2h #221' 2026-11-11T08:00:00Z
    run 900 'live-probe q13 3h #229' 2026-12-11T09:00:00Z)")"
  { job 7 1 completed success 2026-10-02T10:00:05Z; job 7 2 completed success 2026-12-01T06:00:00Z; } | jq -s .
  job 8 2 completed success 2026-12-01T01:00:00Z | jq -s .
  { job 9 1 completed failure 2026-10-31T23:00:05Z; job 9 2 completed success 2026-12-01T01:00:00Z; } | jq -s .
  { job 10 1 completed success 2026-11-05T10:00:05Z; job 10 2 completed success 2026-12-03T09:00:00Z; job 10 2 completed success 2026-12-03T09:01:00Z run; } | jq -s .
  job 11 1 completed success 2026-12-01T00:05:00Z | jq -s .
  { job 12 1 completed success 2026-11-20T08:00:05Z; job 12 1 completed success 2026-11-20T08:01:00Z run; } | jq -s .
  { job 13 1 completed success 2026-11-15T08:00:05Z; job 13 2 queued - -; } | jq -s .
  { job 14 1 completed cancelled 2026-11-16T08:00:05Z; job 14 2 in_progress - 2026-11-30T23:59:59Z; } | jq -s .
  job 15 1 completed success - | jq -s .
  { job 16 1 completed success 2026-11-30T23:59:59Z; job 16 1 completed success 2026-12-01T00:00:00Z run; } | jq -s .
  job 17 1 completed - 2026-12-04T08:00:05Z | jq -s .
  { job 18 1 completed success 2026-11-10T08:00:05Z; job 18 2 waiting - 2026-11-30T22:00:00Z; } | jq -s .
  { job 19 1 completed success 2026-11-11T08:00:05Z; job 19 2 pending - 2026-11-30T22:30:00Z; } | jq -s .
  { job 900 1 completed failure 2026-12-11T09:00:05Z; job 900 2 in_progress - 2026-12-11T10:00:00Z; } | jq -s .
} | db
BR "a month's admissions: by budget-job start, not run creation" 2026-12-11T12:00:00Z 0 "$(jq -nc '[
  ["q12 2h #221", "success"], ["q12 4h #221", "success"], ["q12 4h #221", "success"], ["q13 3h #229", "success"],
  ["q13 3h #229", "queued"], ["q12 2h #221", "in_progress"], ["q12 3h #221", "success"], ["q13 3h #229", "unknown"],
  ["q13 3h #229", "waiting"], ["q12 2h #221", "pending"], ["q13 3h #229", "failure"]]
  | map({name: "live-probe \(.[0])", budget: .[1]})')" 2026-09-28
same "budget-runs: and budget.sh charges them 2 + 4 + 4 + 3 + 3 + 2 + 3 + 3 + 3 + 2 hours (the failed attempt is not)" \
  "earlier admitted this month: 10 budget job(s), 29 instance-hour(s), worst case USD 11.6928" \
  "$(bash "$LIVE/budget.sh" --rate 0.4032 --probe q12 --hours 2 --issue 221 --runs "$work/br.json" | sed -n 2p)"
BR "the same runs, read on 30 November (window from 29 August)" 2026-11-30T23:59:59Z 0 "$(jq -nc '[
  ["q12 4h #221", "success"], ["q12 2h #221", "success"], ["q13 3h #229", "success"],
  ["q13 3h #229", "queued"], ["q12 2h #221", "cancelled"], ["q12 2h #221", "in_progress"], ["q12 3h #221", "success"],
  ["q12 4h #221", "success"], ["q13 3h #229", "success"], ["q13 3h #229", "waiting"], ["q12 2h #221", "success"],
  ["q12 2h #221", "pending"]] | map({name: "live-probe \(.[0])", budget: .[1]})')" 2026-08-29
# 1 March (the window starts 27 December): run 20, created on 29 January, was re-run and admitted on
# 1 March; run 22, created on 30 December, was re-run on its thirtieth day and admitted on 1 March behind a
# run waiting for approval; run 21, created on 26 December, is outside the window.
{
  printf '[%s,%s,%s]\n' "$(run 20 'live-probe q12 4h #221' 2027-01-29T10:00:00Z)" "$(run 21 'live-probe q13 3h #229' 2026-12-26T10:00:00Z)" \
    "$(run 22 'live-probe q13 3h #229' 2026-12-30T10:00:00Z)"
  { job 20 1 completed success 2027-01-29T10:00:05Z; job 20 2 completed success 2027-03-01T08:00:00Z; } | jq -s .
  job 21 2 completed success 2027-03-01T09:00:00Z | jq -s .
  { job 22 1 completed success 2026-12-30T10:00:05Z; job 22 2 completed success 2027-03-01T06:00:00Z; } | jq -s .
} | db
BR "1 March counts a 29 January run admitted on 1 March, and a 30 December one" 2027-03-01T12:00:00Z 0 \
  '[{"name":"live-probe q12 4h #221","budget":"success"},{"name":"live-probe q13 3h #229","budget":"success"}]' 2026-12-27
BR "31 March still counts them" 2027-03-31T23:59:59Z 0 \
  '[{"name":"live-probe q12 4h #221","budget":"success"},{"name":"live-probe q13 3h #229","budget":"success"}]' 2026-12-27
BR "1 April does not" 2027-04-01T00:00:00Z 0 '[]' 2027-01-27
# Paging: 101 runs, and one run with 101 budget jobs, are all read.
{
  jq -nc '[range(101) | {id: (1000 + .), display_title: "live-probe q12 2h #221", created_at: "2026-12-02T00:00:00Z"}]'
  for i in $(seq 1000 1100); do job "$i" 1 completed success 2026-12-02T00:00:05Z; done | jq -sc 'map([.]) | .[]'
} | db
BR "101 runs are all read" 2026-12-11T12:00:00Z 0 "$(jq -nc '[range(101) | {name: "live-probe q12 2h #221", budget: "success"}]')"
{
  printf '[%s]\n' "$(run 30 'live-probe q12 2h #221' 2026-12-02T00:00:00Z)"
  for i in $(seq 101); do job 30 "$i" completed success 2026-12-02T00:00:05Z; done | jq -s .
} | db
BR "101 budget attempts of one run are all read" 2026-12-11T12:00:00Z 0 "$(jq -nc '[range(101) | {name: "live-probe q12 2h #221", budget: "success"}]')"

# --- ledger.sh ---
L() { set +e; bash "$LIVE/ledger.sh" "$@" >"$work/out" 2>&1; rc=$?; set -e; }
st="$work/store"; mkdir -p "$st"
echo '{"bytes":5,"requests":7}' >"$st/p12a.json"
L precharge-p12a --store "$st" --procedure "$PROC" --prior "$work/prior.json"
check "ledger: p12a pre-charge" 0 "$rc" "p12a: pre-charged to the envelope; publication.sh is given the prior use" "$work/out"
same "ledger: publication.sh is given the prior use" '{"bytes":5,"requests":7}' "$(cat "$work/prior.json")"
same "ledger: the store holds the whole envelope while unresolved" '{"bytes":8589934592,"requests":100000}' "$(cat "$st/p12a.json")"
L check-p12a --store "$st" --procedure "$PROC"
check "ledger: a pre-charged (unresolved) ledger refuses the next run" 20 "$rc" "REFUSED: ledger: prior P12a use of 8589934592 bytes and 100000 requests is at the 8589934592-byte or 100000-request envelope" "$work/out"
echo '{"bytes":40,"requests":9}' >"$work/final.json"
L settle-p12a --store "$st" --final "$work/final.json" --requests 4
same "ledger: settle is publication.sh's final ledger plus the ledger's requests" '{"bytes":40,"requests":13}' "$(cat "$st/p12a.json")"
echo '{"bytes":10,"requests":99999}' >"$st/p12a.json"
L check-p12a --store "$st" --procedure "$PROC"
check "ledger: one request below the envelope is admitted" 0 "$rc" "p12a: prior use 10 bytes, 99999 requests; envelope 8589934592 bytes, 100000 requests" "$work/out"
echo '{"bytes":8589934591,"requests":100000}' >"$st/p12a.json"
L check-p12a --store "$st" --procedure "$PROC"
check "ledger: requests at the envelope refuse" 20 "$rc" "" "$work/out"
echo '{"bytes":8589934592,"requests":0}' >"$st/p12a.json"
L check-p12a --store "$st" --procedure "$PROC"
check "ledger: bytes at the envelope refuse" 20 "$rc" "" "$work/out"
L precharge-p12a --store "$st" --procedure "$PROC" --prior "$work/prior3.json"
check "ledger: bytes at the envelope refuse the pre-charge too" 20 "$rc" "" "$work/out"
echo '{"bytes":8589934591,"requests":100000}' >"$st/p12a.json"
L add-requests --store "$st" --requests 3
same "ledger: add-requests adds to requests only" '{"bytes":8589934591,"requests":100003}' "$(cat "$st/p12a.json")"
for bad in '{"bytes":1}' '{"bytes":1,"requests":2,"x":3}' '{"bytes":1.5,"requests":2}' '{"bytes":-1,"requests":2}' '{"bytes":1,"requests":2}{"bytes":1,"requests":2}' '[1,2]'; do
  echo "$bad" >"$st/p12a.json"; cp "$st/p12a.json" "$work/before"
  L precharge-p12a --store "$st" --procedure "$PROC" --prior "$work/prior2.json"
  check "ledger: refuses $bad" 20 "$rc" "REFUSED: ledger: $st/p12a.json must hold exactly one {\"bytes\":\"N\",\"requests\":\"N\"}" "$work/out"
  same "ledger: writes nothing on $bad" "$(cat "$work/before")" "$(cat "$st/p12a.json")"
done
same "ledger: no prior written on a refusal" "absent" "$([[ -e "$work/prior2.json" ]] && echo present || echo absent)"
echo '{"seconds":3118}' >"$st/harness.json"
L check-harness --store "$st" --allowance-s 482
check "ledger: 4082 s left is exactly 3600 + 482" 0 "$rc" "harness: prior use 3118s of 7200s" "$work/out"
echo '{"seconds":3119}' >"$st/harness.json"
L check-harness --store "$st" --allowance-s 482
check "ledger: one second short refuses" 20 "$rc" "REFUSED: ledger: harness use of 3119s leaves 4081s, under the 3600s step plus the 482s cleanup allowance" "$work/out"
echo '{"seconds":100}' >"$st/harness.json"
L precharge-harness --store "$st" --allowance-s 482 --prior "$work/hprior.json"
same "ledger: harness pre-charge is 3600 s plus the allowance" '{"seconds":4182}' "$(cat "$st/harness.json")"
same "ledger: harness prior" '{"seconds":100}' "$(cat "$work/hprior.json")"
L settle-harness --store "$st" --prior "$work/hprior.json" --seconds 1234
same "ledger: harness settle is prior plus measured" '{"seconds":1334}' "$(cat "$st/harness.json")"

# --- timed.sh ---
cat >"$work/trapper.sh" <<'T'
trap 'trap "" TERM; echo cleanup-started >>"$1"; sleep 1; echo cleanup-done >>"$1"; exit 21' TERM  # as harness.sh: a second TERM is ignored
sleep 30 & wait
T
cat >"$work/ignorer.sh" <<'T'
trap '' TERM; echo started >>"$1"; sleep 30
T
set +e; bash "$LIVE/timed.sh" --limit-s 5 --allowance-s 2 --record "$work/t0.json" -- sleep 1 >"$work/out" 2>&1; rc=$?; set -e
same "timed: a command that ends on its own" "0 {\"seconds\":1,\"exit\":0}" "$rc $(jq -c '.seconds |= (if . <= 2 then 1 else . end)' "$work/t0.json")"
set +e; bash "$LIVE/timed.sh" --limit-s 1 --allowance-s 5 --record "$work/t1.json" -- bash "$work/trapper.sh" "$work/trap.log" >"$work/out" 2>&1; rc=$?; set -e
same "timed: TERM at the limit lets the cleanup finish" "124 cleanup-started|cleanup-done" "$rc $(paste -sd'|' "$work/trap.log")"
same "timed: the measure includes the cleanup" 1 "$(jq '.seconds >= 2 and .seconds <= 4 and .exit == 124 | if . then 1 else 0 end' "$work/t1.json")"
set +e; bash "$LIVE/timed.sh" --limit-s 1 --allowance-s 2 --record "$work/t2.json" -- bash "$work/ignorer.sh" "$work/ign.log" >"$work/out" 2>&1; rc=$?; set -e
same "timed: KILL only after the allowance" "137 1" "$rc $(jq '.seconds >= 3 and .seconds <= 5 | if . then 1 else 0 end' "$work/t2.json")"
set +e; bash "$LIVE/timed.sh" --limit-s 0 --allowance-s 2 --record "$work/t3.json" -- true >"$work/out" 2>&1; rc=$?; set -e
check "timed: a zero limit is a usage error" 2 "$rc" "usage: timed.sh --limit-s L --allowance-s A --record FILE -- COMMAND [ARG...]" "$work/out"

# --- reap.sh ---
now=1800000000
iso() { date -u -d "@$1" +%Y-%m-%dT%H:%M:%S+00:00; }
inst() {  # id, launch epoch, state, tags json
  jq -nc --arg id "$1" --arg t "$(iso "$2")" --arg s "$3" --argjson tags "$4" '{InstanceId: $id, LaunchTime: $t, State: {Name: $s}, Tags: $tags}'
}
tg() { jq -nc --arg v "$1$([[ $2 == - ]] || echo ":$2")" '[{Key: "prifly-probe", Value: $v}]'; }
{
  echo '{"Reservations":[{"Instances":['
  inst i-aged $((now - 4 * 3600)) running "$(tg 1 4)"; echo ,
  inst i-young $((now - 4 * 3600 + 1)) running "$(tg 2 4)"; echo ,
  inst i-notag $((now - 60)) running "$(tg 3 -)"; echo ,
  inst i-zero $((now - 60)) running "$(tg 4 04)"; echo ,
  inst i-big $((now - 60)) pending "$(tg 5 25)"; echo ,
  inst i-stopped $((now - 10 * 3600)) stopped "$(tg 6 1)"; echo ,
  inst i-gone $((now - 10 * 3600)) terminated "$(tg 7 1)"; echo ,
  inst i-going $((now - 10 * 3600)) shutting-down "$(tg 8 1)"; echo ,
  inst i-shape $((now - 60)) running "$(tg x 4)"; echo ,
  inst i-other $((now - 10 * 3600)) running '[{"Key":"Name","Value":"x"}]'
  echo ']},{"Instances":['
  jq -nc --arg id i-frac --argjson tags "$(tg 9 1)" '{InstanceId: $id, LaunchTime: "2027-01-15T06:00:00.000Z", State: {Name: "running"}, Tags: $tags}'
  echo ']}]}'
} >"$work/instances.json"
rule() { jq -nc --arg id "$1" --argjson e "$2" --arg x "$3" '{SecurityGroupRuleId: $id, IsEgress: $e} + (if $x == "-" then {} elif ($x | startswith("=")) then {Description: $x[1:]} else {Description: "prifly-run-9-expires-\($x)"} end)'; }
jq -n "{SecurityGroupRules: [$(rule sgr-old false $now),$(rule sgr-new false $((now + 1))),$(rule sgr-untagged false -),$(rule sgr-bad false 1e9),$(rule sgr-other false "=ssh admin"),$(rule sgr-egress true -)]}" >"$work/rules.json"
bash "$LIVE/reap.sh" --instances "$work/instances.json" --rules "$work/rules.json" --now "$now" >"$work/out" 2>&1; rc=$?
same "reap: exactly the aged, unreadably tagged and stopped hosts, and every ingress rule not live" \
  "0 instance i-aged|instance i-notag|instance i-zero|instance i-big|instance i-stopped|instance i-shape|instance i-frac|rule sgr-old|rule sgr-untagged|rule sgr-bad|rule sgr-other" \
  "$rc $(paste -sd'|' "$work/out")"

# --- bundle.sh ---
# Two recipients, each with its own throwaway key (#431), and a third key that is neither's.
for k in key key2 key3; do age-keygen -o "$work/$k.txt" 2>/dev/null; done
R="$(age-keygen -y "$work/key.txt")" R2="$(age-keygen -y "$work/key2.txt")"
mkdir -p "$work/b"; echo "canary-7f3a" >"$work/b/canary.txt"; echo "results" >"$work/b/run.txt"
B() {  # name, want exit, want line, out name, then the arguments after --out FILE's place: recipients, then the rest
  set +e; PROBE_CANARY=canary-7f3a HDR=age-encryption.org/v1 bash "$LIVE/bundle.sh" --dir "$work/b" "${@:5:$RC}" --out "$work/$4" "${@:5+$RC}" >"$work/out" 2>&1; rc=$?; set -e
  check "bundle: $1" "$2" "$rc" "$3" "$work/out"
}
opened() { age -d -i "$work/$1.txt" "$work/b.age" 2>/dev/null | tar -xOf - ./canary.txt 2>/dev/null || echo "does not open"; }
two=(--recipient "$R" --recipient "$R2") RC=4
B "two recipients" 0 "" b.age "${two[@]}" --absent-env PROBE_CANARY
same "bundle: prints only the ciphertext digest" "bundle sha256: $(sha256sum "$work/b.age" | cut -d' ' -f1)" "$(cat "$work/out")"
same "bundle: the canary is not in the ciphertext" absent "$(grep -aqF canary-7f3a "$work/b.age" && echo present || echo absent)"
same "bundle: the first recipient's key alone opens it" canary-7f3a "$(opened key)"
same "bundle: the second recipient's key alone opens it" canary-7f3a "$(opened key2)"
same "bundle: another key does not" "does not open" "$(opened key3)"
B "a value found in the ciphertext refuses" 20 "REFUSED: bundle: HDR's value appears in the ciphertext" c.age "${two[@]}" --absent-env HDR
same "bundle: and removes the file" absent "$([[ -e "$work/c.age" ]] && echo present || echo absent)"
B "an unset canary refuses" 20 "REFUSED: bundle: UNSET_CANARY_VAR is unset or empty" d.age "${two[@]}" --absent-env UNSET_CANARY_VAR
B "a malformed first recipient refuses" 20 "REFUSED: bundle: a recipient is not an age1 X25519 recipient" e.age --recipient "${R}x" --recipient "$R2"
B "a malformed second recipient refuses" 20 "REFUSED: bundle: a recipient is not an age1 X25519 recipient" e.age --recipient "$R" --recipient "${R2}x"
B "an empty second recipient refuses" 20 "REFUSED: bundle: a recipient is not an age1 X25519 recipient" e.age --recipient "$R" --recipient ""
B "the same recipient twice refuses" 20 "REFUSED: bundle: the two recipients are the same" e.age --recipient "$R" --recipient "$R"
RC=2 B "one recipient is a usage error" 2 "" e.age --recipient "$R"
B "a recipient that age itself refuses (a wrong checksum) fails" 1 "" e.age --recipient "$R" --recipient "${R2%?}$([[ "$R2" == *q ]] && echo p || echo q)"
same "bundle: and none of the refused recipients wrote a file" absent "$([[ -e "$work/e.age" ]] && echo present || echo absent)"

# --- manifest.sh ---
mf=(MF_HOST_RESERVATION_REF=p1a:i-0abc:run-9 MF_HOST_REF=aws-ec2:i-0abc MF_ENGINE_SOCKET=/run/docker.sock
  MF_WORKSPACE_ROOT=/home/ubuntu/prifly/work MF_BUCKET_REF=r2-bucket:prifly MF_PREFIX=prifly-221-9/
  MF_BOOTSTRAP_IDENTITY_REF=bootstrap:owner MF_CODEX_MODEL=model:a MF_CODEX_EFFORT=effort:high
  MF_CODEX_ACCOUNT_REF=account:codex MF_CLAUDE_MODEL=model:b MF_CLAUDE_EFFORT=effort:high
  MF_CLAUDE_ACCOUNT_REF=account:claude MF_CRED_R2=R2_PARENT_TOKEN MF_CRED_CODEX=CODEX_AUTH_JSON
  MF_CRED_CLAUDE=CLAUDE_CODE_OAUTH_TOKEN MF_AUTHORIZATION_REF=https://github.com/blac9216/PriFly/issues/38#issuecomment-7605127065)
M() { set +e; env "${mf[@]}" "$@" bash "$LIVE/manifest.sh" --out "$work/m.json" >"$work/out" 2>&1; rc=$?; set -e; }
M
check "manifest: every reference named passes preflight" 0 "$rc" "VERDICT: every reference named; operator attestation and live checks remain UNKNOWN" "$work/out"
same "manifest: harness versions are the schema's constants" "0.177.4 2.1.346" \
  "$(jq -r '[.subscription_tuples[] | {(.harness): .harness_version}] | add | "\(.["codex-cli"]) \(.["claude-code"])"' "$work/m.json")"
same "manifest: credential refs name environment secrets" "github-environment-secret:R2_PARENT_TOKEN" "$(jq -r '.credential_refs.r2 | "\(.mechanism):\(.ref)"' "$work/m.json")"
for c in MF_HOST_RESERVATION_REF:10 MF_CRED_CLAUDE:11 MF_AUTHORIZATION_REF:12 MF_PREFIX:13 MF_CODEX_MODEL:13; do
  M "${c%%:*}="
  check "manifest: an empty ${c%%:*} holds (exit ${c#*:})" "${c#*:}" "$rc" "VERDICT: held; no probe may run until every missing input is named" "$work/out"
done
M MF_PREFIX=prifly-221-9
check "manifest: a malformed prefix is invalid, not guessed" 4 "$rc" "" "$work/out"

# --- r2-mint.sh: the three R2 key sets, signed locally (#429) ---
# Each want is what Cloudflare's published createTempCredentials example (source register S74), run with jose
# 6.3.1, gives for the same inputs and clock. The secret is the SHA-256 of the signed JWT, so it pins every
# byte of the JWT, its key and signature included. python3 is shimmed to record its argv; curl, to show no request.
mkdir -p "$work/mbin"; real_py="$(command -v python3)"
printf '#!/usr/bin/env bash\nprintf "%%s\\n" "$@" >>%q\nexec %q "$@"\n' "$work/mint-argv" "$real_py" >"$work/mbin/python3"
printf '#!/usr/bin/env bash\ntouch %q\nexit 7\n' "$work/mint-curl" >"$work/mbin/curl"
printf '#!/usr/bin/env bash\n[[ "$*" == "-u +%%s" ]] && echo 1798149600\n' >"$work/mbin/date"; chmod +x "$work/mbin/"*
MINT() {  # name, want exit, want line, scope, hours [, assignment]
  rm -f "$work/mint.env"
  set +e; env -i PATH="$work/mbin:$PATH" R2_PARENT_TOKEN=parent-token-4e1 R2_ACCOUNT_ID=acct4e1 R2_BUCKET=prifly-live \
    R2_PARENT_ACCESS_KEY_ID=kid-4e1 "${@:6}" bash "$LIVE/r2-mint.sh" --scope "$4" --issue 221 --run 7 --hours "$5" \
    --out "$work/mint.env" >"$work/out" 2>&1; rc=$?; set -e
  check "r2-mint: $1" "$2" "$rc" "$3" "$work/out"
}
MINTED() {  # scope, prefix, exp, secret [, access] -> the file, the claims and the job log of the set just signed
  local tok jwt; tok="$(sed -n 's/^R2_SESSION_TOKEN=//p' "$work/mint.env")"; jwt="$(base64 -d <<<"$tok")"
  same "r2-mint: the $1 set's claims" \
    '{"bucket":"prifly-live","scope":"'"${5:-object-read-write}"'","paths":{"prefixPaths":["'"$2"'"],"objectPaths":[]},"sub":"acct4e1","iss":"kid-4e1","aud":"acct4e1.r2.cloudflarestorage.com","iat":1798149600,"exp":'"$3"'}' \
    "$(jq -rR 'split(".")[1] | gsub("-"; "+") | gsub("_"; "/") | @base64d' <<<"$jwt")"
  same "r2-mint: the $1 set's session token is jwt/ and the JWT its secret digests" "jwt/ $4" \
    "${jwt:0:4} $(printf %s "${jwt#jwt/}" | sha256sum | cut -c1-64)"
  same "r2-mint: the $1 set's file, mode 600" \
    "600|R2_ACCESS_KEY_ID=kid-4e1|R2_SECRET_ACCESS_KEY=$4|R2_SESSION_TOKEN=$tok|R2_ENDPOINT=https://acct4e1.r2.cloudflarestorage.com|R2_BUCKET=prifly-live|R2_PREFIX=$2" \
    "$(stat -c %a "$work/mint.env")|$(paste -sd'|' "$work/mint.env")"
  same "r2-mint: the $1 set's log masks each value and prints nothing else but the summary" \
    "::add-mask::kid-4e1|::add-mask::$4|::add-mask::$tok" "$(sed '$d' "$work/out" | paste -sd'|')"
}
MINT "the job set is signed" 0 "r2-mint: job credentials signed for prifly-ledger/, TTL 2h" job 2
MINTED job prifly-ledger/ 1798156800 363541067f3c50b4804eb6c679ada934a107132192970c2b632de78ba73d40c3
MINT "the host set is signed" 0 "r2-mint: host credentials signed for prifly-221-7/, TTL 3h" host 3
MINTED host prifly-221-7/ 1798160400 8dda07165134205f3b2e18ac9fcad97e5fc105b6ace2bee782927060d058f9a4
MINT "the read set is signed" 0 "r2-mint: read credentials signed for prifly-221-7/, TTL 1h" read 1
MINTED read prifly-221-7/ 1798153200 79745f909334423fce2ac3d9d305b6983385e203243f6244f04850f34f26717f object-read-only
same "r2-mint: neither the parent token nor its S3 secret reaches python3's argv, and no request is sent" "prifly-live|0|absent" \
  "$(sed -n 3p "$work/mint-argv")|$(grep -cF -e parent-token-4e1 -e "$(printf %s parent-token-4e1 | sha256sum | cut -c1-64)" "$work/mint-argv" || true)|$([[ -e "$work/mint-curl" ]] && echo present || echo absent)"
for v in R2_PARENT_TOKEN R2_ACCOUNT_ID R2_BUCKET R2_PARENT_ACCESS_KEY_ID; do
  MINT "an empty $v refuses" 20 "REFUSED: r2-mint: $v is not set" job 2 "$v="
  MINT "a trailing newline in $v refuses" 20 "REFUSED: r2-mint: $v holds white space" job 2 "$v=x"$'\n'
done
printf '#!/usr/bin/env bash\nexit 1\n' >"$work/mbin/python3"
MINT "a failed signing refuses" 20 "REFUSED: r2-mint: the job credentials were not signed" job 2
same "r2-mint: and writes no file" absent "$([[ -e "$work/mint.env" ]] && echo present || echo absent)"

# --- run-live.sh: the refusals before any key, AWS call or host ---
RL() {  # name, want line, env assignments...
  set +e; env -i PATH="$PATH" HOME="$work" GITHUB_RUN_ID=7 "${@:3}" bash "$LIVE/run-live.sh" --probe q13 --hours 3 --issue 229 \
    --work "$work/rl" --out "$work/rlo" >"$work/out" 2>&1; rc=$?; set -e
  check "run-live: $1" 20 "$rc" "$2" "$work/out"
  same "run-live: $1, before any key is minted" absent "$([[ -e "$work/rl/job-keys.env" ]] && echo present || echo absent)"
}
RL "no probe pinned" "REFUSED: no probe (#229) is pinned in live-probe.yml, so no host is created" LIVE_PROBE= GITHUB_RUN_ATTEMPT=1 BUDGET_ATTEMPT=1
RL "a budget pass of an earlier attempt" "REFUSED: budget admitted attempt '1', not this attempt 2; re-run all jobs" \
  LIVE_PROBE=scripts/live/budget.sh GITHUB_RUN_ATTEMPT=2 BUDGET_ATTEMPT=1
RL "no budget pass handed on" "REFUSED: budget admitted attempt '', not this attempt 2; re-run all jobs" \
  LIVE_PROBE=scripts/live/budget.sh GITHUB_RUN_ATTEMPT=2
RL "the same attempt passes that check" "REFUSED: AWS_REGION is not set" LIVE_PROBE=scripts/live/budget.sh GITHUB_RUN_ATTEMPT=2 BUDGET_ATTEMPT=2
# The job log's last line names the step a non-zero exit came from (#431): before any step, in a step that fails,
# and, after a failed host run, the host step and not the ledger step that follows it.
same "run-live: a refusal before the first step ends the log with it" "ended at step: checks before the first step (exit 20)" "$(tail -n1 "$work/out")"
RL "a step that fails is named last, with its exit" "ended at step: mint R2 keys (host prefix, ledger prefix) (exit 20)" LIVE_PROBE=scripts/live/budget.sh \
  GITHUB_RUN_ATTEMPT=2 BUDGET_ATTEMPT=2 AWS_REGION=r AWS_ROLE_ARN=a PROBE_AMI_PARAMETER=p PROBE_SECURITY_GROUP=g INSTANCE_TYPE=t STEP_DEADLINE_MS=10000
same "run-live: and that line is the last" "ended at step: mint R2 keys (host prefix, ledger prefix) (exit 20)" "$(tail -n1 "$work/out")"
same "run-live: its exit trap prints nothing on exit 0" "" "$(bash -c "exec 3>&1; STEP=s; $(grep '^trap .* EXIT$' "$LIVE/run-live.sh"); exit 0" 2>&1)"
same "run-live: a host run's exit is the host step's" 'STEP="run on the host"  # the exit is host-run.sh'"'"'s, not the ledger step'"'"'s|exit "$rc"' \
  "$(tail -n2 "$LIVE/run-live.sh" | paste -sd'|')"

# --- codex-signin.sh, called by run-live.sh for q12 before any key, AWS call or host (#433) ---
# date -u +%s is the shim's (from budget-runs.sh's cases), so each bound is met to the second. A sign-in that passes
# gets as far as r2-mint.sh, which refuses here because it has no token.
snow=1798149600
b64u() { printf '%s' "$1" | base64 -w0 | tr '+/' '-_' | tr -d '='; }
jwt() { printf '%s.%s.%s' "$(b64u '{"alg":"RS256"}')" "$(b64u "$1")" c2ln-canary-5d0e; }  # payload
auth() { jq -nc --arg t "$1" '{auth_mode: "chatgpt", OPENAI_API_KEY: null, tokens: {id_token: "id-canary-5d0e", access_token: $t, refresh_token: "rt-canary-5d0e", account_id: "acc"}, last_refresh: "2026-12-24T00:00:00Z"}'; }
CS() {  # name, probe, hours, want line, CODEX_AUTH_JSON
  rm -rf "$work/cs" "$work/cso"
  set +e; env -i PATH="$work/bin:$PATH" HOME="$work" FAKE_NOW="$snow" GITHUB_RUN_ID=7 GITHUB_RUN_ATTEMPT=1 BUDGET_ATTEMPT=1 \
    LIVE_LAUNCHER=scripts/live/budget.sh LIVE_PROBE=scripts/live/budget.sh AWS_REGION=r AWS_ROLE_ARN=a PROBE_AMI_PARAMETER=p \
    PROBE_SECURITY_GROUP=g INSTANCE_TYPE=t STEP_DEADLINE_MS=10000 CODEX_AUTH_JSON="$5" \
    bash "$LIVE/run-live.sh" --probe "$2" --hours "$3" --issue 221 --work "$work/cs" --out "$work/cso" >"$work/out" 2>&1; rc=$?; set -e
  check "codex-signin: $1" 20 "$rc" "$4" "$work/out"
  local s="mint R2 keys (host prefix, ledger prefix)"
  same "codex-signin: $1, $([[ "$4" == "$passes" ]] && echo "goes on to" || echo "before") the key step" \
    "$([[ "$4" == "$passes" ]] && echo 1 || echo 0)" "$(grep -cxF "$s" "$work/out" || true)"
  local seen=absent v
  # the secret's marked values, the token's payload, its expiry and a parser's error, in the job log and in the bundled output
  for v in canary-5d0e Traceback "$(cut -s -d. -f2 <<<"$5")" "$(grep -oE '[0-9]{10,}' <<<"${6:-}" || true)"; do
    [[ -z "$v" ]] || ! cat "$work/out" "$work/cso/run-live.out" | grep -qF -- "$v" || seen=present
  done
  same "codex-signin: $1, nothing from the secret is printed" absent "$seen"
}
passes="REFUSED: r2-mint: R2_PARENT_TOKEN is not set"
expired="REFUSED: codex-signin: the Codex access token has expired; store a fresh Codex sign-in in CODEX_AUTH_JSON"
unreadable="REFUSED: codex-signin: the access token's expiry in CODEX_AUTH_JSON cannot be read; store a fresh Codex sign-in"
soon() { echo "REFUSED: codex-signin: the Codex access token expires before the run's $1 h plus 30 min; store a fresh Codex sign-in in CODEX_AUTH_JSON"; }
CE() { CS "$1" "$2" "$3" "$4" "$(auth "$(jwt "{\"exp\":$((snow + $5))}")")" "$((snow + $5))"; }  # name, probe, hours, want line, seconds left
CE "a token that expired ten days ago refuses" q12 2 "$expired" -864000
CE "a token that expires now refuses as expired" q12 2 "$expired" 0
CE "a token with a second left refuses" q12 2 "$(soon 2)" 1
CE "a token a second short of 2 h 30 min refuses a 2-hour run" q12 2 "$(soon 2)" 8999
CE "a token with 2 h 30 min left passes a 2-hour run" q12 2 "$passes" 9000
CE "and refuses a 4-hour run" q12 4 "$(soon 4)" 9000
CE "a token with 4 h 30 min left passes a 4-hour run" q12 4 "$passes" 16200
CE "a fresh ten-day token passes" q12 2 "$passes" 864000
CE "a q13 run does not read the sign-in" q13 3 "$passes" -864000
# Payloads whose base64url holds - and _, and each length modulo 4, are read.
for p in '"sub":"??>>~~"' '"sub":"a"' '"sub":"ab"' '"sub":"abc"'; do
  CS "a payload with $p is read" q12 2 "$passes" "$(auth "$(jwt "{$p,\"exp\":$((snow + 9000))}")")"
done
CS "an unset secret refuses" q12 2 "REFUSED: codex-signin: CODEX_AUTH_JSON is not set" ""
good="$(jwt "{\"exp\":$((snow + 864000))}")" pay="$(b64u "{\"exp\":$((snow + 864000))}")"
CS "a secret that is not JSON refuses" q12 2 "$unreadable" "canary-5d0e {"
CS "a secret that is a bare token refuses" q12 2 "$unreadable" "$good"
CS "an API-key sign-in, with no tokens, refuses" q12 2 "$unreadable" '{"auth_mode":"apikey","OPENAI_API_KEY":"sk-canary-5d0e","tokens":null}'
CS "a null access token refuses" q12 2 "$unreadable" '{"tokens":{"access_token":null,"refresh_token":"rt-canary-5d0e"}}'
CS "an opaque access token refuses" q12 2 "$unreadable" "$(auth opaque-canary-5d0e)"
CS "a token without its signature refuses" q12 2 "$unreadable" "$(auth "${good%.*}")"
CS "a token with an empty signature refuses" q12 2 "$unreadable" "$(auth "${good%.*}.")"
CS "a payload with a character outside base64url refuses" q12 2 "$unreadable" "$(auth "h.${pay:0:4}*${pay:4}.canary-5d0e")"
CS "a payload that is not JSON refuses" q12 2 "$unreadable" "$(auth "$(jwt 'exp canary-5d0e')")"
CS "a payload without exp refuses" q12 2 "$unreadable" "$(auth "$(jwt '{"iat":1}')")"
for e in null '"1799013600"' 1799013600.5 true 1799013600000 0 -10000000000000000000; do
  CS "an exp of $e refuses" q12 2 "$unreadable" "$(auth "$(jwt "{\"exp\":$e}")")" "$e"
done
for a in "" "--hours 0" "--hours 10" "--hour 2" "--hours 2 x"; do
  set +e; read -ra args <<<"$a"; CODEX_AUTH_JSON="$(auth "$good")" bash "$LIVE/codex-signin.sh" "${args[@]}" >"$work/out" 2>&1; rc=$?; set -e
  check "codex-signin: usage refuses '$a'" 2 "$rc" "usage: codex-signin.sh --hours H" "$work/out"
done

# --- run-live.sh whole, on shims for aws, ssh, curl and git: what is charged when (#437, #439) ---
# The aws shim keeps R2's ledger documents in $FAKE/r2 and logs each R2 request with the prefix its session token is
# scoped to (read from the token r2-mint.sh signed), and "host created" for a launch that is not a dry run. The ssh
# shim runs the command here with HOME=$FAKE/host. The git shim sends a tree that holds one file, a stand-in
# host-run.sh, which logs its --probe value, the ledger R2 holds at that moment and whether the host has credentials,
# and exits as told; the ssh shim logs the sending of the credentials beside the ledger too. So the log is the order of every R2 request and host step, and the ledger beside each.
mkdir -p "$work/rlbin" "$work/rltree/scripts/live"
cat >"$work/rlbin/aws" <<'A'
#!/usr/bin/env bash
set -euo pipefail
log() { echo "$*" >>"$FAKE/log"; }
case "$1 $2" in
  "s3api --endpoint-url")
    op="$4" max=all key="" body="" prefix="" file=""; shift 4
    while (($#)); do case "$1" in --key) key="$2"; shift ;; --body) body="$2"; shift ;; --prefix) prefix="$2"; shift ;; --max-keys) max="$2"; shift ;; --bucket) shift ;;
      --no-paginate) ;; *) file="$1" ;; esac; shift; done
    scope="$(base64 -d <<<"$AWS_SESSION_TOKEN" | python3 -I -c 'import base64, json, sys
p = sys.stdin.read().split(".")[1]; print(json.loads(base64.urlsafe_b64decode(p + "=" * (-len(p) % 4)))["paths"]["prefixPaths"][0])')"
    case "$op" in
      get-object) log "get $key as $scope"
        [[ "$(grep -c '^get ' "$FAKE/log")$FAKE_BACK" != 2fail ]] || exit 1
        [[ "$(grep -c '^get ' "$FAKE/log")$FAKE_BACK" != 2differ ]] || { echo '{"bytes":45,"requests":0}' >"$file"; exit 0; }
        cp "$FAKE/r2/$key" "$file" ;;
      put-object) log "put $key as $scope $(cat "$body")"
        [[ "$(grep -c '^put ' "$FAKE/log")" != "$FAKE_PUT" ]] || exit 1
        cp "$body" "$FAKE/r2/$key" ;;
      list-objects-v2) log "list $max under $prefix as $scope"; exit "$FAKE_LIST" ;;
    esac ;;
  "sts "*) echo arn:aws:sts::0:assumed-role/x ;;
  "ssm "*) echo ami-0a1 ;;
  "ec2 describe-images") echo /dev/sda1 ;;
  "ec2 describe-instances") echo 192.0.2.7 ;;
  "ec2 run-instances") case " $* " in *" --dry-run "*) echo "DryRunOperation" >&2; exit 254 ;; *) log "host created"; echo i-0a1 ;; esac ;;
esac
A
cat >"$work/rlbin/ssh" <<'A'
#!/usr/bin/env bash
[[ "$1 $3" == "-F ubuntu@192.0.2.7" && $# -eq 4 ]] || exit 9
[[ "$4" != *secrets.env* ]] || echo "credentials sent, ledger $(cat "$FAKE/r2/prifly-ledger/p12a.json")" >>"$FAKE/log"
umask 022
HOME="$FAKE/host" exec bash -c "$4"
A
printf '#!/usr/bin/env bash\n[[ "$*" == *checkip* ]] && echo 192.0.2.9 || echo %s\n' "'{\"value\":\"oidc-test-token\"}'" >"$work/rlbin/curl"
printf '#!/usr/bin/env bash\nexec tar -C %q -cf - scripts\n' "$work/rltree" >"$work/rlbin/git"
chmod +x "$work"/rlbin/*
cat >"$work/rltree/scripts/live/host-run.sh" <<'A'
probe="$2" out="$4"; mkdir -p "$out"
creds=none; [[ ! -e ~/prifly/secrets.env ]] || creds="$(sed -n 's/^R2_PREFIX=//p' ~/prifly/secrets.env)"
echo "host-run $probe, ledger $(cat "$FAKE/r2/prifly-ledger/p12a.json"), credentials $creds" >>"$FAKE/log"
echo "from $probe" >"$out/$probe.txt"
mkdir -p "$out/logs/run3"; echo "log of $probe" >"$out/logs/run3/serve.log"
[[ "$probe" != q13 ]] || jq -c '{bytes: (.bytes + 40), requests: (.requests + 50)}' ~/prifly/ledger.json >"$out/ledger-final.json"
[[ "$probe" != q12 || "$FAKE_RUN" == 255 ]] || echo '{"seconds":9}' >"$out/harness-time.json"
[[ "$probe" == *-setup ]] && exit "$FAKE_SETUP"; exit "$FAKE_RUN"
A
WL() {  # name, want exit, want job-log line, probe, prior requests (after 5 bytes) or a whole prior ledger, list exit, setup exit, run exit [, the number of the put R2 refuses [, fail or differ: the second get]]
  export FAKE="$work/rlf"; rm -rf "$FAKE" "$work/rlw" "$work/rlo"; mkdir -p "$FAKE/r2/prifly-ledger" "$FAKE/host"; : >"$FAKE/log"
  [[ "$5" == "{"* ]] && echo "$5" >"$FAKE/r2/prifly-ledger/p12a.json" || echo "{\"bytes\":5,\"requests\":$5}" >"$FAKE/r2/prifly-ledger/p12a.json"; echo '{"seconds":100}' >"$FAKE/r2/prifly-ledger/harness.json"
  set +e; env -i PATH="$work/rlbin:$PATH" HOME="$work" FAKE="$FAKE" FAKE_LIST="$6" FAKE_SETUP="$7" FAKE_RUN="$8" FAKE_PUT="${9:-0}" FAKE_BACK="${10:-}" GITHUB_RUN_ID=7 GITHUB_RUN_ATTEMPT=1 \
    BUDGET_ATTEMPT=1 LIVE_LAUNCHER=scripts/live/budget.sh LIVE_PROBE=scripts/live/budget.sh AWS_REGION=r AWS_ROLE_ARN=a PROBE_AMI_PARAMETER=p \
    PROBE_SECURITY_GROUP=g INSTANCE_TYPE=t STEP_DEADLINE_MS=10000 R2_ACCOUNT_ID=acct R2_BUCKET=b R2_PARENT_TOKEN=tok R2_PARENT_ACCESS_KEY_ID=kid \
    CODEX_AUTH_JSON="$(auth "$(jwt "{\"exp\":$(($(date +%s) + 864000))}")")" ACTIONS_ID_TOKEN_REQUEST_URL='http://x?y' ACTIONS_ID_TOKEN_REQUEST_TOKEN=t \
    bash "$LIVE/run-live.sh" --probe "$4" --hours 3 --issue 229 --work "$work/rlw" --out "$work/rlo" >"$work/out" 2>&1; rc=$?; set -e
  check "run-live whole: $1" "$2" "$rc" "$3" "$work/out"
}
E='{"bytes":8589934592,"requests":100000}' p=prifly-ledger/p12a.json k='as prifly-ledger/'  # the envelope; the ledger and its key
checked="get $p $k|put $p $k {\"bytes\":5,\"requests\":10}|list 1 under prifly-229-7/ as prifly-229-7/"
ready="$checked|host created|host-run q13-setup, ledger {\"bytes\":5,\"requests\":10}, credentials none"
ran="$ready|put $p $k $E|credentials sent, ledger $E|host-run q13, ledger $E, credentials prifly-229-7/"
settled="put $p $k {\"bytes\":45,\"requests\":63}|get $p $k"
WLOG() { same "run-live whole: $1" "$2" "$(paste -sd'|' "$FAKE/log")"; }  # name, want log
WL "a q13 run that passes" 0 "host-run exit: 0" q13 7 0 0 0
WLOG "q13 charges its list before sending it, sets the host up with no credential, charges the envelope, then sends the credentials; each of its 6 requests, the read-back of the settled ledger included, is counted once" \
  "$ran|$settled"
same "run-live whole: the bundle has both host calls' results" "from q13-setup from q13 log of q13" "$(cat "$work/rlo/host/q13-setup.txt" "$work/rlo/host/q13.txt" "$work/rlo/host/logs/run3/serve.log" | paste -sd' ')"
same "run-live whole: the credentials file on the host is mode 600" 600 "$(stat -c %a "$FAKE/host/prifly/secrets.env")"
same "run-live whole: the job log says the stored ledger is the settled one, and the bundle has it (#527)" 'settled ledger read back: equal|{"bytes":45,"requests":63}' \
  "$(grep '^settled ledger' "$work/out")|$(cat "$work/rlo/stored/p12a.json")"
for x in "fail:not read" "differ:differs"; do
  WL "a read-back of the settled ledger that is ${x#*:} keeps the run's exit (#527)" 3 "settled ledger read back: ${x#*:}" q13 7 0 0 3 0 "${x%:*}"
  WLOG "and the settled ledger stands" "$ran|$settled"
done
WL "a q13 run whose verdict is a rejection" 1 "ended at step: run on the host (exit 1)" q13 7 0 0 1
WLOG "exit 1 is settled too" "$ran|$settled"
WL "a q13 run that misses a limit" 3 "ended at step: run on the host (exit 3)" q13 7 0 0 3
WLOG "exit 3 is a verdict, so it is settled too (#448)" "$ran|$settled"
bash "$LIVE/ledger.sh" check-p12a --store "$FAKE/r2/prifly-ledger" --procedure "$PROC" >"$work/out" 2>&1 && rc=0 || rc=$?
check "run-live whole: the next q13 run is admitted after a missed limit" 0 "$rc" "" "$work/out"
for x in 2 20 21 255; do
  WL "a q13 runner that exits $x" "$x" "ended at step: run on the host (exit $x)" q13 7 0 0 "$x"
  WLOG "after the pre-charge, exit $x gives nothing back" "$ran"
  same "run-live whole: and the ledger step says so after exit $x" 1 "$(grep -c '^no verdict of publication.sh .*: the full envelope charge stands' "$work/rlo/run-live.out")"
done
for x in 20 1 255; do
  WL "a q13 host setup that exits $x" "$x" "ended at step: set up the host (exit $x)" q13 7 0 "$x" 0
  WLOG "a setup that exits $x leaves the envelope uncharged, and the runner is not called" "$ready"
  same "run-live whole: a setup that exits $x, and its results are in the bundle with the ledger" 'from q13-setup {"bytes":5,"requests":10}' \
    "$(cat "$work/rlo/host/q13-setup.txt" "$work/rlo/p12a.json" | paste -sd' ')"
done
bash "$LIVE/ledger.sh" check-p12a --store "$FAKE/r2/prifly-ledger" --procedure "$PROC" >"$work/out" 2>&1 && rc=0 || rc=$?
check "run-live whole: the next q13 run is admitted after a failed setup" 0 "$rc" "" "$work/out"
WL "a host key R2 refuses" 20 "REFUSED: R2 did not answer the host key's list" q13 7 1 0 0
WLOG "the refused list is counted, and no host is created" "$checked"
WL "a first ledger write R2 refuses" 20 "ended at step: read and check the ledger (exit 20)" q13 7 0 0 0 1
WLOG "nothing is listed, and no host is created" "get $p $k|put $p $k {\"bytes\":5,\"requests\":10}"
WL "a pre-charge R2 refuses" 20 "ended at step: pre-charge the ledger (exit 20)" q13 7 0 0 0 2
WLOG "no credential is sent, and the runner is not called" "$ready|put $p $k $E"
WL "a ledger the check would bring to the envelope" 20 "REFUSED: P12a ledger" q13 99997 0 0 0
WLOG "nothing is written or listed, and no host is created" "get $p $k"
WL "a ledger one request short of that" 0 "host-run exit: 0" q13 99996 0 0 0
# The paid run (#458) and the first run's charge of the whole envelope (#457): refused as it stands. With the owner's inventory in
# its place, the run gets the inventory plus its 3 requests as the prior use, and the real runner admits its first ticket on that.
WL "a ledger that holds the whole envelope" 20 "REFUSED: P12a ledger" q13 "$E" 0 0 0
WLOG "nothing is written or listed, and no host is created" "get $p $k"
RT() {  # name, want line, ledger file, want fixture call (bound and ledger): publication.sh, with a fake probe that ends it after its first ticket
  local t="$work/rt"; rm -rf "$t"; mkdir -p "$t/state"; cp "$3" "$t/ledger.json"
  set +e; FAKE_STATE="$t/state" FAKE_MODE="no-lineage@1:0" bash "$HERE/../qualification/early/publication.sh" --manifest "$HERE/../../tests/qualification/early_publication/manifest.json" \
    --probe "$HERE/../../tests/qualification/early_publication/fake-probe.sh" --ledger "$t/ledger.json" --work "$t/work" >"$work/out" 2>/dev/null; rc=$?; set -e
  same "first ticket: $1" "$2|$4" "$(grep -E '^(REFUSED|ABORTED)' "$work/out")|$(sed -n 's/^fixture .*run1 //p' "$t/state/calls" 2>/dev/null)"
}
RT "the whole envelope is refused before any probe call" "REFUSED: prior P12a use of 8589934592 bytes and 100000 requests is at the 8589934592-byte or 100000-request envelope; no probe step ran" "$FAKE/r2/$p" ""
WL "the ledger after the owner's inventory" 0 "host-run exit: 0" q13 '{"bytes":753208723,"requests":21000}' 0 0 0
same "run-live whole: the runner is given the inventory plus the run's 3 requests, and the next run starts from the sum" \
  '{"bytes":753208723,"requests":21003}|{"bytes":753208763,"requests":21056}' "$(cat "$FAKE/host/prifly/ledger.json" "$FAKE/r2/$p" | paste -sd'|')"
RT "the inventory admits the fixture step, charged before it is sent" "ABORTED: run 1 fixture reported no lineage; no verdict" "$FAKE/host/prifly/ledger.json" \
  '52494336 2 9 {"bytes":805703059,"requests":21013}'
hl=prifly-ledger/harness.json L7='{"bytes":5,"requests":7}'
q12ready="get $hl $k|host created|host-run q12-setup, ledger $L7, credentials none"
q12ran="$q12ready|put $hl $k {\"seconds\":3742}|credentials sent, ledger $L7|host-run q12, ledger $L7, credentials prifly-229-7/"
WL "a q12 run" 0 "host-run exit: 0" q12 7 0 0 0
WLOG "q12 sets the host up with no credential, charges its harness time, then sends the credentials and runs, with no list" \
  "$q12ran|put $hl $k {\"seconds\":109}|get $p $k|put $p $k {\"bytes\":5,\"requests\":12}"
WL "a q12 run whose harness exit is not seen" 255 "ended at step: run on the host (exit 255)" q12 7 0 0 255
WLOG "the harness-time pre-charge stands" "$q12ran|get $p $k|put $p $k {\"bytes\":5,\"requests\":11}"
for x in 20 1 255; do
  WL "a q12 host setup that exits $x" "$x" "ended at step: set up the host (exit $x)" q12 7 0 "$x" 0
  WLOG "a q12 setup that exits $x charges no harness time, only its 3 ledger requests, and the harness is not called" \
    "$q12ready|get $p $k|put $p $k {\"bytes\":5,\"requests\":10}"
  same "run-live whole: a q12 setup that exits $x leaves the harness-time ledger at its prior use" '{"seconds":100}' "$(cat "$FAKE/r2/$hl")"
done
WL "a harness-time pre-charge R2 refuses" 20 "ended at step: pre-charge the ledger (exit 20)" q12 7 0 0 0 1
WLOG "no credential is sent, and the harness is not called" "$q12ready|put $hl $k {\"seconds\":3742}"

# --- the q13 arm on the host (#400): the Litestream pin, the probe's environment, and host-run.sh's calls ---
# litestream-install.sh through a curl shim that serves a stand-in archive: the pinned digest refuses it with
# nothing extracted, and a scratch copy pinning the stand-in's digest extracts it. The pin is the source register's.
mkdir -p "$work/lsbin" "$work/lsa"; printf '#!/bin/sh\necho stand-in litestream\n' >"$work/lsa/litestream"; chmod +x "$work/lsa/litestream"
tar -C "$work/lsa" -czf "$work/lsa.tgz" litestream
printf '#!/usr/bin/env bash\nwhile [[ $# -gt 1 ]]; do [[ "$1" == -o ]] && out="$2"; shift; done\necho "$1" >>"%s"\ncp %q "$out"\n' \
  "$work/ls-urls" "$work/lsa.tgz" >"$work/lsbin/curl"; chmod +x "$work/lsbin/curl"
LI() {  # name, want exit, want line, script, into
  set +e; env PATH="$work/lsbin:$PATH" bash "$4" --into "$5" >"$work/out" 2>&1; rc=$?; set -e
  check "litestream-install: $1" "$2" "$rc" "$3" "$work/out"
}
: >"$work/ls-urls"
LI "a stand-in archive is not the pinned one" 3 \
  "litestream-install: litestream-0.5.20-linux-x86_64.tar.gz is not the pinned archive ($(sed -n 's/^SHA256=//p' "$LIVE/litestream-install.sh")); nothing extracted" \
  "$LIVE/litestream-install.sh" "$work/li1"
same "litestream-install: nothing is extracted from it" absent "$([[ -e "$work/li1/litestream" ]] && echo present || echo absent)"
same "litestream-install: the archive is the 0.5.20 release's" \
  "https://github.com/benbjohnson/litestream/releases/download/v0.5.20/litestream-0.5.20-linux-x86_64.tar.gz" "$(cat "$work/ls-urls")"
sed "s/^SHA256=.*/SHA256=$(sha256sum <"$work/lsa.tgz" | cut -c1-64)/" "$LIVE/litestream-install.sh" >"$work/li-standin.sh"
LI "an archive with the pinned digest is extracted" 0 "$work/li2/litestream" "$work/li-standin.sh" "$work/li2"
same "litestream-install: and the executable is the archive's" "stand-in litestream" "$("$work/li2/litestream")"
LI "a relative directory is refused" 2 "usage: litestream-install.sh --into DIR (absolute)" "$LIVE/litestream-install.sh" li3
same "litestream-install: the pin is the source register's archive digest (S67)" 1 \
  "$(grep -cF "archive's SHA-256 is \`$(sed -n 's/^SHA256=//p' "$LIVE/litestream-install.sh")\`" "$HERE/../../docs/reference/source-register.md")"

# --- age-install.sh (#410): the same shape through its own curl shim. The stand-in archive also holds an
# age-plugin-x and an age-inspect, as the release's does, so an extraction of every member has something to reach.
mkdir -p "$work/agebin" "$work/aga/age"
for x in age age-keygen age-plugin-x age-inspect; do printf '#!/bin/sh\necho stand-in %s\n' "$x" >"$work/aga/age/$x"; chmod +x "$work/aga/age/$x"; done
tar -C "$work/aga" -czf "$work/aga.tgz" age
printf '#!/usr/bin/env bash\nwhile [[ $# -gt 1 ]]; do [[ "$1" == -o ]] && out="$2"; shift; done\necho "$1" >>"%s"\ncp %q "$out"\n' \
  "$work/age-urls" "$work/aga.tgz" >"$work/agebin/curl"; chmod +x "$work/agebin/curl"
AI() {  # name, want exit, script, into -> runs it with --path-file $work/age-path
  : >"$work/age-path"
  set +e; env PATH="$work/agebin:$PATH" bash "$3" --path-file "$work/age-path" --into "$4" >"$work/out" 2>&1; rc=$?; set -e
  check "age-install: $1" "$2" "$rc" "" "$work/out"
}
: >"$work/age-urls"
AI "a stand-in archive is not the pinned one, and refuses" 1 "$LIVE/age-install.sh" "$work/ai1"
same "age-install: nothing is extracted from it, and no PATH line is written" "absent|" \
  "$([[ -e "$work/ai1/age" ]] && echo present || echo absent)|$(cat "$work/age-path")"
same "age-install: the archive is the v1.3.2 release's" \
  "https://github.com/FiloSottile/age/releases/download/v1.3.2/age-v1.3.2-linux-amd64.tar.gz" "$(cat "$work/age-urls")"
sed "s/^SHA256=.*/SHA256=$(sha256sum <"$work/aga.tgz" | cut -c1-64)/" "$LIVE/age-install.sh" >"$work/ai-standin.sh"
AI "an archive with the pinned digest is extracted" 0 "$work/ai-standin.sh" "$work/ai2"
same "age-install: only age and age-keygen are extracted, and their directory is the PATH line" \
  "age|age-keygen|$work/ai2/age|stand-in age|stand-in age-keygen" \
  "$(ls -A "$work/ai2/age" | LC_ALL=C sort | paste -sd'|')|$(cat "$work/age-path")|$("$work/ai2/age/age")|$("$work/ai2/age/age-keygen")"
same "age-install: the pin is the source register's archive digest (S76)" 1 \
  "$(grep '^\*\*S76 — ' "$HERE/../../docs/reference/source-register.md" | grep -cF "\`age-$(sed -n 's/^VERSION=//p' "$LIVE/age-install.sh")-linux-amd64.tar.gz\`, whose SHA-256 is \`$(sed -n 's/^SHA256=//p' "$LIVE/age-install.sh")\`")"

# --- gitleaks-install.sh (#650), through a curl shim that gives a stand-in archive.
mkdir -p "$work/glbin"; printf '#!/bin/sh\necho stand-in gitleaks\n' >"$work/glbin/gitleaks"; chmod +x "$work/glbin/gitleaks"
tar -C "$work/glbin" -czf "$work/gl.tgz" gitleaks
sed "s|$work/aga.tgz|$work/gl.tgz|" "$work/agebin/curl" >"$work/glbin/curl"; chmod +x "$work/glbin/curl"
set +e; env PATH="$work/glbin:$PATH" bash "$LIVE/gitleaks-install.sh" --path-file "$work/gl-path" --into "$work/gl" >"$work/out" 2>&1; rc=$?; set -e
check "gitleaks-install: a stand-in archive is not the pinned one, and refuses" 1 "$rc" "" "$work/out"
same "gitleaks-install: nothing is extracted from it, and no PATH line is written" "" "$(ls "$work/gl/gitleaks" "$work/gl-path" 2>/dev/null)"

# q13-probe-env.sh: the command runs with its arguments, and exactly PATH, HOME and the probe's Q13_* names
# reach it (read from /proc, as exec gave them), each from its source.
QE_ENV=(MF_BUCKET_REF=r2-bucket:prifly MF_PREFIX=prifly-400-7/ R2_ENDPOINT=https://acct.r2.cloudflarestorage.com R2_BUCKET=prifly-probe
  R2_PREFIX=prifly-400-7/ R2_ACCESS_KEY_ID=kid-4e1 R2_SECRET_ACCESS_KEY=secret-4e1 R2_SESSION_TOKEN=token-4e1
  CLAUDE_CODE_OAUTH_TOKEN=claude-4e1 CODEX_AUTH_JSON=codex-4e1 MF_WORKSPACE_ROOT=/home/ubuntu/prifly/ws)
QE() {  # name, want exit, want line, assignments to drop or replace...
  local e=("${QE_ENV[@]}" "${@:4}")
  set +e; env -i PATH="$PATH" HOME="$work" "${e[@]}" bash "$LIVE/q13-probe-env.sh" --litestream /opt/ls/litestream \
    --state /home/ubuntu/prifly/ws/q13-probe-state -- bash -c 'echo "command ran: $0 $1"; tr "\0" "\n" </proc/$$/environ' a1 a2 \
    >"$work/out" 2>&1; rc=$?; set -e
  check "q13-probe-env: $1" "$2" "$rc" "$3" "$work/out"
}
QE "runs the command with its arguments" 0 "command ran: a1 a2"
same "q13-probe-env: the command's whole environment" \
  "HOME=$work|PATH=$PATH|Q13_BUCKET_REF=r2-bucket:prifly|Q13_LITESTREAM=/opt/ls/litestream|Q13_PROBE_STATE=/home/ubuntu/prifly/ws/q13-probe-state|Q13_S3_BUCKET=prifly-probe|Q13_S3_ENDPOINT=https://acct.r2.cloudflarestorage.com|Q13_S3_KEY_ID=kid-4e1|Q13_S3_SECRET=secret-4e1|Q13_S3_SESSION_TOKEN=token-4e1" \
  "$(grep -v '^command ran' "$work/out" | LC_ALL=C sort | paste -sd'|')"
for v in MF_BUCKET_REF MF_PREFIX R2_ENDPOINT R2_BUCKET R2_PREFIX R2_ACCESS_KEY_ID R2_SECRET_ACCESS_KEY R2_SESSION_TOKEN; do
  QE "an empty $v refuses" 20 "REFUSED: q13-probe-env: $v is not set" "$v="
  same "q13-probe-env: and the command does not run without $v" absent "$(grep -q '^command ran' "$work/out" && echo present || echo absent)"
done
QE "a key scoped to another prefix refuses" 20 "REFUSED: q13-probe-env: the host key's prefix prifly-400-8/ is not the manifest's prifly-400-7/" R2_PREFIX=prifly-400-8/
# host-run.sh's q13 calls, run in a scratch tree: the real host-run.sh and q13-probe-env.sh, with shims for the
# host setup (sudo, apt-get, docker, curl, the Go install, the manifest), for litestream-install.sh, and for the
# probe and publication.sh, which record their argv and the exact environment exec gave them.
T="$work/hr/tree"; mkdir -p "$T/scripts/live" "$T/scripts/qualification/early" "$work/hr/bin" "$work/hr/go"
cp "$LIVE/host-run.sh" "$LIVE/q13-probe-env.sh" "$T/scripts/live/"
# sudo drops the caller's environment, as the real one does; systemd-run's options are kept in ~/scopes. tail never
# fills memory here, and a 10 s sleep (the sampler's, or between apt-get tries) is 0.1 s. timedatectl, lsblk and vmstat
# need a real host. ~/apt keeps each apt-get call and 10 s sleep in order, and ~/apt-parent the command line of each call's parent
# (timeout, whose limit is the time left). Each line of ~/apt-busy, "COMMAND FROM TO", fails that command's calls FROM to TO. A
# fourth word changes what they do: slow, take 2 s and succeed; stall, take 30 s, longer than the deadline met below, as with a
# mirror that never answers; hang, the same and ignore TERM.
for c in sudo apt-get sysctl docker dpkg-query ps curl findmnt free df nproc lsblk vmstat timedatectl setpriv tail sleep; do
  case "$c" in sudo) body='[[ "$1" != -n ]] || shift
if [[ "$1" == systemd-run ]]; then o="$*"; echo "$o" >>"$HOME/scope-commands"; echo "${o%% -- *}" >>"$HOME/scopes"; while [[ "$1" != -- ]]; do shift; done; shift; exec env -i PATH="$PATH" "$@"; fi
exec env "$@"' ;;
    setpriv) body='while [[ "$1" == --* ]]; do [[ "$1" == --init-groups ]] || shift; shift; done; exec "$@"' ;;
    tail) body='[[ "$*" == /dev/zero ]] && exit 137; exec '"$(command -v tail)"' "$@"' ;;
    findmnt|free|df|lsblk|vmstat|ps|timedatectl) body='echo "${0##*/} $*"' ;;
    sleep) body='[[ "$1" != 10 ]] || { echo "sleep 10" >>"$HOME/apt"; set -- 0.1; }; exec '"$(command -v sleep)"' "$@"' ;; curl) body='exit 7' ;;
    apt-get) body='echo "$DEBIAN_FRONTEND apt-get $*" >>"$HOME/apt"; tr "\\0" " " <"/proc/$PPID/cmdline" >>"$HOME/apt-parent"; echo >>"$HOME/apt-parent"
while read -r c from to how; do
  [[ " $* " == *" $c "* ]] || continue
  i="$(grep -c " $c" "$HOME/apt")"; ((i >= from && i <= to)) || continue
  case "$how" in slow) exec sleep 2 ;; stall) exec sleep 30 ;; hang) trap "" TERM; exec sleep 30 ;; *) exit 100 ;; esac
done <"$HOME/apt-busy"' ;;
    *) body='exit 0' ;; esac  # curl: no IMDS here
  printf '#!/usr/bin/env bash\n%s\n' "$body" >"$work/hr/bin/$c"
done
printf '#!/usr/bin/env bash\necho "go version go1.27.5 linux/amd64"\n' >"$work/hr/go/go"
printf '#!/usr/bin/env bash\necho %q\n' "$work/hr/go" >"$T/scripts/live/go-toolchain.sh"
printf '#!/usr/bin/env bash\necho {} >"$2"; exit "$(cat "$HOME/mf-rc")"\n' >"$T/scripts/live/manifest.sh"
printf '#!/usr/bin/env bash\nrc="$(cat "$HOME/li-rc")"; ((rc == 0)) || exit "$rc"; mkdir -p "$2"; echo "$2/litestream"\n' >"$T/scripts/live/litestream-install.sh"
# Each fake appends its name and argv, then its environment as exec gave it (read from /proc, since a shell adds
# PWD, SHLVL and _ to its own): each Q13_* name with its value, and every other name alone.
rec='{ echo "CALL $(basename "$0") $*"; tr "\0" "\n" </proc/$$/environ | sed -nE "s/^(Q13_[A-Z0-9_]*=.*)/  \1/p; s/^([A-Za-z_][A-Za-z0-9_]*)=.*/  name \1/p" | LC_ALL=C sort; } >>"$HOME/calls"'
printf '#!/usr/bin/env bash\n%s\nexit "$(cat "$HOME/build-rc")"\n' "$rec" >"$T/scripts/qualification/early/probe.sh"
printf '#!/usr/bin/env bash\n%s\necho "{\\"bytes\\":1,\\"requests\\":1}" >"$6"\ncommand -v go >"$HOME/runner-go"\n. "$HOME/runner-work"\nexit "$(cat "$HOME/runner-rc")"\n' "$rec" >"$T/scripts/qualification/early/publication.sh"
# The stand-in cgroup record: 8 CPUs, 16 GiB, no swap, all three programs inside; ~/cg, a jq filter, changes it ($scope,
# and $n, the record's number in that scope). ~/cg-args keeps its arguments. The runner waits for a record made while it runs.
mkdir -p "$T/scripts/qualification/early/launcher"
cat >"$T/scripts/qualification/early/launcher/cgroup.sh" <<'A'
#!/usr/bin/env bash
echo "$PRIFLY_SCOPE ${*:2}" >>"$HOME/cg-args"
jq -nce --arg scope "$PRIFLY_SCOPE" --argjson n "$(grep -c "^$PRIFLY_SCOPE " "$HOME/cg-args")" '($scope == "prifly-q13-measure") as $m
  | {cgroup: "/system.slice/\($scope).scope", effective: {cpus: 8.0, memory: 17179869184, swap: 0, pids: 9000},
     usage: {"memory.peak": 17179869184, "memory.events": {oom_kill: (if $m then 1 else 0 end)}},
     named: ({"publication.sh": 1, "prifly-q13-probe-*": 2, litestream: 3} | map_values(if $n == 1 then [] else [{pid: ., inside: true}] end))}
  | '"$(cat "$HOME/cg")"
A
chmod +x "$work"/hr/bin/* "$work/hr/go/go" "$T"/scripts/live/*.sh "$T"/scripts/qualification/early/*.sh
# secrets.env is absent during q13-setup, as run-live.sh leaves it, and written before q13 (HS)
HS() { printf 'R2_ENDPOINT=https://acct.r2.cloudflarestorage.com\nR2_BUCKET=prifly-probe\nR2_PREFIX=prifly-400-7/\nR2_ACCESS_KEY_ID=kid-4e1\nR2_SECRET_ACCESS_KEY=secret-4e1\nR2_SESSION_TOKEN=token-4e1\nCLAUDE_CODE_OAUTH_TOKEN=claude-4e1\n' >"$h/prifly/secrets.env"; }
HR() {  # name, want exit, want line, litestream-install exit, build exit [, runner exit]; with a runner exit, q13 after q13-setup
  local h="$work/hr/home"; rm -rf "$h" "$work/hr/out"; mkdir -p "$h/prifly"; echo "${CG:-.}" >"$h/cg"
  echo "${WORKS:-for i in \$(seq 50); do ((\$(wc -l <$work/hr/out/enforcement.jsonl) < 3)) || break; sleep 0.1; done}" >"$h/runner-work"
  echo "${BUSY:-none 0 0}" >"$h/apt-busy"; echo "${MF:-0}" >"$h/mf-rc"
  echo "$4" >"$h/li-rc"; echo "$5" >"$h/build-rc"; echo "${6:-0}" >"$h/runner-rc"; echo '{"bytes":0,"requests":0}' >"$h/prifly/ledger.json"
  printf 'LIVE_PROBE=scripts/qualification/early/probe.sh\nMF_WORKSPACE_ROOT=%q\nMF_BUCKET_REF=r2-bucket:prifly\nMF_PREFIX=prifly-400-7/\n' "$h/ws" >"$h/prifly/refs.env"
  set +e; env -i PATH="$work/hr/bin:$PATH" HOME="$h" ${Q13_MEMORY:+Q13_MEMORY="$Q13_MEMORY"} bash "$T/scripts/live/host-run.sh" --probe q13-setup --out "$work/hr/out" >/dev/null 2>&1; rc=$?; set -e
  ws="$([[ -d "$h/ws" ]] && echo made || echo absent)"
  if [[ $# -lt 6 ]]; then check "host-run q13-setup: $1" "$2" "$rc" "$3" "$work/hr/out/host-setup.out"; return; fi
  check "host-run q13-setup: before $1" 0 "$rc" "setup finished" "$work/hr/out/host-setup.out"
  cp "$h/calls" "$h/setup-calls"; HS
  set +e; env -i PATH="$work/hr/bin:$PATH" HOME="$h" ${Q13_MEMORY:+Q13_MEMORY="$Q13_MEMORY"} bash "$T/scripts/live/host-run.sh" --probe q13 --out "$work/hr/out" >/dev/null 2>&1; rc=$?; set -e
  check "host-run q13: $1" "$2" "$rc" "$3" "$work/hr/out/host-run.out"
}
HR "install and build pass, so the runner runs and its exit is host-run's" 0 "runner exit: 0" 0 0 0
h="$work/hr/home"
same "host-run q13: the probe is built, with PATH and HOME alone, then the runner runs with the probe's environment" \
  "CALL probe.sh build|  name HOME|  name PATH|CALL publication.sh --manifest $work/hr/out/manifest.json --probe $T/scripts/qualification/early/probe.sh --ledger $h/prifly/ledger.json --work $h/ws|  Q13_BUCKET_REF=r2-bucket:prifly|  Q13_LITESTREAM=$h/prifly/litestream/litestream|  Q13_PROBE_STATE=$h/ws/q13-probe-state|  Q13_S3_BUCKET=prifly-probe|  Q13_S3_ENDPOINT=https://acct.r2.cloudflarestorage.com|  Q13_S3_KEY_ID=kid-4e1|  Q13_S3_SECRET=secret-4e1|  Q13_S3_SESSION_TOKEN=token-4e1|  name HOME|  name PATH" \
  "$(paste -sd'|' "$h/calls")"
same "host-run q13: q13-setup calls the probe's build and not the runner" "CALL probe.sh build" "$(grep '^CALL' "$h/setup-calls" | paste -sd'|')"
same "host-run q13: the runner has the pinned Go that q13-setup installed" "$work/hr/go/go" "$(cat "$h/runner-go")"
same "host-run q13: the final ledger is copied out" '{"bytes":1,"requests":1}' "$(cat "$work/hr/out/ledger-final.json")"
same "host-run q13: q13-setup made the workspace root" made "$ws"
MF=20 HR "a manifest that preflight refuses is a refusal" 20 "REFUSED: host-run: preflight exit 20" 0 0
WORKS='echo traced >"$HOME/ws/trace.jsonl"' HR "a runner that wrote a trace and aborted" 21 "runner exit: 21" 0 0 21
same "host-run q13: and the runner's trace is copied" traced "$(cat "$work/hr/out/publication-trace.jsonl" 2>/dev/null)"
# apt-get against a held lock (#444): the exact calls and waits. Here the fake fails, as the real one does at once on a held
# package-list or archive lock; for the dpkg locks the real one waits as DPkg::Lock::Timeout says.
apt="noninteractive apt-get -qq -o DPkg::Lock::Timeout=10 -o Acquire::Retries=3 -o Acquire::http::Timeout=10" pk="install -y jq docker.io python3 acl"
APT() { same "host-run q13-setup: $1" "$2" "$(uniq -c "$h/apt" | sed 's/^ *//' | paste -sd'|')"; }  # name, want calls and waits, each with its count
tries() { local i; for ((i = 1; i < $1; i++)); do printf '1 %s %s|1 sleep 10|%s' "$apt" "$2" "${3:-}"; done; printf '1 %s %s' "$apt" "$2"; }  # tries, command [, the call before each repeat]
again="1 $apt update|"
HR "free locks" 0 "setup finished" 0 0
APT "one update, then one install" "1 $apt update|1 $apt $pk"
BUSY="update 1 2" HR "a package-list lock held for two tries is waited out" 0 "setup finished" 0 0
APT "the update is tried again after 10 s each time, then the install runs" "$(tries 3 update)|1 $apt $pk"
BUSY="install 1 2" HR "an archive lock held for two tries is waited out" 0 "setup finished" 0 0
APT "the install is tried again after 10 s and a new update each time (#448)" "1 $apt update|$(tries 3 "$pk" "$again")"
BUSY=$'install 1 2\nupdate 2 2' HR "a repeated update that fails does not refuse, and the install decides" 0 "setup finished" 0 0
APT "and is not itself tried again" "1 $apt update|$(tries 3 "$pk" "$again")"
BUSY="update 1 99" HR "a package-list lock that stays held refuses" 20 "REFUSED: host-run: apt-get update failed 30 times" 0 0
APT "after 30 updates, with no install" "$(tries 30 update)"
BUSY="install 1 99" HR "an install that keeps failing refuses" 20 "REFUSED: host-run: apt-get install failed 30 times" 0 0
APT "after 30 installs" "1 $apt update|$(tries 30 "$pk" "$again")"
# The deadline both calls share (#448): as written on the first call, then met in a scratch copy where it is 3 s.
same "host-run q13-setup: every apt-get call runs under timeout, KILL 10 s after TERM, with at most 1500 s left" "60" \
  "$(grep -cE '^timeout -k 10 (1500|14[0-9][0-9]) apt-get ' "$h/apt-parent")"
BUSY="update 1 1 slow" HR "an update that takes 2 s" 0 "setup finished" 0 0
same "host-run q13-setup: the install has only the time the update left" "1498 or less" \
  "$(sed -nE '2s/^timeout -k 10 ([0-9]+) apt-get .*/\1/p' "$h/apt-parent" | jq -r 'if . <= 1498 then "1498 or less" else . end')"
same "host-run.sh: the limit is set once, to 1500 s" "APT_LIMIT_S=1500" "$(grep -E 'APT_LIMIT_S\+?=' "$LIVE/host-run.sh")"
sed 's/^APT_LIMIT_S=1500$/APT_LIMIT_S=3/; s/timeout -k 10 /timeout -k 1 /' "$LIVE/host-run.sh" >"$T/scripts/live/host-run.sh"
late="had not succeeded when apt-get's 3 s ran out"
BUSY="update 1 99 hang" HR "an update that never ends is killed, and refuses" 20 "REFUSED: host-run: apt-get update $late" 0 0
APT "after one update" "1 $apt update"
BUSY="install 1 99 hang" HR "an install that never ends is killed, and refuses" 20 "REFUSED: host-run: apt-get install $late" 0 0
APT "after one install" "1 $apt update|1 $apt $pk"
BUSY=$'install 1 1\nupdate 2 2 stall' HR "a repeated update that never ends refuses" 20 "REFUSED: host-run: apt-get install $late" 0 0
APT "and no install starts after the deadline" "1 $apt update|1 $apt $pk|1 sleep 10|1 $apt update"
cp "$LIVE/host-run.sh" "$T/scripts/live/"
HR "the runner's exit 1 is host-run's exit" 1 "runner exit: 1" 0 0 1
HR "the runner's exit 2 is host-run's exit" 2 "runner exit: 2" 0 0 2
HR "a failed Litestream install refuses" 20 "REFUSED: host-run: litestream install exit 3" 3 0
same "host-run q13: and neither the probe nor the runner is called" absent "$([[ -e "$h/calls" ]] && echo present || echo absent)"
HR "a failed probe build refuses" 20 "REFUSED: host-run: probe build exit 4" 0 4
same "host-run q13: and the runner is not called" "CALL probe.sh build" "$(grep '^CALL' "$h/calls" | paste -sd'|')"
# q13's limits (#441): the scopes' properties, the records and what they are held to, and the logs.
limits="--scope --quiet --collect --expand-environment=no --unit=UNIT -p CPUQuota=800% -p MemoryMax=17179869184 -p MemorySwapMax=0 -p OOMPolicy=continue"
HR "its limits hold" 0 "runner exit: 0" 0 0 0
same "host-run q13: setup measures in a scope with the limits the runner's scope has" \
  "systemd-run ${limits/UNIT/prifly-q13-measure}|systemd-run ${limits/UNIT/prifly-q13}" "$(paste -sd'|' "$h/scopes")"
same "host-run q13: and neither scope's command line holds a value of secrets.env" "2|0" \
  "$(wc -l <"$h/scope-commands")|$(cut -d= -f2- "$h/prifly/secrets.env" | grep -cFf - "$h/scope-commands")"
idle="lsblk -b|df -B1 / $h/ws|findmnt -T $h/ws|free -b|vmstat -w 5 2|ps -eo rss,time,comm --sort=-rss"
same "host-run q13-setup: the volume, the mounts and the host's own use are recorded" "$idle" "$(paste -sd'|' "$work/hr/out/tuple/idle.txt")"
same "host-run q13: the clock's state is recorded before and after the runner" "timedatectl show|timedatectl show" \
  "$(cat "$work/hr/out/tuple/clock-before.txt" "$work/hr/out/tuple/clock-after.txt" | paste -sd'|')"
same "host-run q13: the scope is recorded with the volume and the three programs before, during and after the run" \
  "prifly-q13 --disk / --named publication.sh prifly-q13-probe-* litestream|true" \
  "$(grep '^prifly-q13 ' "$h/cg-args" | sort -u)|$(jq -s 'length >= 4 and all(.cgroup == "/system.slice/prifly-q13.scope")' "$work/hr/out/enforcement.jsonl")"
same "host-run q13: and the measurement is kept" 17179869184 "$(jq '.usage["memory.peak"]' "$work/hr/out/scope-measure.json")"
# rehearse-q13.sh (Q31) judging a finished rehearsal. Its own run takes about 2 h on a runner (rehearse-q13.yml), so here
# the records are written by hand: 3 schedules of 150, a failed upload in each, one of them applied.
RQ() {  # name, want exit, want line, a command that changes the records
  local rq="$work/rq"; rm -rf "$rq"; mkdir -p "$rq/host" "$rq/s3"
  jq -nc 'range(1; 4) as $r | {ev: "run", run: $r, lineage: "l\($r)", litestream: "0.5.20", generator: "g", bytes: 5, writes: 1, requests: 1},
    (range(1; 151) | (if . == 1 then 2 else 1 end) as $w | {ev: "cmd", run: $r, n: ., outcome: "published", bytes: (7 * $w), writes: $w,
      requests: $w, reservedBytes: 28, reservedWrites: 4, reservedRequests: 8}),
    ({ev: ("grant", "group"), run: $r, ticket: 1, outcome: "published"}, {ev: "audit", run: $r, outcome: "passed"}
      | . + {bytes: 0, writes: 0, requests: 0, reservedBytes: 0, reservedWrites: 0, reservedRequests: 0})' >"$rq/host/publication-trace.jsonl"
  for r in 1 2 3; do
    echo "PUT p/run$r-a/db 200 5"; echo "PUT p/run$r-a/artifacts/1 503 7"; echo "PUT p/run$r-a/artifacts/1 $((r == 2 ? 412 : 200)) 7"
    for n in $(seq 2 150); do echo "PUT p/run$r-a/artifacts/$n 200 7"; done
    mkdir -p "$rq/host/logs/run$r"
    echo "LIMITS run $r failed commands 0" >&3; echo "RUN $r measured 150 meets ${MEETS:-true}" >&3
  done >"$rq/s3/requests.log" 3>"$rq/host/publication.out"
  for r in 1 2 3; do awk -v r="run$r-" 'index($2, r) {print "D T forwarded", $1, "/u sent=" $4, "status=" $3, "received=0"}' "$rq/s3/requests.log" >"$rq/host/logs/run$r/serve.log"; done
  jq -nc '{effective: {memory: 9, cpus: 8, swap: 0}, usage: {"memory.events": {oom_kill: 0}}, named: ({a: 1, b: 2, c: 3} | map_values([{pid: ., inside: true}]))}' >"$rq/host/enforcement.jsonl"
  echo '{"bytes":9,"requests":9}' >"$rq/host/ledger-final.json"; echo '{"rc":0,"memory":9,"commit":"c","prefix":"p/"}' >"$rq/setting.json"
  (cd "$rq"; eval "$4"); set +e; bash "$LIVE/rehearse-q13.sh" --out "$rq" --judge >"$work/rq.out" 2>&1; rc=$?; set -e
  check "rehearse-q13: $1" "$2" "$rc" "$3" "$work/rq.out"
}
t=host/publication-trace.jsonl
RQ "every criterion decided and met" 0 "REHEARSED: time limits met on this machine: true" :
MEETS=false RQ "a slow machine's missed time limit, for which the host script exits 3, is reported, and is no miss" 0 "REHEARSED: time limits met on this machine: false" \
  "sed -i 's/\"rc\":0/\"rc\":3/' setting.json"
RQ "a request charged whose client went before an answer is no difference" 0 "REHEARSED: time limits met on this machine: true" \
  "echo 'D T upstream GET /u sent=0 ms=1: context canceled' >>host/logs/run1/serve.log; sed -i '1s/\"requests\":1/\"requests\":2/' $t"
RQ "the same request, charged to nobody" 3 MISS "echo 'D T upstream GET /u sent=0 ms=1: context canceled' >>host/logs/run1/serve.log"
# Each criterion with a wrong value (a file and a sed script), and the host script's exit 3, as for a missed time limit: a miss.
while read -r f edit; do RQ "$f with $edit" 3 MISS "sed -i 's/\"rc\":0/\"rc\":3/' setting.json; sed -i '$edit' $f"; done <<A
$t 9s/published/failed/
$t s/passed/failed/
$t 9s/"reservedWrites":4/"reservedWrites":0/
$t /grant/s/published/failed/
$t s/"l2"/"l1"/
$t 1s/0.5.20/0.5.21/
s3/requests.log \$aGET p/x 200 0
setting.json s/"rc":3/"rc":1/
$t 9s/"reservedBytes":28/"reservedBytes":6/
$t 9s/"reservedRequests":8/"reservedRequests":0/
$t /"group"/s/"reservedWrites":0/"reservedWrites":-1/
$t /"grant"/s/"reservedWrites":0/"reservedWrites":-1/
$t /"audit"/s/"reservedWrites":0/"reservedWrites":-1/
$t 1s/"g"/"h"/
$t 9s/published/failed/;10d
host/ledger-final.json s/9/100001/2
host/ledger-final.json s/9/8589934593/1
host/enforcement.jsonl h;s/"memory":9/"memory":8/p;x
host/enforcement.jsonl s/"cpus":8/"cpus":7/
host/enforcement.jsonl s/"swap":0/"swap":1/
host/enforcement.jsonl s/"c":[^]]*]/"c":[]/
host/enforcement.jsonl s/"oom_kill":0/"oom_kill":2/
host/enforcement.jsonl s/true/false/
host/logs/run1/serve.log s/503/200/
A
RQ "a run that stopped at its first failed upload, before any audit or renewal" 3 MISS "sed -i '/audit/d; /grant/d; s/published/failed/' $t"
RQ "one schedule without a failed upload" 20 "NOT A REHEARSAL: not every schedule recovered a failed upload, or only one kind failed" "sed -i '/run3-/s/ 503 / 200 /' s3/requests.log; sed -i s/503/200/ host/logs/run3/serve.log"
RQ "no failed upload" 20 "NOT A REHEARSAL: not every schedule recovered a failed upload, or only one kind failed" "sed -i 's/ 503 / 200 /' s3/requests.log; sed -i s/503/200/ host/logs/run?/serve.log"
RQ "failed uploads, none of them applied" 20 "NOT A REHEARSAL: not every schedule recovered a failed upload, or only one kind failed" "sed -i 's/ 412 / 200 /' s3/requests.log; sed -i s/412/200/ host/logs/run?/serve.log"
# Each observation removed, and each record absent or cut short: undecided, and the record names the criterion.
while read -r names edit; do RQ "without its record, by $edit" 20 "undecided: ${names//,/ }" "$edit"; done <<A
published sed -i 9d $t
audits sed -i /audit/d $t
renewals sed -i /grant/d $t
lineages,versions sed -i 1d $t
resource_limits sed -i d host/enforcement.jsonl
resource_limits rm host/enforcement.jsonl
resource_limits truncate -s -9 host/enforcement.jsonl
resource_limits sed -i s/,.named.*/}/ host/enforcement.jsonl
ledger rm host/ledger-final.json
ledger eval echo {} >host/ledger-final.json
time_limits sed -i 1,2d host/publication.out
time_limits rm host/publication.out
use_equals_received sed -i d host/logs/run1/serve.log host/logs/run2/serve.log host/logs/run3/serve.log
use_equals_received rm host/logs/run2/serve.log
use_equals_received rm s3/requests.log
evaluator_verdict,resource_limits rm setting.json
published,audits,use_equals_received,within_reservations,lineages,renewals,versions rm $t
published,audits,use_equals_received,within_reservations,renewals,versions truncate -s -9 $t
A
CG='.effective.memory = 9 | .usage["memory.peak"] = 9' Q13_MEMORY=9 HR "a rehearsal's own memory limit is met" 0 "runner exit: 0" 0 0 0
same "host-run q13: and both scopes have it" 2 "$(grep -c -- '-p MemoryMax=9 -p MemorySwapMax=0' "$h/scopes")"
for f in '.usage["memory.events"].oom_kill = 0' '.usage["memory.peak"] = 17000000000' '.usage["memory.peak"] += 1' \
  '.effective.memory += 1' '.effective.cpus = 7' '.effective.swap = null'; do
  CG="if \$m then $f else . end" HR "a measurement with $f refuses" 20 "REFUSED: host-run: the scope's limits do not hold" 0 0
  same "host-run q13: and the probe is not built" absent "$([[ -e "$h/calls" ]] && echo present || echo absent)"
done
CG='if $m then error("no") else . end' HR "a measurement that cannot be read refuses" 20 "REFUSED: host-run: the scope's memory limit could not be measured" 0 0
for f in '.effective.memory = null' '.effective.cpus = null' '.effective.swap = null' '.cgroup = "/system.slice/x.scope"'; do
  CG="if \$m then . else $f end" HR "a scope with $f refuses" 20 "REFUSED: host-run: the scope's effective limits are not Q13_SCOPE's" 0 0 0
  same "host-run q13: and the runner is not called" "CALL probe.sh build" "$(grep '^CALL' "$h/calls" | paste -sd'|')"
done
CG='if $m then . else error("no") end' HR "a scope that cannot be read refuses" 20 "REFUSED: host-run: the scope's limits could not be read" 0 0 0
held="the records of the scope's limits do not hold: exit"
CG='if $m then . else .usage["memory.events"].oom_kill = $n - 1 end' HR "a passing run with an OOM kill does not pass" 1 "$held 1" 0 0 0
CG='if $m then . else .usage["memory.events"].oom_kill = $n - 1 end' HR "another exit stays with an OOM kill" 21 "$held 21" 0 0 21
for p in publication.sh 'prifly-q13-probe-*' litestream; do
  CG="if \$n == 2 then .named[\"$p\"] += [{pid: 9, inside: false}] else . end" HR "a passing run with $p once outside the scope does not pass" 1 "$held 1" 0 0 0
  CG=".named[\"$p\"] = []" HR "a passing run where $p was never seen does not pass" 1 "$held 1" 0 0 0
done
WORKS='echo "error(\"no\")" >"$HOME/cg"' HR "a passing run whose last record cannot be read does not pass" 1 "$held 1" 0 0 0
WORKS='for n in 1 2 3; do mkdir -p "$HOME/ws/run$n"; for f in serve.log litestream.log litestream.yml q13.db; do echo "$n $f" >"$HOME/ws/run$n/$f"; done; done; rm "$HOME/ws/run3/litestream.log"; rm -r "$HOME/ws/run2"; echo "{\"reseeded\":\"cut off\"}" >"$HOME/ws/probe.1"; echo db >"$HOME/ws/probe.db"' \
  HR "an aborted run's exit is host-run's" 21 "runner exit: 21" 0 0 21
same "host-run q13: and each run's logs are copied, never a database" \
  "run1/litestream.log:1 litestream.log|run1/litestream.yml:1 litestream.yml|run1/serve.log:1 serve.log|run3/litestream.yml:3 litestream.yml|run3/serve.log:3 serve.log" \
  "$(cd "$work/hr/out/logs" && grep -r . | LC_ALL=C sort | paste -sd'|')"
same "host-run q13: and each probe call's output after an abort, and nothing beside them (#527)" 'probe.1:{"reseeded":"cut off"}' \
  "$(cd "$work/hr/out/probe" && grep -r . | LC_ALL=C sort | paste -sd'|')"
# A finished D4 run (#457): its trace, GRANT lines and STEP lines, each whole, beside the logs of all three runs.
v2='{"ev":"group","run":1,"members":[1,2]}|{"ev":"audit","run":1,"outcome":"passed"}'
WORKS='tr "|" "\n" <<<'"'$v2'"' >"$HOME/ws/trace.jsonl"; echo "GRANT run 1 grant 0"; echo "STEP audit 1" >&2; for n in 1 2 3; do mkdir -p "$HOME/ws/run$n"; for f in serve.log litestream.log litestream.yml; do echo "$n $f" >"$HOME/ws/run$n/$f"; done; done; echo "{\"reseeded\":\"doubt\"}" >"$HOME/ws/probe.9"; echo "{\"commands\":[{\"n\":2,\"error\":\"no\"}]}" >"$HOME/ws/probe.10"' \
  HR "a finished run that missed a limit" 3 "runner exit: 3" 0 0 3
same "host-run q13: and its groups, audits, grants and steps are in the results with nine log files" "$v2|GRANT run 1 grant 0|STEP audit 1|9" \
  "$(cat "$work/hr/out/publication-trace.jsonl" "$work/hr/out/publication.out" "$work/hr/out/publication.err" | paste -sd'|')|$(grep -r . "$work/hr/out/logs" | wc -l)"
same "host-run q13: and each probe call's output after a finished run (#527)" 'probe.10:{"commands":[{"n":2,"error":"no"}]}|probe.9:{"reseeded":"doubt"}' \
  "$(cd "$work/hr/out/probe" && grep -r . | LC_ALL=C sort | paste -sd'|')"
mv "$work/hr/bin/sudo" "$work/hr/sudo"; printf '#!/bin/sh\nexit 1\n' >"$work/hr/bin/sudo"; chmod +x "$work/hr/bin/sudo"; rm "$work/hr/out/host-run.out"
set +e; env -i PATH="$work/hr/bin:$PATH" HOME="$h" bash "$T/scripts/live/host-run.sh" --probe q13 --out "$work/hr/out" >"$work/out" 2>&1; rc=$?; set -e; mv "$work/hr/sudo" "$work/hr/bin/sudo"
check "host-run q13: a scope that does not start refuses, not the runner's exit 1" 20 "$rc" "REFUSED: host-run: the scope did not start" "$work/out"
HR "a failed probe build refuses" 20 "REFUSED: host-run: probe build exit 4" 0 4
HS; set +e; env -i PATH="$work/hr/bin:$PATH" HOME="$h" bash "$T/scripts/live/host-run.sh" --probe q13 --out "$work/hr/out" >/dev/null 2>&1; rc=$?; set -e
check "host-run q13: refuses on a host whose setup did not finish" 20 "$rc" "REFUSED: host-run: q13-setup did not finish on this host" "$work/hr/out/host-run.out"
# host-run.sh's q12 calls (#439), in the same scratch tree, with the real timed.sh and stand-ins for launcher/host.sh and
# harness.sh. The canary is the credential secrets.env holds: q12-setup must not have it, and q12 must.
cp "$LIVE/timed.sh" "$T/scripts/live/"; mkdir -p "$T/scripts/qualification/early/launcher"
q12rec='echo "CALL $(basename "$0") $*, token ${CLAUDE_CODE_OAUTH_TOKEN:-none}, go $(command -v go)" >>"$HOME/calls"'
printf '#!/usr/bin/env bash\n%s\nexit "$(cat "$HOME/up-rc")"\n' "$q12rec" >"$T/scripts/qualification/early/launcher/host.sh"
printf '#!/usr/bin/env bash\n%s\necho traced >"$HOME/ws/trace.jsonl"\nfor r in a1 b2; do mkdir -p "$HOME/prifly/launcher/runs/$r"; echo "rec $r" >"$HOME/prifly/launcher/runs/$r/limits.jsonl"; echo x >"$HOME/prifly/launcher/runs/$r/cred"; done\nexit "$(cat "$HOME/runner-rc")"\n' "$q12rec" >"$T/scripts/qualification/early/harness.sh"
printf '#!/usr/bin/env bash\n' >"$T/scripts/qualification/early/launcher/launcher.sh"; chmod +x "$T"/scripts/qualification/early/launcher/*.sh
HQ() {  # name, want exit, want line, probe [, host.sh exit, runner exit: a fresh host]
  if [[ $# -gt 4 ]]; then
    rm -rf "$h" "$work/hr/out"; mkdir -p "$h/prifly"; echo none 0 0 >"$h/apt-busy"; echo 0 >"$h/mf-rc"; echo "$5" >"$h/up-rc"; echo "$6" >"$h/runner-rc"
    printf 'LIVE_LAUNCHER=scripts/qualification/early/launcher/launcher.sh\nMF_WORKSPACE_ROOT=%q\nHERDR_SOCKET=/s\nOBSERVE_MS=5\nSTEP_DEADLINE_MS=1000\n' "$h/ws" >"$h/prifly/refs.env"
  fi
  [[ "$4" == *-setup ]] || HS
  set +e; env -i PATH="$work/hr/bin:$PATH" HOME="$h" bash "$T/scripts/live/host-run.sh" --probe "$4" --out "$work/hr/out" >/dev/null 2>&1; rc=$?; set -e
  check "host-run $4: $1" "$2" "$rc" "$3" "$work/hr/out/host-$([[ "$4" == *-setup ]] && echo setup || echo run).out"
}
up="CALL host.sh up, token none, go $work/hr/go/go"
for x in 0 7; do
  HQ "host.sh up passes, so the setup finishes" 0 "setup finished" q12-setup 0 "$x"
  same "host-run q12-setup: only host.sh up is called, with no credential" "$up" "$(cat "$h/calls")"
  same "host-run q12-setup: the volume, the mounts and the host's own use are recorded" "$idle" "$(paste -sd'|' "$work/hr/out/tuple/idle.txt")"
  HQ "the harness's exit $x is host-run's exit" "$x" "runner exit: $x" q12
  same "host-run q12: harness.sh alone is called, with the credential and the pinned Go" \
    "$up|CALL harness.sh --manifest $work/hr/out/manifest.json --launcher $T/scripts/qualification/early/launcher/launcher.sh --herdr-socket /s --work $h/ws --observe-ms 5 --step-deadline-ms 1000, token claude-4e1, go $work/hr/go/go" \
    "$(paste -sd'|' "$h/calls")"
  same "host-run q12: each attempt's limit records are copied, and nothing else of its run directory" "a1.jsonl:rec a1|b2.jsonl:rec b2" \
    "$(cd "$work/hr/out/limits" && grep -r . | LC_ALL=C sort | paste -sd'|')"
  same "host-run q12: the harness's trace is copied" traced "$(cat "$work/hr/out/harness-trace.jsonl" 2>/dev/null)"
  same "host-run q12: and its time is recorded" number "$(jq -r '.seconds | type' "$work/hr/out/harness-time.json")"
done
HQ "a failed host.sh up refuses" 20 "REFUSED: host-run: launcher host setup exit 5" q12-setup 5 0
HQ "refuses on a host whose setup did not finish" 20 "REFUSED: host-run: q12-setup did not finish on this host" q12
same "host-run q12: and neither call reaches the harness" "$up|absent" "$(cat "$h/calls")|$([[ -e "$work/hr/out/harness-time.json" ]] && echo present || echo absent)"
same "live-probe.yml: LIVE_PROBE is the probe, executable in this tree" "scripts/qualification/early/probe.sh x" \
  "$(sed -nE 's/^  LIVE_PROBE: ([^ ]+).*/\1/p' "$WF") $([[ -x "$HERE/../../$(sed -nE 's/^  LIVE_PROBE: ([^ ]+).*/\1/p' "$WF")" ]] && echo x)"

# --- ssh-pin.sh: the host's key is minted here and pinned, never trusted on first use (#395) ---
sp="$work/sp"; mkdir -m 700 "$sp"
set +e; bash "$LIVE/ssh-pin.sh" keys --work "$sp" --run 77 --hours 3 >"$work/out" 2>&1 </dev/null; rc=$?; set -e
same "ssh-pin: keys exits 0 and prints nothing" "0 0" "$rc $(wc -c <"$work/out")"
same "ssh-pin: the host key is an ed25519 pair" "ssh-ed25519 $(cut -d' ' -f2 "$sp/host-key.pub")" "$(ssh-keygen -y -f "$sp/host-key" | cut -d' ' -f1,2)"
same "ssh-pin: the host key is not the client key" different "$([[ "$(cut -d' ' -f2 "$sp/host-key.pub")" == "$(cut -d' ' -f2 "$sp/ssh-key.pub")" ]] && echo same || echo different)"
{
  echo '#!/bin/bash'
  echo 'shutdown -h +180'
  echo 'install -d -m 700 -o ubuntu -g ubuntu /home/ubuntu/.ssh'
  echo "echo '$(cat "$sp/ssh-key.pub")' >>/home/ubuntu/.ssh/authorized_keys"
  echo 'chown ubuntu:ubuntu /home/ubuntu/.ssh/authorized_keys && chmod 600 /home/ubuntu/.ssh/authorized_keys'
  echo 'install -m 600 -o root -g root /dev/null /etc/ssh/ssh_host_ed25519_key'
  echo "cat >/etc/ssh/ssh_host_ed25519_key <<'PRIFLY_HOST_KEY'"
  cat "$sp/host-key"
  echo 'PRIFLY_HOST_KEY'
  echo "echo '$(cat "$sp/host-key.pub")' >/etc/ssh/ssh_host_ed25519_key.pub"
  echo 'chmod 644 /etc/ssh/ssh_host_ed25519_key.pub'
  echo 'systemctl try-reload-or-restart ssh.service'
} >"$work/ud-want"
same "ssh-pin: the user-data installs the client key, then the host key, then reloads ssh" "$(sha256sum <"$work/ud-want")" "$(sha256sum <"$sp/user-data.sh")"
# The heredoc as bash reads it (the delimiter quoted, so nothing in the key expands) gives back the private key.
same "ssh-pin: the user-data's heredoc is the host's private key, byte for byte" "$(sha256sum <"$sp/host-key")" \
  "$(sed -n '/^cat >\/etc\/ssh\/ssh_host_ed25519_key <</,/^PRIFLY_HOST_KEY$/p' "$sp/user-data.sh" | sed '1s|^cat >/etc/ssh/ssh_host_ed25519_key|cat|' | bash | sha256sum)"
set +e; bash "$LIVE/ssh-pin.sh" pin --work "$sp" --ip 203.0.113.7 >"$work/out" 2>&1; rc=$?; set -e
same "ssh-pin: known_hosts is the one line IP ssh-ed25519 KEY" "0 203.0.113.7 $(cut -d' ' -f1,2 "$sp/host-key.pub")" "$rc $(cat "$sp/known_hosts")"
same "ssh-pin: ssh finds that line for the host's address on port 22" "203.0.113.7 $(cut -d' ' -f1,2 "$sp/host-key.pub")" \
  "$(ssh-keygen -F 203.0.113.7 -f "$sp/known_hosts" | grep -v '^#')"
ssh -G -F "$sp/ssh-config" ubuntu@203.0.113.7 >"$work/sshg" 2>&1 || true
for l in "stricthostkeychecking true" "userknownhostsfile $sp/known_hosts" "globalknownhostsfile /dev/null" \
  "hostkeyalgorithms ssh-ed25519" "updatehostkeys false" "batchmode yes" "identitiesonly yes" "identityfile $sp/ssh-key" \
  "connecttimeout 10" "serveraliveinterval 30"; do
  check "ssh-pin: ssh resolves $l" 0 0 "$l" "$work/sshg"
done
for ip in None '' x203.0.113.7 1203.0.113.7 203.0.113 203.0.113.256 203.0.113.07 '203.0.113.7 ' 2001:db8::1 '203.0.113.7;x'; do
  rm -f "$sp/known_hosts"
  set +e; bash "$LIVE/ssh-pin.sh" pin --work "$sp" --ip "$ip" >"$work/out" 2>&1; rc=$?; set -e
  check "ssh-pin: refuses the address '$ip'" 2 "$rc" "ssh-pin.sh: '$ip' is not an IPv4 address" "$work/out"
  same "ssh-pin: writes no known_hosts for '$ip'" absent "$([[ -e "$sp/known_hosts" ]] && echo present || echo absent)"
done
mkdir -m 700 "$work/sp2"; echo "ecdsa-sha2-nistp256 AAAAE2VjZHNh prifly-host-77" >"$work/sp2/host-key.pub"
set +e; bash "$LIVE/ssh-pin.sh" pin --work "$work/sp2" --ip 203.0.113.7 >"$work/out" 2>&1; rc=$?; set -e
check "ssh-pin: a host key that is not ed25519 refuses" 2 "$rc" "ssh-pin.sh: host-key.pub is not an ed25519 key" "$work/out"
same "ssh-pin: and writes no known_hosts" absent "$([[ -e "$work/sp2/known_hosts" ]] && echo present || echo absent)"
for a in "keys --work $sp --run 77 --hours 0" "keys --work $sp --run 77" "pin --work $sp" "trust --work $sp --ip 203.0.113.7"; do
  set +e; read -ra args <<<"$a"; bash "$LIVE/ssh-pin.sh" "${args[@]}" >"$work/out" 2>&1 </dev/null; rc=$?; set -e
  check "ssh-pin: usage refuses '$a'" 2 "$rc" "usage: ssh-pin.sh keys --work DIR --run RUN --hours H | pin --work DIR --ip IP" "$work/out"
done
# run-live.sh: every ssh call reads only that configuration, the address is pinned before the first one, and
# no trust-on-first-use option remains in scripts/live/.
same "run-live: no accept-new or StrictHostKeyChecking=no, off or false in scripts/live (this file aside)" 0 \
  "$(for f in "$LIVE"/*.sh; do [[ "$f" == */test-live.sh ]] || cat "$f"; done | grep -ciE 'accept-new|stricthostkeychecking[= ]*(no|off|false)' || true)"
same "run-live: the ssh options are the pinned configuration alone" 1 "$(grep -cxF 'S=(-F "$WORK/ssh-config")' "$LIVE/run-live.sh")"
# Each ssh command word (not in a comment) and the two words after it: every call must be exactly
# ssh "${S[@]}" "ubuntu@$ip", so no option can follow the configuration, and there are 8.
same "run-live: every ssh call is ssh \"\${S[@]}\" \"ubuntu@\$ip\" and nothing more before the command" '8 "${S[@]}" "ubuntu@$ip"' \
  "$(grep -v '^ *#' "$LIVE/run-live.sh" | grep -oE '(^|[^-[:alnum:]_/."])ssh( +[^ ]+){0,2}' | sed -E 's/^.*ssh +//' | sort | uniq -c | sed -E 's/^ +//')"
same "run-live: keys, then pin, then the first ssh call" "keys pin ssh" \
  "$(grep -noE 'ssh-pin\.sh" (keys|pin)|ssh "\$\{S\[@\]\}"' "$LIVE/run-live.sh" | sort -t: -k1,1n | awk -F'[: "]+' '{print ($2 ~ /ssh-pin/) ? $3 : "ssh"}' | uniq | paste -sd' ' | cut -d' ' -f1-3)"

# --- live-probe.yml: only run and teardown can mint an OIDC token; the rehearsal runs in its own job (#395) ---
# Per job (or "(workflow)" above jobs:), the lines that grant id-token or write-all, and the job each script runs in.
wfjobs() {  # pattern -> the jobs (sorted, unique) holding a line that matches it
  awk -v pat="$1" '/^ *#/ {next} /^jobs:/ {in_jobs = 1; next} in_jobs && /^  [A-Za-z0-9_-]+:/ {job = $1; sub(/:$/, "", job)}
    $0 ~ pat {print (in_jobs ? job : "(workflow)")}' "$WF" | sort -u | paste -sd' '
}
same "live-probe.yml: only run and teardown hold id-token or write-all" "run teardown" "$(wfjobs 'id-token|write-all')"
same "live-probe.yml: rehearse.sh runs in the rehearse job alone" "rehearse" "$(wfjobs 'scripts/live/rehearse\.sh')"
same "live-probe.yml: run-live.sh runs in the run job alone" "run" "$(wfjobs 'scripts/live/run-live\.sh')"
# The rehearse job's whole permissions block, so a second permission is red too.
same "live-probe.yml: the rehearse job has contents: read only" "permissions:|contents: read" \
  "$(awk '/^  rehearse:/ {j = 1; next} /^  [A-Za-z0-9_-]+:/ {j = 0} !j {next}
    /^    permissions:/ {p = 1; print; next} p && /^      / {print; next} {p = 0}' "$WF" | sed 's/^ *//' | paste -sd'|')"

# --- live-probe.yml: a paid run waits for the owner, a rehearsal for nobody (#542) ---
# Every line with an environment key, quoted or not, under its job: run's is the one with the owner as reviewer.
same "live-probe.yml: only run and teardown name an environment, live-probe and probe-reaper" \
  "run environment: live-probe|teardown environment: probe-reaper" \
  "$(awk '/^ *#/ {next} /^  [A-Za-z0-9_-]+:/ {job = $1; sub(/:$/, "", job)}
    /(^|[^A-Za-z0-9_])environment["\047]? *:/ {sub(/^ */, ""); print job, $0}' "$WF" | paste -sd'|')"
# GitHub reads a context's name in any case.
same "live-probe.yml: only run reads a secret" run "$(wfjobs '(^|[^A-Za-z])[Ss][Ee][Cc][Rr][Ee][Tt][Ss]([^A-Za-z]|$)')"
same "live-probe.yml: only run and teardown read a setting" "run teardown" "$(wfjobs '(^|[^A-Za-z])[Vv][Aa][Rr][Ss]([^A-Za-z]|$)')"

# --- live-probe.yml: both results bundles go to the owner's key and the project's (#431) ---
# In each job, the one bundle.sh call, and no line that sets either recipient again; each recipient is pinned once, in
# the workflow's own env:, and age encrypts to it (a mistyped character fails its checksum). The owner's is pinned here
# too (#542): any other valid key would encrypt as well, to somebody else.
for j in rehearse run; do
  same "live-probe.yml: the $j job encrypts to both recipients" \
    'bash scripts/live/bundle.sh --dir "$RUNNER_TEMP/bundle" --recipient "$RESULTS_AGE_RECIPIENT" \|--recipient "$PROJECT_AGE_RECIPIENT" --out "$RUNNER_TEMP/out/results.tar.age" --absent-env PROBE_CANARY | tee -a "$GITHUB_STEP_SUMMARY"' \
    "$(awk -v j="  $j:" '/^ *#/ {next} $0 == j {in_j = 1; next} /^  [^ ]/ {in_j = 0} in_j && /_AGE_RECIPIENT|bundle\.sh/' "$WF" | sed 's/^ *//' | paste -sd'|')"
done
# Every step of the job that names upload-artifact, whole but for its action's pin and comment lines: so a second path, or a
# second upload, is seen.
uploads() {  # job
  awk -v j="  $1:" 'function flush() { if (step ~ /upload-artifact/) printf "%s", step; step = "" }
    /^ *(#|$)/ {next} /^  [^ ]/ {flush(); in_j = $0 == j; next} !in_j {next} /^      - / {flush()} {step = step $0 "\n"} END {flush()}' "$WF" |
    sed 's/^ *//; s/\(upload-artifact\)@.*/\1/' | paste -sd'|'
}
for j in rehearse run; do
  same "live-probe.yml: the $j job uploads the encrypted bundle and nothing else (#444)" \
    '- name: Upload the encrypted bundle|if: always()|uses: actions/upload-artifact|with:|name: results-encrypted|path: ${{ runner.temp }}/out/results.tar.age|if-no-files-found: error|retention-days: 90' "$(uploads "$j")"
done
for k in RESULTS PROJECT; do
  pinned="$(sed -n "s/^  ${k}_AGE_RECIPIENT: //p" "$WF")"
  same "live-probe.yml: ${k}_AGE_RECIPIENT is set once" 1 "$(grep -cE "^[^#]*${k}_AGE_RECIPIENT[^A-Za-z0-9_]*:" "$WF")"
  same "live-probe.yml: and is a recipient age encrypts to" 0 "$(set +e; age -r "$pinned" -o /dev/null </dev/null >/dev/null 2>&1; echo $?)"
done
same "live-probe.yml: RESULTS_AGE_RECIPIENT is the owner's key" age1jxyszx54nkujmp2g7q5y3euscnf9p3hqtnkmjd4tv43s75evef2s9a99dx \
  "$(sed -n 's/^  RESULTS_AGE_RECIPIENT: //p' "$WF")"

# --- the three lines of probe-host deletion (#401) ---
# The host terminates itself at its run's hours (run-live.sh's launch, with ssh-pin.sh's shutdown line above);
# live-probe.yml's teardown job removes the run's hosts and rules in an environment with no reviewer; and
# probe-reaper.yml removes every aged one each hour. Each line is pinned where it is written.
RW="${RW:-$HERE/../../.github/workflows/probe-reaper.yml}"  # RW may name a scratch copy too
jobkeys() {  # file, job -> the job's own keys (four spaces in), comments dropped, one per line
  awk -v j="  $2:" '/^ *#/ {next} $0 == j {in_j = 1; next} /^  [A-Za-z0-9_-]+:/ {in_j = 0} in_j && /^    [a-z-]+:/' "$1" | sed 's/^ *//'
}
jobshape() {  # file, job -> the job's keys, then each step's keys, each as written up to its first colon, with (N) for
  # the N lines nested under it (a block's or a mapping's lines, or a plain scalar's continuation); comments and
  # blank lines dropped
  awk -v j="  $2:" '/^ *#/ || /^ *$/ {next} $0 == j {in_j = 1; next} /^  [^ ]/ {in_j = 0} !in_j {next}
    function key(t) {i = index(t, ":"); return i ? substr(t, 1, i - 1) : t}
    function flush() {if (k != "") {w = k (c ? "(" c ")" : ""); if (n) st[n] = st[n] (st[n] == "" ? "" : " ") w; else job = job (job == "" ? "" : " ") w}; k = ""; c = 0}
    {match($0, /^ */); ind = RLENGTH}
    ind == 4 {flush(); k = key(substr($0, 5)); next}
    ind == 6 && /^      - / {flush(); n++; st[n] = ""; k = key(substr($0, 9)); next}
    ind == 8 && n {flush(); k = key(substr($0, 9)); next}
    {c++}
    END {flush(); print "job: " job; for (i = 1; i <= n; i++) print "step: " st[i]}' "$1"
}
jobruns() {  # file, job -> each run: of the job as written, a block scalar's lines below it two spaces in
  awk -v j="  $2:" '/^ *#/ {next} $0 == j {in_j = 1; next} /^  [A-Za-z0-9_-]+:/ {in_j = 0} !in_j {next}
    b && /^          / {sub(/^          /, "  "); print; next} {b = 0}
    /^        run: / {sub(/^ */, ""); print; b = ($0 == "run: |")}' "$1"
}
# The rehearsal's canary (#542): made by a step before the rehearsal and the bundle, the only lines that name it. The step is
# run here twice as a runner runs it: bash -e, with GITHUB_ENV a file.
same "live-probe.yml: the rehearse job makes its canary, rehearses, then bundles, and sets it nowhere else" \
  'echo "PROBE_CANARY=$canary" >> "$GITHUB_ENV"|run: bash scripts/live/rehearse.sh --work "$RUNNER_TEMP/w" --out "$RUNNER_TEMP/bundle/run"|--recipient "$PROJECT_AGE_RECIPIENT" --out "$RUNNER_TEMP/out/results.tar.age" --absent-env PROBE_CANARY | tee -a "$GITHUB_STEP_SUMMARY"' \
  "$(awk '/^ *#/ {next} $0 == "  rehearse:" {j = 1; next} /^  [^ ]/ {j = 0} j && /PROBE_CANARY|rehearse\.sh/' "$WF" | sed 's/^ *//' | paste -sd'|')"
jobruns "$WF" rehearse | awk '/^  canary=/ {p = 1} /^run:/ {p = 0} p' >"$work/canary.sh"
for i in 1 2; do : >"$work/canary$i"; GITHUB_ENV="$work/canary$i" bash -e "$work/canary.sh" >"$work/canary$i.out" || true; done
canary="$(sed -n 's/^PROBE_CANARY=//p' "$work/canary1")"
same "the canary step sets one value, 128 random bits" 1 "$(grep -cE '^PROBE_CANARY=canary-[0-9a-f]{32}$' "$work/canary1")"
same "the canary step prints it only to mask it" "::add-mask::$canary" "$(cat "$work/canary1.out")"
same "the canary step makes another value the next time" differs "$(cmp -s "$work/canary1" "$work/canary2" && echo equal || echo differs)"
same "teardown job: the probe-reaper environment, after run, always, for the two paid probes" \
  "needs: run|if: always() && (inputs.probe == 'q12' || inputs.probe == 'q13')|environment: probe-reaper" \
  "$(jobkeys "$WF" teardown | grep -E '^(needs|if|environment):' | paste -sd'|')"
# Every key of the two deletion jobs and of each of their steps, as written up to its colon, and the number of
# lines nested under each. Every line of either job that is not blank or a comment is one of these keys or is
# counted under one, so an if:, continue-on-error or working-directory added to a job or a step is red in any
# spelling ("if", 'if', a space before the colon), and so is a line folded into a key's value or added to a block.
# A nested line changed in place is not read here; each step's env: entries are read by stepenv below.
same "teardown job: its keys and its steps' keys" \
  "job: needs if runs-on environment timeout-minutes permissions(2) steps|step: name uses with(1)|step: name env(3) run" \
  "$(jobshape "$WF" teardown | paste -sd'|')"
same "probe-reaper.yml: the reap job's keys and its steps' keys" \
  "job: runs-on environment timeout-minutes permissions(2) steps|step: name uses with(1)|step: name env(4) run(6)" \
  "$(jobshape "$RW" reap | paste -sd'|')"
# Each step's env: entries (#410), one per line, prefixed by the step's number in the job. Every step key line and
# every line under an env: key is accounted for: an entry is a plain name at ten spaces under a step key spelled
# exactly env:, and a line nested deeper than an entry is joined to it. Each of these prints "N: unread: LINE"
# instead, so none of them can hide an entry: a step key not written as a plain lower-case name and a colon (env :,
# "env":, an escape), an env key with anything after its colon (a flow mapping, an anchor, a tag), a second env: key
# in the same step, a line under a step indented less than its keys, an entry whose name is not plain, and a line
# under env: that is neither an entry nor joined to one (an entry at another indent). Lines under any other step key
# are not read.
# A wrong AWS_REGION makes teardown.sh's final "none remains" check pass with nothing found, so the deletion steps'
# region and security group must be those of the step that runs run-live.sh: it launches the host in that region and
# adds the ingress rule to that group. AWS_ROLE_ARN is the same vars name in each step, but not the same role:
# vars.AWS_ROLE_ARN resolves per environment, to the paid-host role in live-probe and to the delete-only role in
# probe-reaper, so it is pinned by name only.
stepenv() {  # file, job
  awk -v j="  $2:" '/^ *#/ || /^ *$/ {next} $0 == j {in_j = 1; next} /^  [^ ]/ {in_j = 0} !in_j {next}
    function flush() {if (e != "") print n ": " e; e = ""}
    function stepkey(t) {flush(); env = 0
      if (t !~ /^[a-z-]+:( |$)/ || (t ~ /^env:/ && t != "env:") || (t == "env:" && envs[n]++)) print n ": unread: " t
      else env = (t == "env:")}
    {match($0, /^ */); ind = RLENGTH; t = substr($0, ind + 1)}
    ind < 6 {flush(); env = 0; steps = (ind == 4 && t == "steps:"); next}
    !steps {next}
    ind == 6 && /^      - / {flush(); n++; stepkey(substr($0, 9)); next}
    ind == 8 {stepkey(t); next}
    ind < 8 {flush(); env = 0; print n ": unread: " t; next}
    env && ind == 10 && t ~ /^[A-Za-z_][A-Za-z0-9_]*:( |$)/ {flush(); e = t; next}
    env && ind > 10 && e != "" {e = e " " t; next}
    env {flush(); print n ": unread: " t}
    END {flush()}' "$1"
}
same "teardown job: its step's env: entries, as written" \
  '2: AWS_REGION: ${{ vars.AWS_REGION }}|2: AWS_ROLE_ARN: ${{ vars.AWS_ROLE_ARN }}|2: PROBE_SECURITY_GROUP: ${{ vars.PROBE_SECURITY_GROUP }}' \
  "$(stepenv "$WF" teardown | paste -sd'|')"
same "probe-reaper.yml: the reap step's env: entries, as written" \
  "2: AWS_REGION: \${{ vars.AWS_REGION }}|2: AWS_ROLE_ARN: \${{ vars.AWS_ROLE_ARN }}|2: PROBE_SECURITY_GROUP: \${{ vars.PROBE_SECURITY_GROUP }}|2: DRY_RUN: \${{ github.event_name == 'workflow_dispatch' && inputs.dry_run }}" \
  "$(stepenv "$RW" reap | paste -sd'|')"
# The run job: exactly one line of it names run-live (any spelling of the path or the key, a run: block's lines
# included; comments are skipped), and that line is in step 4, the launching step. That step's entries named
# AWS_REGION or PROBE_SECURITY_GROUP, with every unread line of that step, are the teardown step's two. Entries of the
# run job's other steps are not compared, so a copy of the two lines in another step is no stand-in.
launch_step="$(awk -v j="  run:" '/^ *#/ || /^ *$/ {next} $0 == j {in_j = 1; next} /^  [^ ]/ {in_j = 0} !in_j {next}
  /^      - / {n++} /run-live/ {print n + 0}' "$WF" | paste -sd' ')"
same "live-probe.yml: exactly one line of the run job names run-live, in step 4" 4 "$launch_step"
same "live-probe.yml: the step that runs run-live.sh takes AWS_REGION and PROBE_SECURITY_GROUP from the teardown step's vars names" \
  "$(stepenv "$WF" teardown | grep -E '^[0-9]+: (AWS_REGION|PROBE_SECURITY_GROUP):' | sed 's/^[0-9]*: //' | paste -sd'|')" \
  "$(stepenv "$WF" run | grep -E "^$launch_step: (unread: |AWS_REGION:|PROBE_SECURITY_GROUP:)" | sed 's/^[0-9]*: //' | paste -sd'|')"
same "live-probe.yml: no line under a step of the run job is unread" "" "$(stepenv "$WF" run | grep ': unread: ' | paste -sd'|')"
same "teardown job: its one run step is teardown.sh --run for this run" 'run: bash scripts/live/teardown.sh --run "$GITHUB_RUN_ID"' \
  "$(jobruns "$WF" teardown)"
same "probe-reaper.yml: the reap job names the probe-reaper environment" "environment: probe-reaper" \
  "$(jobkeys "$RW" reap | grep -E '^environment:' | paste -sd'|')"
# The on: block's own lines: a schedule of one hourly cron, and a dispatch.
same "probe-reaper.yml: on: an hourly schedule and a dispatch" "schedule:|- cron: '17 * * * *'|workflow_dispatch:" \
  "$(awk '/^ *#/ {next} /^on:/ {o = 1; next} /^[^ ]/ {o = 0} o && /^  [a-z_]+:/ {sub(/^ */, ""); print; next} o && /^    - / {sub(/^ */, ""); print}' "$RW" | paste -sd'|')"
same "probe-reaper.yml: only a dispatch can ask for a dry run" \
  "DRY_RUN: \${{ github.event_name == 'workflow_dispatch' && inputs.dry_run }}" \
  "$(grep -E '^ *DRY_RUN:' "$RW" | sed 's/^ *//' | paste -sd'|')"
# The reap job's one run step, run with a stand-in teardown.sh that prints its arguments and with only the
# environment a runner gives it here: a schedule (DRY_RUN false) reaps, a dispatch's dry run (true) only lists,
# and the step summary gets the same line.
same "probe-reaper.yml: the reap job has one run step, a block" "run: |" "$(jobruns "$RW" reap | grep -v '^  ' | paste -sd'#')"
mkdir -p "$work/rp/scripts/live"; printf 'echo "teardown.sh $*"\n' >"$work/rp/scripts/live/teardown.sh"
jobruns "$RW" reap | sed -n 's/^  //p' >"$work/rp/step.sh"
for d in schedule:false:--reap workflow_dispatch:true:"--reap --dry-run"; do
  ev="${d%%:*}" dr="${d#*:}"; dr="${dr%%:*}"
  rm -f "$work/rp/summary"
  set +e; (cd "$work/rp" && env -i PATH="$PATH" HOME="$work" GITHUB_EVENT_NAME="$ev" GITHUB_ACTIONS=true DRY_RUN="$dr" \
    GITHUB_STEP_SUMMARY="$work/rp/summary" timeout 20 bash step.sh </dev/null) >"$work/out" 2>&1; rc=$?; set -e
  same "probe-reaper.yml: a $ev run (DRY_RUN=$dr) runs teardown.sh ${d##*:}" "0 teardown.sh ${d##*:}|teardown.sh ${d##*:}" \
    "$rc $(paste -sd'|' "$work/out")|$(cat "$work/rp/summary" 2>/dev/null)"
done
# The launch array's shutdown behaviour and user-data (whose shutdown line ssh-pin.sh's cases pin above); that
# the shutdown-behaviour option appears nowhere else outside comments; and that the array is assigned once and
# expanded only as "${launch[@]}", twice (the dry run and the launch), so neither a launch+= nor a substitution
# at expansion such as ${launch[@]/terminate/stop} is green.
same "run-live: the host is launched to terminate, not stop, when it shuts itself down, with ssh-pin.sh's user-data" \
  "launch: --instance-initiated-shutdown-behavior terminate|launch: --user-data \"file://\$WORK/user-data.sh\"|file: --instance-initiated-shutdown-behavior terminate|2 array: \${launch[@]}|1 array: launch=" \
  "$({ awk '/^ *#/ {next} /^launch=\(/ {l = 1} l {print} l && /\)$/ {l = 0}' "$LIVE/run-live.sh" |
        grep -oE -- '--(instance-initiated-shutdown-behavior|user-data) +[^ ]+' | sed 's/^/launch: /'
      grep -v '^ *#' "$LIVE/run-live.sh" | grep -oE -- '--instance-initiated-shutdown-behavior( +[^ ]+)?' | sed 's/^/file: /'
      grep -v '^ *#' "$LIVE/run-live.sh" | grep -oE '\$\{[^}]*launch[^}]*\}|(^|[^[:alnum:]_{])launch(\[[^]]*\])?\+?=' |
        sed -E 's/^[^$l]*//; s/^/array: /' | LC_ALL=C sort | uniq -c | sed -E 's/^ +//'
    } | paste -sd'|')"

# --- teardown.sh, through an aws shim ---
# The shim keeps EC2's state in $AWS_DB: it answers the two describe calls with the filters teardown.sh and
# reap.sh's input use (a tag value ending in * matches by prefix, as EC2's filters do), applies
# terminate-instances (an id named ID=STATE in $AWS_STUCK is left in STATE, any other goes to terminated), stop-instances and
# revoke-security-group-ingress, and logs every call that is not a describe or a wait to $AWS_LOG.
# A curl shim answers oidc.sh.
mkdir -p "$work/tbin"
printf '#!/usr/bin/env bash\necho %s\n' "'{\"value\":\"oidc-test-token\"}'" >"$work/tbin/curl"
cat >"$work/tbin/aws" <<'A'
#!/usr/bin/env bash
set -euo pipefail
[[ "${1:-}" == ec2 ]] || { echo "aws shim: unexpected $*" >&2; exit 9; }
op="$2"; shift 2
tagv="" tagkey="" states="" group="" query="" ids=() rules=() gid=""
while (($#)); do
  case "$1" in
    --filters) shift; while (($#)) && [[ "$1" == Name=* ]]; do
        case "$1" in
          Name=tag:prifly-probe,Values=*) tagv="${1#*Values=}" ;;
          Name=tag-key,Values=prifly-probe) tagkey=1 ;;
          Name=instance-state-name,Values=*) states="${1#*Values=}" ;;
          Name=group-id,Values=*) group="${1#*Values=}" ;;
          *) echo "aws shim: unexpected filter $1" >&2; exit 9 ;;
        esac; shift; done; continue ;;
    --query) query="$2"; shift ;;
    --output) shift ;;
    --instance-ids) shift; while (($#)) && [[ "$1" != --* ]]; do ids+=("$1"); shift; done; continue ;;
    --security-group-rule-ids) shift; while (($#)) && [[ "$1" != --* ]]; do rules+=("$1"); shift; done; continue ;;
    --group-id) gid="$2"; shift ;;
    instance-terminated) ;;
    *) echo "aws shim: unexpected argument $1" >&2; exit 9 ;;
  esac
  shift
done
sel='[.instances[] | . as $i
  | select($tagkey == "" or ([(.Tags // [])[] | .Key] | index("prifly-probe")))
  | select($tagv == "" or ([(.Tags // [])[] | select(.Key == "prifly-probe") | .Value][0] // null | . != null and
      (if ($tagv | endswith("*")) then startswith($tagv[:-1]) else . == $tagv end)))
  | select($states == "" or (.State.Name as $s | $states | split(",") | index($s)))]'
case "$op" in
  describe-instances)
    case "$query" in
      'Reservations[].Instances[].InstanceId') jq -r --arg tagv "$tagv" --arg tagkey "$tagkey" --arg states "$states" "$sel | map(.InstanceId) | join(\"\\t\")" "$AWS_DB" ;;
      'length(Reservations[].Instances[])') jq -r --arg tagv "$tagv" --arg tagkey "$tagkey" --arg states "$states" "$sel | length" "$AWS_DB" ;;
      '') jq --arg tagv "$tagv" --arg tagkey "$tagkey" --arg states "$states" "{Reservations: [{Instances: $sel}]}" "$AWS_DB" ;;
      *) echo "aws shim: unexpected query $query" >&2; exit 9 ;;
    esac ;;
  describe-security-group-rules) jq --arg g "$group" '{SecurityGroupRules: [.rules[] | select(.GroupId == $g)]}' "$AWS_DB" ;;
  terminate-instances|stop-instances)
    echo "ec2 $op ${ids[*]}" >>"$AWS_LOG"
    jq --arg op "$op" --arg ids "${ids[*]}" --arg stuck "${AWS_STUCK:-}" '($ids | split(" ")) as $ids
      | ($stuck | split(" ") | map(split("=") | {(.[0]): .[1]}) | add // {}) as $st
      | .instances |= map(if (.InstanceId | IN($ids[])) then .State.Name = (if $op == "stop-instances" then "stopped"
          else ($st[.InstanceId] // "terminated") end) else . end)' "$AWS_DB" >"$AWS_DB.new"
    mv "$AWS_DB.new" "$AWS_DB" ;;
  revoke-security-group-ingress)
    echo "ec2 $op $gid ${rules[*]}" >>"$AWS_LOG"
    jq --arg g "$gid" --arg r "${rules[*]}" '($r | split(" ")) as $r | .rules |= map(select((.GroupId == $g and (.SecurityGroupRuleId | IN($r[]))) | not))' \
      "$AWS_DB" >"$AWS_DB.new"
    mv "$AWS_DB.new" "$AWS_DB" ;;
  wait) ;;
  *) echo "aws shim: unexpected ec2 $op" >&2; exit 9 ;;
esac
A
chmod +x "$work/tbin/curl" "$work/tbin/aws"
tnow="$(date +%s)"
ti() {  # id, state, tag value ("-" none), launched seconds ago
  jq -nc --arg id "$1" --arg s "$2" --arg v "$3" --arg t "$(iso $((tnow - $4)))" \
    '{InstanceId: $id, LaunchTime: $t, State: {Name: $s}, Tags: (if $v == "-" then [{Key: "Name", Value: "x"}] else [{Key: "prifly-probe", Value: $v}] end)}'
}
tr_() {  # id, group, egress, description ("-" none)
  jq -nc --arg id "$1" --arg g "$2" --argjson e "$3" --arg d "$4" '{SecurityGroupRuleId: $id, GroupId: $g, IsEgress: $e} + (if $d == "-" then {} else {Description: $d} end)'
}
T() {  # name, want exit, want whole line, want mutating calls (| joined), want instances left not terminated, args...
  : >"$work/aws.log"
  set +e; env PATH="$work/tbin:$PATH" AWS_DB="$work/aws.json" AWS_LOG="$work/aws.log" AWS_REGION=eu-west-1 \
    AWS_ROLE_ARN=arn:aws:iam::1:role/probe-reaper PROBE_SECURITY_GROUP=sg-probe GITHUB_RUN_ID=5150 \
    ACTIONS_ID_TOKEN_REQUEST_URL='https://token.invalid/?x=1' ACTIONS_ID_TOKEN_REQUEST_TOKEN=t \
    bash "$LIVE/teardown.sh" "${@:6}" >"$work/out" 2>&1; local rc=$?; set -e
  check "teardown: $1" "$2" "$rc" "$3" "$work/out"
  same "teardown: $1, its calls" "$4" "$(paste -sd'|' "$work/aws.log")"
  same "teardown: $1, what is left" "$5" "$(jq -r '[.instances[] | select(.State.Name != "terminated") | "\(.InstanceId)=\(.State.Name)"] | join(" ")' "$work/aws.json")"
}
# Run 42's hosts are i-r1 (running), i-r2 (pending) and i-r3 (stopped); i-r4 is already terminated. i-n1 (run
# 420), i-n2 (run 4) and i-n3 (no probe tag) are not run 42's. Run 42's ingress rule is sgr-r1; sgr-n1 is run
# 420's, sgr-n2 an egress rule with run 42's description, and sgr-n3 run 42's description on another group.
tdb_run() {
  jq -n --argjson i "[$(ti i-r1 running 42:3 60),$(ti i-r2 pending 42:3 60),$(ti i-r3 stopped 42:3 60),$(ti i-r4 terminated 42:3 60),$(ti i-n1 running 420:3 60),$(ti i-n2 running 4:3 60),$(ti i-n3 running - 60)]" \
    --argjson r "[$(tr_ sgr-r1 sg-probe false prifly-run-42-expires-2000000000),$(tr_ sgr-n1 sg-probe false prifly-run-420-expires-2000000000),$(tr_ sgr-n2 sg-probe true prifly-run-42-expires-2000000000),$(tr_ sgr-n3 sg-other false prifly-run-42-expires-2000000000)]" \
    '{instances: $i, rules: $r}' >"$work/aws.json"
}
tdb_run
T "--run terminates exactly the run's tagged hosts and revokes exactly its rule" 0 "teardown: no instance tagged with run 42 remains" \
  "ec2 terminate-instances i-r1 i-r2 i-r3|ec2 revoke-security-group-ingress sg-probe sgr-r1" "i-n1=running i-n2=running i-n3=running" --run 42
same "teardown: --run leaves every other rule" "sgr-n1 sgr-n2 sgr-n3" "$(jq -r '[.rules[].SecurityGroupRuleId] | join(" ")' "$work/aws.json")"
# A host left in any state but terminated fails the run: one row for each state the final check counts.
for left in pending running shutting-down stopping stopped; do
  tdb_run
  AWS_STUCK="i-r2=$left" T "--run exits 1 when a host is left $left" 1 "teardown: 1 instance(s) tagged with run 42 are not terminated" \
    "ec2 terminate-instances i-r1 i-r2 i-r3|ec2 revoke-security-group-ingress sg-probe sgr-r1" "i-r2=$left i-n1=running i-n2=running i-n3=running" --run 42
done
tdb_run
AWS_STUCK="i-r1=running i-r3=stopped" T "--run counts every host left" 1 "teardown: 2 instance(s) tagged with run 42 are not terminated" \
  "ec2 terminate-instances i-r1 i-r2 i-r3|ec2 revoke-security-group-ingress sg-probe sgr-r1" "i-r1=running i-r3=stopped i-n1=running i-n2=running i-n3=running" --run 42
T "--run with nothing left to remove calls nothing" 0 "teardown: no instance tagged with run 43 remains" "" "i-r1=running i-r3=stopped i-n1=running i-n2=running i-n3=running" --run 43
# The reaper: i-a1 is past its hours, i-a2 ten minutes short of them, i-a3 tagged unreadably, i-a4 stopped and
# past, i-a5 past but already shutting down, i-a6 untagged and old. sgr-a1's expiry has passed, sgr-a2's has
# not, sgr-a3 has no description, sgr-a4 is an egress rule.
tdb_reap() {
  jq -n --argjson i "[$(ti i-a1 running 7:2 7200),$(ti i-a2 running 8:2 6600),$(ti i-a3 running x:2 60),$(ti i-a4 stopped 9:1 3601),$(ti i-a5 shutting-down 10:1 9000),$(ti i-a6 running - 99999)]" \
    --argjson r "[$(tr_ sgr-a1 sg-probe false "prifly-run-7-expires-$((tnow - 1))"),$(tr_ sgr-a2 sg-probe false "prifly-run-8-expires-$((tnow + 3600))"),$(tr_ sgr-a3 sg-probe false -),$(tr_ sgr-a4 sg-probe true -)]" \
    '{instances: $i, rules: $r}' >"$work/aws.json"
}
tdb_reap
T "--reap --dry-run removes nothing" 0 "dry run: nothing removed" "" "i-a1=running i-a2=running i-a3=running i-a4=stopped i-a5=shutting-down i-a6=running" --reap --dry-run
same "teardown: --reap --dry-run lists reap.sh's selection" "instances: 3 (i-a1 i-a3 i-a4)|ingress rules: 2 (sgr-a1 sgr-a3)" "$(grep -E '^(instances|ingress rules):' "$work/out" | paste -sd'|')"
T "--reap removes reap.sh's selection" 0 "ingress rules: 2 (sgr-a1 sgr-a3)" \
  "ec2 terminate-instances i-a1 i-a3 i-a4|ec2 revoke-security-group-ingress sg-probe sgr-a1 sgr-a3" "i-a2=running i-a5=shutting-down i-a6=running" --reap

# --- rehearse.sh: which exits of publication.sh settle the ledger (#448), with stub runners in a copied tree ---
rs="$work/rs"; mkdir -p "$rs/tree/scripts" "$rs/tree/tests"
cp -r "$HERE/../qualification" "$rs/tree/scripts/"; cp -r "$LIVE" "$rs/tree/scripts/live"; cp -r "$HERE/../../tests/qualification" "$rs/tree/tests/"; cp -r "$HERE/../../schemas" "$rs/tree/"
printf '#!/usr/bin/env bash\nexit 0\n' >"$rs/tree/scripts/qualification/early/harness.sh"
printf '#!/usr/bin/env bash\necho %s >"$6"; exit "$STUB"\n' "'{\"bytes\":40,\"requests\":60}'" >"$rs/tree/scripts/qualification/early/publication.sh"
for x in 0 1 3 2 20 21; do
  case "$x" in 0|1|3) want='{"bytes":40,"requests":60}' ;; *) want="$E" ;; esac
  set +e; STUB="$x" bash "$rs/tree/scripts/live/rehearse.sh" --work "$rs/w$x" --out "$rs/o$x" >"$work/out" 2>&1; rc=$?; set -e
  check "rehearsal: a publication.sh that exits $x" "$((x > 0))" "$rc" "publication.sh (fake probe, virtual clock): exit $x" "$work/out"
  same "rehearsal: the p12a ledger after publication.sh exits $x" "$want" "$(cat "$rs/o$x/p12a-after.json")"
done

# --- rehearse.sh: the whole free path ---
# Every client the live scripts reach AWS, R2 or a host with is a shim here that records its call and fails (#457).
mkdir "$work/rhbin"; for c in aws curl ssh; do printf '#!/usr/bin/env bash\necho "%s $*" >>%q\nexit 9\n' "$c" "$work/rh-remote" >"$work/rhbin/$c"; done; chmod +x "$work"/rhbin/*
set +e; PATH="$work/rhbin:$PATH" PROBE_CANARY=canary-rh-51c2 bash "$LIVE/rehearse.sh" --work "$work/rh" --out "$work/rho" >"$work/out" 2>&1; rc=$?; set -e
check "rehearsal: green" 0 "$rc" "publication.sh (fake probe, virtual clock): exit 0" "$work/out"
same "rehearsal: every step and exit, in order" \
  "preflight: exit 0|harness ledger pre-charge: exit 0|harness.sh (fake launcher): exit 0|harness ledger settle: exit 0|p12a ledger pre-charge: exit 0|publication.sh (fake probe, virtual clock): exit 0|p12a ledger settle: exit 0" \
  "$(paste -sd'|' "$work/out")"
same "rehearsal: no call to aws, curl or ssh" "" "$(cat "$work/rh-remote" 2>/dev/null)"
same "rehearsal: the bundled trace has published groups and passed audits in each run" "true true true" \
  "$(jq -rs '[range(1; 4) as $r | map(select(.run == $r)) | any(.ev == "group" and .outcome == "published") and any(.ev == "audit" and .outcome == "passed")] | join(" ")' "$work/rho/publication-trace.jsonl")"
same "rehearsal: harness verdict" "VERDICT: expected observations for both candidates (local trace only; not a live PASS)" "$(tail -n1 "$work/rho/harness.out")"
same "rehearsal: publication verdict" "VERDICT: trace v2: every run meets the fixed publication thresholds; feasibility evidence only, not a V12a PASS" "$(tail -n1 "$work/rho/publication.out")"
same "rehearsal: the harness ledger settled at the measured time" "$(jq -c '{seconds}' "$work/rho/harness-time.json")" "$(cat "$work/rho/harness-after.json")"
same "rehearsal: the p12a ledger settled at publication.sh's final ledger" "$(cat "$work/rh/p/ledger.json")" "$(cat "$work/rho/p12a-after.json")"
same "rehearsal: the p12a ledger is below the envelope again" 1 "$(jq '.bytes < 8589934592 and .requests < 100000 and .requests > 0 | if . then 1 else 0 end' "$work/rho/p12a-after.json")"
same "rehearsal: the canary is in the bundle directory" canary-rh-51c2 "$(cat "$work/rho/canary.txt")"
same "rehearsal: the canary is not on stdout" absent "$(grep -qF canary-rh-51c2 "$work/out" && echo present || echo absent)"

echo "failures: $fails"
((fails == 0))
