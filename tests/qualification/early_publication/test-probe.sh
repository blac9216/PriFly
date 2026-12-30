#!/usr/bin/env bash
# Local proof for the Q13 probe (scripts/qualification/early/probe.sh) against s3-standin.go, a local
# S3-compatible stand-in that checks SigV4: no R2, no credential, and never a Q13 PASS. Group "accept" runs
# publication.sh over the fixed procedure with the real probe, the pinned Litestream daemon and the runner's
# date and sleep on the virtual clock of test-publication.sh, and compares the trace with what the stand-in
# received. Group "refusals" calls the probe and its gateway directly. Group "group" saves groups of commands
# through the probe's group verbs. Group "fixture" runs the probe package's Go
# tests without the race detector, the only place the fixture tests run: they generate the 50 MiB P13 fixture
# several times, which takes minutes under -race, so "go test -race ./..." leaves them out. Group "image" runs the
# package's tests of the verifier image on files that Litestream writes to the stand-in. Litestream: LITESTREAM names the 0.5.20
# executable, or scripts/live/litestream-install.sh downloads the pinned release archive and checks it against
# the digest pinned there before extracting it. EARLY may name a scratch copy of
# scripts/qualification/early (mutant pass), in a tree that also holds the repository's go.mod, go.sum and
# internal/store where they are beside the original, since probe.sh binds and builds those too;
# ONLY may list the groups to run; without it all run, and a name that is no group is refused. GitHub runs them in two
# jobs, and check-ci-agreement.sh fails unless each group is named there once. Prints one ok line per case, the groups that ran, and "N failed".
# shellcheck disable=SC2016  # jq filters and shim bodies expand later
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
EARLY="${EARLY:-$HERE/../../../scripts/qualification/early}"
GROUPS_HERE="$(sed -n 's/^if group \([a-z][a-z0-9-]*\); then$/\1/p' "${BASH_SOURCE[0]}" | tr '\n' ' ')"
[[ -n "${ONLY:=$GROUPS_HERE}" && -n "${ONLY// /}" ]] || { echo "REFUSED: ONLY names no group" >&2; exit 2; }
for g in $ONLY; do
  [[ " $GROUPS_HERE" == *" $g "* ]] || { echo "REFUSED: ONLY names $g, which is no group: $GROUPS_HERE" >&2; exit 2; }
done
work="$(mktemp -d "${TMPDIR:-/tmp}/prifly-q13-probe.XXXXXX")"
export TMPDIR="$work" Q13_PROBE_STATE="$work/state"
cleanup() { "$EARLY/probe.sh" stop >/dev/null 2>&1 || true; [[ -z "${SPID:-}" ]] || kill -- "-$SPID" 2>/dev/null || true
  if ((fails)); then echo "kept $work for inspection"; else rm -rf -- "$work"; fi; }
fails=0
trap cleanup EXIT
ran=''
group() {
  [[ " $GROUPS_HERE" == *" $1 "* ]] || { echo "FAIL $1 is not written as a group of this script"; exit 1; }
  if [[ " $ONLY " == *" $1 "* ]]; then ran+=" $1"; else return 1; fi
}
ok() { if "${@:2}" >/dev/null 2>&1; then echo "ok   $1"; else echo "FAIL $1"; fails=$((fails + 1)); fi; }
no() { if "${@:2}" >/dev/null 2>&1; then echo "FAIL $1"; fails=$((fails + 1)); else echo "ok   $1"; fi; }

if [[ -z "${LITESTREAM:-}" ]]; then
  LITESTREAM="$(bash "$HERE/../../../scripts/live/litestream-install.sh" --into "$work/litestream-release")"
fi
go build -o "$work/standin" "$HERE/s3-standin.go"
"$EARLY/probe.sh" build >/dev/null 2>"$work/build.err" || { cat "$work/build.err"; exit 1; }
setsid "$work/standin" "$work/port" "$work/s3" probe-key probe-secret q13-bucket 2>"$work/standin.err" & SPID=$!
for _ in $(seq 100); do [[ -s "$work/port" ]] && break; sleep 0.1; done
export Q13_BUCKET_REF=bucket:example Q13_S3_ENDPOINT="http://127.0.0.1:$(cat "$work/port")" Q13_S3_BUCKET=q13-bucket \
  Q13_S3_KEY_ID=probe-key Q13_S3_SECRET=probe-secret Q13_LITESTREAM="$LITESTREAM"
mkdir "$work/vclock"
printf '#!/usr/bin/env bash\n%s\n' 'exec 9>>"$VCLOCK.lock"; flock 9; read -r c <"$VCLOCK"; c=$((c + 7)); echo "$c" >"$VCLOCK"; printf "%d.%03d000000\n" $((c / 1000)) $((c % 1000))' >"$work/vclock/date"
printf '#!/usr/bin/env bash\n%s\n' 'exec 9>>"$VCLOCK.lock"; flock 9; read -r c <"$VCLOCK"; s="${1/./}"; echo $((c + 10#$s)) >"$VCLOCK"' >"$work/vclock/sleep"
chmod +x "$work"/vclock/*
P="$EARLY/probe.sh"
log="$work/s3/requests.log"
# When an accept case fails, the job log is the only evidence that outlives the runner, so print what says why,
# bounded: the runner's exit and output tails, the trace's cmd count and last line, every entry that did not
# publish (ev run n kind reason), each probe error with the step it ended and that step's stdout, and the run
# daemons' and Litestream's log lines from that step's wall-clock window (their tails when no step reported an
# error), and the stand-in's stderr. The runner's stderr is stamped with UTC wall time as it is read, since the
# runner's own clock is virtual. The windows hold only on a host whose zone (/etc/localtime) is UTC, as GitHub's
# runners are: the run daemon logs in TZ=UTC0, but Litestream runs with PATH and HOME alone and logs in the host's
# zone. Every credential in this test is the fixed stand-in value probe-key / probe-secret.
stamp() { local l t; while IFS= read -r l || [[ -n $l ]]; do t=$EPOCHREALTIME; TZ=UTC0 printf '%(%Y-%m-%dT%H:%M:%S)T.%s %s\n' "${t%.*}" "${t#*.}" "$l"; done; }
logs() {  # FROM TO: each run log's lines stamped FROM to TO (UTC, to the millisecond), at most 40 a log; no FROM: last 10
  local f
  for f in "$d"/work/run*/serve.log "$d"/work/run*/litestream.log; do
    [[ -e $f ]] || continue
    if [[ -z $1 ]]; then echo "--- ${f#"$d/"}, last 10 lines"; tail -n 10 "$f" | cut -c1-400; continue; fi
    echo "--- ${f#"$d/"}, lines from $1 to $2"
    awk -v a="$1" -v b="$2" '{k = substr($1, 1, 5) == "time=" ? substr($1, 6, 23) : $1 "T" substr($2, 1, 12); gsub("/", "-", k)}
      k >= a && k <= b && ++c <= 40 {print substr($0, 1, 400)} END {if (c > 40) print "... " c - 40 " more"}' "$f"
  done
}
report() {  # DIR: the accept group's directory
  local d="$1" t="$1/work/trace.jsonl" w=0 from to k line
  echo "--- accept failure report"
  echo "publication.sh exit: $(cat "$d/rc" 2>/dev/null || echo none)"
  echo "--- publication.sh stdout, last 10 lines"; tail -n 10 "$d/out" 2>/dev/null | cut -c1-400
  echo "--- publication.sh stderr, last 10 lines"; tail -n 10 "$d/err" 2>/dev/null | cut -c1-400
  [[ -e $t ]] && echo "--- trace: $(grep -c '"ev":"cmd"' "$t") cmd lines; last line:" && tail -n 1 "$t" | cut -c1-2000 || echo "--- no trace"
  echo "--- trace entries not published (ev run n kind reason), first 40"
  jq -r 'select(has("outcome") and .outcome != "published") | "\(.ev) \(.run) \(.n // "-") \(.kind // "renewal") \(.reason)"' "$t" 2>/dev/null |
    awk 'NR <= 40 {print} END {if (NR > 40) print "... " NR - 40 " more"}'
  # Each stderr line that is not a STEP line, with the STEP line before it: the k-th STEP is the k-th probe call,
  # whose stdout publication.sh keeps as work/probe.k. The first three such errors get their logs' window.
  while IFS='|' read -r from to k line; do
    ((++w <= 3)) || { echo "... more probe errors follow in stderr"; break; }
    echo "--- probe error $w: $line"
    [[ -z $k ]] || { echo "--- its step's stdout (work/probe.$k), last 3 lines"; tail -n 3 "$d/work/probe.$k" 2>/dev/null | cut -c1-400; }
    logs "$from" "$to"
  done < <(awk '{t = substr($1, 1, 23); sub(/^[^ ]* /, "")} /^STEP / {s = t; k++; st = $0; next}
    {print s "|" t "|" k "|" substr(st, 1, 200) " -> " substr($0, 1, 300)}' "$d/err" 2>/dev/null)
  ((w)) || logs ""
  echo "--- standin.err, last 10 lines"; tail -n 10 "$work/standin.err" | cut -c1-400
  echo "--- end of accept failure report"
}

if group accept; then
  before=$fails
  d="$work/accept"; mkdir -p "$d"; echo 1789000000000 >"$d/clock"; echo '{"bytes":0,"requests":0}' >"$d/ledger.json"
  # Storage that fails briefly at every kind of request, in every schedule: the first and then every 40th of its kind.
  kinds=('PUT .*/artifacts/' 'GET .*/artifacts/' 'PUT .*/coordination.json' 'GET .*/coordination.json' 'PUT .*/0000/' 'GET [^?]*/0000/[0-9a-f-]*[.]ltx( |$)')  # the last: verify's own reads, not Litestream's
  if [[ -n "${FAIL_EVERY:-}" ]]; then echo "$FAIL_EVERY"; else printf '40 %s\n' "${kinds[@]}"; fi >"$work/s3/fail-every"
  set +e
  timeout -k 5 1500 env TZ=UTC0 PATH="$work/vclock:$PATH" VCLOCK="$d/clock" bash "$EARLY/publication.sh" --manifest "$HERE/manifest.json" \
    --probe "$P" --ledger "$d/ledger.json" --work "$d/work" 2>&1 >"$d/out" | stamp >"$d/err"; echo "${PIPESTATUS[0]}" >"$d/rc"
  set -e
  rm -f "$work/s3/fail-every"
  t="$d/work/trace.jsonl"
  for r in 1 2 3; do for k in "${kinds[@]}"; do  # twice: once not applied and once applied
    ok "schedule $r: storage failed at a request like $k, at least twice" test "$(grep -cE " forwarded $k.* ?status=503 " "$d/work/run$r/serve.log")" -ge 2
  done; done
  no "no failed read made verify discard its image" grep -q '"reseeded":"[^"]' "$d"/work/probe.*
  ok "the runner's trace with the probe is accepted (exit 0)" grep -qx 0 "$d/rc"
  ok "the verdict is feasibility evidence, never a V12a PASS" grep -qxF "VERDICT: trace v2: every run meets the fixed publication thresholds; feasibility evidence only, not a V12a PASS" "$d/out"
  ok "at least 6 audits in each run, every one equal" jq -se 'map(select(.ev == "audit")) | group_by(.run) | length == 3 and all(length >= 6 and all(.[]; .outcome == "passed"))' "$t"
  ok "every command of all three runs published, the burst in groups" jq -se 'map(select(.ev == "cmd")) as $c | ($c | length == 450 and all(.[]; .outcome == "published"))
    and (map(select(.ev == "group")) | group_by(.run) | all(map(.members | length) | max > 2))' "$t"
  ok "the trace binds the probe wrapper's SHA-256" jq -se --arg s "$(sha256sum "$P" | cut -c1-64)" '.[0].probeSha256 == $s' "$t"
  ok "three fresh lineages and prefixes from one generator at 48-52 MiB" jq -se 'map(select(.ev == "run")) | length == 3 and (map(.lineage) | unique | length == 3)
    and (map(.prefix) | unique | length == 3) and (map(.generator) | unique | length == 1) and all(.[]; .dbBytes >= 50331648 and .dbBytes <= 54525952 and .seed == 9216)' "$t"
  # The fixture, upload, group, renewal and audit lines must account every request, every PUT and every uploaded byte
  # (accounted.sh). Plan calls report no use.
  acc() { "$HERE/accounted.sh" "$@"; }
  # A step's use counts a request that is still open when the step ends, and both logs name it only at its end. Litestream merges
  # its files every 30 s and every 5 minutes, and may hold a read of 33 MB open for seconds. So the count waits for that, 30 s at most.
  settled() {  # TRACE
    for _ in $(seq 60); do
      cat "$d"/work/run[123]/serve.log >"$work/daemons"
      ! acc "$1" "$work/daemons" "$log" >/dev/null || return 0
      sleep 0.5
    done
    return 1
  }
  ok "trace use equals what the run daemons sent, and what the stand-in received is that: requests, PUTs, uploaded bytes" settled "$t"
  acc "$t" "$work/daemons" "$log" || true  # the totals, passing or not
  { cat "$log"; echo "PUT x 200 9"; } >"$work/more"; { cat "$work/more"; echo "PUT x 200 9"; } >"$work/most"; { cat "$log"; echo "PUT x 499 9"; } >"$work/part"
  sed 1d "$log" >"$work/less"
  jq -c 'if .ev == "run" and .run == 1 then .requests += 1 | .writes += 1 | .bytes += 9 else . end' "$t" >"$work/charged"
  { cat "$work/daemons"; echo "- - upstream PUT /x sent=9 ms=1: context canceled"; } >"$work/left"
  no "a request that arrived uncharged is refused" acc "$t" "$work/daemons" "$work/more"
  no "a request that was answered and never arrived is refused" acc "$t" "$work/daemons" "$work/less"
  no "a charge that no daemon logged is refused" acc "$work/charged" "$work/daemons" "$log"
  no "a request sent without a charge is refused, though its client went" acc "$t" "$work/left" "$log"
  ok "a charged request whose client went is accepted if it never arrived" acc "$work/charged" "$work/left" "$log"
  ok "and if it arrived" acc "$work/charged" "$work/left" "$work/more"
  ok "and if it arrived in part" acc "$work/charged" "$work/left" "$work/part"
  no "but not if a second one arrived with it" acc "$work/charged" "$work/left" "$work/most"
  no "a part that arrived uncharged is refused" acc "$t" "$work/daemons" "$work/part"
  # A read of the first replica file in a step of run 1, which ends while the read is open: one more request in run 1's use. It is
  # an upload step, because Litestream still asks for listings and would use up a lane step's one request.
  python3 - "$d/work/run1" "$(jq -r 'select(.ev == "run" and .run == 1) | .prefix' "$t")" "$work/open" <<'EOF' &
import socket, sys, time, urllib.request
d, prefix, opened = sys.argv[1:]
s = socket.socket(socket.AF_UNIX); s.connect(d + "/m.sock"); step = s.makefile("rw")
def say(m): step.write(m + "\n"); step.flush(); return step.readline().split()
name = say("open upload 0 0 1")[1]
url = f"http://127.0.0.1:{open(d + '/port').read()}/q13-bucket/{prefix}0000/{1:016x}-{1:016x}.ltx"
answer = urllib.request.build_opener(urllib.request.ProxyHandler({})).open(
    urllib.request.Request(url, headers={"Authorization": f"AWS4-HMAC-SHA256 Credential={name}/"}))
assert say("close") == ["used", "0", "0", "1"]
open(opened, "w").close(); time.sleep(3); answer.read()
EOF
  for _ in $(seq 100); do [[ ! -e "$work/open" ]] || break; sleep 0.1; done
  jq -c 'if .ev == "run" and .run == 1 then .requests += 1 else . end' "$t" >"$work/one-more"; cat "$d"/work/run[123]/serve.log >"$work/daemons"
  no "a read still open when its step has ended is in no log yet" acc "$work/one-more" "$work/daemons" "$log"
  ok "and the count waits for it" settled "$work/one-more"
  no "but a count that really differs is still refused, once the wait is over" settled "$work/charged"
  ok "plan calls report no remote use" jq -se 'all(.[] | select(.ev == "plan"); .bytes == 0 and .requests == 0)' "$t"
  settings="sqlite=3.54.1 journal_mode=wal synchronous=2 foreign_keys=1"
  ok "each run daemon logged its database's settings, read back" test "$(grep -hc " database $settings\$" "$d"/work/run[123]/serve.log | tr -d '\n')" = 111
  no "no run daemon logged the key, its secret or a signature" grep -qE 'probe-key|probe-secret|Signature=' "$d"/work/run[123]/serve.log
  no "the stand-in refused no signature" grep -q ' 403 ' "$log"
  no "no DELETE or POST reached the stand-in" grep -qE '^(DELETE|POST) ' "$log"
  ok "every key and listing that reached the stand-in is under a run's prefix" awk -v p="$(jq -r '.r2.prefix' "$HERE/manifest.json")" \
    'NF != 4 || index($2, p) != 1 {exit 1} END {exit NR < 1000}' "$log"
  ok "every run renewed its grant through a published renewal" jq -se 'map(select(.ev == "grant" and .ticket)) | group_by(.run) | length == 3 and all(.[]; any(.[]; .outcome == "published"))' "$t"
  ok "each run's frontier ends at its last sequence" jq -se 'group_by(.run) | map(select(.[0].run)) | length == 3 and all((map(.casSeq // 0) | max) == (map(select(.ev == "cmd" or (.ev == "grant" and .ticket))) | length))' "$t"
  ok "the ledger file is the prior use plus every charge" jq -se --slurpfile l "$d/ledger.json" '$l[0] == {bytes: (map(.bytes // 0) | add), requests: (map(.requests // 0) | add)}' "$t"
  # P13: the database stays at or under 64 MiB through each whole run, with the JSON record bytes every command writes.
  ok "every command left its run's database at or under 64 MiB" jq -se 'map(select(.ev == "cmd")) | length == 450 and all(.[]; .dbBytes >= 50331648 and .dbBytes <= 67108864)' "$t"
  jq -sr '"measured: initial \(map(select(.ev == "run") | .dbBytes) | max) bytes, largest after a command \(map(select(.ev == "cmd") | .dbBytes) | max) bytes"' "$t"
  # The coordination record each run leaves on the stand-in (key: the run's prefix and coordination.json, stored
  # under the key's hex): PRD 23.4's field set, the two fields a qualification run cannot know recorded UNKNOWN
  # with their reasons, no predecessor, the run's replica, and the run's last published frontier.
  coordination() {
    local r p f
    for r in 1 2 3; do
      p=$(jq -r --argjson r "$r" 'select(.ev == "run" and .run == $r) | .prefix' "$t")
      f="$work/s3/objects/$(printf '%s' "${p}coordination.json" | od -An -tx1 | tr -d ' \n')"
      jq -se --slurpfile c "$f" --argjson r "$r" '
        (map(select(.run == $r and .ticket and .outcome == "published")) | max_by(.casSeq)) as $last
        | (map(select(.ev == "run" and .run == $r))[0]) as $run
        | $c[0] | (keys == ["factory", "generation", "kind", "lifecycle_state", "predecessor", "published_application_sequence", "receipt",
            "replica", "restore_position", "schema_version", "unknown"]) and .kind == "coordination_record" and .schema_version == 1
          and .factory.scope == "QUALIFICATION_RUN" and .generation == "UNKNOWN" and .lifecycle_state == "UNKNOWN"
          and (.unknown | keys) == ["generation", "lifecycle_state"] and .predecessor == null
          and .replica.lineage == $run.lineage and .replica.prefix == $run.prefix and .replica.adapter == "litestream 0.5.20"
          and .restore_position.txid == $last.casTxid and .receipt.kind == "INCREMENTAL" and .receipt.image_sha256 == $last.casImage and .published_application_sequence == 6830 + $last.casSeq' "$t" >/dev/null || return 1
    done
  }
  ok "each run's coordination record: PRD 23.4's fields, generation and lifecycle UNKNOWN with reasons, its last frontier" coordination
  ((fails == before)) || report "$d" || :  # || : so set -e and pipefail never end the script inside the report
  "$P" stop
fi

if group refusals; then
  A="300000000 64 2048"
  # A fixture of its own, so the cases below run against a live run daemon without a runner. About a second after its
  # first upload, Litestream compacts that file and takes a snapshot, usually inside the step. The allowance here holds
  # one whole-database file and the record, so those two are refused.
  "$P" fixture 7 bucket:example q13-refusals/run7/ 9216 "$work/run7" 40000000 64 2048 >"$work/f7" 2>&1
  late=$(sed -n '/ PUT .*coordination.json/q; s/.* unadmitted PUT \([^?]*\)?.*/\1/p' "$work/run7/serve.log" | head -n1)
  ok "a background upload that no longer fits the fixture step is refused before the record is written" test -n "$late"
  ok "and Litestream sends it in a later lane step" python3 - "$work/run7" "$late" <<'EOF'
import socket, sys, time
s = socket.socket(socket.AF_UNIX); s.connect(sys.argv[1] + "/m.sock"); f = s.makefile("rw")
f.write("open lane 300000000 64 2048\n"); f.flush(); assert f.readline().startswith("ok ")
sent = lambda: any(" forwarded PUT " + sys.argv[2] + "?" in l and " status=200 " in l for l in open(sys.argv[1] + "/serve.log"))
end = time.time() + 90
while not sent() and time.time() < end: time.sleep(0.2)
f.write("close\n"); f.flush(); f.readline()
sys.exit(not sent())
EOF
  ok "a direct fixture step reports its identity and use" jq -e '.lineage != "" and .writes >= 2 and .dbBytes >= 50331648' "$work/f7"
  ok "its record has the FULL receipt of the image restored from the store, at the fixture's sequence and TXID" jq -se --arg d "$(sha256sum "$work/run7/image.db" | cut -c1-64)" \
    '.[0] as $f | .[1] | .receipt as $r | $r.kind == "FULL" and $r.members == [] and $r.first_sequence == 6830 and $r.last_sequence == 6830 and .published_application_sequence == 6830
    and $r.txid == $f.txid and .restore_position.txid == $f.txid and $r.lineage == $f.lineage and $r.image_sha256 == $d and $f.image == $d' \
    "$work/f7" "$work/s3/objects/$(printf 'q13-refusals/run7/coordination.json' | od -An -tx1 | tr -d ' \n')"
  before=$(wc -l <"$log")
  no "an artifact past its byte allowance fails" "$P" artifact 7 1 attempt-result 1048576 1048575 64 2048
  # Litestream's own upload from the fixture step may still be arriving, so only a PUT of an artifact counts.
  sent="$(tail -n +"$((before + 1))" "$log" | grep '^PUT ' || :)"
  no "and sends nothing: a refused upload never reaches the store" grep -q '^PUT q13-refusals/run7/artifacts/' <<<"$sent"
  [[ $sent != *"PUT q13-refusals/run7/artifacts/"* ]] || printf 'PUTs logged since the refused upload began:\n%s\n' "$sent"
  no "an artifact past its request allowance fails" "$P" artifact 7 2 attempt-result 1048576 2000000 64 1
  no "an artifact past its write allowance fails" "$P" artifact 7 3 attempt-result 1048576 2000000 0 2048
  # Litestream's own background requests (listings, compaction) are charged to the lane, so an upload's use is exactly
  # its own and a lane step's is at least its own.
  ok "an artifact inside its allowance succeeds and reports exactly its use" sh -c "'$P' artifact 7 1 attempt-result 1048576 $A | tee '$work/a1' | jq -e '.bytes == 1048576 and .writes == 1 and .requests == 2'"
  ok "the same artifact again is accepted by reading it back: one refused write, nothing stored" sh -c "'$P' artifact 7 1 attempt-result 1048576 $A | jq -e '.writes == 1 and .requests == 2' && tail -n 9 '$log' | grep -q '^PUT q13-refusals/run7/artifacts/.* 412 '"
  no "a group out of sequence is refused" "$P" group 7 2 1 $A
  no "a command with no uploaded artifact does not commit" "$P" group 7 1 2 $A
  ok "command 2's artifact is uploaded before command 1 commits" sh -c "'$P' artifact 7 2 finding-review 65536 $A >'$work/a2'"
  ok "command 1 commits and syncs" sh -c "'$P' group 7 1 1 $A >/dev/null && '$P' sync 7 1 $A >'$work/s7'"
  tx=$(jq -r .txid "$work/s7")
  no "a publication that skips a sequence is refused" "$P" publish 7 2 "$tx" $A
  no "a verification at a TXID that is not 16 hex digits is refused" "$P" verify 7 1 "${tx:1}" $A
  ok "a verification at the synced TXID reads sequence 1 and its payload, and is published" sh -c "'$P' verify 7 1 $tx $A | jq -e '.restoredSeq == 1 and .integrity == \"ok\" and .restoreTxid == \"$tx\" and .payloads == [\"$(jq -r .payloadSha256 "$work/a1")\"]' && '$P' publish 7 1 $tx $A"
  ok "then command 2 commits with its own artifact, not command 1's" sh -c "'$P' group 7 2 2 $A >/dev/null && '$P' sync 7 2 $A >'$work/s7' &&
    '$P' verify 7 2 \$(jq -r .txid '$work/s7') $A | jq -se '.[0].payloads == [.[1].payloadSha256] and .[0].restoredSeq == 2' - '$work/a2'"
  # The one-command path's verbs are gone. Each would have opened a step, which the run daemon logs when it ends.
  steps=$(grep -c ' step [a-z]*-[0-9]* ' "$work/run7/serve.log")
  for v in "commit 7 3 0" "restore 7 1 $tx" "cas 7 3 $tx"; do
    ok "${v%% *} is refused as an unknown verb" test "$("$P" $v $A 2>&1)" = "probe: ${v%% *}: unknown verb \"${v%% *}\""
  done
  ok "and opens no step, so it can send nothing" test "$steps" -gt 0 -a "$(grep -c ' step [a-z]*-[0-9]* ' "$work/run7/serve.log")" -eq "$steps"
  no "a plan for a payload over 128 MiB is refused" "$P" plan 7 attempt-result 134217729 0 0 0
  no "a plan for an unknown kind is refused" "$P" plan 7 bogus 1 0 0 0
  no "a fixture whose bucket reference is not the operator's is refused" "$P" fixture 8 bucket:other q13-refusals/run8/ 9216 "$work/run8" $A
  no "and it created nothing" test -e "$work/run8"
  printf '#!/bin/sh\necho 0.5.20\n' >"$work/not-litestream" && chmod +x "$work/not-litestream"
  no "a fixture with another executable that reports 0.5.20 is refused" env Q13_LITESTREAM="$work/not-litestream" "$P" fixture 8 bucket:example q13-refusals/run8/ 9216 "$work/run8" $A
  no "a fixture into an existing directory is refused" "$P" fixture 9 bucket:example q13-refusals/run9/ 9216 "$work/run7" $A
  lpid=$(pgrep -f "replicate -config $work/run7/litestream.yml" | head -n1)
  ok "Litestream runs with no operator variable in its environment" sh -c "test -n '$lpid' && ! tr '\\0' '\\n' </proc/$lpid/environ | grep -q '^Q13_'"
  ok "the probe binary is built with CGO_ENABLED=0" sh -c "go version -m '$TMPDIR/prifly-q13-probe-$(sed -n 's/^SOURCES=//p' "$P")' | grep -q 'CGO_ENABLED=0'"
  # The gateway itself, with a step open on its control socket and a request a probe step would never send.
  # Litestream's background requests share the lane step, so what is pinned here is the refusal and that the
  # refused key never arrived; the charging rule is pinned in probe/gateway_test.go.
  port=$(cat "$work/run7/port")
  gw() { python3 - "$work/run7/m.sock" "$port" "$@" <<'EOF'
import socket, sys, urllib.request
s = socket.socket(socket.AF_UNIX); s.connect(sys.argv[1]); f = s.makefile("rw")
f.write("open lane 1000000 10 10\n"); f.flush(); assert f.readline().startswith("ok lane-")
req = urllib.request.Request("http://127.0.0.1:%s%s" % (sys.argv[2], sys.argv[4]), method=sys.argv[3], data=(b"x" if sys.argv[3] in ("PUT", "POST") else None))
try: code = urllib.request.urlopen(req).status
except urllib.error.HTTPError as e: code = e.code
f.write("close\n"); f.flush(); used = f.readline().split()
sys.exit(0 if code == 403 else 1)
EOF
  }
  before=$(wc -l <"$log")
  ok "the gateway refuses an object outside the run prefix" gw GET /q13-bucket/q13-refusals/run6/x
  ok "the gateway refuses a prefix escape by dot segments" gw GET /q13-bucket/q13-refusals/run7/../run6/x
  ok "the gateway refuses another bucket" gw GET /other-bucket/q13-refusals/run7/x
  ok "the gateway refuses DELETE" gw DELETE /q13-bucket/q13-refusals/run7/coordination.json
  ok "the gateway refuses POST (multipart, batch delete)" gw POST "/q13-bucket/q13-refusals/run7/x?uploads"
  ok "the gateway refuses a PUT with a query it does not name" gw PUT "/q13-bucket/q13-refusals/run7/x?partNumber=1"
  ok "the gateway refuses a listing outside the run prefix" gw GET "/q13-bucket?list-type=2&prefix=q13-refusals/"
  no "none of the refused requests reached the store" grep -qE '(run6|other-bucket|run7/x|^DELETE|^POST)' <(tail -n +"$((before + 1))" "$log")
  python3 -c 'import socket, sys
s = socket.create_connection(("127.0.0.1", int(sys.argv[1]))); s.sendall(b"PUT /q13-bucket/cut HTTP/1.1\r\nHost: x\r\nContent-Length: 1000\r\n\r\n" + b"x" * 300)' "$(cat "$work/port")"
  ok "the stand-in logs an upload cut off halfway as that, with its declared size" timeout 5 sh -c "until grep -qx 'PUT cut 499 1000' '$log'; do sleep 0.1; done"
  # An audit of the fixture's position, beside a lane step that has no room for a request.
  audit() { python3 - "$work/run7/m.sock" "$P" audit 7 0 "$(jq -r .txid "$work/f7")" "$1" 0 0 2048 <<'EOF' >"$work/audit7"
import socket, subprocess, sys
s = socket.socket(socket.AF_UNIX); s.connect(sys.argv[1]); f = s.makefile("rw")
f.write("open lane 0 0 0\n"); f.flush(); assert f.readline().startswith("ok lane-")
rc = subprocess.run(sys.argv[2:]).returncode
f.write("close\n"); f.flush(); sys.exit(rc or f.readline().strip() != "used 0 0 0")
EOF
  }
  ok "an audit beside a lane step restores the published image" audit "$(jq -r .image "$work/f7")"
  ok "and it alone is charged" jq -e '.restoredImage == .expectedImage and .requests >= 2 and .writes == 0' "$work/audit7"
  no "an audit that is given another digest fails" audit "$(printf '%064d' 0)"
  "$P" stop
  ok "stop ends the run daemon and its Litestream" test ! -e "$work/run7/port"
  # A scratch tree holding exactly what probe.sh binds: a copy runs (control), and an edit to any part refuses.
  tree() { rm -rf "$work/tree"; mkdir -p "$work/tree/scripts/qualification" "$work/tree/internal"; cp -r "$EARLY" "$work/tree/scripts/qualification/early"
    cp -r "$EARLY/../../../internal/store" "$work/tree/internal/store"; cp "$EARLY/../../../go."{mod,sum} "$work/tree/"; }
  declared() { local rc; tree; [[ -z $1 ]] || printf '%s\n' "$2" >>"$work/tree/$1"
    set +e; "$work/tree/scripts/qualification/early/probe.sh" declare >/dev/null 2>&1; rc=$?; set -e; echo "$rc"; }
  ok "probe.sh runs an unedited copy of the sources it binds (exit 0)" test "$(declared "")" -eq 0
  ok "probe.sh refuses an edited probe source (exit 3)" test "$(declared scripts/qualification/early/probe/main.go '// changed')" -eq 3
  ok "probe.sh refuses an edited migration file (exit 3)" test "$(declared "$(cd "$EARLY/../../.." && ls internal/store/migrations/*.sql | head -n1)" '-- changed')" -eq 3
  ok "probe.sh refuses an edited record schema (exit 3)" test "$(declared internal/store/schemas/work_item.1.json ' ')" -eq 3
  ok "probe.sh refuses an edited internal/store source (exit 3)" test "$(declared internal/store/migrate.go '// changed')" -eq 3
  ok "probe.sh refuses an edited coordination record schema (exit 3)" test "$(declared scripts/qualification/early/probe/coordination/coordination_record.1.json ' ')" -eq 3
fi

if group group; then
  # Groups through the probe's own verbs, against the stand-in. From a fresh fixture the rule of at most two unfinished
  # attempts lets one group take two attempt results, never a third, so the third below must fail alone, and the
  # mix of the sizes that follow is capped at two. The schedule's own order has three in 11 commands and four in 16.
  A="300000000 64 2048" next=1 seq=0
  "$P" fixture 5 bucket:example q13-group/run5/ 9216 "$work/run5" $A >"$work/f5"
  tx=$(jq -r .txid "$work/f5") rec="$work/s3/objects/$(printf 'q13-group/run5/coordination.json' | od -An -tx1 | tr -d ' \n')"
  save() {  # MEMBERS KIND...: publish a group of these commands, of which MEMBERS commit; its outputs are $work/g.VERB
    local want=$1 ns="" sums="" base=$next k v; shift
    for k in "$@"; do
      [[ $k != renewal ]] || { ns=0 sums=none base=0; break; }
      "$P" artifact 5 "$next" "$k" 65536 $A >"$work/g.artifact" || return 1
      ns+=",$next" sums+="$(jq -r .payloadSha256 "$work/g.artifact") " next=$((next + 1))
    done
    before=$(wc -l <"$log") from=$tx
    "$P" group 5 $((seq + 1)) "${ns#,}" $A >"$work/g.group" || return 1
    seq=$((seq + want))
    "$P" sync 5 "$seq" $A >"$work/g.sync" && tx=$(jq -r .txid "$work/g.sync") || return 1
    for v in verify publish; do "$P" "$v" 5 "$seq" "$tx" $A >"$work/g.$v" || return 1; done
    jq -se --argjson w "$want" --argjson s "$seq" --arg t "$tx" --arg sums "$sums" --argjson n "$base" '.[0].commands as $c | .[1] as $v | .[2] as $p | .[3] as $r
      | ($c | map(select(.seq)) | map(.seq) == [range($s - $w + 1; $s + 1)]) and $v.payloads == ($sums | split(" ") as $x | $c | map(select(.seq) | $x[.n - $n]))
      and $p.casSeq == $s and $p.casTxid == $t and $p.casImage == $v.image and $r.receipt.image_sha256 == $v.image and ($r.receipt.members | length) == $w
      and $r.receipt.last_sequence == $r.published_application_sequence' "$work"/g.{group,verify,publish} "$rec" >/dev/null || return 1
    # Once each: one update of the record, and one read of each new level-0 file.
    tail -n +"$((before + 1))" "$log" >"$work/g.log"
    [[ $(grep -c '^PUT .*/coordination.json ' "$work/g.log") -eq 1 && $(grep -c '^GET .*/0000/[^ ]*[.]ltx ' "$work/g.log") -eq $((16#$tx - 16#$from)) ]]
  }
  mix() { local i; for ((i = 0; i < $1; i++)); do case $i in 0 | 7) echo attempt-result ;; *) printf '%s\n' package-revision finding-review target-reconciliation | sed -n "$((i % 3 + 1))p" ;; esac; done; }
  ok "a third attempt result from a fresh fixture fails alone: the other three are published together" save 3 attempt-result attempt-result attempt-result package-revision
  ok "its entry says why, with no sequence, and the command after it takes the next one" jq -e '.commands | map(.seq) == [1, 2, null, 3] and (.[2].error | test("no record left"))' "$work/g.group"
  for size in 1 2 11 16; do ok "a group of $size: one sync, verification and update, every result present" save $size $(mix $size); done
  no "a command that has committed can't be in another group" "$P" group 5 $((seq + 1)) $((next - 1)) $A
  no "a group whose predecessor is not the published frontier is refused" "$P" group 5 "$seq" 0 $A
  ok "a renewal is a group of its own" save 1 renewal
  no "nothing but the image beside the image" sh -c "ls '$work/run5' | grep '^image.db.'"
  "$P" stop
fi

if group fixture; then
  # The probe package's tests, the fixture tests included, without the race detector: P13 counts and states, the
  # golden identity and size, the schema digest, the migration ledger row, every record against its schema, commit
  # and the commit-beside-another-writer case.
  set +e; (cd "$EARLY/probe" && go test -count=1 -v -skip 'TestImage.*Litestream' .) >"$work/gotest" 2>&1; rc=$?; set -e
  ok "the probe package's tests pass" test "$rc" -eq 0
  ok "and the fixture tests ran in them" grep -qx -- '--- PASS: TestFixtureIsTheP13WorkloadAndReproducible ([0-9.]*s)' "$work/gotest"
  ((rc == 0)) || tail -n 40 "$work/gotest"
fi

if group image; then
  # V03c, V03d and V03g (#480): the image against a stock restore at 500 positions and against the writer's database,
  # and each fault in a file that Litestream wrote. Without the variables exported above these tests skip.
  set +e; (cd "$EARLY/probe" && go test -count=1 -v -run 'TestImage.*Litestream' .) >"$work/imagetest" 2>&1; rc=$?; set -e
  ok "the image tests on Litestream's files pass" test "$rc" -eq 0
  ok "the image equalled a stock restore at each position" grep -q -- '^--- PASS: TestImageEqualsAStockRestoreAtEachLitestreamPosition ' "$work/imagetest"
  ok "each fault in a file that Litestream wrote was refused" grep -q -- '^--- PASS: TestImageRefusesDamageToLitestreamFiles ' "$work/imagetest"
  ok "the whole-database file that Litestream writes after a VACUUM was refused" grep -q -- '^--- PASS: TestImageRefusesLitestreamsWholeDatabaseFile ' "$work/imagetest"
  ok "a lineage that Litestream replicates opens only on the source copy's rows" grep -q -- '^--- PASS: TestImageOpensALitestreamLineageOnlyOnTheSourceCopysRows ' "$work/imagetest"
  grep -E 'files end inside the run|positions equal' "$work/imagetest" || :
  ((rc == 0)) || tail -n 40 "$work/imagetest"
fi

if group damage; then
  # V10a: publication.sh on the fixed procedure with the real probe, behind a wrapper that damages one replica file in
  # the store just before each run's second audit (damage.go; FILE:HOW for each run). To shorten a run, the wrapper also moves the
  # virtual clock 90 s at a group's plan call, while the grant lasts, so that a group takes about 6 commands. Litestream compacts
  # only while a lane step is open, so a sync is held open (hold.py): a run's first until the whole database is compacted once,
  # which may otherwise replace a damaged snapshot, and for a compacted file the first after the first audit, until there is one. A run without damage loses its first group instead.
  go build -o "$work/damage" "$HERE/damage.go"
  cat >"$work/damaging" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
d="$DAMAGE_DIR"; IFS=, read -ra how <<<"none,$DAMAGE"
case "$1 ${how[${2:-0}]:-none}" in
  "group none") exit 1 ;;
  "plan none" | "declare "*) ;;
  "plan "*) exec 9>>"$VCLOCK.lock"; flock 9; c=$(cat "$VCLOCK"); [[ $3 != group ]] || ((c + 120000 > $(cat "$d/opened") + 600000)) || echo $((c + 90000)) >"$VCLOCK"
    [[ $3 == group ]] || echo "$c" >"$d/opened"
    exec 9>&- ;;
  "sync "*:*) w=first l="$d/work/run$2/l.sock"; [[ ! -e $d/audit$2 ]] || w=${how[$2]%%:*}
    found=("$DAMAGE_BIN" "$DAMAGE_STORE" "$(cat "$d/prefix$2")" ffffffffffffffff "$w" find)
    "${found[@]}" >&2 2>/dev/null || { mv "$l" "$l.real"; python3 "$d/../hold.py" "$l" "$l.real" "${found[@]}" & until [[ -S $l ]]; do command -p sleep 0.1; done
      rc=0; "$DAMAGE_PROBE" "$@" || rc=$?; wait; mv "$l.real" "$l"; exit $rc; } ;;
  "fixture "*) echo "$4" >"$d/prefix$2" ;;
  "audit "*) if [[ -e $d/audit$2 ]]; then echo "$4" >"$d/txid$2"; "$DAMAGE_BIN" "$DAMAGE_STORE" "$(cat "$d/prefix$2")" "$4" ${how[$2]/:/ } >"$d/key$2"; else : >"$d/audit$2"; fi ;;
esac
exec "$DAMAGE_PROBE" "$@"
EOF
  cat >"$work/hold.py" <<'EOF'
# hold.py LISTEN REAL COMMAND...: passes one sync request on to Litestream's socket once COMMAND succeeds, or after 80 s
import socket, subprocess, sys, time
server, real, end = socket.socket(socket.AF_UNIX), socket.socket(socket.AF_UNIX), time.time() + 80
server.bind(sys.argv[1]); server.listen(); client = server.accept()[0]
while subprocess.run(sys.argv[3:], capture_output=True).returncode and time.time() < end: time.sleep(0.3)
real.connect(sys.argv[2]); real.sendall(client.recv(65536)); real.settimeout(2)
try:
    while data := real.recv(65536): client.sendall(data)
except OSError: pass  # no more to come
EOF
  chmod +x "$work/damaging"
  damaged() {  # NAME FILE:HOW,...: one invocation
    local d="$work/$1"; mkdir -p "$d/tmp"; echo 1789000000000 >"$d/clock"; echo '{"bytes":0,"requests":0}' >"$d/ledger.json"
    set +e; timeout -k 5 1200 env PATH="$work/vclock:$PATH" VCLOCK="$d/clock" Q13_PROBE_STATE="$d/state" DAMAGE="$2" DAMAGE_DIR="$d" DAMAGE_STORE="$work/s3/objects" DAMAGE_BIN="$work/damage" DAMAGE_PROBE="$P" \
      bash "$EARLY/publication.sh" --manifest "$HERE/manifest.json" --probe "$work/damaging" --ledger "$d/ledger.json" --work "$d/work" >"$d/out" 2>"$d/err"; echo $? >"$d/rc"
    Q13_PROBE_STATE="$d/state" "$P" stop >/dev/null 2>&1; set -e
  }
  damaged damage1 snapshot:flip,snapshot:value,compacted:flip & first=$!; damaged damage2 compacted:value; wait "$first"
  ok "the runner reserves what the probe plans for an audit" test "$("$P" plan 1 audit 0 0 0 0 | jq -r .planRequests)" = "$(sed -nE 's/^AID=.* AR=([0-9]+) .*/\1/p' "$EARLY/publication.sh")"
  for c in damage1:1:snapshot:flip damage1:2:snapshot:value damage1:3:compacted:flip damage2:1:compacted:value; do
    IFS=: read -r g r what how <<<"$c"; d="$work/$g" t="$work/$g/work/trace.jsonl"
    ok "$what, $how: the first audit passes, the one after the damage fails, and the trace fails" sh -c "grep -qx 1 '$d/rc' && grep -q '^REJECT AUDIT-FAILED run $r ' '$d/out' && jq -se 'map(select(.ev == \"audit\" and .run == $r).outcome) == [\"passed\", \"failed\"]' '$t'"
    ok "$what, $how: that audit is the first failure, and no update is sent after it" jq -se --argjson r "$r" 'map(select(.run == $r)) | (map(select(.ev == "audit"))[1].end) as $e
      | (map(select(.ticket)) | length > 3 and all(.[]; .casStart < $e and (.outcome == "published" or .casStart == 0 and .reason == "audit-exit1"))) and (map(select(.ev == "plan").t) | max < $e) and all(.[] | select(.ev == "cmd"); .reason | IN("", "audit-exit1", "lane-blocked"))' "$t"
    [[ $how == value ]] || continue
    ok "$what, value: the output says that the digest differs" grep -q "audit mismatch" "$d/err"
    sed "s|http://127.0.0.1:[0-9]*|$Q13_S3_ENDPOINT|; s|probe-gateway|probe-secret|" "$d/work/run$r/litestream.yml" >"$d/restore.yml"
    ok "$what, value: a stock restore succeeds and passes the integrity check" env -i PATH="$PATH" PROBE_STEP=probe-key \
      "$LITESTREAM" restore -config "$d/restore.yml" -txid "$(cat "$d/txid$r")" -integrity-check full -o "$d/restored.db" "$d/work/run$r/q13.db"
  done
fi
echo "groups that ran:$ran"
echo "$fails failed"
((fails == 0))
