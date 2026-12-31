#!/usr/bin/env bash
# The check before a live qualification run of a released PriFly. It asks no provider and changes nothing. Every credential
# is only looked at as a file, never read. It can't check the budget yet, so it holds every run (#109, second part).
# Usage: preflight.sh check --manifest FILE
# PRIFLY_BOOTSTRAP names the released prifly-bootstrap, whose own check of the machine (#629) is asked, not repeated.
# Exit: 2 usage; 4 the manifest is invalid; 10 held, each missing thing on a line of its own.
set -euo pipefail
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
usage() { sed -n 's/^# \(Usage: .*\)/\1/p' "${BASH_SOURCE[0]}" >&2; exit 2; }
[[ $# -gt 0 ]] || usage
MODE="$1"; shift
declare -A A=()
while (($#)); do
  [[ $# -ge 2 && "$1" =~ ^--(manifest)$ && -z "${A[$1]:-}" && -n "$2" ]] || usage
  A[$1]="$2"; shift 2
done
case "$MODE:$(printf '%s\n' "${!A[@]}" | sort | tr -d '\n')" in check:--manifest) ;; *) usage ;; esac
WORK="$(mktemp -d)"; trap 'rm -rf -- "$WORK"' EXIT

cat -- "${A[--manifest]}" >"$WORK/manifest.json" || exit 2
A[--manifest]="$WORK/manifest.json" # one copy is read from here on
# What each run needs is added to the schema; its form and its secret-looking values are the early check's rules.
python3 -I - "$HERE/../../../schemas/qualification/live-environment.json" "${A[--manifest]}" "$WORK/schema.json" >"$WORK/digest" <<'PY' || exit 2
import json, sys
# What each run must name, and what it may name besides. Its own item settles its row when it is built.
NEEDS = {
    'durability': ('host storage', 'bootstrap_ref'),
    'runtime': ('host storage bootstrap_ref subscriptions', 'github'),
    'github': ('github', 'host storage bootstrap_ref'),
    'recovery': ('host clean_host_ref storage bootstrap_ref', 'github'),
}
KEYS = {'storage': ['storage'], 'github': ['github-app'], 'bootstrap_ref': ['bootstrap'], 'subscriptions': ['codex-cli', 'claude-code']}
schema = json.load(open(sys.argv[1], encoding='utf-8'))
try:
    named = json.load(open(sys.argv[2], encoding='utf-8'))
    must, may = (set(x.split()) for x in NEEDS[named['run']])
except (OSError, ValueError, KeyError, TypeError, RecursionError):
    sys.exit(f"preflight: the manifest can't be read, or its run is none of {', '.join(NEEDS)}")
parts = must | may & set(named)
if 'host' in parts: parts.add('bootstrap_digest')  # the program that judges it
credentials = [k for p in sorted(parts) for k in KEYS.get(p, [])]
schema['required'] = ['schema', 'run', 'run_id', 'commit', *sorted(parts), 'credentials', 'budget', 'authorization']
schema['properties']['credentials']['required'] = credentials
for part in {'host', 'bootstrap_digest', 'clean_host_ref', 'storage', 'github', 'bootstrap_ref', 'subscriptions'} - parts:
    del schema['properties'][part]  # a run gets nothing that it doesn't need
for c in set(schema['properties']['credentials']['properties']) - set(credentials):
    del schema['properties']['credentials']['properties'][c]
json.dump(schema, open(sys.argv[3], 'w', encoding='utf-8'))
if 'host' in parts: print(named.get('bootstrap_digest') or 'not named')
PY
held=0
# It looks for Python's modules in the folder that it stands in, so that is ours, and it gets nothing of the environment.
(cd "$WORK" && env -i PATH="$PATH" PYTHONNOUSERSITE=1 bash "$HERE/../early/preflight.sh" --manifest "${A[--manifest]}" --schema "$WORK/schema.json" >"$WORK/form") || held=$?
grep -v '^VERDICT' "$WORK/form" || true
case "$held" in 0 | 1[0-3]) ;; *) echo "REFUSED: the manifest is invalid"; exit 4 ;; esac
# The machine: the released program's own check. Without it, or if it refuses, the machine isn't fit.
machine=0
if [[ -s "$WORK/digest" ]]; then
  program="$(realpath -- "${PRIFLY_BOOTSTRAP:-/nonexistent}" 2>/dev/null)" || program=/nonexistent # a bare name isn't looked up in PATH
  digest="$(sha256sum <"$program" 2>/dev/null | cut -d' ' -f1)" || digest=none
  echo "prifly-bootstrap $digest" >"$WORK/machine"
  if [[ "${digest:0:32}" != "$(<"$WORK/digest")" ]]; then
    machine=1; echo "it isn't the program that the manifest names" >>"$WORK/machine"
  else "$program" -check >>"$WORK/machine" 2>&1 || machine=$?; fi
fi
export HELD="$held" MACHINE="$machine"

python3 -I - "${A[--manifest]}" "$WORK" <<'PY'
import datetime, json, os, stat, sys
subject, extra = sys.argv[1:]
now = datetime.datetime.now(datetime.timezone.utc).strftime('%Y-%m-%dT%H:%M:%SZ')
held = []
def end():
    for h in held: print(f'HOLD: {h}')
    print('HELD: nothing live may run'); sys.exit(10)

m = {k: v for k, v in json.load(open(subject, encoding='utf-8')).items() if v}
run, run_id, allowed = m['run'], m.get('run_id') or '', m.get('authorization') or {}
if os.environ['HELD'] != '0': held.append('the manifest names not everything that this run needs')
if os.environ['MACHINE'] != '0':
    held.append('the machine: the released prifly-bootstrap is missing or refuses it')
    print(''.join(f'  {line}' for line in open(f'{extra}/machine', encoding='utf-8', errors='replace')), end='')
CHANGES = {'storage': 'storage-objects', 'host': 'containers', 'subscriptions': 'subscription-use', 'github': 'github-repository', 'clean_host_ref': 'clean-host'}
changes = {c for part, c in CHANGES.items() if part in m}  # by what it names, so nothing is used that the owner's word doesn't say
if allowed:
    if missing := changes - set(allowed.get('changes') or []): held.append(f"authorization: it doesn't cover {', '.join(sorted(missing))}")
    if more := set(allowed.get('changes') or []) - changes: held.append(f"authorization: this run has no use for {', '.join(sorted(more))}")
    if allowed.get('run_id') != run_id: held.append('authorization: it is for another run')
    try: over = datetime.datetime.strptime(allowed.get('until') or '', '%Y-%m-%dT%H:%M:%SZ') <= datetime.datetime.strptime(now, '%Y-%m-%dT%H:%M:%SZ')
    except ValueError: over = True
    if over: held.append('authorization: its time is over, or is no time')
if 'storage' in m and m['storage'].get('prefix') != run_id + '/': held.append("storage.prefix: it isn't this run's own")
if 'clean_host_ref' in m and m['clean_host_ref'] == (m.get('host') or {}).get('ref'): held.append('clean_host_ref: it is the same host')
for name, path in sorted((m.get('credentials') or {}).items()):
    try:
        s = os.lstat(path or '')
        if not stat.S_ISREG(s.st_mode) or s.st_size == 0: held.append(f'credentials.{name}: no file with something in it')
        elif s.st_uid != os.geteuid(): held.append(f'credentials.{name}: it belongs to another user')
        elif s.st_mode & 0o077: held.append(f'credentials.{name}: others on this machine may read it')
    except OSError: held.append(f'credentials.{name}: the file is missing')
if held: end()
print(f"The owner's word must allow exactly this: {', '.join(sorted(changes))}, for {run_id}, until {allowed['until']}: {allowed['ref']}")
print(f"It uses these credentials: {', '.join(sorted(m['credentials']))}")
held.append("budget: it can't be checked yet"); end()
PY
