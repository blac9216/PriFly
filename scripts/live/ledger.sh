#!/usr/bin/env bash
# The two shared ledgers a live probe charges, kept as files in a store directory: p12a.json, the
# {"bytes":N,"requests":N} that publication.sh --ledger reads (P12a's shared cumulative R2 envelope), and
# harness.json, {"seconds":N} of aggregate subscribed harness use against P12a's 2 h. The contents are
# counts, never secrets. This script only does the arithmetic on local files; live-probe.yml moves the store
# to and from R2 (prifly-ledger/, with the job's keys) through r2-ledger.sh, and a rehearsal keeps a local one.
# Usage:
#   ledger.sh check-p12a --store DIR --procedure FILE
#       refuses unless the prior use L is below publication.json's envelope on both counts
#   ledger.sh precharge-p12a --store DIR --procedure FILE --prior OUT
#       writes L to OUT, for publication.sh --ledger, then writes the envelope itself (8 GiB, 100,000
#       requests) to the store, so the whole remainder stays charged while the run is unresolved
#   ledger.sh settle-p12a --store DIR --final FILE --requests N
#       after a normal exit of publication.sh: replaces the store's copy with publication.sh's final ledger
#       plus N, the ledger's own R2 requests in this run. After any other exit the caller does not call this,
#       and the full charge stands until an owner-approved inventory reconciles it (P12b).
#   ledger.sh add-requests --store DIR --requests N
#       adds N requests to the store's p12a.json (a run that did not run publication.sh still charges its
#       ledger reads and writes)
#   ledger.sh check-harness --store DIR --allowance-s A
#       refuses unless 7200 - used >= 3600 + A: a run needs 60 minutes plus the cleanup allowance
#   ledger.sh precharge-harness --store DIR --allowance-s A --prior OUT
#       the same check, then writes used to OUT and used + 3600 + A to the store, the charge that stands
#       if the job never sees the harness exit
#   ledger.sh settle-harness --store DIR --prior FILE --seconds S
#       replaces that charge with the prior use plus S, the measured wall-clock seconds
# Every ledger document must be exactly one object with exactly those keys, each a whole number below 2^53;
# anything else refuses. Exit: 0 done; 20 refused (nothing written).
set -euo pipefail

HARNESS_BUDGET=7200 HARNESS_STEP=3600
refuse() { echo "REFUSED: ledger: $*"; exit 20; }
count='type == "number" and . >= 0 and . < 9007199254740992 and . == floor'
read_doc() {  # FILE, sorted key list as JSON: sets VALS to the values in key order, or refuses
  local out
  out="$(jq -rs --argjson keys "$2" "select(length == 1) | .[0] | select(type == \"object\" and (keys == \$keys))
    | select(all(.[]; $count)) | [.[]] | map(tostring) | join(\" \")" "$1" 2>/dev/null)" || out=""
  [[ -n "$out" ]] || refuse "$1 must hold exactly one $(jq -c 'map({(.): "N"}) | add' <<<"$2")"
  read -ra VALS <<<"$out"
}
atomic() { local f="$1"; shift; printf '%s\n' "$*" >"$f.new" && mv -f "$f.new" "$f"; }

cmd="${1:-}"; shift || true
STORE="" PROC="" PRIOR="" FINAL="" N="" A="" S=""
while (($#)); do
  [[ $# -ge 2 ]] || refuse "$1 needs a value"
  case "$1" in
    --store) STORE="$2" ;; --procedure) PROC="$2" ;; --prior) PRIOR="$2" ;; --final) FINAL="$2" ;;
    --requests) N="$2" ;; --allowance-s) A="$2" ;; --seconds) S="$2" ;; *) refuse "unknown argument $1" ;;
  esac
  shift 2
done
[[ -n "$STORE" && -d "$STORE" ]] || refuse "--store must name a directory"
whole() { [[ "$2" =~ ^(0|[1-9][0-9]{0,14})$ ]] || refuse "$1 must be a whole number"; }
envelope() {
  local out; [[ -n "$PROC" ]] || refuse "--procedure is required"
  out="$(jq -r ".envelope | select((.bytes | $count) and (.requests | $count) and .bytes > 0 and .requests > 0)
    | \"\(.bytes) \(.requests)\"" "$PROC" 2>/dev/null)" || out=""
  [[ -n "$out" ]] || refuse "$PROC holds no envelope"; read -r EB ER <<<"$out"
}
p12a() { read_doc "$STORE/p12a.json" '["bytes","requests"]'; B="${VALS[0]}" R="${VALS[1]}"; }
harness() { read_doc "$STORE/harness.json" '["seconds"]'; U="${VALS[0]}"; }
need_harness() {
  whole --allowance-s "$A"; harness
  ((HARNESS_BUDGET - U >= HARNESS_STEP + A)) ||
    refuse "harness use of ${U}s leaves $((HARNESS_BUDGET - U))s, under the ${HARNESS_STEP}s step plus the ${A}s cleanup allowance"
}

case "$cmd" in
  check-p12a)
    envelope; p12a
    ((B < EB && R < ER)) || refuse "prior P12a use of $B bytes and $R requests is at the $EB-byte or $ER-request envelope"
    echo "p12a: prior use $B bytes, $R requests; envelope $EB bytes, $ER requests" ;;
  precharge-p12a)
    envelope; p12a; [[ -n "$PRIOR" ]] || refuse "--prior is required"
    ((B < EB && R < ER)) || refuse "prior P12a use of $B bytes and $R requests is at the $EB-byte or $ER-request envelope"
    atomic "$PRIOR" "{\"bytes\":$B,\"requests\":$R}"
    atomic "$STORE/p12a.json" "{\"bytes\":$EB,\"requests\":$ER}"
    echo "p12a: pre-charged to the envelope; publication.sh is given the prior use" ;;
  settle-p12a)
    whole --requests "$N"; [[ -n "$FINAL" ]] || refuse "--final is required"
    read_doc "$FINAL" '["bytes","requests"]'; FB="${VALS[0]}" FR="${VALS[1]}"
    atomic "$STORE/p12a.json" "{\"bytes\":$FB,\"requests\":$((FR + N))}"
    echo "p12a: settled at publication.sh's final ledger plus $N ledger request(s)" ;;
  add-requests)
    whole --requests "$N"; p12a
    atomic "$STORE/p12a.json" "{\"bytes\":$B,\"requests\":$((R + N))}"
    echo "p12a: $N ledger request(s) added" ;;
  check-harness)
    need_harness; echo "harness: prior use ${U}s of ${HARNESS_BUDGET}s" ;;
  precharge-harness)
    need_harness; [[ -n "$PRIOR" ]] || refuse "--prior is required"
    atomic "$PRIOR" "{\"seconds\":$U}"
    atomic "$STORE/harness.json" "{\"seconds\":$((U + HARNESS_STEP + A))}"
    echo "harness: pre-charged ${HARNESS_STEP}s plus the ${A}s allowance" ;;
  settle-harness)
    whole --seconds "$S"; [[ -n "$PRIOR" ]] || refuse "--prior is required"
    read_doc "$PRIOR" '["seconds"]'; PU="${VALS[0]}"
    atomic "$STORE/harness.json" "{\"seconds\":$((PU + S))}"
    echo "harness: settled at the prior use plus ${S}s measured" ;;
  *) refuse "usage: ledger.sh check-p12a|precharge-p12a|settle-p12a|add-requests|check-harness|precharge-harness|settle-harness ..." ;;
esac
