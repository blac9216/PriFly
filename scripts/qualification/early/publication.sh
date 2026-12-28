#!/usr/bin/env bash
# Q13 early remote-publication runner: drives an operator probe (the Litestream/R2 client) through the
# fixed P13 schedule in publication.json, writes a trace in fixture.go's grammar and execs fixture.go on it.
# A run with a fake probe is never a live PASS; this script itself contacts nothing remote.
# Usage: publication.sh --manifest FILE --probe EXECUTABLE --ledger FILE --work DIR
# The ledger is the operator-held record {"bytes":N,"requests":N} of use already charged to the shared
# cumulative P12a envelope. It is required as exactly one such document, read before any probe call, and
# rewritten and read back after every debit and settlement, before anything more is sent; a failed write or
# readback aborts, so the file never shows less than may have been sent or than the LEDGER line reports.
# The trace header carries the prior values. Probe contract: argv, then (except declare) the remaining
# reservation BYTES WRITES REQUESTS, which its use must stay within; its last stdout line is one JSON object
# with the fields below and the bytes, writes and requests it used:
#   declare                                     → (no remote use) the most one plan call may use; no writes
#   plan RUN fixture|renewal|group 0            → the entry's finite bound: planBytes planWrites planRequests; a
#                                                 group's covers 16 members, whose uploads it leaves out
#   fixture RUN BUCKET_REF PREFIX SEED DIR      → generator seed litestream dbBytes lineage txid verification image
#   artifact RUN N KIND PAYLOAD_BYTES           → payloadSha256 payloadBytes (upload and read-verify)
#   group RUN FIRST N[,N...] (N 0: renewal)     → commands: for each N its n, and seq before after dbBytes, or error
#   sync RUN SEQ → txid lineage | verify RUN SEQ TXID → restoreTxid restoredSeq integrity verification image payloads
#   publish RUN SEQ TXID                        → casSeq casTxid casImage
#   audit RUN SEQ TXID SHA256                   → auditSeq auditTxid restoredImage (a full restore; reads only)
# Grants are P12b control/recovery grants of grant.ms, each with its own control maxima, never refilled. Per run:
# open a grant; send the fixture's plan at t0, the fixture step's ticket; the fixture as one ticket; then the
# commands, grouped as D4 03 steps 1, 2 and 7 say (ADR-0033).
# Uploads. From its submission clock each command waits, in arrival order, for its artifact's upload, at most
# maxWritesInFlight writes at once, a sync and a publish counting as one each and going first. An upload reserves
# every send of it: 4 times its payload bytes, 4 writes and 8 requests. It starts only if the live grant does not end
# within thresholds.maxMs, and that grant and P12a then still hold a declared plan call and a maximal ticket: one
# renewal.
# The lane is one step at a time beside the uploads. When it is free it takes every command whose upload has ended, in
# arrival order, up to group.max, and waits for no more. The members are fixed at the ticket's clock, after every end
# already reported is recorded. Before the plan call the grant and P12a must hold two such pairs, the second for the
# renewal after it. A renewal is a published group of its own (C3); it goes first when the grant lacks that room or
# ends within thresholds.maxMs, or when it is what holds an upload back. Sequences follow commit order: a member that
# does not commit takes none, is left out of the group and fails alone.
# Every plan call is debited at the declared use before send, and its bound must be within the ticket maxima; no plan,
# ticket or upload is sent after its grant's deadline. Each lane entry: reserve the whole ticket; group; sync,
# requiring a 16-hex TXID and the run's lineage before verify; verify that T, requiring its sequence, T, integrity and
# every member's artifact; pace the CAS casMinSpacingMs after the last (P4); require the CAS readback of sequence, T
# and image; only then ack. Every upload, group and renewal records the reservation charged before its first step
# beside the use settled after it, so a failure is read at the charge it kept.
# Audits (D4 03, "Full-restore audit" and "Holds"). A full restore of the last position recorded as published before its
# start clock runs outside the lane, one at a time. It falls due at the first of audit.dueMs or audit.duePublications
# (renewals count) after the last covered position, at first the fixture's. It reserves AR requests and nothing else. It
# starts only if the live grant does not end within thresholds.maxMs, and that grant and P12a then still hold a renewal,
# and a group unless one has its ticket in the lane. When the grant is what stops it, a renewal goes first. A run
# ends only after its audit, and after one that is still due, unless one failed.
# Charges. Only this process charges a grant or the ledger: it writes each charge and reads it back before it starts
# the call that may send, and settles a call only once its end was reported, into the grant that was charged. A
# background call touches neither. Each probe call runs in its own process group under a child of this process, which
# reaps it by the wait builtin and reports its end on a fifo; a watchdog TERMs that group at stepTimeoutS and KILLs it
# a second later, timing both waits by read on a fifo nothing writes, so nothing polls between a probe's exit and the
# step's end clock, and a call the bound ends exits 143, or 137 once killed.
# Failures. A failure charges the whole reservation and blocks the lane for the rest of the run, so an ambiguous CAS
# never admits a successor; a plan call left without a ticket also stops the run (its trace cannot pass). A failed
# upload or member blocks it once the group in the lane, or the one whose plan call was sent, has finished. Then no
# upload starts, those running are settled, and waiting commands are recorded failed, never dropped. A failed audit,
# whatever its cause, is not retried. No plan call is sent after it, and no CAS either: an entry that has its plan call
# goes on, and fails there, unless its CAS was sent before the failure was read. Once a publication has been uncovered
# for audit.overdueMs, no upload or plan call starts for the rest of the run, but an entry that has one finishes, CAS included.
# Exit: fixture.go's code; 20 refused before any probe call (usage; ledger missing, malformed or at the
# envelope; clock; preflight non-zero; evaluator build); 21 aborted with no verdict (no write-free plan use, a
# fixture step failed or lacked room, a ledger write, the clock ran backwards, a signal, or any other failure).
# shellcheck disable=SC2015,SC2016  # A && B || C is the fail-closed form here; jq filters expand inside jq
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROC="$HERE/publication.json" STOP=20 NOW=0
halt() { if ((STOP == 20)); then echo "REFUSED: $*; no probe step ran"; else echo "ABORTED: $*; no verdict"; fi; exit "$STOP"; }
[[ $# -eq 8 && "$1 $3 $5 $7" == "--manifest --probe --ledger --work" && -x "$4" ]] ||
  halt "usage: publication.sh --manifest FILE --probe EXECUTABLE --ledger FILE --work DIR"
MANIFEST="$2" PROBE="$4" LEDGER="$6" WORK="$8"
USE='select(type == "object" and all(.bytes, .writes, .requests; type == "number" and . >= 0 and . < 9007199254740992 and . == floor))'
read -r RUNS SEED STEP SPACING MAXMS WMAX GMAX DUEMS DUEN OVERMS GMS GB GW GR TB TW TR EB ER < <(jq -r '[.runs, .seed, .stepTimeoutS, .casMinSpacingMs,
  .thresholds.maxMs, .maxWritesInFlight, .group.max, .audit.dueMs, .audit.duePublications, .audit.overdueMs, .grant.ms, (.control | .bytes, .writes, .requests), (.ticket | .bytes, .writes, .requests), .envelope.bytes, .envelope.requests] | @tsv' "$PROC")
read -r PB PR < <(jq -rs "select(length == 1) | .[0] | select(type == \"object\" and keys == [\"bytes\", \"requests\"]) | .writes = 0 | $USE | \"\(.bytes) \(.requests)\"" "$LEDGER" 2>/dev/null) ||
  halt "--ledger must hold the prior cumulative P12a use as {\"bytes\":N,\"requests\":N}"
((PB < EB && PR < ER)) || halt "prior P12a use of $PB bytes and $PR requests is at the $EB-byte or $ER-request envelope"
now() {  # NOW: epoch ms from date's full-width nanoseconds; another shape, or a clock running backwards, halts
  local v; v="$(date +%s.%N)" || true
  [[ "$v" =~ ^([1-9][0-9]{9})\.([0-9]{3})[0-9]{6}$ ]] && ((${BASH_REMATCH[1]}${BASH_REMATCH[2]} >= NOW)) ||
    halt "clock read '$v' is not seconds.nanoseconds, or ran backwards"
  NOW=$((${BASH_REMATCH[1]}${BASH_REMATCH[2]}))
}
now
if bash "$HERE/preflight.sh" --manifest "$MANIFEST"; then :; else halt "preflight exit $?"; fi
mkdir -p "$WORK" && go build -o "$WORK/fixture" "$HERE/fixture.go" || halt "evaluator build failed"
rm -f "$WORK/bound" "$WORK/ends" && mkfifo "$WORK/bound" "$WORK/ends" && exec 9<>"$WORK/bound" 8<>"$WORK/ends" || halt "cannot open the step fifos"
mapfile -t ARR < <(jq -r '.warmupMs as $w | .burst as $b | range(0; $w + .durationMs; .cadenceMs) as $a
  | $a, (if $a == $w + $b.atMs then range($b.count) | $a else empty end)' "$PROC")
mapfile -t MIX < <(jq -r '.mix[] | "\(.kind) \(.payloadBytes)"' "$PROC")
read -r BUCKET PREFIX < <(jq -r '[.r2.bucket_ref, .r2.prefix] | @tsv' "$MANIFEST")
TRACE="$WORK/trace.jsonl" CALLS=0 UB=0 UR=0 STOP=21
CMDS=${#ARR[@]} NEXT=$((CMDS + 1)) HEAD=$NEXT CALLING=0 UPLOADS=0 WRITING=0 PLANNING=0 BLOCKED="" FULL="" GI=0
AID=$NEXT AR=2048 AUDITING=0 TICKETED=0 HOLD="" SUSPECT="" COV=0  # an audit: its call ID, and its requests, the probe's own bound for one
declare -A CLK=()
POS=()  # with PSEQ, PTXID and PIMG, the run's published positions: CAS result clock, sequence, T, image; COV is the last one covered by an audit
declare -a QB QW QR OUT RC ENDED KIND SIZE SUBMIT STATE WHY SENT GRANT UP PUT
report() { echo "LEDGER: prior $PB bytes $PR requests; after this invocation $((PB + UB)) bytes $((PR + UR)) requests"; }
finish() { local rc=$?; trap '' INT TERM HUP; trap - EXIT; report; ((rc == 21)) || echo "ABORTED: exit $rc; no verdict"; exit 21; }  # every exit but exec
trap finish EXIT
trap 'halt "signal"' INT TERM HUP
ledger() {  # BYTES REQUESTS: this invocation's charge UB UR once the ledger file holds it and reads back
  local j; j="$(printf '{"bytes":%d,"requests":%d}' $((PB + $1)) $((PR + $2)))"
  { echo "$j" >"$LEDGER.new" && mv "$LEDGER.new" "$LEDGER" && [[ "$(cat "$LEDGER")" == "$j" ]]; } 2>/dev/null || halt "ledger write failed"
  UB=$1 UR=$2
}
charge() { QB[$1]=$((QB[$1] + $2)) QW[$1]=$((QW[$1] + $3)) QR[$1]=$((QR[$1] + $4)); ledger $((UB + $2)) $((UR + $4)); }  # GRANT BYTES WRITES REQUESTS: it and P12a
ms() { printf '%d.%03d' $(($1 / 1000)) $(($1 % 1000)); }
sha() { sha256sum "$1" | cut -d' ' -f1; }
bound() {  # PID: TERM PID's process group at the step bound and KILL it a second later, waiting on fd 9,
  read -t "$STEP" -u 9 -r _ && return 0  # which nothing writes, so each wait is one builtin rather than a poll
  kill -TERM -- "-$1" 2>/dev/null || return 0
  read -t 1 -u 9 -r _ && return 0
  kill -KILL -- "-$1" 2>/dev/null || :
}
start() {  # ID VERB ARGS...: one bounded probe call in the background (ID a command's upload, 0 the lane), its output in its own file
  local id="$1" f="$WORK/probe.$((++CALLS))"; shift
  OUT[id]="$f" RC[id]="" CALLING=$((CALLING + 1))
  echo "STEP $*" >&2
  {
    rc=0
    setsid "$PROBE" "$@" >"$f" 8>&- & pid=$!  # its own process group, so the bound reaches what the probe started
    bound "$pid" & wd=$!
    wait "$pid" 2>/dev/null || rc=$?  # 2>/dev/null: bash would report a call the watchdog ends with KILL
    kill -KILL "$wd" 2>/dev/null || :; wait "$wd" 2>/dev/null || :
    echo "$id $rc" >&8
  } &
}
result() {  # ID KEYS VERB: the ended call's use in b w r and PICK = KEYS of its output; 1 and REASON if it failed
  read -r b w r PICK < <(tail -n1 "${OUT[$1]}" | jq -rc --arg k "$2" "$USE"' | "\(.bytes) \(.writes) \(.requests) \(with_entries(select(.key | IN($k | split(" ")[]))))"' 2>/dev/null) &&
    ((RC[$1] == 0)) || { REASON="$3-exit${RC[$1]}"; ((RC[$1])) || REASON="$3-output"; return 1; }
}
audited() {  # the audit's end: settled into the grant it was charged to and recorded; any failure starts the hold
  local seq txid image outcome=passed
  AUDITING=0; overdue
  if result "$AID" "auditSeq auditTxid restoredImage" audit && { ((b == 0 && w == 0 && r <= AR)) || { REASON=audit-over-ticket; false; }; }; then
    read -r seq txid image < <(jq -r '"\(.auditSeq) \(.auditTxid) \(.restoredImage)"' <<<"$PICK")
    [[ "$seq $txid $image" == "${PSEQ[AP]} ${PTXID[AP]} ${PIMG[AP]}" ]] || REASON=audit-mismatch
  fi
  if [[ -z $REASON ]]; then COV=$AP; charge "${GRANT[AID]}" 0 0 $((r - AR))
  else outcome=failed b=0 w=0 r=$AR HOLD=${HOLD:-$REASON} SUSPECT=$REASON BLOCKED=1; fi
  printf '{"ev":"audit","run":%d,"t":%d,"end":%d,"seq":%d,"txid":"%s","image":"%s","outcome":"%s","reason":"%s","bytes":%d,"writes":%d,"requests":%d,"reservedBytes":0,"reservedWrites":0,"reservedRequests":%d}\n' \
    "$run" "${SENT[AID]}" "${ENDED[AID]}" "${PSEQ[AP]}" "${PTXID[AP]}" "${image:-}" "$outcome" "$REASON" "$b" "$w" "$r" "$AR" >>"$TRACE" || halt "trace write failed"
}
ended() {  # ID RC: a call's end as reported; an upload is settled into the grant it was charged to
  local b w r PICK REASON=""
  now; RC[$1]=$2 ENDED[$1]=$NOW CALLING=$((CALLING - 1))
  case $1 in 0) return ;; "$AID") audited; return ;; esac
  UPLOADS=$((UPLOADS - 1))
  if result "$1" "payloadSha256 payloadBytes" artifact && { ((b <= 4 * SIZE[$1] && w <= 4 && r <= 8)) || { REASON=artifact-over-ticket; false; }; }; then
    STATE[$1]=ready UP[$1]="$b $w $r verified" PUT[$1]=$PICK
    charge "${GRANT[$1]}" $((b - 4 * SIZE[$1])) $((w - 4)) $((r - 8))
  else
    STATE[$1]=lost WHY[$1]=$REASON UP[$1]="$((4 * SIZE[$1])) 4 8 failed" BLOCKED=1
  fi
}
drain() { local id rc; while read -t 0 -u 8; do read -r -u 8 id rc; ended "$id" "$rc"; done; }  # every end already reported
upload() {  # N: start its artifact's upload, or 1: the lane needs the room (P12a without it fails N and blocks the lane)
  local REASON=""
  if ! room $((1 + PLANNING)) $((4 * SIZE[$1])) 4 8 || { ((NOW + MAXMS > DEADLINE)) && REASON=grant-headroom; }; then
    [[ $REASON == envelope ]] || FULL=1
    [[ $REASON != envelope ]] || ((PLANNING)) || { WHY[$1]=envelope BLOCKED=1; }
    return 1
  fi
  STATE[$1]=sending SENT[$1]=$NOW GRANT[$1]=$GI UPLOADS=$((UPLOADS + 1))
  charge "$GI" $((4 * SIZE[$1])) 4 8
  start "$1" artifact "$run" "$1" "${KIND[$1]}" "${SIZE[$1]}" $((4 * SIZE[$1])) 4 8
}
due() {  # DUE: when the next audit falls due, 0 while nothing published is uncovered
  DUE=0; ((${#POS[@]} > COV + 1)) || return 0
  DUE=$((POS[COV] + DUEMS))
  ((${#POS[@]} <= COV + DUEN || POS[COV + DUEN] >= DUE)) || DUE=${POS[COV + DUEN]}
}
overdue() { [[ -n $HOLD ]] || ((${#POS[@]} <= COV + 1 || NOW - POS[COV + 1] < OVERMS)) || HOLD=audit-overdue BLOCKED=1; }
audit() {  # start a due audit of the last published position, outside the lane; it leaves room for a renewal, and for a group not yet ticketed
  local REASON=""
  due; [[ -z $SUSPECT ]] && ((AUDITING == 0 && DUE && DUE <= NOW)) || return 0
  now
  if ! room $((2 - TICKETED)) 0 0 "$AR" || { ((NOW + MAXMS > DEADLINE)) && REASON=grant-headroom; }; then
    [[ $REASON == envelope ]] || FULL=1
    ((FULL == 0 || QR[GI])) || halt "an unused grant has no room for an audit"
    return 0
  fi
  AP=$((${#POS[@]} - 1)) AUDITING=1 SENT[AID]=$NOW GRANT[AID]=$GI
  charge "$GI" 0 0 "$AR"
  start "$AID" audit "$run" "${PSEQ[AP]}" "${PTXID[AP]}" "${PIMG[AP]}" 0 0 "$AR"
}
position() { POS+=("$1") PSEQ+=("$2") PTXID+=("$3") PIMG+=("$(printf '%s' "$PART" | jq -rs 'add.image | strings')"); }  # CLOCK SEQ TXID: published, its image in PART
pump() {  # record ends and arrivals, and start a due audit and every upload that may start
  drain; FULL=""; overdue; audit
  while ((NEXT <= CMDS && SUBMIT[NEXT] <= NOW)); do NEXT=$((NEXT + 1)); done
  while [[ -z $BLOCKED ]] && ((HEAD < NEXT && UPLOADS + WRITING < WMAX)) && now && { overdue; [[ -z $HOLD ]]; } && upload "$HEAD"; do HEAD=$((HEAD + 1)); done
}
rest() {  # [UNTIL]: wait until a call ends, the next command arrives, an audit falls due or overdue, or the clock reaches UNTIL
  local t="${1:-0}" id rc c line="" more=""
  ((NEXT > CMDS || (t && t < SUBMIT[NEXT]))) || t=${SUBMIT[NEXT]}
  due; [[ -n $HOLD ]] || ((DUE == 0)) || for c in "$DUE" $((POS[COV + 1] + OVERMS)); do ((c <= NOW || (t && t < c))) || t=$c; done
  if ((CALLING == 0)); then
    ((t)) || halt "nothing to wait for"
    ((t <= NOW)) || sleep "$(ms $((t - NOW)))"; now; return
  elif ((t == 0)); then IFS= read -r -u 8 line
  elif ! IFS= read -t "$(ms $((t > NOW ? t - NOW : 1)))" -r -u 8 line; then
    [[ -n $line ]] || { now; return; }
    IFS= read -r -u 8 more  # the time ran out inside a line: its start was already taken off the fifo
  fi
  read -r id rc <<<"$line$more"; ended "$id" "$rc"
}
call() {  # KEYS VERB ARGS...: a lane call; uploads go on beside it. b w r = its use, PICK = KEYS of its output
  local keys="$1"; shift
  start 0 "$@"
  while pump; [[ -z ${RC[0]} ]]; do rest; done
  result 0 "$keys" "$1"
}
live() { now; ((NOW <= DEADLINE)) || { REASON=grant-expired; return 1; }; }  # NOW is inside the live grant
room() {  # K BYTES WRITES REQUESTS: P12a, then the live grant's control maxima, hold this use and K times a declared plan call and a maximal ticket
  ((PB + UB + $2 + $1 * (DB + TB) <= EB && PR + UR + $4 + $1 * (DR + TR) <= ER)) || { REASON=envelope; return 1; }
  ((QB[GI] + $2 + $1 * (DB + TB) <= GB && QW[GI] + $3 + $1 * TW <= GW && QR[GI] + $4 + $1 * (DR + TR) <= GR)) || { REASON=grant-headroom; return 1; }
}
plan() {  # WHAT: sent at PT under grant GI, charged at the declared use; RB RW RR = its bound, within the ticket maxima
  live || return 1
  overdue; [[ -z $HOLD ]] || { REASON=$HOLD; return 1; }
  local rc=0; PT=$NOW LB=$DB LW=0 LR=$DR PART=""; charge "$GI" "$DB" 0 "$DR"
  step "planBytes planWrites planRequests" plan "$run" "$1" 0 || rc=1 LB=0 LR=0
  charge "$GI" $((-LB)) 0 $((-LR))
  printf '{"ev":"plan","run":%d,"t":%d,"grant":%d,"bytes":%d,"writes":0,"requests":%d}\n' "$run" "$PT" "$GI" $((DB - LB)) $((DR - LR)) >>"$TRACE" || halt "trace write failed"
  ((rc == 0)) && read -r RB RW RR < <(printf '%s' "$PART" | jq -r "{bytes: .planBytes, writes: .planWrites, requests: .planRequests} | $USE | \"\(.bytes) \(.writes) \(.requests)\"") ||
    { ((rc)) || REASON=plan-output; return 1; }
  ((RB <= TB && RW <= TW && RR <= TR)) || { REASON=plan-over-maxima; return 1; }
}
step() {  # KEYS VERB ARGS...: a lane step within the remaining reservation LB LW LR; KEYS of its output join PART
  call "$@" "$LB" "$LW" "$LR" || return 1
  ((b <= LB && w <= LW && r <= LR)) || { REASON="$2-over-ticket"; return 1; }
  LB=$((LB - b)) LW=$((LW - w)) LR=$((LR - r)) PART+="$PICK"$'\n'
}
timed() {  # CLOCK VERB KEYS ARGS...: CLOCKStart, the lane step, CLOCKEnd; a sync or a CAS first takes a write slot
  local s="$1" v="$2" k="$3" rc=0; shift 3
  if [[ $s == sync || $s == cas ]]; then WRITING=1; while ((UPLOADS >= WMAX)); do rest; pump; done; drain; fi
  [[ $s != cas || -z $SUSPECT ]] || { WRITING=0 REASON=$SUSPECT; return 1; }  # an audit failed: this update is not sent
  now; CLK[${s}Start]=$NOW; [[ $s != cas ]] || LASTCAS=$NOW
  step "$k" "$v" "$run" "$@" || rc=$?
  CLK[${s}End]=${ENDED[0]} WRITING=0; return $rc
}
check() { printf '%s' "$PART" | jq -se --arg t "$TXID" --arg l "$LINEAGE" --argjson s "$LAST" --argjson put "{${PUTS#,}}" "add | $1" >/dev/null; }
clocks() { local k; for k in ticket commitStart commitEnd syncStart syncEnd restoreStart restoreEnd casStart casEnd ack; do printf ',"%s":%d' "$k" "${CLK[$k]:-0}"; done; }
emit() {  # JSON: one trace line: JSON plus the PART fields it names (probe use and other fields dropped)
  printf '%s' "$PART" | jq -cs --argjson b "$1" '$b + (add // {} | with_entries(select(.key as $k | $b | has($k) and ($k | IN("bytes", "writes", "requests") | not))))' >>"$TRACE" || halt "trace write failed"
}
settled() {  # the fields a group and a renewal share
  printf '"outcome":"%s","reason":"%s","bytes":%d,"writes":%d,"requests":%d,"reservedBytes":%d,"reservedWrites":%d,"reservedRequests":%d' "$OUTCOME" "$REASON" $((RB - LB)) $((RW - LW)) $((RR - LR)) "$RB" "$RW" "$RR"
  printf ',"txid":"","lineage":"","restoreTxid":"","restoredSeq":0,"integrity":"","casSeq":0,"casTxid":"","verification":"none","image":"","casImage":""'; clocks
}
publish() {  # N...: commands N (0: a renewal) from sequence FIRST, ticketed at the NOW its checks read; debits RB RW RR before sending
  local ids="$*" n; PUTS=""
  CLK=([ticket]=$NOW) LB=$RB LW=$RW LR=$RR PART="" TXID="" LAST=$((FIRST - 1)); charge "$GI" "$RB" "$RW" "$RR"; PLANNING=0 TICKETED=$(($1 > 0))
  for n; do ((n == 0)) || PUTS+=",\"$n\":${PUT[n]}"; done
  timed commit group commands "$FIRST" "${ids// /,}" || { CLK[commitEnd]=0; return 1; }
  LAST=$(printf '%s' "$PART" | jq -se --argjson f "$FIRST" --arg ids "$ids" 'add.commands | select(map("\(.n)") == ($ids | split(" "))) | map(select(.seq))
    | select(length > 0 and map(.seq) == [range($f; $f + length)]) | $f + length - 1' 2>/dev/null) || { LAST=$((FIRST - 1)) CLK[commitEnd]=0 PART="" REASON=group-output; return 1; }
  timed sync sync "txid lineage" "$LAST" || return 1
  TXID="$(printf '%s' "$PART" | jq -rs 'add.txid | strings')"
  [[ "$TXID" =~ ^[0-9a-f]{16}$ ]] && check '.lineage == $l' || { REASON=sync-lineage; return 1; }
  timed restore verify "restoreTxid restoredSeq integrity verification image payloads" "$LAST" "$TXID" || return 1
  check '.restoreTxid == $t and .restoredSeq == $s and .integrity == "ok" and ($put == {} or .payloads == [.commands[] | select(.seq) | $put["\(.n)"].payloadSha256])' ||
    { REASON=verify-mismatch; return 1; }
  now; while ((NOW - LASTCAS < SPACING)); do rest $((LASTCAS + SPACING)); pump; done
  timed cas publish "casSeq casTxid casImage" "$LAST" "$TXID" || return 1
  check '.casSeq == $s and .casTxid == $t and .casImage == .image' || { REASON=cas-mismatch; return 1; }
  now; CLK[ack]=$NOW; position "${CLK[casEnd]}" "$LAST" "$TXID"
}
entry() {  # N...: publish, then settle: a published entry's charge becomes its use, a failure keeps all
  OUTCOME=published REASON="" FIRST=$((SEQ + 1))
  publish "$@" || OUTCOME=failed LB=0 LW=0 LR=0
  charge "$GI" $((-LB)) $((-LW)) $((-LR)); TICKETED=0
  SEQ=$LAST
}
block() {  # REASON: no later entry; the first waiting command is recorded with it, the others as lane-blocked
  local n; BLOCKED=1
  for ((n = 1; n <= CMDS; n++)); do [[ ${STATE[n]} != wait && ${STATE[n]} != ready ]] || { WHY[n]=${WHY[n]:-$1}; return; }; done
}
renew() {  # a renewal, as a published group of its own; the next grant opens at its ack
  PLANNING=1 REASON=""
  plan renewal && live || { PLANNING=0; block "renewal-$REASON"; return 1; }
  entry 0
  local t=0; [[ $OUTCOME != published ]] || t=${CLK[ack]}
  emit "{\"ev\":\"grant\",\"run\":$run,\"t\":$t,\"deadline\":$((t ? t + GMS : 0)),$(settled)}"
  [[ $OUTCOME == published ]] || { block "renewal-$REASON"; return 1; }
  GI=$((GI + 1)) DEADLINE=$((t + GMS)); QB[GI]=0 QW[GI]=0 QR[GI]=0
}
ready() { local n; MEM=(); for ((n = 1; n < HEAD && ${#MEM[@]} < GMAX; n++)); do [[ ${STATE[n]} != ready ]] || MEM+=("$n"); done; ((${#MEM[@]})); }
save() {  # every ready command as one group; 1 when the lane must block
  REASON=""; now
  if ! room 2 0 0 0 || ((NOW + MAXMS > DEADLINE)); then
    [[ $REASON != envelope ]] || { block envelope; return 1; }
    renew && [[ -z $BLOCKED ]] || return 1  # an upload may have failed, or met P12a, beside the renewal
    room 2 0 0 0 || { block "$REASON"; return 1; }
  fi
  PLANNING=1
  plan group || { PLANNING=0; block "$REASON"; return 1; }
  drain; live || { PLANNING=0; block "$REASON"; return 1; }
  ready; entry "${MEM[@]}"
  local ack=0 took="${MEM[*]}"; [[ $OUTCOME != published ]] || ack=${CLK[ack]}
  ((${CLK[commitEnd]} == 0)) || took="$(printf '%s' "$PART" | jq -rs 'add.commands | map(select(.seq).n) | join(" ")')"
  emit "{\"ev\":\"group\",\"run\":$run,\"first\":$FIRST,\"last\":$LAST,\"members\":[${took// /,}],$(settled)}"
  local why="$REASON" n
  for n in "${MEM[@]}"; do [[ " $took " == *" $n "* ]] || { WHY[n]=group-member; BLOCKED=1; }; done
  # shellcheck disable=SC2086  # took is a list of numbers
  record "$OUTCOME" "$why" "$FIRST" "$ack" $took
  [[ $OUTCOME == published ]] || BLOCKED=1
}
record() {  # OUTCOME REASON GROUP ACK N...: these commands' lines, with what the upload and the group reported for each
  local o="$1" why="$2" g="$3" ack="$4" n b w r up size got='{}'; shift 4
  ((g == 0)) || got="$(printf '%s' "$PART" | jq -cs 'add // {}')"
  for n; do STATE[n]=done; done
  for n; do
    size=0; read -r b w r up <<<"${UP[n]:-0 0 0 none}"; [[ $up == none ]] || size=${SIZE[n]}
    printf '{"ev":"cmd","run":%d,"n":%d,"kind":"%s","arrival":%d,"submit":%d,"outcome":"%s","reason":"%s","bytes":%d,"writes":%d,"requests":%d,"payloadSha256":"none","payloadBytes":0,"before":"none","after":"","dbBytes":0,"restoredPayloadSha256":"","upload":"%s","uploadStart":%d,"uploadEnd":%d,"group":%d,"seq":0,"ack":%d,"reservedBytes":%d,"reservedWrites":%d,"reservedRequests":%d,"put":%s}\n' \
      "$run" "$n" "${KIND[n]}" "${ARR[n - 1]}" "${SUBMIT[n]}" "$o" "${why:-${WHY[n]:-}}" "$b" "$w" "$r" "$up" "${SENT[n]:-0}" "${ENDED[n]:-0}" "$g" "$ack" \
      $((4 * size)) $((size ? 4 : 0)) $((size ? 8 : 0)) "${PUT[n]:-{\}}"
  done | jq -c --argjson got "$got" '([$got.commands[]? | select(.seq)] | to_entries | map({key: "\(.value.n)",
    value: (.value + {restoredPayloadSha256: ($got.payloads[.key]? // "")})}) | from_entries) as $m | . + .put + ($m["\(.n)"] // {}) | del(.put)' >>"$TRACE" || halt "trace write failed"
}

printf '{"ev":"trace","schema":"prifly/qualification/early-publication-trace/v2","procedureSha256":"%s","runnerSha256":"%s","evaluatorSha256":"%s","probeSha256":"%s","manifestSha256":"%s","priorBytes":%d,"priorRequests":%d}\n' \
  "$(sha "$PROC")" "$(sha "${BASH_SOURCE[0]}")" "$(sha "$HERE/fixture.go")" "$(sha "$PROBE")" "$(sha "$MANIFEST")" "$PB" "$PR" >"$TRACE"
call "" declare && ((w == 0 && 2 * (b + TB) <= GB && 2 * (r + TR) <= GR)) || halt "the probe declares no write-free plan use that leaves a grant two tickets: ${REASON:-$b bytes $w writes $r requests}"
DB=$b DR=$r
for ((run = 1; run <= RUNS; run++)); do
  prefix="${PREFIX}run$run-$(od -An -N6 -tx1 /dev/urandom | tr -d ' \n')/" QB=(0) QW=(0) QR=(0) GI=0 REASON="" PART="" POS=() PSEQ=() PTXID=() PIMG=() COV=0 HOLD="" SUSPECT=""
  now; DEADLINE=$((NOW + GMS)); emit "{\"ev\":\"grant\",\"run\":$run,\"t\":$NOW,\"deadline\":$DEADLINE}"
  room 1 0 0 0 && plan fixture || halt "run $run fixture: $REASON"
  T0=$PT LB=$RB LW=$RW LR=$RR PART=""; charge 0 "$RB" "$RW" "$RR"
  step "generator seed litestream dbBytes lineage txid verification image" fixture "$run" "$BUCKET" "$prefix" "$SEED" "$WORK/run$run" || halt "run $run fixture: $REASON"
  charge 0 $((-LB)) $((-LW)) $((-LR))
  LINEAGE="$(printf '%s' "$PART" | jq -rs 'add.lineage | strings')"
  [[ -n $LINEAGE ]] || halt "run $run fixture reported no lineage"
  emit "{\"ev\":\"run\",\"run\":$run,\"t0\":$T0,\"grant\":0,\"prefix\":\"$prefix\",\"lineage\":\"\",\"generator\":\"\",\"seed\":0,\"litestream\":\"\",\"dbBytes\":0,\"txid\":\"\",\"verification\":\"\",\"image\":\"\",\"bytes\":$((RB - LB)),\"writes\":$((RW - LW)),\"requests\":$((RR - LR))}"
  position "$T0" 0 "$(printf '%s' "$PART" | jq -rs 'add.txid | strings')"
  LASTCAS=$((-SPACING)) SEQ=0 NEXT=1 HEAD=1 BLOCKED="" ENDED=() WHY=() SENT=() GRANT=() UP=() PUT=()
  for ((n = 1; n <= CMDS; n++)); do
    SUBMIT[n]=$((T0 + ARR[n - 1])) STATE[n]=wait; read -r "KIND[n]" "SIZE[n]" <<<"${MIX[(n - 1) % ${#MIX[@]}]}"
  done
  while pump; [[ -z $BLOCKED ]] || ((UPLOADS + AUDITING)); do  # the lane is free here
    if [[ -n $BLOCKED ]]; then rest
    elif [[ -n $FULL ]]; then renew || :
    elif ready; then save || :
    elif ((HEAD > CMDS && UPLOADS + AUDITING == 0)); then break
    else rest; fi
  done
  [[ -z $HOLD ]] || block "$HOLD"
  for ((n = 1; n <= CMDS; n++)); do [[ ${STATE[n]} == done ]] || { WHY[n]=${WHY[n]:-lane-blocked}; record failed "" 0 0 "$n"; }; done
  for n in "${!QB[@]}"; do echo "GRANT run $run grant $n bytes ${QB[n]} writes ${QW[n]} requests ${QR[n]}"; done
  NEXT=$((CMDS + 1)) HEAD=$NEXT
done
report; trap - EXIT
exec "$WORK/fixture" "$PROC" "$TRACE"
