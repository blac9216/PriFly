#!/usr/bin/env bash
# Local fake probe for test-publication.sh: no Litestream, R2, network or credential. It appends each call's
# argv and the ledger file it sees ($FAKE_STATE/../ledger.json) to $FAKE_STATE/calls, and the use of each call but
# declare that ends to $FAKE_STATE/received. FAKE_MODE lists faults MODE@RUN:KEY. KEY is a sequence at sync, verify and publish:
# lineage, short-txid, over-use, garbage (sync reports another lineage, a 1-digit T, use past its reservation, a use
# that is not a count), hang (sync ignores TERM and sleeps 3s), restore-txid, restore-seq, integrity, payload (verify
# reports another T, sequence, integrity or payload), cas-seq, cas-txid, cas-image (publish reads back another
# sequence, T or image), cas-lost (publish exits 1). At group it is the first command N (0: a renewal): exit1 (reports,
# then exits 1), ledger, ledger-dir (makes the ledger file unwritable, or a directory), term (signals the runner), and
# no-commit is keyed by any member that does not commit. KEY 0 at the fixture: trace (makes the trace unwritable),
# no-lineage, fixture-over (use past its plan). KEY fixture, renewal or groupK (the run's K-th group) at a plan: huge
# (bound past the ticket maxima), badplan (a bound that is not a count), greedy (use past the declared), plan-write.
# Any of N at group, pN at command N's upload and these plan keys take slow (FAKE_SLOW s of real time, 0.6 unless set),
# jump (0.3 s, then moves the virtual clock FAKE_JUMP ms, 700 s unless set) and die (0.3 s, then is killed). Such an
# upload uses 1 request, not 2. put-over, put-twice and put-thrice@RUN:pN use a byte, a write
# or a request past the reservation of N's upload.
# aK is the run's K-th audit: it takes slow, jump and die, mismatch (restores another image), plan-write and over-use. An audit restores
# what the fixture step or the verify of the sequence it names reported. FAKE_GATE lists KEY|FILE|REGEX, split by ";": the call
# KEY (one of the keys above, or its verb and sequence at sync, verify and publish) first waits until a line of
# $FAKE_STATE/FILE matches. Each call adds its KEY to $FAKE_STATE/done at its end; a renewal's publish adds "renewed".
# plan-writes@0:declare and bigplan@0:declare declare a plan write, or 200 MiB of plan use; heavy@RUN:K declares
# 110 MiB of plan use and spends it on that run's first K plans; bulk@RUN:K gives its first K groups FAKE_BULK bytes, 200 MiB
# unless set, and until then plans a renewal as large.
set -euo pipefail
st="$FAKE_STATE" mode=" ${FAKE_MODE:-} " verb="$1" run="${2:-0}" gets=2 KEY=""
echo "$* $(tr -d '\n' 2>/dev/null <"$st/../ledger.json")" >>"$st/calls"
use() { echo "$KEY" >>"$st/done"; printf '"bytes":%d,"writes":%d,"requests":%d}\n' "$@"; [[ $verb == declare ]] || echo "$1 $3" >>"$st/received"; }
hit() { [[ "$mode" == *" $1@$run:$2 "* ]]; }
alt() { if hit "$1" "$2"; then echo "$3"; else echo "$4"; fi; }  # MODE KEY FAULTY NORMAL
gate() {  # KEY: the waits of FAKE_GATE
  local g; KEY="$1"
  while read -r -d ';' g; do
    [[ $g != "$1|"* ]] || { g="${g#*|}"; until grep -qE "${g#*|}" "$st/${g%%|*}" 2>/dev/null; do command -p sleep 0.05; done; command -p sleep 0.2; }
  done <<<"${FAKE_GATE:-};"
}
timing() {  # KEY: its gate, then the faults of time and death
  gate "$1"
  hit slow "$1" || hit jump "$1" || hit die "$1" || return 0
  gets=1; command -p sleep "$(hit slow "$1" && echo "${FAKE_SLOW:-0.6}" || echo 0.3)"
  ! hit jump "$1" || { flock 9; echo $(($(cat "$VCLOCK") + ${FAKE_JUMP:-700000})) >"$VCLOCK"; } 9>>"$VCLOCK.lock"
  ! hit die "$1" || kill -KILL $$
}
count() { local k; k=$(($(cat "$st/$1-$run" 2>/dev/null || echo 0) + 1)); echo "$k" | tee "$st/$1-$run"; }
first() { local k="${mode#* "$1"@"$run":}"; [[ "$k" != "$mode" && $(cat "$st/$1-$run" 2>/dev/null || echo 0) -lt "${k%% *}" ]]; }  # MODE: this run's first K
heavy=0 bulk=0; ! first heavy || heavy=$((110 << 20)); ! first bulk || bulk=${FAKE_BULK:-$((200 << 20))}
sum() { sha256sum <<<"$1" | cut -d' ' -f1; }
case "$verb" in
  declare) printf '{'; use "$(alt bigplan declare $((200 << 20)) "$([[ "$mode" == *" heavy@"* ]] && echo $((110 << 20)) || echo 0)")" "$(alt plan-writes declare 1 0)" 1 ;;
  plan) key="$3"; [[ $key != group ]] || key="group$(count group)"
    timing "$key"; ((heavy == 0)) || count heavy >/dev/null
    case "$3" in fixture) b=52494336 w=2 r=9 ;; renewal) b=$((bulk + 8192)) w=4 r=20 ;; *) b=$((bulk + 65536)) w=8 r=40 ;; esac
    printf '{"planBytes":%d,"planWrites":%d,"planRequests":%d,' "$(alt huge "$key" 268435457 "$(alt badplan "$key" -1 "$b")")" "$w" "$r"; use "$heavy" "$(alt plan-write "$key" 1 0)" "$(alt greedy "$key" 2 1)" ;;
  fixture) lineage="lineage-$(sum "$4" | cut -c1-12)"; echo "$lineage" >"$st/lineage-$run"
    ! hit trace 0 || { rm "$st/../work/trace.jsonl" && mkdir "$st/../work/trace.jsonl"; }
    sum "$4" >"$st/image-$run-0"
    printf '{"generator":"fake-gen-v1","seed":%d,"litestream":"0.5.20","dbBytes":52428800,"txid":"0000000000000001","verification":"FULL","image":"%s","lineage":"%s",' \
      "$5" "$(sum "$4")" "$(alt no-lineage 0 "" "$lineage")"
    use "$(alt fixture-over 0 52494337 52494336)" 2 9 ;;
  artifact) timing "p$3"; sum "$run-$3" >"$st/payload-$run-$3"
    printf '{"payloadSha256":"%s","payloadBytes":%d,' "$(sum "$run-$3")" "$5"; use "$(alt put-over "p$3" $((4 * $5 + 1)) "$5")" "$(alt put-twice "p$3" 5 1)" "$(alt put-thrice "p$3" 9 "$gets")" ;;
  group) seq=$3 n1="${4%%,*}" list=""
    ! hit ledger "$n1" || mkdir "$st/../ledger.json.new"
    ! hit ledger-dir "$n1" || { rm "$st/../ledger.json" && mkdir "$st/../ledger.json"; }
    ! hit term "$n1" || { read -r _ _ _ runner _ <"/proc/$PPID/stat"; kill -TERM "$runner"; }  # this call's parent is the runner's child
    timing "$n1"; : >"$st/members"; [[ $n1 == 0 ]] || ((bulk == 0)) || count bulk >/dev/null
    for n in ${4//,/ }; do
      if hit no-commit "$n"; then list+=",{\"n\":$n,\"error\":\"refused\"}"; continue; fi
      s="$(cat "$st/state-$run" 2>/dev/null || echo 0)"; ((n == 0)) || echo $((s + 1)) >"$st/state-$run"  # a renewal changes no state
      list+=",{\"n\":$n,\"seq\":$seq,\"before\":\"s$s\",\"after\":\"s$((s + 1))\",\"dbBytes\":$((52428800 + seq * 4096))}" seq=$((seq + 1))
      echo "\"$(cat "$st/payload-$run-$n" 2>/dev/null)\"" >>"$st/members"
    done
    ((seq > $3)) || exit 1
    printf '{"commands":[%s],' "${list:1}"; use "$([[ $n1 == 0 ]] && echo 0 || echo "$bulk")" 0 0; ! hit exit1 "$n1" || exit 1 ;;
  sync) gate "sync$3"; hit hang "$3" && { trap '' TERM; sleep 3; }
    printf '{"txid":"%s","lineage":"%s",' "$(alt short-txid "$3" 5 "$(printf %016x "$3")")" "$(alt lineage "$3" other-lineage "$(cat "$st/lineage-$run")")"
    use 4096 1 "$(alt over-use "$3" 100000 "$(alt garbage "$3" -1 3)")" ;;
  verify) gate "verify$3"; sum "$run-$3" | tee "$st/image" >"$st/image-$run-$3"
    printf '{"restoreTxid":"%s","restoredSeq":%d,"verification":"INCREMENTAL","image":"%s","payloads":[%s],"integrity":"%s",' "$(alt restore-txid "$3" 0000000000000000 "$4")" \
      "$(alt restore-seq "$3" $(($3 - 1)) "$3")" "$(cat "$st/image")" "$(alt payload "$3" '"other"' "$(paste -sd, "$st/members")")" "$(alt integrity "$3" corrupt ok)"
    use 0 0 10 ;;
  publish) gate "publish$3"; [[ $(cat "$st/members") != '""' ]] || KEY=renewed; hit cas-lost "$3" && exit 1
    printf '{"casSeq":%d,"casTxid":"%s","casImage":"%s",' "$(alt cas-seq "$3" $(($3 - 1)) "$3")" "$(alt cas-txid "$3" 0000000000000000 "$4")" "$(alt cas-image "$3" other "$(cat "$st/image")")"
    use 256 1 2 ;;
  audit) key="a$(count audit)"; timing "$key"
    printf '{"auditSeq":%d,"auditTxid":"%s","restoredImage":"%s",' "$3" "$4" "$(alt mismatch "$key" other "$(cat "$st/image-$run-$3")")"; use 0 "$(alt plan-write "$key" 1 0)" "$(alt over-use "$key" 2049 12)" ;;
esac
