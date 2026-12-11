#!/usr/bin/env bash
# Local proof for scripts/live/: the budget check, both ledgers, the harness-time bound, the reaper's
# selection, the encrypted bundle and the manifest builder, each on local files, then one whole rehearsal
# (rehearse.sh) with the fake launcher and fake probe. No AWS, Cloudflare, R2, GitHub API, harness or
# credential is used. Each case asserts an exit code and a whole output line, or an exact file.
# Needs: pinned go first on PATH, jq, age and age-keygen, python3, setsid, timeout, unprivileged user and mount
# namespaces (the fake launcher's probes; see go-checks.yml), and a reaping init (on a container whose PID 1
# does not reap orphans, run this under a subreaper, or the rehearsal's writers stay as zombies and its
# harness verdict is a rejection). LIVE may name a scratch copy of scripts/live (mutant pass).
# shellcheck disable=SC2016  # jq filters expand inside jq
set -euo pipefail
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
LIVE="${LIVE:-$HERE}" PROC="$HERE/../qualification/early/publication.json"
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
runs '[{"name": "something else", "budget": "failure"}]'
budget "an uncounted run's name is not read" q12 2 0 "ADMITTED"
runs '{"name": "live-probe q12 4h #221", "budget": "success"}'
budget "a runs file that is not an array" q12 2 20 "REFUSED: the runs file is not an array of {name, budget} strings"
runs '[{"name": "live-probe q12 4h #221"}]'
budget "a job without its budget state" q12 2 20 "REFUSED: the runs file is not an array of {name, budget} strings"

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
age-keygen -o "$work/key.txt" 2>/dev/null; R="$(age-keygen -y "$work/key.txt")"
mkdir -p "$work/b"; echo "canary-7f3a" >"$work/b/canary.txt"; echo "results" >"$work/b/run.txt"
set +e; PROBE_CANARY=canary-7f3a bash "$LIVE/bundle.sh" --dir "$work/b" --recipient "$R" --out "$work/b.age" --absent-env PROBE_CANARY >"$work/out" 2>&1; rc=$?; set -e
check "bundle: prints only the ciphertext digest" 0 "$rc" "bundle sha256: $(sha256sum "$work/b.age" | cut -d' ' -f1)" "$work/out"
same "bundle: one line of output" 1 "$(wc -l <"$work/out")"
same "bundle: the canary is not in the ciphertext" absent "$(grep -aqF canary-7f3a "$work/b.age" && echo present || echo absent)"
same "bundle: the canary is in the decrypted bundle" canary-7f3a "$(age -d -i "$work/key.txt" "$work/b.age" | tar -xOf - ./canary.txt)"
set +e; HDR=age-encryption.org/v1 bash "$LIVE/bundle.sh" --dir "$work/b" --recipient "$R" --out "$work/c.age" --absent-env HDR >"$work/out" 2>&1; rc=$?; set -e
check "bundle: a value found in the ciphertext refuses" 20 "$rc" "REFUSED: bundle: HDR's value appears in the ciphertext" "$work/out"
same "bundle: and removes the file" absent "$([[ -e "$work/c.age" ]] && echo present || echo absent)"
set +e; bash "$LIVE/bundle.sh" --dir "$work/b" --recipient "$R" --out "$work/d.age" --absent-env UNSET_CANARY_VAR >"$work/out" 2>&1; rc=$?; set -e
check "bundle: an unset canary refuses" 20 "$rc" "REFUSED: bundle: UNSET_CANARY_VAR is unset or empty" "$work/out"
set +e; bash "$LIVE/bundle.sh" --dir "$work/b" --recipient "${R}x" --out "$work/e.age" >"$work/out" 2>&1; rc=$?; set -e
check "bundle: a malformed recipient refuses" 20 "$rc" "REFUSED: bundle: the recipient is not an age1 X25519 recipient" "$work/out"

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
same "manifest: harness versions are the schema's constants" "0.154.0 2.1.268" \
  "$(jq -r '[.subscription_tuples[] | {(.harness): .harness_version}] | add | "\(.["codex-cli"]) \(.["claude-code"])"' "$work/m.json")"
same "manifest: credential refs name environment secrets" "github-environment-secret:R2_PARENT_TOKEN" "$(jq -r '.credential_refs.r2 | "\(.mechanism):\(.ref)"' "$work/m.json")"
for c in MF_HOST_RESERVATION_REF:10 MF_CRED_CLAUDE:11 MF_AUTHORIZATION_REF:12 MF_PREFIX:13 MF_CODEX_MODEL:13; do
  M "${c%%:*}="
  check "manifest: an empty ${c%%:*} holds (exit ${c#*:})" "${c#*:}" "$rc" "VERDICT: held; no probe may run until every missing input is named" "$work/out"
done
M MF_PREFIX=prifly-221-9
check "manifest: a malformed prefix is invalid, not guessed" 4 "$rc" "" "$work/out"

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

# --- rehearse.sh: the whole free path ---
set +e; PROBE_CANARY=canary-rh-51c2 bash "$LIVE/rehearse.sh" --work "$work/rh" --out "$work/rho" >"$work/out" 2>&1; rc=$?; set -e
check "rehearsal: green" 0 "$rc" "publication.sh (fake probe, virtual clock): exit 0" "$work/out"
same "rehearsal: every step and exit, in order" \
  "preflight: exit 0|harness ledger pre-charge: exit 0|harness.sh (fake launcher): exit 0|harness ledger settle: exit 0|p12a ledger pre-charge: exit 0|publication.sh (fake probe, virtual clock): exit 0|p12a ledger settle: exit 0" \
  "$(paste -sd'|' "$work/out")"
same "rehearsal: harness verdict" "VERDICT: expected observations for both candidates (local trace only; not a live PASS)" "$(tail -n1 "$work/rho/harness.out")"
same "rehearsal: publication verdict" "VERDICT: every run meets the fixed publication thresholds; feasibility evidence only, not a Q13 PASS" "$(tail -n1 "$work/rho/publication.out")"
same "rehearsal: the harness ledger settled at the measured time" "$(jq -c '{seconds}' "$work/rho/harness-time.json")" "$(cat "$work/rho/harness-after.json")"
same "rehearsal: the p12a ledger settled at publication.sh's final ledger" "$(cat "$work/rh/p/ledger.json")" "$(cat "$work/rho/p12a-after.json")"
same "rehearsal: the p12a ledger is below the envelope again" 1 "$(jq '.bytes < 8589934592 and .requests < 100000 and .requests > 0 | if . then 1 else 0 end' "$work/rho/p12a-after.json")"
same "rehearsal: the canary is in the bundle directory" canary-rh-51c2 "$(cat "$work/rho/canary.txt")"
same "rehearsal: the canary is not on stdout" absent "$(grep -qF canary-rh-51c2 "$work/out" && echo present || echo absent)"

echo "failures: $fails"
((fails == 0))
