#!/usr/bin/env bash
# The free rehearsal of a paid q13 run (PRD 18.8, Q31): host-run.sh's own two calls, q13-setup and q13, on this machine and
# the real clock, with the real probe, Litestream, runner and evaluator. Replaced: R2, by the local stand-in over plain HTTP
# (tests/qualification/early_publication/s3-standin.go); the rented host, by this machine, with a lower memory limit; and
# run-live.sh (host, keys, stored ledger, SSH, teardown), which does not run. It proves nothing about R2 or the rented host.
# The stand-in answers the first and then every 20th artifact upload of each schedule with 503, every second one of them after
# storing it, so that each schedule of 150 uploads has at least eight failures and both kinds. FAIL_EVERY changes that, for the negative controls.
# It uses no secret and no paid resource. Every key in it is a fixed stand-in value. For a disposable machine only: it removes
# Docker packages that conflict with the ones host-run.sh installs, and it writes ~/prifly.
# Usage: rehearse-q13.sh --out DIR            (systemd, sudo without a password, git, jq, curl)
#        rehearse-q13.sh --out DIR --judge    judges a finished DIR again, and runs nothing
# DIR/rehearsal.json holds the commit, the replacements, and each criterion with the record that decides it.
# Exit: 0 REHEARSED (a time limit missed on this machine is reported, and is no miss of the rehearsal);
#       3 MISS (a command not published, an audit not equal, a renewal that failed, evidence the evaluator refuses,
#         limits that did not hold for the whole run, or use that accounted.sh doesn't settle);
#       20 NOT A REHEARSAL (setup refused, no recovered upload in some schedule, or, with no failure recorded, a criterion that nothing decides).
set -euo pipefail
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$HERE/../.." && pwd)"
[[ $# -ge 2 && "$1" == --out && "${*:3}" =~ ^(--judge)?$ ]] || { echo "usage: rehearse-q13.sh --out DIR [--judge]" >&2; exit 2; }
OUT="$2" P="$HOME/prifly" PREFIX="prifly-458-${GITHUB_RUN_ID:-1}/"
void() { echo "NOT A REHEARSAL: $*"; exit 20; }
rehearse() {
[[ ! -e "$P" ]] || void "$P exists: this machine is not fresh"
mkdir -p "$OUT/s3" "$OUT/ledger"; mkdir -p -m 700 "$P/tree"
git -C "$ROOT" archive --format=tar HEAD | tar -C "$P/tree" -xf -
L="$P/tree/scripts/live"
sudo apt-get -qq remove -y docker-ce docker-ce-cli containerd.io moby-engine moby-containerd >/dev/null 2>&1 || true
export Q13_MEMORY=$(($(awk '$1 == "MemTotal:" {print $2}' /proc/meminfo) / 16 * 12 * 1024))  # three quarters, in whole pages: the kernel rounds a limit down to one

go="$(bash "$L/go-toolchain.sh" --into "$OUT/go")"
(cd "$P/tree" && PATH="$go:$PATH" go build -o "$OUT/standin" tests/qualification/early_publication/s3-standin.go)
echo "${FAIL_EVERY:-20 PUT .*/artifacts/}" >"$OUT/s3/fail-every"
"$OUT/standin" "$OUT/port" "$OUT/s3" rehearsal-key rehearsal-secret rehearsal-bucket 2>"$OUT/standin.err" & standin=$!
# shellcheck disable=SC2064  # the process id is known now
trap "kill $standin 2>/dev/null || true" EXIT
for _ in $(seq 100); do [[ -s "$OUT/port" ]] && break; sleep 0.1; done

# refs.env and secrets.env, with the names run-live.sh sends
cat >"$P/refs.env" <<A
LIVE_PROBE=scripts/qualification/early/probe.sh
MF_ENGINE_SOCKET=/var/run/docker.sock
MF_WORKSPACE_ROOT=$P/ws
MF_HOST_RESERVATION_REF=p1a:rehearsal:run-${GITHUB_RUN_ID:-1}
MF_HOST_REF=rehearsal:no-host
MF_BUCKET_REF=rehearsal:no-bucket
MF_PREFIX=$PREFIX
MF_BOOTSTRAP_IDENTITY_REF=rehearsal:no-identity
MF_CODEX_MODEL=rehearsal:model-a
MF_CODEX_EFFORT=rehearsal:effort
MF_CODEX_ACCOUNT_REF=rehearsal:account-a
MF_CLAUDE_MODEL=rehearsal:model-b
MF_CLAUDE_EFFORT=rehearsal:effort
MF_CLAUDE_ACCOUNT_REF=rehearsal:account-b
MF_CRED_R2=rehearsal-none
MF_CRED_CODEX=rehearsal-none
MF_CRED_CLAUDE=rehearsal-none
MF_AUTHORIZATION_REF=https://github.com/blac9216/PriFly/issues/38#issuecomment-7605127065
A
rc=0; bash "$L/host-run.sh" --probe q13-setup --out "$OUT/host" || rc=$?
echo "host-run q13-setup: exit $rc"
((rc == 0)) || void "the host's setup refused"
echo '{"bytes":0,"requests":0}' >"$OUT/ledger/p12a.json"
bash "$L/ledger.sh" precharge-p12a --store "$OUT/ledger" --procedure "$P/tree/scripts/qualification/early/publication.json" --prior "$P/ledger.json"
(umask 077; cat >"$P/secrets.env" <<A
R2_ENDPOINT=http://127.0.0.1:$(cat "$OUT/port")
R2_BUCKET=rehearsal-bucket
R2_PREFIX=$PREFIX
R2_ACCESS_KEY_ID=rehearsal-key
R2_SECRET_ACCESS_KEY=rehearsal-secret
R2_SESSION_TOKEN=rehearsal-token
A
)
rc=0; bash "$L/host-run.sh" --probe q13 --out "$OUT/host" || rc=$?
echo "host-run q13: exit $rc"
jq -n --argjson rc "$rc" --argjson memory "$Q13_MEMORY" --arg commit "$(git -C "$ROOT" rev-parse HEAD)" --arg prefix "$PREFIX" --arg failures "$(cat "$OUT/s3/fail-every")" '$ARGS.named' >"$OUT/setting.json"
}
[[ "${3:-}" == --judge ]] || rehearse

# Each criterion: false if a record shows it broken, else null if a record it needs is absent or damaged, else true. A failed upload
# is a key whose PUT was answered 503; it was applied if a later PUT of that key met 412, and recovered if its command published.
lines() { { [[ -s "$1" ]] && jq -Rnc '[inputs | try fromjson catch null]' "$1" 2>/dev/null; } || echo '[null]'; }  # a line that isn't JSON is null
object() { jq -cs 'if length == 1 then .[0] else null end' "$1" 2>/dev/null || echo null; }
t="$OUT/host/publication-trace.jsonl"
awk -v p="$(object "$OUT/setting.json" | jq -r '.prefix // ""')" '$1 == "PUT" && $2 ~ "/artifacts/" {k = $2; sub("^" p, "", k); r = substr(k, 4, 1)
    if ($3 == 503) f[k] = r; else if (k in f) print f[k], ($3 == 412 ? "applied" : "not-applied"), $3}' "$OUT/s3/requests.log" >"$OUT/recovered.txt" || true
# The gateways' logs against the trace and what arrived, by status too, so that every temporary failure is in both. In a miss they
# can differ without a fault in the counting: an upload that failed for good is charged its whole reservation.
PIN="$(sed -n 's/^VERSION=//p' "$HERE/litestream-install.sh")"
equal=null
if cat "$OUT"/host/logs/run{1,2,3}/serve.log >"$OUT/daemons.log" 2>/dev/null && [[ -s "$OUT/daemons.log" && -s "$OUT/s3/requests.log" ]] &&
  lines "$t" | jq -e 'all(. != null)' >/dev/null; then
  "$ROOT/tests/qualification/early_publication/accounted.sh" "$t" "$OUT/daemons.log" "$OUT/s3/requests.log" >"$OUT/use.txt" && equal=true || equal=false
fi
jq -n --slurpfile t <(lines "$t") --argjson equal "$equal" --rawfile use <(cat "$OUT/use.txt" 2>/dev/null) --arg pin "$PIN" \
  --slurpfile e <(lines "$OUT/host/enforcement.jsonl") --slurpfile l <(object "$OUT/host/ledger-final.json") --slurpfile s <(object "$OUT/setting.json") \
  --rawfile o <(cat "$OUT/host/publication.out" 2>/dev/null) --rawfile rec "$OUT/recovered.txt" '
  def ev($k): [$t[0][] | select(. == null or .ev? == $k)];
  def num: if type == "number" then . else error("absent") end;
  def verdict: if any(.[]; . == false) then false elif length == 0 or any(.[]; . == null) then null else true end;
  def each($xs; f): [$xs[] | if . == null then null else (try f catch null) end];
  $s[0].memory as $mem | ($o | [scan("(?m)^LIMITS run [1-3] .*$")]) as $limits | ($rec | [scan("(?m)^([1-3]) (applied|not-applied) (?:200|412)$")]) as $rec
  | {commit: $s[0].commit, host_run_exit: $s[0].rc, versions: ([ev("run")[] | {litestream, generator}] | unique),
     replaced: [{what: "R2: the local stand-in over HTTP, failing uploads by \($s[0].failures)", unproven: "how R2 answers, how fast, how it recovers, its session keys and TLS"},
       {what: "the rented host: this machine, memory limit \($mem) bytes, its own Docker packages removed first", unproven: "save times there, and that 16 GiB holds"},
       {what: "run-live.sh (host, keys, stored ledger, SSH, teardown): not run", unproven: "those steps at this commit"}],
     only_the_paid_run: ["the qualified host and the real bucket: host/tuple and host/manifest.json have the same form"],
     recovered_uploads: ($rec | group_by(.[0]) | map({run: .[0][0], count: length})),
     use: ($use | rtrimstr("\n")),
     recovery: (([$rec[][0]] | unique | length) == 3 and ([$rec[][1]] | unique | length) == 2),
     time_limits: (if ($limits | length) == 3 then ($o | [scan("(?m)^RUN [1-3] .* meets (true|false)$")[0]] | all(. == "true")) else null end),
     criteria: {
       evaluator_verdict: ($s[0].rc | if . == null then null else IN(0, 3) end),
       published: (ev("cmd") | each(.; .outcome == "published") + [if length == 450 then true else null end] | verdict),
       audits: (each(ev("audit"); .outcome == "passed") | verdict),
       use_equals_received: $equal,
       within_reservations: (each(ev("cmd") + ev("group") + ev("audit") + (ev("grant") | map(select(. == null or .ticket)));
         (.bytes | num) <= (.reservedBytes | num) and (.writes | num) <= (.reservedWrites | num) and (.requests | num) <= (.reservedRequests | num)) | verdict),
       ledger: (each($l; (.requests | num) <= 100000 and (.bytes | num) <= 8589934592) | verdict),
       lineages: (ev("run") | map(.lineage? | strings) | if length == 3 then (unique | length) == 3 else null end),
       resource_limits: (each($e[0]; (.effective.memory | num) == ($mem | num) and (.effective.cpus | num) == 8 and (.effective.swap | num) == 0
           and (.usage["memory.events"].oom_kill | num) == 0 and all(.named[][]; .inside))
         + [try ([$e[0][].named | to_entries[]] | group_by(.key) | length == 3 and all(map(.value[]) | length > 0)) catch null] | verdict),
       renewals: (each(ev("grant") | map(select(. == null or .ticket)); .outcome == "published") | verdict),
       versions: (ev("run") | if length == 3 then each(.; .litestream == $pin) + [(map(values.generator) | unique | length) == 1] | verdict else null end)}}' >"$OUT/rehearsal.json"
jq . "$OUT/rehearsal.json"
# A failure can stop the run before the rest is recorded, so it is a miss though another criterion is undecided. Unequal use alone
# isn't: a missing record causes it too.
jq -e '.criteria | del(.use_equals_received) | all(.[]; . != false)' "$OUT/rehearsal.json" >/dev/null || { echo "MISS"; exit 3; }
jq -r '"undecided: \(.criteria + {time_limits} | [to_entries[] | select(.value == null).key] | join(" "))"' "$OUT/rehearsal.json"
jq -e '(.criteria | all(.[]; . != null)) and .time_limits != null' "$OUT/rehearsal.json" >/dev/null || void "a criterion is decided by nothing that was recorded"
jq -e '.criteria.use_equals_received' "$OUT/rehearsal.json" >/dev/null || { echo "MISS"; exit 3; }
jq -e .recovery "$OUT/rehearsal.json" >/dev/null || void "not every schedule recovered a failed upload, or only one kind failed"
echo "REHEARSED: time limits met on this machine: $(jq -r .time_limits "$OUT/rehearsal.json")"
