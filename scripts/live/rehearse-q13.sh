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
#       20 NOT A REHEARSAL (setup refused, no recovered upload in some schedule, or a criterion that nothing recorded decides).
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
[[ -z "${SETUP_ONLY:-}" ]] || exit 0  # TRIAL ONLY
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
jq -n --argjson rc "$rc" --argjson memory "$Q13_MEMORY" --arg commit "$(git -C "$ROOT" rev-parse HEAD)" --arg prefix "$PREFIX" '$ARGS.named' >"$OUT/setting.json"
}
[[ "${3:-}" == --judge ]] || rehearse

# Each criterion: null if nothing recorded decides it, else whether it was met. A failed upload is a key whose PUT was
# answered 503; it was applied if a later PUT of that key met 412, and recovered if its command published.
t="$OUT/host/publication-trace.jsonl" o="$OUT/host/publication.out"
[[ -s "$t" && -s "$o" && -s "$OUT/s3/requests.log" ]] || void "the runner left no trace or no output, or the stand-in no log"
awk -v p="$(jq -r .prefix "$OUT/setting.json")" '$1 == "PUT" && $2 ~ "/artifacts/" {k = $2; sub("^" p, "", k); r = substr(k, 4, 1)
    if ($3 == 503) f[k] = r; else if (k in f) print f[k], ($3 == 412 ? "applied" : "not-applied"), $3}' "$OUT/s3/requests.log" >"$OUT/recovered.txt"
# The gateways' logs against the trace and what arrived, by status too, so that every temporary failure is in both.
PIN="$(sed -n 's/^VERSION=//p' "$HERE/litestream-install.sh")"
equal=null
if cat "$OUT"/host/logs/run{1,2,3}/serve.log >"$OUT/daemons.log" 2>/dev/null && [[ -s "$OUT/daemons.log" ]]; then
  "$ROOT/tests/qualification/early_publication/accounted.sh" "$t" "$OUT/daemons.log" "$OUT/s3/requests.log" >"$OUT/use.txt" && equal=true || equal=false
fi
jq -n --slurpfile t "$t" --argjson equal "$equal" --rawfile use <(cat "$OUT/use.txt" 2>/dev/null) --arg pin "$PIN" \
  --slurpfile e "$OUT/host/enforcement.jsonl" --slurpfile l "$OUT/host/ledger-final.json" --slurpfile s "$OUT/setting.json" \
  --rawfile o "$o" --rawfile rec "$OUT/recovered.txt" '
  def ev($k): [$t[] | select(.ev == $k)];
  def each($xs; f): if ($xs | length) == 0 then null else all($xs[]; f) end;
  $s[0].memory as $mem | ($o | [scan("(?m)^LIMITS run [1-3] .*$")]) as $limits | ($rec | [scan("(?m)^([1-3]) (applied|not-applied) (?:200|412)$")]) as $rec
  | {commit: $s[0].commit, host_run_exit: $s[0].rc, versions: ([$t[] | select(.ev == "run") | {litestream, generator}] | unique),
     replaced: [{what: "R2: the local stand-in over HTTP", unproven: "how R2 answers, how fast, how it recovers, its session keys and TLS"},
       {what: "the rented host: this machine, memory limit \($mem) bytes, its own Docker packages removed first", unproven: "save times there, and that 16 GiB holds"},
       {what: "run-live.sh (host, keys, stored ledger, SSH, teardown): not run", unproven: "those steps at this commit"}],
     only_the_paid_run: ["the qualified host and the real bucket: host/tuple and host/manifest.json have the same form"],
     recovered_uploads: ($rec | group_by(.[0]) | map({run: .[0][0], count: length})),
     use: ($use | rtrimstr("\n")),
     recovery: (([$rec[][0]] | unique | length) == 3 and ([$rec[][1]] | unique | length) == 2),
     time_limits: (if ($limits | length) == 3 then ($o | [scan("(?m)^RUN [1-3] .* meets (true|false)$")[0]] | all(. == "true")) else null end),
     criteria: {
       evaluator_verdict: ($s[0].rc | IN(0, 3)),
       published: (ev("cmd") | if length == 450 then all(.[]; .outcome == "published") else null end),
       audits: each(ev("audit"); .outcome == "passed"),
       use_equals_received: $equal,
       within_reservations: each(ev("cmd") + ev("group") + (ev("grant") | map(select(.ticket))); if .reservedBytes == null then false else .bytes <= .reservedBytes and .writes <= .reservedWrites and .requests <= .reservedRequests end),
       ledger: (if ($l | length) == 1 then $l[0].requests <= 100000 and $l[0].bytes <= 8589934592 else null end),
       lineages: (ev("run") | if length == 3 then ([.[].lineage] | unique | length) == 3 else null end),
       resource_limits: (if ($e | length) == 0 then null else all($e[]; .effective.memory == $mem and .effective.cpus == 8 and .effective.swap == 0 and .usage["memory.events"].oom_kill == 0)
         and ([$e[].named | to_entries[]] | group_by(.key) | length == 3 and all(map(.value[]) | length > 0 and all(.inside))) end),
       renewals: each(ev("grant") | map(select(.ticket)); .outcome == "published"),
       versions: (ev("run") | if length == 3 then all(.[]; .litestream == $pin) and ([.[].generator] | unique | length) == 1 else null end)}}' >"$OUT/rehearsal.json"
jq . "$OUT/rehearsal.json"
jq -e '(.criteria | all(.[]; . != null)) and .time_limits != null' "$OUT/rehearsal.json" >/dev/null || void "a criterion is decided by nothing that was recorded"
jq -e '.criteria | all(.[]; .)' "$OUT/rehearsal.json" >/dev/null || { echo "MISS"; exit 3; }
jq -e .recovery "$OUT/rehearsal.json" >/dev/null || void "not every schedule recovered a failed upload, or only one kind failed"
echo "REHEARSED: time limits met on this machine: $(jq -r .time_limits "$OUT/rehearsal.json")"
