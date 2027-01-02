#!/usr/bin/env bash
# Local proof for publication.sh with the fake probe and a placeholder manifest: no Litestream, R2, network,
# credential or real run. Every completed trace is judged by fixture.go from the same tree (the runner execs
# it), so a verdict line also proves the runner wrote fixture.go's grammar (a grammar break is exit 2). The
# fixed P13 schedule runs on a virtual clock: PATH shims for date and sleep move a counter file. Group "real"
# runs the real date and sleep over a copy whose procedure is scaled to 21 commands and a 1 s step bound, with a
# PATH "timeout" that keeps the real one's semantics and adds the 100 ms poll of uutils coreutils 0.8.0: the
# runner bounds its own steps, so that shim must never run and the measured steps must not carry its floor.
# Group "overlap" runs short schedules on the virtual clock, in which uploads and lane steps take real time beside
# each other. Group "audits" runs short schedules, most on the real clock, in which calls wait for one another. fixture.go refuses a scaled procedure (exit 2), so those traces are checked directly. Each case asserts an
# exit code and a whole output line, or a jq condition.
# EARLY may name a scratch copy of scripts/qualification/early with schemas/ three levels up (mutant pass);
# ONLY may list the groups to run (envelope needs accept); MAN and PRB override the manifest and probe.
# shellcheck disable=SC2016  # jq filters and shim bodies expand later
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
EARLY="${EARLY:-$HERE/../../../scripts/qualification/early}"
work="$(mktemp -d "${TMPDIR:-/tmp}/prifly-early-publication.XXXXXX")"
trap 'rm -rf -- "$work"' EXIT
mkdir "$work/vclock" "$work/badclock" "$work/polled" "$work/killer" "$work/slowjq"
printf '#!/usr/bin/env bash\n%s\n' 'exec 9>>"$VCLOCK.lock"; flock 9; read -r c <"$VCLOCK"; c=$((c + ${VSTEP:-7})); echo "$c" >"$VCLOCK"; printf "%d.%03d000000\n" $((c / 1000)) $((c % 1000))' >"$work/vclock/date"
printf '#!/usr/bin/env bash\n%s\n' 'exec 9>>"$VCLOCK.lock"; flock 9; read -r c <"$VCLOCK"; s="${1/./}"; echo $((c + 10#$s)) >"$VCLOCK"' >"$work/vclock/sleep"
printf '#!/bin/sh\necho 1789634570348164755\n' >"$work/badclock/date"  # date +%%s%%3N on uutils coreutils 0.8.0
printf '#!/usr/bin/env bash\n%s\n' ': >"${0%/*}/called"; command -p timeout "$@"; rc=$?; sleep 0.105; exit $rc' >"$work/polled/timeout"
# mv writes each charge to the ledger file: KILL_AT "K before" or "K after" kills the runner there, at its K-th write;
# SLOW_AT "K" holds that write up for 1 s.
printf '#!/usr/bin/env bash\n%s\n' 'n=$(($(cat "$FAKE_STATE/mv" 2>/dev/null || echo 0) + 1)); echo "$n" >"$FAKE_STATE/mv"; [[ "$SLOW_AT" != "$n" ]] || command -p sleep 1; [[ "$KILL_AT" != "$n before" ]] || { kill -KILL "$PPID"; exit; }
command -p mv "$@"; [[ "$KILL_AT" != "$n after" ]] || kill -KILL "$PPID"' >"$work/killer/mv"
# the check of a run's second verification takes 1.5 s
printf '#!/usr/bin/env bash\n%s\n%s\n' 'if [[ "$*" == *".restoredSeq == "* ]]; then echo >>"$FAKE_STATE/checks"; [[ $(wc -l <"$FAKE_STATE/checks") != 2 ]] || command -p sleep 1.5; fi' "exec '$(command -v jq)' \"\$@\"" >"$work/slowjq/jq"
chmod +x "$work/slowjq/jq" "$work"/vclock/* "$work/badclock/date" "$work/polled/timeout" "$work/killer/mv"
EB=8589934592 fails=0
PASS="VERDICT: trace v2: every run meets the fixed publication thresholds; feasibility evidence only, not a V12a PASS"
MISS="VERDICT: trace v2: a run misses a fixed publication threshold; feasibility evidence only"
group() { [[ -z "${ONLY:-}" || " $ONLY " == *" $1 "* ]]; }
runner() {  # group, ledger JSON ("" none), FAKE_MODE [, env assignments]: one runner invocation in $work/<group>, bounded by BOUND s
  local d="$work/$1" path="${SHIM:+$SHIM:}$work/vclock:$PATH"; mkdir -p "$d/state"; : >"$d/state/received"; [[ -z "$2" ]] || echo "$2" >"$d/ledger.json"
  echo 1789000000000 >"$d/clock"; [[ "${CLOCK:-}" == real ]] && path="${SHIM:+$SHIM:}$PATH"; [[ "${CLOCK:-}" == bad ]] && path="$work/badclock:$PATH"
  set +e; timeout -k 5 "${BOUND:-900}" env PATH="$path" VCLOCK="$d/clock" FAKE_STATE="$d/state" FAKE_MODE="$3" "${@:4}" bash "${RUNNER:-$EARLY}/publication.sh" \
    --manifest "${MAN:-$HERE/manifest.json}" --probe "${PRB:-$HERE/fake-probe.sh}" --ledger "$d/ledger.json" --work "$d/work" >"$d/out" 2>"$d/err"; echo $? >"$d/rc"; set -e
}
line() {  # name, group, want exit, want whole output line
  if [[ "$(cat "$work/$2/rc")" == "$3" ]] && grep -qxF -- "$4" "$work/$2/out" "$work/$2/err"; then echo "ok   $1"; else
    echo "FAIL $1: exit $(cat "$work/$2/rc") (want $3), want line: $4"; grep -E '^(REJECT|RUN|FAILURE|VERDICT|REFUSED|ABORTED|fixture)' "$work/$2/out" | head -n 8 | sed 's/^/     | /' || true; fails=$((fails + 1)); fi
}
holds() {  # name, group, jq -e condition over the slurped trace ($l: the ledger after the run, $p: its procedure)
  local p="$work/$2.tree/scripts/qualification/early/publication.json"; [[ -e $p ]] || p="$EARLY/publication.json"
  if jq -se --slurpfile p "$p" --slurpfile l "$work/$2/ledger.json" "${@:4}" "$3" "$work/$2/work/trace.jsonl" >/dev/null 2>&1; then echo "ok   $1"; else echo "FAIL $1"; fails=$((fails + 1)); fi
}
cond() { if "${@:2}" >/dev/null 2>&1; then echo "ok   $1"; else echo "FAIL $1"; fails=$((fails + 1)); fi; }  # name, command
scaled() {  # name, jq edit of the procedure: a copy of the runner's tree in $work/<name>.tree with that procedure
  local t="$work/$1.tree/scripts/qualification/early"; mkdir -p "$t" && cp -r "$EARLY/." "$t" && cp -r "$EARLY/../../../schemas" "$work/$1.tree/"
  jq "$2" "$EARLY/publication.json" >"$t/publication.json"
}
short() {  # name, jq edit, FAKE_MODE [, env assignments]: one run of a short schedule on the virtual clock
  scaled "$1" ".runs = 1 | .warmupMs = 0 | .durationMs = 30000 | .burst = {atMs: 0, count: 0} | $2"
  RUNNER="$work/$1.tree/scripts/qualification/early" runner "$1" "{\"bytes\":0,\"requests\":${PRIOR:-0}}" "${@:3}"
  line "$1: the runner writes the whole trace" "$1" 2 "fixture: procedure is not the fixed P4/P12a/P12b/P13 procedure"
  whole "$1"
}
lane='[.ticket, .commitStart, .commitEnd, .syncStart, .syncEnd, .restoreStart, .restoreEnd, .casStart, .casEnd, .ack]'
# lane: a run's groups and renewals by ticket; charged: each entry's grant (the last open at its start), clocks, reservation and use.
defs='def lane: map(select(.ticket)) | sort_by(.ticket);
  def cmds: map(select(.ev == "cmd")) | sort_by(.n);
  def charged: (map(select(.ev == "grant" and .t > 0).t)) as $g | [.[] | (if .ticket then {from: .ticket, to: ([.ticket, .commitStart, .commitEnd, .syncStart, .syncEnd, .restoreStart, .restoreEnd, .casStart, .casEnd, .ack] | max)}
      elif .ev == "cmd" and .uploadStart > 0 then {from: .uploadStart, to: .uploadEnd} elif .ev == "run" then {from: .t0, to: .t0} elif .ev == "plan" then {from: .t, to: .t} elif .ev == "audit" then {from: .t, to: .end} else empty end) as $c
    | $c + {use: [.bytes, .writes, .requests], held: [.reservedBytes // .bytes, .reservedWrites // .writes, .reservedRequests // .requests], grant: ([$g[] | select(. <= $c.from)] | length - 1)}];
  def audits: ([.[] | select(.ev == "run") | {seq: 0, T: .t0, ack: .t0, txid, image}] + [lane[] | select(.outcome == "published") | {seq: .casSeq, T: .casEnd, ack, txid, image}]) as $q
    | reduce (map(select(.ev == "audit")) | sort_by(.t))[] as $a ({c: 0, out: []}; $q[.c] as $from | ([$q[] | select(.ack <= $a.t)] | length - 1) as $i
      | .out += [$a + {at: $q[$i], due: ([$from.T + $p[0].audit.dueMs, ($q[.c + $p[0].audit.duePublications].T // infinite)] | min)}] | if $a.outcome == "passed" then .c = $i else . end) | .out;
  def total: if length == 0 then [0, 0, 0] else transpose | map(add) end;'
whole() {  # name: what holds in every trace, one run at a time
  holds "$1: each audit is due, starts after the one before it ended, and names the last position acknowledged by then" "$1" "$defs"' group_by(.run) | all(audits as $a
    | all($a[]; .t >= .due and [.seq, .txid] == [.at.seq, .at.txid] and (.outcome == "failed" or .image == .at.image)) and all(range(1; $a | length); $a[.].t >= $a[. - 1].end))'
  holds "$1: each group took exactly the commands that were ready at its ticket, in order, up to 16" "$1" "$defs"' group_by(.run) | all(cmds as $c
    | reduce (lane[] | select(.ev == "group")) as $g ({ok: true, taken: []}; .taken as $t | [$c[] | select(.upload == "verified" and .uploadEnd <= $g.ticket and (.n | IN($t[]) | not)) | .n][0:16] as $ready
      | {ok: (.ok and ($g.members == $ready or (($g.members - $ready == []) and all($c[] | select(.n | IN(($ready - $g.members)[])); .reason == "group-member")))), taken: ($t + $ready)}) | .ok)'
  holds "$1: at most two writes in flight" "$1" "$defs"' group_by(.run) | all([(cmds[] | [.uploadStart, .uploadEnd]), (lane[] | [.syncStart, .syncEnd], [.casStart, .casEnd]) | select(.[0] > 0)] as $w
    | all($w[]; .[0] as $t | [$w[] | select(.[0] <= $t and $t < .[1])] | length <= 2))'
  holds "$1: every plan call, ticket and upload starts inside a live grant, an upload or audit at least thresholds.maxMs before its end" "$1" "$defs"' group_by(.run) | all((map(select(.ev == "grant" and .t > 0))) as $g
    | all(charged[]; .from <= $g[.grant].deadline) and all(.[] | select(.ev == "audit" or .ev == "cmd" and .uploadStart > 0) | .t // .uploadStart; . as $t | [$g[] | select(.t <= $t)][-1].deadline - $t >= $p[0].thresholds.maxMs))'
  holds "$1: in each grant, settled use and open reservations stay within its maxima at every charge" "$1" "$defs"' group_by(.run) | all(charged as $e
    | all($e[]; . as $at | [$e[] | select(.grant == $at.grant and .from <= $at.from) | if .to <= $at.from then .use else .held end] | total | .[0] <= $p[0].control.bytes and .[1] <= $p[0].control.writes and .[2] <= $p[0].control.requests))'
  cond "$1: each upload, plan call and ticket was settled into the grant it was charged to" diff <(grep '^GRANT ' "$work/$1/out") \
    <(jq -rs "$defs"' group_by(.run)[] | select(.[0].run) | .[0].run as $r | charged as $e | range(map(select(.ev == "grant" and .t > 0)) | length) as $k | [$e[] | select(.grant == $k).use] | total | "GRANT run \($r) grant \($k) bytes \(.[0]) writes \(.[1]) requests \(.[2])"' "$work/$1/work/trace.jsonl")
  holds "$1: the ledger file is the prior use plus every charge" "$1" '.[0] as $h | $l[0] == {bytes: ($h.priorBytes + (map(.bytes // 0) | add)), requests: ($h.priorRequests + (map(.requests // 0) | add))}'
}
if group refusals; then
  runner no-ledger "" ""
  runner malformed-ledger '{"bytes":1}' ""
  runner bytes-at-bound '{"bytes":8589934592,"requests":0}' ""
  runner requests-at-bound '{"bytes":0,"requests":100000}' ""
  BOUND=30 CLOCK=bad runner bad-clock '{"bytes":0,"requests":0}' ""
  runner extra-key '{"bytes":0,"requests":0,"writes":0}' ""
  runner two-documents '{"bytes":0,"requests":0} {"bytes":8589934592,"requests":100000}' ""
  jq 'del(.host_reservation_ref)' "$HERE/manifest.json" >"$work/held.json" && MAN="$work/held.json" runner preflight-hold '{"bytes":0,"requests":0}' ""
  runner no-build '{"bytes":0,"requests":0}' "" GOFLAGS=-mod=bogus
  cp "$HERE/fake-probe.sh" "$work/probe.sh" && chmod -x "$work/probe.sh" && PRB="$work/probe.sh" runner not-executable '{"bytes":0,"requests":0}' ""
  LEDGER='REFUSED: --ledger must hold the prior cumulative P12a use as {"bytes":N,"requests":N}; no probe step ran'
  line "no prior P12a usage input refuses" no-ledger 20 "$LEDGER"
  line "malformed prior P12a usage refuses" malformed-ledger 20 "$LEDGER"
  line "prior P12a bytes at the envelope refuse" bytes-at-bound 20 "REFUSED: prior P12a use of 8589934592 bytes and 0 requests is at the 8589934592-byte or 100000-request envelope; no probe step ran"
  line "prior P12a requests at the envelope refuse" requests-at-bound 20 "REFUSED: prior P12a use of 0 bytes and 100000 requests is at the 8589934592-byte or 100000-request envelope; no probe step ran"
  line "ledger with another key refuses" extra-key 20 "$LEDGER"
  line "ledger of two JSON documents refuses" two-documents 20 "$LEDGER"
  line "preflight hold refuses" preflight-hold 20 "REFUSED: preflight exit 10; no probe step ran"
  line "evaluator build failure refuses" no-build 20 "REFUSED: evaluator build failed; no probe step ran"
  line "probe that is not executable refuses" not-executable 20 "REFUSED: usage: publication.sh --manifest FILE --probe EXECUTABLE --ledger FILE --work DIR; no probe step ran"
  line "clock of the wrong shape refuses" bad-clock 20 "REFUSED: clock read '1789634570348164755' is not seconds.nanoseconds, or ran backwards; no probe step ran"
  if find "$work"/{no-ledger,malformed-ledger,bytes-at-bound,requests-at-bound,bad-clock,extra-key,two-documents,preflight-hold,no-build}/state -name calls | grep -q .; then echo "FAIL refusals called the probe"; fails=$((fails + 1)); else echo "ok   refusals never called the probe"; fi
  runner backwards '{"bytes":0,"requests":0}' "" VSTEP=-5
  line "clock running backwards aborts" backwards 21 "ABORTED: clock read '1788999999.990000000' is not seconds.nanoseconds, or ran backwards; no verdict"
  runner fixture-envelope "{\"bytes\":$((EB - 268435456 + 1)),\"requests\":0}" ""  # one byte short of a maximal fixture ticket
  line "P12a stop before a fixture plan" fixture-envelope 21 "ABORTED: run 1 fixture: envelope; no verdict"
  cond "no plan call past the P12a envelope" awk '$1 == "plan" {exit 1}' "$work/fixture-envelope/state/calls"
  runner ledger-denied '{"bytes":0,"requests":0}' "ledger@1:3"
  line "ledger write failure aborts before the next send" ledger-denied 21 "ABORTED: ledger write failed; no verdict"
  cond "ledger file holds what the LEDGER line reports after a failed write" grep -qxF "LEDGER: prior 0 bytes 0 requests; after this invocation $(jq -r '"\(.bytes) bytes \(.requests)"' "$work/ledger-denied/ledger.json") requests" "$work/ledger-denied/out"
  cond "no probe call after the ledger write failed" grep -q '^publish 1 3 ' <(tail -n1 "$work/ledger-denied/state/calls")
  for f in "ledger-dir@1:3|ledger write failed" "trace@1:0|trace write failed" "term@1:3|signal" "no-lineage@1:0|run 1 fixture reported no lineage" "fixture-over@1:0|run 1 fixture: fixture-over-ticket" \
    "huge@1:fixture|run 1 fixture: plan-over-maxima" "plan-writes@0:declare|the probe declares no write-free plan use that leaves a grant two tickets: 0 bytes 1 writes 1 requests" \
    "bigplan@0:declare|the probe declares no write-free plan use that leaves a grant two tickets: 209715200 bytes 0 writes 1 requests"; do
    runner "${f%%@*}" '{"bytes":0,"requests":0}' "${f%|*}"
    line "abort: ${f%|*}" "${f%%@*}" 21 "ABORTED: ${f#*|}; no verdict"
  done
fi
if group real; then
  scaled real '.runs = 1 | .warmupMs = 300 | .durationMs = 900 | .cadenceMs = 300 | .burst = {atMs: 300, count: 17} | .stepTimeoutS = 1'
  t0=$(($(date +%s%N) / 1000000)); SHIM="$work/polled" CLOCK=real RUNNER="$work/real.tree/scripts/qualification/early" runner real '{"bytes":0,"requests":0}' "slow@1:1 hang@1:21" FAKE_GATE='p2|calls|^group 1 1 ;p3|calls|^group 1 1 '; t1=$(($(date +%s%N) / 1000000))
  line "real clock run reaches the evaluator" real 2 "fixture: procedure is not the fixed P4/P12a/P12b/P13 procedure"
  whole real
  holds "real clock: epoch-ms step clocks inside the run, in lane order" real "map(select(.ev == \"group\")) | length >= 3 and all(.[]; .ticket > 0 and ($lane | map(select(. > 0)) | . == sort and all(.[]; . >= \$t0 and . <= \$t1)))" --argjson t0 "$t0" --argjson t1 "$t1"
  holds "real clock: a lone ready command does not wait for others, though more get ready while the lane is busy with it" real "$defs"' (lane[0]) as $g | cmds as $c
    | $g.members == [1] and ([$c[] | select(.uploadEnd > $g.ticket and .uploadEnd < $g.ack)] | length > 1) and (lane[1].members | length > 1)'
  holds "real clock: nor longer than a step may take" real "$defs"' lane[0].ticket - cmds[0].uploadEnd < 1000'  # "overlap" has the exact bound, on a clock that a slow machine doesn't move
  holds "real clock: coordination updates paced 1100 ms" real "$defs"' [lane[] | select(.casStart > 0).casStart] | length >= 2 and ([range(1; length) as $i | .[$i] - .[$i - 1]] | min >= 1100)'
  holds "the step bound ends a TERM-ignoring step" real "$defs"' lane[-1] | .reason == "sync-exit137" and .syncEnd - .syncStart < 2900'
  holds "no step bound polls a finished probe: a measured step is under the 100 ms poll floor" real \
    'map(select(.ev == "group" and .outcome == "published")) | [.[] | .commitEnd - .commitStart, .syncEnd - .syncStart, .restoreEnd - .restoreStart, .casEnd - .casStart]
     | length >= 8 and min < 100'
  cond "the polling step bound on PATH is never called" test ! -e "$work/polled/called"
fi
if group overlap; then
  tight='.grant.ms = 40000 | .burst.count = 2 | .audit.duePublications = 1'  # commands 1 to 3 at 0 and 4 at 15 s, by when the grant is about to end
  busy="slow@1:1 slow@1:p2 slow@1:p3 slow@1:a1"
  # Group 1 is alone and 2 and 3 share the next, however slow the machine is, so every run makes the same ledger writes. "released" ends the waits of a killed run's calls.
  paced='p2|calls|^group 1 1 |^released$;p3|done|^p2$|^released$;1|done|^p3$|^released$;a1|calls|^group 1 2 |^released$'
  short overlap "$tight" "$busy" FAKE_GATE="$paced"
  holds "two uploads run beside a lane step" overlap "$defs"' cmds as $c | lane[0] as $g | $g.members == [1] and all($c[1, 2]; .uploadStart < $g.commitEnd and .uploadEnd > $g.commitStart)'
  holds "a lone ready command does not wait for others" overlap "$defs"' lane[0].members == [1] and lane[0].ticket - cmds[0].uploadEnd < 300'
  holds "a renewal publishes alone before the group of a command that finds its grant about to end" overlap "$defs"' lane | map(.ev) == ["group", "group", "grant", "group"] and .[-1].members == [4]'
  holds "and an audit runs beside them, across charges" overlap "$defs"' audits[0] as $a | any(lane[]; .ticket > $a.t and .ticket < $a.end)'
  export KILL_AT="" runs=0
  SHIM="$work/killer" RUNNER="$work/overlap.tree/scripts/qualification/early" runner kills '{"bytes":0,"requests":0}' "$busy" FAKE_GATE="$paced"
  writes=$(cat "$work/kills/state/mv") short=0
  for ((k = 1; k <= writes; k++)); do for side in before after; do
    { KILL_AT="$k $side" SHIM="$work/killer" RUNNER="$work/overlap.tree/scripts/qualification/early" runner "kill-$k-$side" '{"bytes":0,"requests":0}' "$busy" FAKE_GATE="$paced"
      echo released | tee -a "$work/kill-$k-$side/state/calls" >>"$work/kill-$k-$side/state/done"; } 2>/dev/null &
    ((++runs % 8)) || wait
  done; done; wait
  while pgrep -f -- "--work $work/kill" >/dev/null; do sleep 0.1; done  # the calls that a killed runner started end by themselves
  for d in "$work"/kill-*; do
    [[ $(cat "$d/rc") == 137 ]] && awk '{b += $1; r += $2} END {printf "{\"b\":%d,\"r\":%d}", b, r}' "$d/state/received" |
      jq -se '.[0].bytes >= (.[1].b // 0) and .[0].requests >= (.[1].r // 0)' "$d/ledger.json" - >/dev/null || { short=1; echo "     | ${d##*/}"; }
  done
  cond "killed before and after each of its $writes ledger writes, the runner leaves a ledger that shows no less than was sent" test "$short$((writes >= 34))" = 01
  short full '.ticket.bytes = 52494336 | .control.bytes = 2 * 52494336 + 1500000 | .burst.count = 10' "slow@1:p2 slow@1:p3 slow@1:group1 bulk@1:9" FAKE_BULK=52428800 FAKE_SLOW=2
  holds "two uploads and the lane together fill a grant to within 1% of its bytes" full "$defs"' charged as $e | any($e[]; . as $at | [$e[] | select(.grant == $at.grant and .from <= $at.from) | if .to <= $at.from then .use else .held end]
    | length > 3 and total[0] > 0.99 * (2 * 52494336 + 1500000))'
  short lone '.ticket.bytes = 52494336 | .control.bytes = 2 * 52494336 + 500000' "bulk@1:9" FAKE_BULK=52428800
  holds "a lone command whose upload lacks room gets a renewal first, then its upload and its group" lone "$defs"' cmds[1] as $c | lane | map(.ev)[0:3] == ["grant", "group", "grant"] and .[2].ack <= $c.uploadStart and .[-1].members == [2] and .[-1].outcome == "published"'
  # The second upload falls due beside the first group. A run with ample room gives the least grant that holds all four of its
  # sends beside that group and a renewal. With one byte, write or request less, one send fits and four don't: it waits until
  # the group has returned what it didn't use.
  edge='.ticket = {bytes: 52494336, writes: 8, requests: 40} | .cadenceMs = 5000 | .durationMs = 10000'
  short ample "$edge" "jump@1:1 bulk@1:9" FAKE_JUMP=6000 FAKE_BULK=52428800
  holds "an upload that falls due beside a group" ample "$defs"' lane[0] as $g | cmds[1] | .uploadStart > $g.ticket and .uploadStart < $g.ack and [.reservedBytes, .reservedWrites, .reservedRequests] == [4194304, 4, 8]'
  read -r b w r < <(jq -rs "$defs"' cmds[1].uploadStart as $t | [charged[] | select(.from < $t) | if .to <= $t then .use else .held end] | total | "\(.[0] + 4194304 + 52494336) \(.[1] + 4 + 8) \(.[2] + 8 + 1 + 40)"' "$work/ample/work/trace.jsonl")
  short exact "$edge | .control = {bytes: $b, writes: $w, requests: $r}" "jump@1:1 bulk@1:9" FAKE_JUMP=6000 FAKE_BULK=52428800
  holds "it starts there if the grant has room for exactly its four sends" exact "$defs"' lane[0] as $g | cmds[1] | .uploadStart > $g.ticket and .uploadStart < $g.ack and .outcome == "published"'
  for f in bytes writes requests; do
    short "less-$f" "$edge | .control = {bytes: $b, writes: $w, requests: $r} | .control.$f -= 1" "jump@1:1 bulk@1:9" FAKE_JUMP=6000 FAKE_BULK=52428800
    holds "and with one of $f less, room for one send but not four, it waits for the group to end" "less-$f" "$defs"' lane as $l | cmds[1] | .uploadStart > $l[0].ack and .outcome == "published"'
  done
  short expiry '.grant.ms = 40000 | .burst = {atMs: 15000, count: 3}' ""
  holds "a grant about to end at the burst: a renewal alone, then the burst's uploads and groups" expiry "$defs"' cmds as $c | lane | map(.ev)[0:3] == ["group", "grant", "group"] and .[1].ack <= $c[1].uploadStart and all(.[]; .outcome == "published")'
  short sixteen '.burst.count = 20 | .durationMs = 15000' "heavy@1:9 slow@1:0" FAKE_SLOW=4
  holds "a group that lacks room waits for a renewal, then takes every ready command up to 16" sixteen "$defs"' lane | .[0].ev == "grant" and (map(select(.members).members | length) == [16, 5]) and all(.[]; .outcome == "published")'
  PRIOR=91800 short stopped . ""  # after the fixture step P12a holds one renewal, but not an upload beside it
  holds "an upload that P12a has no room for is never sent, and its command and the lane fail" stopped "$defs"' (lane == []) and (cmds | map(.reason) == ["envelope", "lane-blocked"] and all(.[]; .upload == "none" and .requests == 0))'
  short dead-upload "$tight" "slow@1:1 die@1:p2" FAKE_SLOW=1.5 FAKE_GATE='p2|calls|^group 1 1 '
  holds "an upload killed beside a lane step keeps its whole reservation, and the group settles its own use" dead-upload "$defs"' cmds as $c | lane[0] as $g | $c[1].uploadEnd < $g.commitEnd and $c[1].uploadEnd > $g.commitStart
    and ($c[1] | .upload == "failed" and .reason == "artifact-exit137" and [.bytes, .writes, .requests] == [.reservedBytes, 4, 8] and .bytes == 4194304) and $g.outcome == "published" and $g.requests == 15 and $g.reservedRequests == 40'
  holds "after it no group forms and no upload starts" dead-upload "$defs"' (lane | length == 1) and (cmds[3] | .upload == "none" and .reason == "lane-blocked")'
  short dead-lane "$tight" "die@1:1 slow@1:p2"
  holds "a lane step killed beside an upload keeps its whole reservation, and the upload settles its own use" dead-lane "$defs"' cmds as $c | lane[0] as $g | $c[1].uploadEnd > ($g | .commitStart)
    and ($g | .outcome == "failed" and .reason == "group-exit137" and .last == .first - 1 and [.bytes, .writes, .requests] == [.reservedBytes, .reservedWrites, .reservedRequests])
    and ($c[1] | .upload == "verified" and .requests == 1 and .reservedRequests == 8 and .reason == "lane-blocked") and $c[0].reason == "group-exit137" and $c[0].seq == 0'
  # Uploads 2 and 3 end after the first group's ticket. Upload 4 starts before the clock jumps, and dies once the renewal's plan call is sent.
  short blocked '.grant.ms = 40000 | .burst.count = 3' "jump@1:1 die@1:p4" FAKE_JUMP=12000 FAKE_GATE='p2|calls|^group 1 1 ;p3|calls|^group 1 1 ;1|calls|^artifact 1 4 ;p4|calls|^plan 1 renewal '
  holds "an upload that fails beside a renewal: the renewal finishes, and no group forms after it" blocked "$defs"' cmds as $c | lane | map(.ev) == ["group", "grant"] and .[1].outcome == "published"
    and $c[3].reason == "artifact-exit137" and $c[3].uploadEnd > .[0].ack and $c[3].uploadEnd < .[1].ack and ($c[1:3] | all(.upload == "verified" and .reason == "lane-blocked"))'
  short planned '.durationMs = 15000 | .burst.count = 1' "slow@1:group1 die@1:p2" FAKE_SLOW=1.5 FAKE_GATE='p2|calls|^plan 1 group '
  holds "an upload that fails during a group's plan call: that group still publishes" planned "$defs"' (lane | length == 1 and .[0].members == [1] and .[0].outcome == "published" and .[0].ticket > 0) and cmds[1].reason == "artifact-exit137"'
  short waiting '.durationMs = 15000 | .burst.count = 3' "die@1:p2 slow@1:p3"
  holds "after a failed upload, a command that had arrived starts none" waiting "$defs"' cmds | .[1].reason == "artifact-exit137" and .[3].upload == "none" and .[3].reason == "lane-blocked"'
  short slots '.durationMs = 15000 | .burst.count = 5' "slow@1:p2 slow@1:p3 slow@1:p4 slow@1:p5"  # a coordination update has to wait for a slot
  SLOW_AT=9 SHIM="$work/killer" short reported '.durationMs = 15000 | .burst.count = 1' "" FAKE_GATE='p2|calls|^plan 1 group '  # held up between the plan call and the ticket
  holds "an upload that ended before the ticket's clock is in the group, though its end was not yet read" reported "$defs"' lane[0].members == [1, 2]'
  short requests '.ticket.requests = 40 | .control.requests = 100' ""
  holds "a grant short of requests alone is renewed" requests "$defs"' lane | map(.ev) == ["group", "grant", "group"] and all(.outcome == "published")'
  short writes '.ticket.writes = 8 | .control.writes = 20' ""
  holds "a grant short of writes alone is renewed" writes "$defs"' lane | map(.ev) == ["group", "grant", "group"] and all(.outcome == "published")'
  for f in put-twice put-thrice; do
    short "$f" . "$f@1:p1"
    holds "$f: an upload past its write or request keeps its reservation and fails" "$f" "$defs"' cmds[0] | .reason == "artifact-over-ticket" and .upload == "failed" and [.writes, .requests] == [4, 8]'
  done
  short late '.grant.ms = 40000 | .durationMs = 15000 | .burst.count = 1' "slow@1:p1 jump@1:p2" FAKE_SLOW=4 FAKE_JUMP=15000
  holds "an upload that outlives its grant's renewal" late "$defs"' map(select(.ev == "grant"))[1].t as $t | cmds[0] | .uploadStart < $t and .uploadEnd > $t and .requests == 1 and .outcome == "published"'
fi
if group audits; then
  beat='.cadenceMs = 1000 | .thresholds.maxMs = 1000 | .audit.duePublications = 1'  # an audit after every publication
  export CLOCK=real
  # On the virtual clock, which group 1 moves on by 1.1 s, 2 is a group alone, and 3 arrives only after the audit failed, however slow the machine is.
  alone="$beat | .durationMs = 4000 | .casMinSpacingMs = 0"
  CLOCK="" short before "$alone" "jump@1:1 mismatch@1:a1" FAKE_JUMP=1100 FAKE_GATE='a1|calls|^group 1 2 ;sync2|done|^a1$'
  CLOCK="" short after "$alone" "jump@1:1 mismatch@1:a1" FAKE_JUMP=1100 FAKE_GATE='a1|calls|^publish 1 2 ;publish2|done|^a1$'
  short across "$beat | .durationMs = 7000 | .grant.ms = 5000" "" FAKE_GATE='a1|done|^renewed$'
  short renewing "$beat | .durationMs = 7000 | .grant.ms = 5000" "mismatch@1:a1" FAKE_GATE='a1|calls|^group 1 [0-9]+ 0 ;0|done|^a1$'
  CLOCK="" SHIM="$work/slowjq" short read-last "$alone" "jump@1:1 mismatch@1:a1" FAKE_JUMP=1100 FAKE_GATE='a1|done|^verify2$'
  short ending "$beat | .durationMs = 1000 | .grant.ms = 6000 | .thresholds.maxMs = 4000" "slow@1:1" FAKE_SLOW=2.5
  small='.ticket.requests = 50 | .control.requests'  # a renewal takes 51 requests with its plan call, and so does a group
  short roomless "$beat | .durationMs = 1000 | $small = 2170" ""
  short beside "$beat | .durationMs = 2000 | $small = 2194 | .audit.duePublications = 20 | .audit.dueMs = 10000" "" FAKE_GATE='p2|done|^publish1$;2|calls|^audit 1 '
  # On the virtual clock: each group moves it 1.5 s, and 4 past the limit. Uploads 4 and 5 end only once the group before has its ticket.
  CLOCK="" short overdue "$beat | .cadenceMs = 1100 | .durationMs = 8800 | .audit.overdueMs = 4000" "jump@1:1 jump@1:2 jump@1:3 jump@1:4" FAKE_JUMP=1500 \
    FAKE_GATE='a1|done|^publish4$;p4|calls|^group 1 3 ;p5|calls|^group 1 4 '
  PRIOR=98500 short poor "$beat | .durationMs = 6000 | .ticket.requests = 50 | .audit.overdueMs = 3000" ""  # P12a holds the renewals, but no audit
  for f in plan-write over-use; do short "audit-$f" "$beat | .durationMs = 1000" "$f@1:a1"; done
  scaled none ".runs = 1 | $beat | $small = 2100" && RUNNER="$work/none.tree/scripts/qualification/early" runner none '{"bytes":0,"requests":0}' ""
  unset CLOCK
  line "a grant that could never hold an audit aborts" none 21 "ABORTED: an unused grant has no room for an audit; no verdict"
  holds "without room in P12a no audit and no renewal starts, and the overdue rule stops the groups" poor "$defs"' audits == [] and (lane | length >= 3 and all(.[]; .ev == "group" and .outcome == "published")) and any(cmds[]; .reason == "audit-overdue")'
  for f in plan-write over-use; do holds "an audit with $f fails and keeps its reservation" "audit-$f" "$defs"' audits | map([.reason, .writes, .requests]) == [["audit-over-ticket", 0, 2048]]'; done
  short plan-late '.audit.overdueMs = 16000 | .burst.count = 0' "jump@1:group2" FAKE_JUMP=6000
  holds "a group whose plan call was sent before the limit publishes, though its ticket is after it" plan-late "$defs"' lane as $l | ($l | map(.outcome) == ["published", "published"]) and $l[1].ticket > $l[0].casEnd + 16000'
  short passed-late '.audit.duePublications = 1 | .audit.overdueMs = 5000' "jump@1:a1" FAKE_JUMP=6000
  holds "an audit that passes after the limit does not lift the hold" passed-late "$defs"' audits[0].outcome == "passed" and (lane | length == 1) and cmds[1].reason == "audit-overdue"'
  for o in 12300 13800 15600 22650; do  # each clock read takes 300 ms, so the limit passes between two of the runner's checks
    short "limit-$o" ".burst = {atMs: 15000, count: 12} | .audit = {dueMs: 900000, duePublications: 20, overdueMs: $o}" "" VSTEP=300
    holds "no upload or plan call starts once a publication is $o ms uncovered" "limit-$o" "$defs"' (lane[0].casEnd + $p[0].audit.overdueMs) as $t | all(.[]; (.ev == "plan" and .t >= $t or .ev == "cmd" and .uploadStart >= $t) | not)'
  done
  short awake '.audit.dueMs = 5000' ""
  holds "an audit starts when it falls due, though nothing else happens then" awake "$defs"' audits[0] | .t - .due < 1000'
  held='(audits | length == 1 and all(.[]; .outcome == "failed" and .reason == "audit-mismatch" and .requests == 2048)) and (cmds[2:] | length == 2 and all(.[]; .outcome == "failed" and .group == 0) and .[1].upload == "none") and (lane | length == 2)'
  holds "an audit that fails beside a group stops its update; the group keeps its whole reservation" before "$defs $held"' and (lane[1] | .outcome == "failed" and .reason == "audit-mismatch" and .syncEnd > 0 and .casStart == 0 and .requests == .reservedRequests)'
  cond "and no update is sent" test "$(grep -c '^publish ' "$work/before/state/calls")" = 1
  holds "an audit that fails while a verification is checked is read before the update" read-last "$defs"' lane[1] | .outcome == "failed" and .reason == "audit-mismatch" and .restoreEnd > 0 and .casStart == 0'
  cond "which is not sent" test "$(grep -c '^publish ' "$work/read-last/state/calls")" = 1
  holds "an audit that fails after the update was sent leaves the group published, and no later one forms" after "$defs $held"' and lane[1].outcome == "published" and audits[0].end < lane[1].casEnd'
  holds "an audit open across a renewal is settled into the grant that was charged" across "$defs"' audits[0] as $a | (map(select(.ev == "grant"))[1]) as $g | $a.t < $g.ticket and $a.end > $g.t and $a.requests == 12'
  holds "an audit that fails beside a renewal stops its update, and nothing follows" renewing "$defs"' lane[-1] as $g | $g.ev == "grant" and $g.outcome == "failed" and $g.reason == "audit-mismatch" and $g.casStart == 0 and any(cmds[]; .reason == "renewal-audit-mismatch")'
  for g in ending roomless; do holds "$g: a renewal publishes first though no command waits, then the audit starts" $g "$defs"' lane as $l | audits[0] as $a | ($l | map(.ev)[0:2] == ["group", "grant"]) and $l[1].ack <= $a.t and $a.seq == 2'; done
  holds "an audit beside a group needs room for one renewal alone" beside "$defs"' lane as $l | audits[0] as $a | $a.t > $l[1].ticket and $a.t < $l[1].commitEnd and ($l[0:2] | map(.ev) == ["group", "group"])'
  holds "groups form until a publication is uncovered for overdueMs, and the one in the lane then finishes" overdue "$defs"' lane as $l | ($l[0].casEnd + 4000) as $t | ($l | length == 4 and all(.[]; .ticket < $t and .outcome == "published")) and $l[3].syncStart > $t'
  holds "none forms after it, though a command is ready and the audit passes; the one still due then runs" overdue "$defs"' (cmds[4] | .upload == "verified" and .reason == "audit-overdue") and all(cmds[4:][]; .outcome == "failed") and (audits | map(.outcome) == ["passed", "passed"] and .[1].seq == 4)'
  # The fixed procedure: 1's audit fails between a group's plan call and its ticket, 2's is killed, and 3's reads the record after a later save.
  runner audit-faults '{"bytes":0,"requests":0}' "jump@1:19 mismatch@1:a1 die@2:a1 jump@3:19 slow@3:a1" FAKE_JUMP=31000 FAKE_GATE='a1|group-1|^20$;group20|done|^a1$'
  whole audit-faults
  line "a failed audit fails the run" audit-faults 1 "VERDICT: trace v2: a failed or overdue audit, so the run misses V12a"
  cond "with no finding but the two failed audits" test "$(grep '^REJECT' "$work/audit-faults/out" | cut -d' ' -f2-4 | paste -sd,)" = "AUDIT-FAILED run 1,AUDIT-FAILED run 2"
  holds "an audit that fails between a plan call and its ticket fails that group before its update" audit-faults "$defs"' map(select(.run == 1)) | lane[-1] as $g | audits[-1] as $a | ($g | .outcome == "failed" and .reason == "audit-mismatch" and .casStart == 0) and $a.end <= $g.ticket and $a.end > (map(select(.ev == "plan"))[-1].t)'
  holds "a save that ends between an audit's start and its read of the record leaves the audit accepted" audit-faults "$defs"' map(select(.run == 3)) | audits[0] as $a | any(lane[]; .casEnd > $a.t and .casEnd < $a.end)'
fi
if group accept; then
  runner accept '{"bytes":1000,"requests":10}' "heavy@1:10 bulk@2:4"
  line "full schedule: accepted" accept 0 "$PASS"
  holds "audits start within 5 s of 5 minutes or 20 publications, all through each run" accept "$defs"' group_by(.run) | map(select(.[0].run)) | all(audits as $a | ($a | length >= 6) and all($a[]; .t - .due < 5000 and .outcome == "passed"))'
  cond "no command failed and every run meets every P13 limit" test "$(grep -cE '^LIMITS run [123] failed commands 0 |^RUN [123] .* failures 0 .* meets true$' "$work/accept/out")" = 6
  whole accept
  holds "renewals are ticketed publications numbered in the command sequence" accept "$defs"' map(select(.ticket)) | group_by(.run) | all(lane | (map(select(.ev == "grant")) | length >= 2) and all(.[]; .outcome == "published")
      and (map(if .members then .first == .last - (.members | length) + 1 else true end) | all) and (reduce .[] as $e ({ok: true, seq: 0}; (.seq + ($e.members // [0] | length)) as $s | {ok: (.ok and $e.casSeq == $s), seq: $s}) | .ok))'
  holds "renewal held beside the ticket: fixture, plan (run 1) and ticket (run 2) use renew before commands 1-5 (run 3: 1)" accept "$defs"' map(select(.ticket)) | group_by(.run) | map(lane | map(.ev)[0:11]) | .[0] == .[1] and .[2][0:3] == ["grant", "group", "group"] and
      .[0] == ["grant", "group", "grant", "group", "grant", "group", "grant", "group", "grant", "group", "group"]'
  holds "grant opens before t0; the fixture plan is sent at t0 under that grant" accept \
    'group_by(.run) | map(select(.[0].run)) | length == 3 and all(map(select(.ev != "cmd"))[0:3] | map(.ev) == ["grant", "plan", "run"] and .[0].t < .[1].t and .[1].t == .[2].t0 and .[1].grant == 0 and .[2].grant == 0)'
  holds "CAS writes at least 1100 ms apart, the burst at that bound" accept \
    'map(select(.casStart > 0)) | group_by(.run) | all(sort_by(.casStart) | [range(1; length) as $i | .[$i].casStart - .[$i - 1].casStart] | min >= 1100 and min < 1200)'
  holds "an upload reserves four sends of its bytes, 4 writes and 8 requests, for each of the four sizes" accept 'map(select(.ev == "cmd") | [.kind, .reservedBytes, .reservedWrites, .reservedRequests]) | unique ==
    [["attempt-result", 4194304, 4, 8], ["finding-review", 262144, 4, 8], ["package-revision", 1048576, 4, 8], ["target-reconciliation", 65536, 4, 8]]'
  cond "and the probe is given exactly that" awk '$1 == "artifact" {n++; if ($6 != 4 * $5 || $7 != 4 || $8 != 8) bad = 1} END {exit bad || n != 450}' "$work/accept/state/calls"
  holds "the burst is published in groups, not one by one" accept 'map(select(.ev == "group")) | group_by(.run) | all(map(.members | length) | max > 2)'
  holds "no ack before its CAS result" accept 'all(.[] | select(.ticket and .outcome == "published"); .ack > .casEnd and .casEnd > .casStart)'
  holds "a published group settles under the reservation it was charged" accept 'map(select(.ev == "group" and .outcome == "published"))[0] |
    .bytes < .reservedBytes and .writes < .reservedWrites and .requests < .reservedRequests'
fi
if group envelope; then  # prior use leaving run 3 800 MiB: its fixture fits, and a later command lacks the 732 MiB two-ticket room
  used=$(jq -s 'map(select(.run < 3) | .bytes // 0) | add' "$work/accept/work/trace.jsonl")
  runner envelope "{\"bytes\":$((EB - used - (800 << 20))),\"requests\":0}" "heavy@1:10 bulk@2:4"
  line "cumulative P12a stop keeps the run inside the envelope" envelope 3 "$MISS"
  holds "P12a stop fails one command before its ticket, then blocks the lane" envelope \
    "map(select(.ev == \"cmd\" and .outcome == \"failed\")) | .[0].reason == \"envelope\" and .[0].group == 0 and .[0].run == 3 and .[0].n > 1 and all(.[1:][]; .reason == \"lane-blocked\") and \$l[0].bytes <= $EB"
fi
if group faults; then
  runner faults '{"bytes":0,"requests":0}' "lineage@1:5 cas-seq@2:6 cas-lost@3:7" &
  runner checks1 '{"bytes":0,"requests":0}' "cas-txid@1:5 restore-txid@2:5 integrity@3:5" &
  runner checks2 '{"bytes":0,"requests":0}' "payload@1:5 restore-seq@2:5 short-txid@3:5" &
  runner checks3 '{"bytes":0,"requests":0}' "over-use@1:5 exit1@2:5 huge@3:group3" &
  runner checks4 '{"bytes":0,"requests":0}' "jump@1:group2 huge@2:renewal greedy@3:group1" &
  runner checks5 '{"bytes":0,"requests":0}' "jump@1:renewal jump@2:5 plan-write@3:group1" &
  runner checks6 '{"bytes":0,"requests":0}' "garbage@1:5 badplan@2:group2 cas-image@3:5" &
  runner held-envelope '{"bytes":0,"requests":90000}' "" & wait  # held-envelope: run 1's first command has P12a room for one maximal ticket, not the held second
  # In the warm-up: an upload over its reservation; then a group of 6 and 7, both ready after 5's jump, that loses 6; then one that loses both.
  runner members '{"bytes":0,"requests":0}' "put-over@1:p5 jump@2:5 no-commit@2:6 jump@3:5 no-commit@3:6 no-commit@3:7" FAKE_JUMP=31000 & wait
  line "lineage mismatch fails the command before its verification" faults 3 "FAILURE run 1 n 5 kind package-revision arrival 60000 reason sync-lineage"
  line "lane blocked after a lineage mismatch" faults 3 "FAILURE run 1 n 6 kind attempt-result arrival 75000 reason lane-blocked"
  line "CAS readback of another sequence fails the command" faults 3 "FAILURE run 2 n 6 kind attempt-result arrival 75000 reason cas-mismatch"
  line "ambiguous CAS fails the command" faults 3 "FAILURE run 3 n 7 kind finding-review arrival 90000 reason publish-exit1"
  cond "uploads, tickets and plan calls in the ledger file before they are sent" awk '{split($NF, j, /[:,}]/)} $1 == "plan" {b = j[2]; r = j[4]} $1 == "publish" {b = -1}
    $1 == "group" {n++; if (j[2] != b + $5 || j[4] != r + $7) bad = 1} $1 == "artifact" {m++; if (j[2] < s + $6 || j[4] < q + $8) bad = 1} {s = j[2]; q = j[4]} END {exit bad || !n || !m}' \
    <(awk '$2 == 1 && !($1 == "artifact" && $3 > 1)' "$work/faults/state/calls")
  holds "a failed command's group is charged its whole reservation" faults 'map(select(.ev == "group" and .reason == "publish-exit1"))[0] | .members == [7] and .bytes == 65536 and .writes == 8 and .requests == 40 and
    [.bytes, .writes, .requests] == [.reservedBytes, .reservedWrites, .reservedRequests]'
  holds "a failed plan call is charged its declared use" checks4 'map(select(.ev == "plan" and .run == 3))[1].requests == 1'
  line "a plan call left without a ticket stops the run" checks3 1 "REJECT PLAN run 3 n 0: plan call serves no entry: after the run's last ticketed entry, or a second plan for it"
  cond "no plan call after the one left without a ticket" test "$(grep -c '^plan 3 group ' "$work/checks3/state/calls")" = 3
  holds "no plan call sent past its grant's deadline" checks5 'map(select(.run == 2)) | .[0].deadline as $d | all(.[] | select(.ev == "plan"); .t <= $d)'
  for f in checks1:1:5:cas-mismatch checks1:2:5:verify-mismatch checks1:3:5:verify-mismatch checks2:1:5:verify-mismatch checks2:2:5:verify-mismatch \
    checks2:3:5:sync-lineage checks3:1:5:sync-over-ticket checks3:2:5:group-exit1 checks3:3:3:plan-over-maxima checks4:1:2:grant-expired \
    checks4:2:39:renewal-plan-over-maxima checks4:3:1:plan-over-ticket \
    checks5:1:39:renewal-grant-expired checks5:2:6:renewal-grant-expired checks5:3:1:plan-over-ticket checks6:1:5:sync-output checks6:2:2:plan-output checks6:3:5:cas-mismatch held-envelope:1:1:envelope \
    members:1:5:artifact-over-ticket members:1:6:lane-blocked members:2:6:group-member members:2:8:lane-blocked members:3:6:group-exit1 members:3:7:group-exit1 members:3:8:lane-blocked; do
    IFS=: read -r g r n why <<<"$f"; read -r kind arrival < <(jq -r --argjson n "$n" '"\(.mix[($n - 1) % 4].kind) \(($n - 1) * .cadenceMs)"' "$EARLY/publication.json")
    rc=3; [[ $g != checks[3-6] ]] || rc=1  # a plan call left without a ticket: REJECT PLAN
    line "$g: run $r n $n fails $why" "$g" "$rc" "FAILURE run $r n $n kind $kind arrival $arrival reason $why"
  done
  whole members
  holds "after an upload that fails, all 450 commands are accounted for, and it is charged all four sends" members 'map(select(.ev == "cmd")) | length == 450 and
    (map(select(.run == 1 and .n == 5))[0] | .upload == "failed" and [.bytes, .writes, .requests] == [1048576, 4, 8])'
  cond "a failed upload, a failed member and a group of failed members are failures, not findings" test "$(grep -c '^REJECT' "$work/members/out")" = 0
  holds "the rest of a partly failed group publish, and no later group forms" members "$defs"' map(select(.run > 1)) | group_by(.run) | map(lane[-1]) | (.[0] | .members == [7] and .outcome == "published" and .first == 6 and .last == 6)
    and (.[1] | .members == [6, 7] and .outcome == "failed" and .first == 6 and .last == 5 and .commitEnd == 0)'
  if grep -q '^publish 3 7 ' "$work/faults/state/calls" && ! grep -qE '^(verify|publish) 1 5 ' "$work/faults/state/calls" && ! awk '/^publish 3 7 /{f=1; next} f' "$work/faults/state/calls" | grep -q .; then
    echo "ok   no verification after a lineage mismatch and no successor after an ambiguous CAS"; else echo "FAIL no verification after a lineage mismatch and no successor after an ambiguous CAS"; fails=$((fails + 1)); fi
fi
if group renewals; then
  runner renewals '{"bytes":0,"requests":0}' "heavy@1:10 cas-lost@1:1 heavy@2:10 cas-lost@2:4 heavy@3:10 greedy@3:group2" &
  runner lost-renewal '{"bytes":0,"requests":0}' "heavy@1:10 cas-lost@1:1" & wait  # lost-renewal: run 1's renewal alone fails
  line "a failed renewal is a failed run, not a rejected trace" lost-renewal 3 "$MISS"
  line "the failed renewal is retained as the failure it is" lost-renewal 3 "FAILURE run 1 grant 1 kind renewal reason publish-exit1"
  cond "and is no finding of its own" test "$(grep -c '^REJECT' "$work/lost-renewal/out")" = 0
  holds "the failed renewal opens no grant and blocks run 1's lane" lost-renewal \
    'map(select(.run == 1)) | (map(select(.ev == "grant" and .outcome == "failed")) | length == 1 and all(.[]; .t == 0 and .deadline == 0))
     and all(.[] | select(.ev == "cmd"); .outcome == "failed")'
  unsent='.outcome == "failed" and .group == 0 and .seq == 0 and .ack == 0'
  holds "a failed renewal leaves the next command failed in no group, with no sequence or ack" renewals "map(select(.run == 1 and .n == 1))[0] | $unsent and .reason == \"renewal-publish-exit1\""
  holds "a command failing its plan after a published renewal is never published" renewals \
    "(map(select(.run == 3 and .ev == \"grant\"))[2].outcome == \"published\") and (map(select(.run == 3 and .n == 2))[0] | $unsent and .reason == \"plan-over-ticket\")"
  holds "a failed command keeps the sequence it committed at, after the renewals before it" renewals 'map(select(.run == 2 and .n == 2))[0] | .reason == "publish-exit1" and .seq == 4'
  cond "its steps ran at that sequence" grep -q '^group 2 4 2 ' "$work/renewals/state/calls"
fi
echo "$fails failed"
((fails == 0))
