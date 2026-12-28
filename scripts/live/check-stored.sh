#!/usr/bin/env bash
# Checks the files that paid run 52248711470 (#458) left in R2, for check-stored.yml. For each round it reads the replica's
# files up to the round's last published position, has the pinned Litestream restore them, requires the digest that the
# run's trace recorded, and runs SQLite's integrity check with the CHECK rules in force. The probe's own check of each
# copy opened it read-only, and there SQLite skips those rules.
# Storage is only read: `fetch` below is the one place that sends a request, always a GET, and the key is refused unless
# its own claims say read only, this run's folder and one hour. Litestream works on local files and never holds the key.
# Usage: check-stored.sh --subject FILE --keys FILE --litestream EXE --work DIR
#   subject: "folder FOLDER/", then per round: "round NUMBER POSITION SEQUENCE SHA256" (check-stored.txt)
#   keys: from r2-mint.sh --scope read. DIR must not exist; it is removed at the end, and nothing is kept.
# The output holds no key, row or value, and no time. Nor does it say which files were read: Litestream merges files by
# fixed periods, so their ranges would show how fast the saves came. Per round it gives one result: OK; BROKEN (read, but
# the restore, the digest, the integrity check or the foreign keys are wrong); MISSING (no unbroken chain of files to the
# position is stored); UNREAD (storage did not answer, or the request limit was reached). A failed round never stops the next.
# Exit: 0 every round OK and the control caught in each; 3 a round BROKEN or MISSING; 4 none of those, but one UNREAD; 5 the
# control was not caught, so an OK proves nothing; 2 usage; 20 refused before any request.
set -euo pipefail
[[ $# -eq 8 && "$1 $3 $5 $7" == "--subject --keys --litestream --work" ]] ||
  { echo "usage: check-stored.sh --subject FILE --keys FILE --litestream EXE --work DIR" >&2; exit 2; }
SUBJECT="$2" KEYS="$4" LS="$6" WORK="$8"
# The run's three rounds have 180 positions each. With no merged file at all that is 540 files and three listings, 543 reads.
MAX_REQUESTS="${MAX_REQUESTS:-600}" PAUSE="${PAUSE:-1.1}"  # P4's repeats: at most 4 sends, 1.1, 2.2 and 4.4 s apart
refuse() { echo "REFUSED: check-stored: $*"; exit 20; }
# shellcheck disable=SC1090  # a key file written by r2-mint.sh
source "$KEYS"
FOLDER="$(sed -n 's/^folder //p' "$SUBJECT")"
claims="$(base64 -d <<<"${R2_SESSION_TOKEN:-}" 2>/dev/null | python3 -I -c '
import base64, json, sys
c = json.loads(base64.urlsafe_b64decode(sys.stdin.read().split(".")[1] + "=="))
print(c["scope"], ",".join(c["paths"]["prefixPaths"] + c["paths"]["objectPaths"]), c["exp"] - c["iat"], "s")' 2>/dev/null)" || refuse "the key's claims can't be read"
[[ -n "$FOLDER" && "$claims" == "object-read-only $FOLDER 3600 s" ]] || refuse "the key is '$claims', not read only, for $FOLDER, for one hour"
echo "key: $claims"
echo "Litestream $("$LS" version), SQLite $(python3 -I -c 'import sqlite3; print(sqlite3.sqlite_version)')"
mkdir -m 700 "$WORK"
trap 'rm -rf -- "$WORK"' EXIT
sent=0

fetch() {  # path with its query, output file: one object or listing, whole; every send is counted before it goes
  local try code
  for try in 1 2 3 4; do
    ((sent < MAX_REQUESTS)) || { echo "  the limit of $MAX_REQUESTS requests is reached"; return 1; }
    sent=$((sent + 1))
    code="$(printf 'user = "%s:%s"\nheader = "x-amz-security-token: %s"\n' "$R2_ACCESS_KEY_ID" "$R2_SECRET_ACCESS_KEY" "$R2_SESSION_TOKEN" |
      curl --config - --silent --get --max-time 120 --aws-sigv4 aws:amz:auto:s3 --output "$2" --write-out '%{http_code}' "$R2_ENDPOINT/$R2_BUCKET$1")" ||
      code="no whole answer ($code)"
    [[ "$code" != 200 ]] || return 0
    echo "  a read got: $code"
    [[ "$code" =~ ^(no\ whole.*|408|429|5..)$ ]] || return 1
    ((try == 4)) || sleep "$(python3 -I -c "print($PAUSE * 2 ** ($try - 1))")"
  done
  return 1
}

# From a listing's pages: "next TOKEN" if there is one more page. Otherwise a short, unbroken chain of files from position 1
# to the round's position, one key per line, or "none", with why.
PLAN='
import re, sys, urllib.parse, xml.etree.ElementTree as ET
prefix, target, pages = sys.argv[1], int(sys.argv[2], 16), [ET.parse(p).getroot() for p in sys.argv[3:]]
text = lambda e, name: next((x.text for x in e.iter() if x.tag.split("}")[-1] == name), None)
if text(pages[-1], "IsTruncated") == "true":
    print("next", urllib.parse.quote(text(pages[-1], "NextContinuationToken"), safe="")); sys.exit()
assert text(pages[-1], "IsTruncated") == "false"
files, folders = {}, set()
for key in (x.text for p in pages for x in p.iter() if x.tag.split("}")[-1] == "Key"):
    m = re.fullmatch(re.escape(prefix) + r"([0-9a-f]{12})/(000[0-9])/([0-9a-f]{16})-([0-9a-f]{16})\.ltx", key)
    if m:
        folders.add(m[1]); files.setdefault(int(m[3], 16), []).append((int(m[4], 16), key))
if len(folders) != 1:
    print("none:", len(folders), "folders hold files of this round, not 1"); sys.exit()
best = {0: []}  # a position that a chain reaches, to its files; the file that starts earliest to end there wins
for start in sorted(files):
    for end, key in sorted(files[start]):
        if start - 1 in best:
            best.setdefault(end, best[start - 1] + [key])
print("\n".join(best[target]) if target in best else "none: no unbroken chain of files from the first position to " + sys.argv[2])'

# The same check for the restored file and for the control: an ordinary connection, on which SQLite tests the CHECK rules.
CHECK='
import shutil, sqlite3, sys
def check(path):
    db = sqlite3.connect(path)
    try:
        found = [r[0] for r in db.execute("PRAGMA integrity_check")]
        return found, len(db.execute("PRAGMA foreign_key_check").fetchall())
    except sqlite3.DatabaseError as e:
        return [f"SQLite cannot read it: {type(e).__name__}"], 0
    finally:
        db.close()
path, control = sys.argv[1], sys.argv[1] + ".control"
shutil.copyfile(path, control)
found, foreign = check(path)
print("  integrity check, CHECK rules in force:", "; ".join(found[:5]), f"({len(found)} findings)" if found != ["ok"] else "")
print("  foreign-key violations:", foreign)
caught = False
try:
    db = sqlite3.connect(control)
    db.execute("PRAGMA ignore_check_constraints = ON")
    changed = db.execute("UPDATE work_item SET state = ? WHERE id = (SELECT min(id) FROM work_item)", ("NOT A STATE",)).rowcount
    db.commit(); db.close()
    rule = "CHECK constraint failed in work_item"
    caught = changed == 1 and rule in check(control)[0]
except sqlite3.DatabaseError:
    pass
print("  control, a value that breaks a CHECK rule in a scratch copy:", "caught" if caught else "NOT CAUGHT")
sys.exit((0 if found == ["ok"] and foreign == 0 else 3) + (0 if caught else 5))'

round() {  # number, position, sequence, digest: sets RESULT, and CONTROL to missed if the control ran and wasn't caught
  local dir="$WORK/$1" prefix="${FOLDER}run$1-" next="" pages=() plan key sum rc=0
  mkdir "$dir"
  RESULT=UNREAD
  while :; do
    pages+=("$dir/list${#pages[@]}.xml")
    fetch "?${next:+continuation-token=$next&}list-type=2&prefix=$(python3 -I -c 'import sys, urllib.parse; print(urllib.parse.quote(sys.argv[1], safe=""))' "$prefix")" "${pages[-1]}" || return 0
    plan="$(python3 -I -c "$PLAN" "$prefix" "$2" "${pages[@]}" 2>/dev/null)" || { echo "  a listing can't be read"; return 0; }
    [[ "$plan" == "next "* ]] || break
    next="${plan#next }"
  done
  RESULT=MISSING
  [[ "$plan" != none* ]] || { echo "  ${plan#none: }"; return 0; }
  RESULT=UNREAD
  while read -r key; do  # as Litestream lays out a file replica: ltx/LEVEL/FILE
    mkdir -p "$dir/replica/ltx/$((10#$(basename "$(dirname "$key")")))"
    fetch "/$key" "$dir/replica/ltx/$((10#$(basename "$(dirname "$key")")))/$(basename "$key")" || return 0
  done <<<"$plan"
  RESULT=BROKEN
  echo "  an unbroken chain of files from the first position to $2 is read"
  env -i PATH=/usr/bin:/bin HOME="$dir" "$LS" restore -txid "$2" -o "$dir/db" "file://$dir/replica" >"$dir/restore.out" 2>&1 ||
    { echo "  Litestream can't restore position $2 from them"; return 0; }
  sum="$(sha256sum "$dir/db" | cut -c1-64)"  # before anything opens it
  echo "  restored position $2 (sequence $3): SHA-256 $sum, $([[ "$sum" == "$4" ]] && echo "as published" || echo "NOT the published $4")"
  python3 -I -c "$CHECK" "$dir/db" || rc=$?
  [[ "$rc" == @(0|3) ]] || CONTROL=missed
  [[ "$sum" != "$4" || "$rc" != @(0|5) ]] || RESULT=OK
}

results="" CONTROL=caught
while read -r _ n position sequence digest; do
  echo "round $n"
  before=$sent
  round "$n" "$position" "$sequence" "$digest" </dev/null
  echo "  result: $RESULT, requests sent: $((sent - before))"
  results+=" $RESULT"
  rm -rf -- "${WORK:?}/$n"
done < <(grep '^round ' "$SUBJECT")
echo "requests sent: $sent, all of them reads"
case "$results" in
  "") refuse "the subject names no round" ;;
  *BROKEN* | *MISSING*) echo "FAIL: a stored copy is broken or missing:$results"; exit 3 ;;
  *UNREAD*) echo "NOT CHECKED: a stored copy couldn't be read:$results"; exit 4 ;;
esac
[[ "$CONTROL" == caught ]] || { echo "NOT CHECKED: the control wasn't caught, so the CHECK rules weren't shown to be in force"; exit 5; }
echo "PASS:$results, control caught in each"
