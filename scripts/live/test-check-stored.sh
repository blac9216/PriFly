#!/usr/bin/env bash
# Local proof for check-stored.sh and check-stored.yml: databases that the pinned Litestream replicated, served by the Q13 probe
# proof's S3 stand-in, which checks every request's signature and logs it. It is not R2, and whether R2 lets a read-only,
# prefix-limited key list its own prefix shows only in the live job. Needs: go first on PATH, curl, python3, and LITESTREAM
# naming the pinned executable, or the network for scripts/live/litestream-install.sh. LIVE and WF may name scratch copies.
# shellcheck disable=SC2016  # the curl shim expands its own variables
set -euo pipefail
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
LIVE="${LIVE:-$HERE}" WF="${WF:-$HERE/../../.github/workflows/check-stored.yml}"
work="$(mktemp -d)" pid=""
trap 'kill $pid 2>/dev/null || :; rm -rf -- "$work"' EXIT
export NO_PROXY=127.0.0.1 no_proxy=127.0.0.1 PAUSE=0
[[ -n "${LITESTREAM:-}" ]] || LITESTREAM="$(bash "$HERE/litestream-install.sh" --into "$work/ls")"
fails=0
same() { if [[ "$2" == "$3" ]]; then echo "ok   $1"; else echo "FAIL $1: want $2, got $3"; sed 's/^/     | /' "$work/out"; fails=$((fails + 1)); fi; }
: >"$work/out"

# Six replicas of three positions each: good, one with a value that breaks the CHECK rule, one with a broken reference, one
# without any CHECK rule; and good again with a snapshot, whose chain is one file at position 3.
for db in good value reference norule snapshot; do
  mkdir "$work/$db"
  for n in 1 2 3; do
    python3 -I - "$work/$db/db" "$db" "$n" <<'PY'
import sqlite3, sys
path, kind, n = sys.argv[1:]
db = sqlite3.connect(path)
db.execute("PRAGMA journal_mode = WAL"); db.execute("PRAGMA ignore_check_constraints = ON")
if n == "1":
    db.execute("CREATE TABLE work_item (id INTEGER PRIMARY KEY, state TEXT" + (")" if kind == "norule" else " CHECK (state IN ('ready', 'done')))"))
    db.execute("CREATE TABLE attempt (id INTEGER PRIMARY KEY, item INTEGER REFERENCES work_item (id))")
db.execute("INSERT INTO work_item VALUES (?, ?)", (int(n), "secret-value" if kind == "value" and n == "2" else "ready"))
db.execute("INSERT INTO attempt VALUES (?, ?)", (int(n), 99 if kind == "reference" and n == "2" else int(n)))
db.commit()
PY
    snap=(); [[ "$db$n" != snapshot3 ]] || snap=(-force-snapshot)
    "$LITESTREAM" replicate -once "${snap[@]}" "$work/$db/db" "file://$work/$db/replica" >"$work/$db/log" 2>&1
  done
  "$LITESTREAM" restore -o "$work/$db/restored" "file://$work/$db/replica" >"$work/$db/log" 2>&1
done
"$LITESTREAM" restore -txid 0000000000000002 -o "$work/earlier" "file://$work/good/replica" >"$work/good/log" 2>&1
earlier="$(sha256sum "$work/earlier" | cut -c1-64)"
sum() { sha256sum "$work/$1/restored" | cut -c1-64; }

F=prifly-458-7/ T=0000000000000003 store="$work/s3"
go build -o "$work/standin" "$HERE/../../tests/qualification/early_publication/s3-standin.go"
put() { cp "$2" "$store/objects/$(printf %s "$F$1" | od -An -v -tx1 | tr -d ' \n')"; }  # key in the folder, file
stage() {  # round, replica, folder's name: stores its files as the paid run's Litestream names them
  local f; for f in "$work/$2/replica/ltx"/*/*.ltx; do put "$3/$(printf %04d "$(basename "$(dirname "$f")")")/$(basename "$f")" "$f"; done
  echo "round $1 $T 9 $(sum "$2")" >>"$work/subject"
}
A=run1-aaaaaaaaaaaa B=run2-bbbbbbbbbbbb C=run3-cccccccccccc
three() { rm -rf "$store"; mkdir -p "$store/objects"; echo "folder $F" >"$work/subject"; stage 1 "$1" $A; stage 2 "$2" $B; stage 3 "$3" $C; }
drop() { rm "$store/objects/$(printf %s "$F$1" | od -An -v -tx1 | tr -d ' \n')"; }
key() {  # what the claims say: scope, prefix, seconds
  local jwt; jwt="h.$(printf '{"scope":"%s","paths":{"prefixPaths":["%s"],"objectPaths":[]},"iat":5,"exp":%s}' "$1" "$2" "$(($3 + 5))" | base64 -w0 | tr '+/' '-_' | tr -d =).s"
  printf 'R2_ACCESS_KEY_ID=kid-1\nR2_SECRET_ACCESS_KEY=hidden-1\nR2_SESSION_TOKEN=%s\nR2_ENDPOINT=http://127.0.0.1:%s\nR2_BUCKET=live\n' \
    "$(printf 'jwt/%s' "$jwt" | base64 -w0)" "$port" >"$work/keys"
}
run() {  # [assignment...]: rc, the results per round, the output; every log line and key is checked in each call
  rm -f "$work/port" "$store/requests.log"
  "$work/standin" "$work/port" "$store" kid-1 hidden-1 live 2>"$work/standin.log" & pid=$!
  while [[ ! -s "$work/port" ]]; do sleep 0.05; done
  port="$(cat "$work/port")"; key "${SCOPE:-object-read-only}" "${PREFIX:-$F}" "${TTL:-3600}"
  set +e; env "$@" bash "$LIVE/check-stored.sh" --subject "$work/subject" --keys "$work/keys" --litestream "$LITESTREAM" --work "$work/w" >"$work/out" 2>&1; rc=$?; set -e
  kill "$pid"; wait "$pid" 2>/dev/null || :; pid=""
  got="$rc $(sed -nE 's/^  result: ([A-Z]+), requests sent: ([0-9]+)$/\1:\2/p' "$work/out" | paste -sd' ')"
  if [[ "$rc" == 20 ]]; then got="20 $([[ -s "$store/requests.log" ]] && echo sent || echo "none sent")"; return; fi
  same "  sent equals received, all GET; no key or value shown; nothing kept" "$(sed -nE 's/^requests sent: ([0-9]+), .*/\1/p' "$work/out") 0 0 gone" \
    "$(wc -l <"$store/requests.log") $(grep -vc '^GET ' "$store/requests.log" || :) $(grep -cE "hidden-1|kid-1|secret-value|NOT A STATE|$(sed -n 's/^R2_SESSION_TOKEN=//p' "$work/keys")" "$work/out" || :) $([[ -e "$work/w" ]] && echo kept || echo gone)"
}
says() { same "$1" 1 "$(grep -cxF -- "$2" "$work/out" || :)"; }

three good snapshot good; run
same "three sound rounds pass, and a snapshot shortens its round's chain" "0 OK:4 OK:2 OK:4" "$got"
says "the last line" "PASS: OK OK OK, control caught in each"
says "the key's claims are shown" "key: object-read-only $F 3600 s"
same "position, digest, CHECK rules, foreign keys and control are shown for each round" "3 3 3 3" \
  "$(for l in "  restored position $T (sequence 9): SHA-256 .*, as published" "  integrity check, CHECK rules in force: ok *" "  foreign-key violations: 0" "  control, .*: caught"; do grep -cx "$l" "$work/out"; done | paste -sd' ')"
same "the files are shown as levels and ranges" "0000:1-1 0000:2-2 0000:3-3|0009:1-3|0000:1-1 0000:2-2 0000:3-3" "$(sed -n 's/^  files read.*ranges: //p' "$work/out" | paste -sd'|')"

sed -i "s/^round 1 .*/round 1 0000000000000002 9 $earlier/" "$work/subject"; run
same "a round whose files go on past its position is restored at the position" "0 OK:3 OK:2 OK:4" "$got"

three value good reference; run
same "a broken CHECK rule and a broken reference fail, each in its round" "3 BROKEN:4 OK:4 BROKEN:4" "$got"
says "the CHECK rule is named, with no value" "  integrity check, CHECK rules in force: CHECK constraint failed in work_item (1 findings)"
says "the reference is counted" "  foreign-key violations: 1"

three good good good; sed -i "s/^round 1 .*/round 1 $T 9 $(sum value)/" "$work/subject"; echo "1 GET .*$B/.*ltx" >"$store/fail-every"; run
same "another digest is broken, a storage failure is unread, and both rounds are shown" "3 BROKEN:4 UNREAD:5 OK:4" "$got"
same "and the output says so, with the published one" 1 "$(grep -c "NOT the published $(sum value)\$" "$work/out")"
same "a digest that differs doesn't skip the other checks" 2 "$(grep -c 'CHECK rules in force: ok' "$work/out")"

three good good good; drop "$B/0000/0000000000000002-0000000000000002.ltx"; for k in 1 2 3; do drop "$C/0000/000000000000000$k-000000000000000$k.ltx"; done; run
same "a gap and an absent folder are missing" "3 OK:4 MISSING:1 MISSING:1" "$got"
three good good good; stage 1 good run1-dddddddddddd; sed -i '$d' "$work/subject"; run
says "two folders for one round are missing, never chosen between" "  2 folders hold files of this round, not 1"

three good good good; put "$A/0000/0000000000000002-0000000000000002.ltx" "$work/value/replica/ltx/0/0000000000000003-0000000000000003.ltx"; run
same "files that Litestream can't restore are broken" "3 BROKEN:4 OK:4 OK:4" "$got"

three good good good; echo "2 GET .*" >"$store/fail-every"; run
same "a brief failure is repeated and counted" "0 OK:8 OK:8 OK:8" "$got"
echo "1 GET .*" >"$store/fail-every"; run
same "a failing store is unread, after four sends a round" "4 UNREAD:4 UNREAD:4 UNREAD:4" "$got"
rm "$store/fail-every"; run MAX_REQUESTS=6
same "the request limit stops the reads" "4 OK:4 UNREAD:2 UNREAD:0" "$got"

for i in $(seq 1000); do put "$A/!$i" /dev/null; done; run
same "a listing of more than one page is read whole" "0 OK:5 OK:4 OK:4" "$got"

mkdir "$work/bin"  # listings that don't say whether more pages follow
printf '#!/usr/bin/env bash\nset -e; %q "$@"; for a; do [[ "$a" != *list0.xml ]] || sed -i "s|<IsTruncated>.*</IsTruncated>||" "$a"; done\n' "$(command -v curl)" >"$work/bin/curl"; chmod +x "$work/bin/curl"
three good good good; run PATH="$work/bin:$PATH"
same "a listing that doesn't say it is whole is unread, not missing" "4 UNREAD:1 UNREAD:1 UNREAD:1" "$got"

three norule good good; run
same "a control that isn't caught fails the job" "5 OK:4 OK:4 OK:4" "$got"
says "and the output says so" "  control, a value that breaks a CHECK rule in a scratch copy: NOT CAUGHT"

three good good good
SCOPE=object-read-write run; same "a key that can write is refused, with no request" "20 none sent" "$got"
PREFIX=prifly-458- run; same "a wider folder is refused, with no request" "20 none sent" "$got"
TTL=7200 run; same "a longer key is refused, with no request" "20 none sent" "$got"

same "check-stored.txt names the run's folder and three rounds" "folder prifly-458-52248711470/ 3" \
  "$(head -n1 "$HERE/check-stored.txt") $(grep -cE '^round [123] 00000000000000b4 153 [0-9a-f]{64}$' "$HERE/check-stored.txt")"
code="$(grep -v '^ *#' "$WF")"
same "check-stored.yml: started by hand only, read permission only, one job, in the approved environment" \
  "on:|  workflow_dispatch:|permissions:|  contents: read|concurrency:|  group: check-stored|jobs:|  check:|    runs-on: ubuntu-24.04|    environment: live-probe|    timeout-minutes: 30|    steps:" \
  "$(sed -n '/^on:/,/^    steps:/p' <<<"$code" | paste -sd'|')"
same "check-stored.yml: the parent token reaches one step, which signs the read key" \
  "1|        run: bash scripts/live/r2-mint.sh --scope read --issue 458 --run 52248711470 --hours 1 --out \"\$RUNNER_TEMP/read.env\"" \
  "$(grep -c 'secrets\.' <<<"$code")|$(grep -A1 'secrets\.R2_PARENT_TOKEN' <<<"$code" | tail -n1)"
same "check-stored.yml: the only action is the checkout" 1 "$(grep -c 'uses: ' <<<"$code")"

echo "$fails failed"
((fails == 0))
