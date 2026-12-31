#!/usr/bin/env bash
# The check before a live qualification run of a released PriFly (docs/how-to/qualification.md), and the closing of the
# run after it. It asks no provider, and changes only the store: the run's own folder, and p12a.json and harness.json.
# Whether a named account works stays UNKNOWN until the run's first step. Every credential is only looked at as a file,
# never read.
# Usage: preflight.sh check --manifest FILE --store DIR
#            Names everything that is missing, all at once. If nothing is, it writes DIR/RUN_ID/preflight.json, which
#            the run needs, and charges the run's whole budget to DIR/p12a.json and DIR/harness.json.
#        preflight.sh close --run-id ID --store DIR --left FILE
#            FILE says what became of each resource the run made, one a line: "removed NAME", or
#            "kept NAME LINK" with a link to the owner's comment that keeps it; and, if it was measured,
#            "used BYTES REQUESTS SECONDS", which replaces the charge. Without it the whole charge stands. Writes
#            DIR/ID/closed.json.
# DIR holds p12a.json and harness.json as scripts/live/ledger.sh keeps them, fresh from R2 each time; the operator
# puts them back after each of the two. PRIFLY_BOOTSTRAP names the released
# prifly-bootstrap, whose own check of the machine (#629) is asked, not repeated.
# Exit: 0 done; 2 usage; 4 the manifest is invalid; 10 held, each missing thing on a line of its own.
set -euo pipefail
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
usage() { sed -n 's/^# \(Usage: .*\|       preflight.sh .*\)/\1/p' "${BASH_SOURCE[0]}" >&2; exit 2; }
[[ $# -gt 0 ]] || usage
MODE="$1"; shift
declare -A A=()
while (($#)); do
  [[ $# -ge 2 && "$1" =~ ^--(manifest|store|run-id|left)$ && -z "${A[$1]:-}" && -n "$2" ]] || usage
  A[$1]="$2"; shift 2
done
case "$MODE:$(printf '%s\n' "${!A[@]}" | sort | tr -d '\n')" in check:--manifest--store | close:--left--run-id--store) ;; *) usage ;; esac
[[ -d "${A[--store]}" && ( "$MODE" == check || -f "${A[--left]}" ) ]] || usage
WORK="$(mktemp -d)"; trap 'rm -rf -- "$WORK"' EXIT

if [[ "$MODE" == check ]]; then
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
  {
    uname -srm; docker version --format 'docker {{.Server.Version}} API {{.Server.APIVersion}}' || echo 'docker unknown'
    docker compose version --short | sed 's/^/compose /' || true; git --version
  } >"$WORK/tools" 2>/dev/null
  [[ -e "$WORK/machine" ]] || echo "not asked: this run needs no PriFly host" >"$WORK/machine"
  export HELD="$held" MACHINE="$machine"
fi

exec 9<"${A[--store]}"; flock 9 # two checks at once must not spend the same rest of the budget
python3 -I - "$MODE" "${A[--store]}" "${A[--manifest]:-${A[--run-id]:-}}" "${A[--left]:-$WORK}" "$HERE/../early/publication.json" <<'PY'
import datetime, json, os, re, stat, sys
mode, store, subject, extra, procedure = sys.argv[1:]
now = datetime.datetime.now(datetime.timezone.utc).strftime('%Y-%m-%dT%H:%M:%SZ')
held = []
limit = {**json.load(open(procedure, encoding='utf-8'))['envelope'], 'harness_seconds': 7200}  # P12a, with its 2 h
BACK = 'Now put p12a.json and harness.json back into prifly-ledger/, before anything live goes on (docs/how-to/qualification.md)'

def write(path, doc):
    with open(path + '.new', 'w', encoding='utf-8') as f:
        json.dump(doc, f, indent=1); f.write('\n'); f.flush(); os.fsync(f.fileno())
    os.rename(path + '.new', path)
    folder = os.open(os.path.dirname(path), os.O_RDONLY); os.fsync(folder); os.close(folder)  # so no later write survives without this one

def used(name, keys):
    try:
        doc = json.load(open(f'{store}/{name}', encoding='utf-8'))
        if sorted(doc) == keys and all(type(v) is int and 0 <= v < 2**53 for v in doc.values()): return doc
    except (OSError, ValueError, AttributeError, TypeError): pass
    held.append(f'{name}: what earlier runs used is unknown')

def end():
    for h in held: print(f'HOLD: {h}')
    print('HELD: nothing live may run'); sys.exit(10)

if mode == 'close':
    if not re.fullmatch('prifly-[0-9]+-[a-z0-9]{1,40}', subject): held.append('the run ID has another form'); end()
    folder = f'{store}/{subject}'
    if not os.path.exists(f'{folder}/preflight.json'): held.append('no such run was checked')
    if os.path.exists(f'{folder}/closed.json'): held.append('the run is closed already')
    left, spent = [], None
    for n, line in enumerate(open(extra, encoding='utf-8').read().splitlines(), 1):
        if (u := re.fullmatch('used ([0-9]{1,12}) ([0-9]{1,12}) ([0-9]{1,12})', line)) and not spent: spent = [int(x) for x in u.groups()]; continue
        m = re.fullmatch(r'(removed|kept) (\S+)(?: (https://github\.com/blac9216/PriFly/[a-z]+/[0-9]+#issuecomment-[0-9]+))?', line)
        if not m or (m[1] == 'kept') != bool(m[3]): held.append(f'line {n} says none of "removed NAME", "kept NAME LINK" and, once, "used BYTES REQUESTS SECONDS"')
        elif any(m[2] == x['name'] for x in left): held.append(f'line {n} names what a line before it names')
        elif not re.match(re.escape(subject) + r'(?![a-z0-9])', m[2]): held.append(f"line {n} names what isn't this run's")
        else: left.append({'state': m[1], 'name': m[2], **({'owner_said': m[3]} if m[3] else {})})
    if not left: held.append('nothing is listed, though every run makes something')
    p12a, harness = used('p12a.json', ['bytes', 'requests']), used('harness.json', ['seconds'])
    if held: end()
    checked = json.load(open(f'{folder}/preflight.json', encoding='utf-8'))
    b, rest, now_used = checked['manifest']['budget'], checked['left_before'], {**p12a, 'harness_seconds': harness['seconds']}
    if any(now_used[k] < limit[k] - rest[k] + int(b[k]) for k in now_used):  # use only grows until this run is closed
        held.append("this run's charge isn't in p12a.json and harness.json: it was never put back"); end()
    # What goes up is written before the run is closed, and what goes down after it. So wherever this is stopped, either
    # the run is still open and can be closed again, or at least what was measured stays charged.
    after = {k: now_used[k] - int(b[k]) + n for k, n in zip(('bytes', 'requests', 'harness_seconds'), spent)} if spent else now_used
    def charge(u): write(f'{store}/p12a.json', {k: u[k] for k in p12a}); write(f'{store}/harness.json', {'seconds': u['harness_seconds']})
    charge({k: max(after[k], now_used[k]) for k in after})
    write(f'{folder}/closed.json', {'closed_at': now, 'resources': left, 'used': spent})
    charge(after)
    print(f"CLOSED: {len(left)} resources accounted for, {sum(r['state'] == 'kept' for r in left)} of them kept"); print(BACK); sys.exit(0)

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
ask = {k: int((m.get('budget') or {}).get(k) or 0) for k in ('bytes', 'requests', 'harness_seconds')}
p12a, harness = used('p12a.json', ['bytes', 'requests']), used('harness.json', ['seconds'])
rest = {}
if p12a: rest = {k: limit[k] - p12a[k] for k in ('bytes', 'requests')}
if harness: rest['harness_seconds'] = limit['harness_seconds'] - harness['seconds']
for k, r in rest.items():
    if ask[k] > r: held.append(f'budget.{k}: {ask[k]} asked, {max(r, 0)} left')
if 'storage' in m and not (ask['bytes'] and ask['requests']): held.append('budget: a run that uses the storage needs bytes and requests')
if ('subscriptions' in m) != bool(ask['harness_seconds']): held.append('budget.harness_seconds: only a run with subscriptions has any, and it needs some')
for other in sorted(os.listdir(store)):
    if os.path.exists(f'{store}/{other}/preflight.json') and not os.path.exists(f'{store}/{other}/closed.json'): held.append(f'{other}: an earlier run is not closed')
if os.path.exists(f'{store}/{run_id}/closed.json'): held.append('run_id: it was used before')
if held: end()
# The charge comes first: a check that is killed here has spent the budget, and never the other way round.
write(f'{store}/p12a.json', {k: p12a[k] + ask[k] for k in p12a})
write(f'{store}/harness.json', {'seconds': harness['seconds'] + ask['harness_seconds']})
os.makedirs(f'{store}/{run_id}', exist_ok=True)
read = lambda name: open(f'{extra}/{name}', encoding='utf-8', errors='replace').read().splitlines()
write(f'{store}/{run_id}/preflight.json', {'checked_at': now, 'manifest': m, 'left_before': rest, 'machine': read('machine'),
      'tools': read('tools'), 'unknown': ['whether each named account, key and host is accepted: the run asks that first',
      *(['whether the second host is fit: the run asks prifly-bootstrap there first'] if 'clean_host_ref' in m else [])]})
print(f"READY: {run} as {run_id}, with at most {ask['bytes']} bytes, {ask['requests']} requests and {ask['harness_seconds']} s of the AI tools")
print(f"The owner's word must allow exactly this: {', '.join(sorted(changes))}, for {run_id}, until {allowed['until']}: {allowed['ref']}")
print(f"It uses these credentials: {', '.join(sorted(m['credentials']))}")
print(BACK)
PY
