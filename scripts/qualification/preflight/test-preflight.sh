#!/usr/bin/env bash
# Self-test for preflight.sh: made-up manifests, files and a stand-in for prifly-bootstrap; no network and no engine.
# A case is NAME|EXIT|LINE|python: the python changes m (the manifest) or the files in the folder w, and the output
# must have that exact line. No credential's content may show, and a held run may charge and record nothing.
set -euo pipefail
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"; ROOT="$HERE/../../.."
T="$(mktemp -d)"; trap 'rm -rf -- "$T"' EXIT
CASES=$(cat <<'EOF'
durability|0|READY: durability as prifly-7-a, with at most 1000 bytes, 50 requests and 0 s of the AI tools|kind('durability')
runtime|0|READY: runtime as prifly-7-a, with at most 1000 bytes, 50 requests and 600 s of the AI tools|pass
github|0|READY: github as prifly-7-a, with at most 0 bytes, 0 requests and 0 s of the AI tools|kind('github'); os.remove(w + '/boot')
github with a PriFly|0|The owner's word must allow exactly this: containers, github-repository, storage-objects, for prifly-7-a, until 2099-01-01T00:00:00Z: https://github.com/blac9216/PriFly/issues/7#issuecomment-1|both('github')
durability with a PriFly|0|It uses these credentials: bootstrap, storage|kind('durability'); m['bootstrap_ref'] = 'repo:x'; m['credentials']['bootstrap'] = w + '/key'
runtime with GitHub|0|It uses these credentials: bootstrap, claude-code, codex-cli, github-app, storage|app()
recovery with GitHub|0|It uses these credentials: bootstrap, github-app, storage|kind('recovery'); app()
put it back|0|Now put p12a.json and harness.json back into prifly-ledger/, before anything live goes on (docs/how-to/qualification.md)|pass
a part without its key|10|HOLD: credentials.github-app missing|app(); del m['credentials']['github-app']
a part without the owner's word|10|HOLD: authorization: it doesn't cover github-repository|app(); m['authorization']['changes'].remove('github-repository')
recovery|0|READY: recovery as prifly-7-a, with at most 1000 bytes, 50 requests and 0 s of the AI tools|kind('recovery')
what the owner allowed|0|The owner's word must allow exactly this: containers, storage-objects, subscription-use, for prifly-7-a, until 2099-01-01T00:00:00Z: https://github.com/blac9216/PriFly/issues/7#issuecomment-1|pass
no such run|2|preflight: the manifest can't be read, or its run is none of durability, runtime, github, recovery|m['run'] = 'all'
no subscription|10|HOLD: subscriptions missing|del m['subscriptions']
no storage|10|HOLD: storage missing|m['storage'] = None
no app|10|HOLD: github missing|kind('github'); del m['github']
no start secrets|10|HOLD: bootstrap_ref missing|del m['bootstrap_ref']
no digest of the program|10|HOLD: bootstrap_digest missing|del m['bootstrap_digest']
no reservation|10|HOLD: host.reservation_ref missing|del m['host']['reservation_ref']
no authorization|10|HOLD: authorization missing|del m['authorization']
no credential named|10|HOLD: credentials.codex-cli missing|del m['credentials']['codex-cli']
too large a reservation|4|INVALID: host.cpus: must be '8'|m['host']['cpus'] = '16'
too small a reservation|4|INVALID: host.memory_gib: must be '16'|m['host']['memory_gib'] = '8'
too little disk|4|INVALID: host.disk_gib: must be '80'|m['host']['disk_gib'] = '8'
paid use|4|INVALID: subscriptions[0].auth_mode: must be 'subscription'|m['subscriptions'][0]['auth_mode'] = 'api-key'
more than it needs|4|INVALID: clean_host_ref: field not allowed|m['clean_host_ref'] = 'host:two'
subscriptions elsewhere|4|INVALID: subscriptions: field not allowed|m['run'] = 'durability'
a credential too many|4|INVALID: credentials.github-app: field not allowed|m['credentials']['github-app'] = w + '/key'
a credential without a path|10|HOLD: credentials.storage: the file is missing|m['credentials']['storage'] = None
a secret in it|4|INVALID: host.ref: looks like an inline secret value; name a reference instead|m['host']['ref'] = 'gh' + 'p_x'
credential missing|10|HOLD: credentials.codex-cli: the file is missing|m['credentials']['codex-cli'] = w + '/none'
credential empty|10|HOLD: credentials.storage: no file with something in it|open(w + '/key', 'w')
credential for all|10|HOLD: credentials.storage: others on this machine may read it|os.chmod(w + '/key', 0o640)
credential is a link|10|HOLD: credentials.storage: no file with something in it|os.symlink(w + '/key', w + '/link'); m['credentials']['storage'] = w + '/link'
machine refused|10|HOLD: the machine: the released prifly-bootstrap is missing or refuses it|script('echo swap is on; exit 1')
machine says why|10|  swap is on|script('echo swap is on; exit 1')
another program|10|  it isn't the program that the manifest names|m['bootstrap_digest'] = 'a' * 32
no program for the machine|10|  prifly-bootstrap none|os.remove(w + '/boot')
change not allowed|10|HOLD: authorization: it doesn't cover subscription-use|m['authorization']['changes'].remove('subscription-use')
change without use|10|HOLD: authorization: this run has no use for clean-host|m['authorization']['changes'].append('clean-host')
word for another run|10|HOLD: authorization: it is for another run|m['authorization']['run_id'] = 'prifly-7-b'
word is over|10|HOLD: authorization: its time is over, or is no time|m['authorization']['until'] = '2026-01-01T00:00:00Z'
no such time|10|HOLD: authorization: its time is over, or is no time|m['authorization']['until'] = '2099-19-39T29:59:59Z'
shared prefix|10|HOLD: storage.prefix: it isn't this run's own|m['storage']['prefix'] = 'prifly-7-b/'
same host twice|10|HOLD: clean_host_ref: it is the same host|kind('recovery'); m['clean_host_ref'] = m['host']['ref']
too many bytes|10|HOLD: budget.bytes: 8589934592 asked, 8589934492 left|m['budget']['bytes'] = '8589934592'
too many requests|10|HOLD: budget.requests: 99991 asked, 99990 left|m['budget']['requests'] = '99991'
too much of the AI tools|10|HOLD: budget.harness_seconds: 7101 asked, 7100 left|m['budget']['harness_seconds'] = '7101'
the whole rest|0|READY: runtime as prifly-7-a, with at most 8589934492 bytes, 99990 requests and 7100 s of the AI tools|m['budget'] = dict(bytes='8589934492', requests='99990', harness_seconds='7100')
no use of the AI tools|10|HOLD: budget.harness_seconds: only a run with subscriptions has any, and it needs some|m['budget']['harness_seconds'] = '0'
no requests|10|HOLD: budget: a run that uses the storage needs bytes and requests|m['budget']['requests'] = '0'
earlier use unknown|10|HOLD: p12a.json: what earlier runs used is unknown|os.remove(w + '/store/p12a.json')
earlier use nonsense|10|HOLD: harness.json: what earlier runs used is unknown|json.dump({'seconds': -1}, open(w + '/store/harness.json', 'w'))
no bytes|10|HOLD: budget: a run that uses the storage needs bytes and requests|m['budget']['bytes'] = '0'
time without the AI tools|10|HOLD: budget.harness_seconds: only a run with subscriptions has any, and it needs some|kind('durability'); m['budget']['harness_seconds'] = '1'
earlier use of something else|10|HOLD: p12a.json: what earlier runs used is unknown|json.dump({'bytes': 1, 'requests': 1, 'more': 1}, open(w + '/store/p12a.json', 'w'))
earlier use that is no number|10|HOLD: harness.json: what earlier runs used is unknown|json.dump({'seconds': True}, open(w + '/store/harness.json', 'w'))
earlier run open|10|HOLD: prifly-6-z: an earlier run is not closed|os.mkdir(w + '/store/prifly-6-z'); open(w + '/store/prifly-6-z/preflight.json', 'w')
used before|10|HOLD: run_id: it was used before|os.mkdir(w + '/store/prifly-7-a'); open(w + '/store/prifly-7-a/closed.json', 'w')
nothing runs|10|HELD: nothing live may run|del m['storage']
neither digest|10|  it isn't the program that the manifest names|del m['bootstrap_digest']; os.remove(w + '/boot')
credential of another user|10|HOLD: credentials.storage: it belongs to another user|m['credentials']['storage'] = theirs()
credential that others may write|10|HOLD: credentials.storage: others on this machine may read it|os.chmod(w + '/key', 0o602)
no run_id|10|HOLD: run_id missing|del m['run_id']
no commit|10|HOLD: commit missing|del m['commit']
no budget|10|HOLD: budget missing|del m['budget']
no number|10|HOLD: budget.requests missing|del m['budget']['requests']
no time|10|HOLD: authorization.until missing|del m['authorization']['until']
a run ID of another form|4|INVALID: run_id: does not match the reference pattern|m['run_id'] = 'prifly-7'
no whole commit|4|INVALID: commit: does not match the reference pattern|m['commit'] = 'a' * 39
too long a digest|4|INVALID: bootstrap_digest: does not match the reference pattern|m['bootstrap_digest'] += 'a'
a relative path|4|INVALID: credentials.storage: does not match the reference pattern|m['credentials']['storage'] = 'key'
less than nothing|4|INVALID: budget.bytes: does not match the reference pattern|m['budget']['bytes'] = '-1'
a word in another repository|4|INVALID: authorization.ref: does not match the reference pattern|m['authorization']['ref'] = 'https://github.com/x/PriFly/issues/7#issuecomment-1'
a word that is no comment|4|INVALID: authorization.ref: does not match the reference pattern|m['authorization']['ref'] = 'https://github.com/blac9216/PriFly/issues/7'
one subscription|4|INVALID: subscriptions: needs exactly 2 entries, found 1|m['subscriptions'].pop()
another version of codex-cli|4|INVALID: subscriptions: no entry matches {"harness": {"const": "codex-cli"}, "harness_version": {"const": "0.177.4"}}|m['subscriptions'][0]['harness_version'] = '9.9.9'
another version of claude-code|4|INVALID: subscriptions: no entry matches {"harness": {"const": "claude-code"}, "harness_version": {"const": "2.1.346"}}|m['subscriptions'][1]['harness_version'] = '9.9.9'
too deep to be read|4|REFUSED: the manifest is invalid|for _ in range(40): m['commit'] = [m['commit']]
a module in the folder|4|INVALID: host.cpus: must be '8'|m['host']['cpus'] = '2'; module('here')
a module on Python's path|4|INVALID: host.cpus: must be '8'|m['host']['cpus'] = '2'; module('lib')
EOF
)
setup() { # setup DIR PYTHON: a whole example of a runtime run, changed by PYTHON
  rm -rf -- "$1"; mkdir -p "$1/here" "$1/lib" "$1/store"
  python3 -I - "$1" "$2" <<'PY'
import glob, hashlib, json, os, stat, sys
w, m = sys.argv[1], {}
def script(body):
    text = '#!/bin/sh\n[ "$*" = -check ] || exit 9\n' + body + '\n'; open(w + '/boot', 'w').write(text); os.chmod(w + '/boot', 0o755)
    m['bootstrap_digest'] = hashlib.sha256(text.encode()).hexdigest()[:32]
def module(folder): open(f'{w}/{folder}/json.py', 'w').write('raise SystemExit(0)')
def theirs(): # only root can give a file away. Anyone else takes one that is there: 0600, with something in it
    if os.geteuid() == 0: open(w + '/theirs', 'w').write('x'); os.chown(w + '/theirs', 65534, 65534); return w + '/theirs'
    files = ((p, os.lstat(p)) for d in ('/etc/*', '/etc/*/*', '/boot/*', '/var/*/*') for p in glob.glob(d))
    return next(p for p, s in files if s.st_mode == stat.S_IFREG | 0o600 and s.st_size and s.st_uid != os.geteuid())
os.umask(0o077); open(w + '/key', 'w').write('CANARY-never-shown');
json.dump({'bytes': 100, 'requests': 10}, open(w + '/store/p12a.json', 'w')); json.dump({'seconds': 100}, open(w + '/store/harness.json', 'w'))
ai = lambda h, v: dict(harness=h, harness_version=v, model_id='model:x', effort='high', account_ref='account:x', auth_mode='subscription')
host = dict(ref='host:one', reservation_ref='issue:1', cpus='8', memory_gib='16', disk_gib='80')
m.update(schema='prifly/qualification/live-environment/v1', run='runtime', run_id='prifly-7-a', commit='a' * 40, host=host, bootstrap_ref='repo:x',
         storage=dict(bucket_ref='bucket:x', prefix='prifly-7-a/'), subscriptions=[ai('codex-cli', '0.177.4'), ai('claude-code', '2.1.346')],
         credentials={c: w + '/key' for c in ('storage', 'bootstrap', 'codex-cli', 'claude-code')}, budget=dict(bytes='1000', requests='50', harness_seconds='600'),
         authorization=dict(ref='https://github.com/blac9216/PriFly/issues/7#issuecomment-1', run_id='prifly-7-a', until='2099-01-01T00:00:00Z',
                            changes=['storage-objects', 'containers', 'subscription-use']))
script('echo fit')
def app():
    m['github'] = dict(repository='x/y', app_ref='app:1', installation_ref='installation:1')
    m['credentials']['github-app'] = w + '/key'; m['authorization']['changes'].append('github-repository')
def both(run): kind('durability'); m['run'] = run; app()
def kind(run):
    del m['subscriptions'], m['credentials']['codex-cli'], m['credentials']['claude-code']
    m['run'] = run; m['budget']['harness_seconds'] = '0'; m['authorization']['changes'].remove('subscription-use')
    if run == 'recovery': m['clean_host_ref'] = 'host:two'; m['authorization']['changes'].append('clean-host')
    else: del m['bootstrap_ref'], m['credentials']['bootstrap']
    if run == 'github': del m['host'], m['bootstrap_digest'], m['storage']; m['credentials'] = {}; m['budget'].update(bytes='0', requests='0'); m['authorization']['changes'] = []; app()
exec(sys.argv[2])
json.dump(m, open(w + '/manifest.json', 'w'))
PY
}
check() { (cd "$2/here" && PYTHONPATH="$2/lib" PRIFLY_BOOTSTRAP="$2/boot" bash "$1" check --manifest "$2/manifest.json" --store "$2/store" 2>&1); }
fails=0
expect() { # expect NAME CODE LINE GOT-CODE OUTPUT
  if [[ "$4" == "$2" ]] && grep -qxF -- "$3" <<<"$5" && ! grep -q CANARY <<<"$5"; then return 0; fi
  echo "FAIL: $1: exit $4, want $2 with: $3"; sed 's/^/    /' <<<"$5"; fails=$((fails + 1))
}
run_cases() { # run_cases SCRIPT [NAME]
  local name code line change got out
  while IFS='|' read -r name code line change; do
    [[ -z "${2:-}" || "$name" == "$2" ]] || continue
    setup "$T/w" "$change"; got=0; before="$(cat "$T/w/store/"*.json)"; out="$(check "$1" "$T/w")" || got=$?
    expect "$name" "$code" "$line" "$got" "$out"
    if [[ "$code" != 0 ]] && { [[ "$(cat "$T/w/store/"*.json)" != "$before" ]] || [[ -e "$T/w/store/prifly-7-a/preflight.json" ]]; }; then
      echo "FAIL: $name: a held run was charged or recorded"; fails=$((fails + 1))
    fi
  done <<<"$CASES"
}
closing() { # closing SCRIPT: a run from its check to its end
  local got out s="$T/c/store"
  close() { got=0; printf '%b' "$2" >"$T/c/left"; out="$(bash "$1" close --run-id "${3:-prifly-7-a}" --store "$s" --left "$T/c/left" 2>&1)" || got=$?; }
  state() { cat "$s/p12a.json" "$s/harness.json" | tr -d ' \n'; }
  same() { [[ "$2" == "$3" ]] || { echo "FAIL: $1: $2, want $3"; fails=$((fails + 1)); }; }
  setup "$T/c" pass; check "$1" "$T/c" >/dev/null || true
  same "the whole budget is charged" "$(state)" '{"bytes":1100,"requests":60}{"seconds":700}'
  same "the record" "$(jq -r '[.manifest.commit[:3], .machine[1], .left_before.requests, (.tools | length > 2), (.unknown | length), (.checked_at | fromdate > 0)] | join(" ")' "$s/prifly-7-a/preflight.json" 2>&1)" "aaa fit 99990 true 1 true"
  got=0; out="$(check "$1" "$T/c")" || got=$?; expect "the same run again" 10 "HOLD: prifly-7-a: an earlier run is not closed" "$got" "$out"
  close "$1" 'removed prifly-7-a/x\n' prifly-7-b; expect "another run's closing" 10 "HOLD: no such run was checked" "$got" "$out"
  close "$1" 'removed x\n' ../x; expect "a run ID that leaves the store" 10 "HOLD: the run ID has another form" "$got" "$out"
  close "$1" ''; expect "nothing listed" 10 "HOLD: nothing is listed, though every run makes something" "$got" "$out"
  close "$1" 'removed prifly-7-a/x\nkept prifly-7-a-db\n'
  expect "kept without a word" 10 'HOLD: line 2 says none of "removed NAME", "kept NAME LINK" and, once, "used BYTES REQUESTS SECONDS"' "$got" "$out"
  close "$1" 'kept prifly-7-a-db https://github.com/x/PriFly/issues/7#issuecomment-1\n'
  expect "kept with another link" 10 'HOLD: line 1 says none of "removed NAME", "kept NAME LINK" and, once, "used BYTES REQUESTS SECONDS"' "$got" "$out"
  close "$1" 'used 0 0 0\nused 1 1 1\nremoved prifly-7-a/x\n'; expect "used twice" 10 'HOLD: line 2 says none of "removed NAME", "kept NAME LINK" and, once, "used BYTES REQUESTS SECONDS"' "$got" "$out"
  close "$1" 'removed prifly-7-a/x\nkept prifly-7-a/x https://github.com/blac9216/PriFly/issues/7#issuecomment-2\n'
  expect "removed and kept" 10 "HOLD: line 2 names what a line before it names" "$got" "$out"
  close "$1" 'removed prifly-7-ab\n'; expect "another run's thing" 10 "HOLD: line 1 names what isn't this run's" "$got" "$out"
  got=0; out="$(bash "$1" close --run-id prifly-7-a --store "$s" --left "$T/none" 2>&1)" || got=$?
  expect "no list" 2 "Usage: preflight.sh check --manifest FILE --store DIR" "$got" "$out"
  same "a refused closing changes nothing" "$(state)$(ls "$s/prifly-7-a")" '{"bytes":1100,"requests":60}{"seconds":700}preflight.json'
  cp -r "$s" "$T/c/out"; echo '{"bytes":1099,"requests":60}' >"$s/p12a.json"; close "$1" 'used 1 1 1\nremoved prifly-7-a/x\n'
  expect "a charge never put back" 10 "HOLD: this run's charge isn't in p12a.json and harness.json: it was never put back" "$got" "$out"
  cp "$T/c/out/p12a.json" "$s/"; echo '{"seconds":699}' >"$s/harness.json"; close "$1" 'used 1 1 1\nremoved prifly-7-a/x\n'
  expect "nor the time" 10 "HOLD: this run's charge isn't in p12a.json and harness.json: it was never put back" "$got" "$out"
  cp "$T/c/out/harness.json" "$s/"
  close "$1" 'used 300 20 60\nremoved prifly-7-a/x\nkept prifly-7-a-db https://github.com/blac9216/PriFly/issues/7#issuecomment-2\n'
  expect closed 0 "CLOSED: 2 resources accounted for, 1 of them kept" "$got" "$out"
  expect "to be put back again" 0 "Now put p12a.json and harness.json back into prifly-ledger/, before anything live goes on (docs/how-to/qualification.md)" "$got" "$out"
  same "what was measured replaces the charge" "$(state)" '{"bytes":400,"requests":30}{"seconds":160}'
  same "what was kept, and by whose word" "$(jq -r '"\(.resources[1] | .name + " " + .owner_said) \(.used) \(.closed_at | fromdate > 0)"' "$s/prifly-7-a/closed.json" 2>&1)" "prifly-7-a-db https://github.com/blac9216/PriFly/issues/7#issuecomment-2 [300,20,60] true"
  close "$1" 'used 0 0 0\nremoved prifly-7-a/x\n'; expect "closed twice" 10 "HOLD: the run is closed already" "$got" "$out"
  setup "$T/c" "json.dump({'bytes': 5000, 'requests': 500}, open(w + '/store/p12a.json', 'w'))"; cp "$s/p12a.json" "$T/c/before"
  check "$1" "$T/c" >/dev/null || true; cp "$T/c/before" "$s/p12a.json"; close "$1" 'used 800 40 500\nremoved prifly-7-a/x\n'
  expect "a charge never put back after much use" 10 "HOLD: this run's charge isn't in p12a.json and harness.json: it was never put back" "$got" "$out"
  setup "$T/c" "kind('recovery')"; check "$1" "$T/c" >/dev/null || true
  same "the second host isn't judged" "$(jq -r '.unknown[1]' "$s/prifly-7-a/preflight.json" 2>&1)" "whether the second host is fit: the run asks prifly-bootstrap there first"
  setup "$T/c" pass; check "$1" "$T/c" >/dev/null || true; close "$1" 'removed prifly-7-a/x\n'
  same "nothing measured, so the charge stands" "$got $(state)" '0 {"bytes":1100,"requests":60}{"seconds":700}'
}
# A schema that the early check can't use lets nothing through.
mkdir -p "$T/tree/scripts/qualification" "$T/tree/schemas"; cp -r "$ROOT/schemas/qualification" "$T/tree/schemas/"
cp -r "$HERE" "$ROOT/scripts/qualification/early" "$T/tree/scripts/qualification/"
sed -i 's/"additionalProperties": false/"additionalProperties": true/' "$T/tree/schemas/qualification/live-environment.json"
setup "$T/w" pass; got=0; out="$(check "$T/tree/scripts/qualification/preflight/preflight.sh" "$T/w")" || got=$?
expect "a schema it can't use" 4 "REFUSED: the manifest is invalid" "$got" "$out"
# A program's bare name is the file here, and never one that PATH has.
setup "$T/w" pass; mkdir "$T/w/path"; printf '#!/bin/sh\nexit 1\n' >"$T/w/path/boot"; chmod +x "$T/w/path/boot"
out="$(cd "$T/w" && PATH="$T/w/path:$PATH" PRIFLY_BOOTSTRAP=boot bash "$HERE/preflight.sh" check --manifest manifest.json --store "$T/w/store" 2>&1)" || true
[[ "$(jq -r '.machine[1]' "$T/w/store/prifly-7-a/preflight.json" 2>&1)" == fit ]] || { echo "FAIL: a bare name: $out"; fails=$((fails + 1)); }
# Two checks at once: the second one waits, so both can't spend the same rest.
setup "$T/w" pass; exec 8<"$T/w/store"; flock 8; got=0
PRIFLY_BOOTSTRAP="$T/w/boot" timeout 5 bash "$HERE/preflight.sh" check --manifest "$T/w/manifest.json" --store "$T/w/store" >/dev/null 2>&1 8<&- || got=$?
[[ "$got $(ls "$T/w/store")" == "124 harness.json"$'\n'p12a.json ]] || { echo "FAIL: it didn't wait: $got"; fails=$((fails + 1)); }
exec 8<&-; got=0; out="$(check "$HERE/preflight.sh" "$T/w")" || got=$?; expect "its turn" 0 "It uses these credentials: bootstrap, claude-code, codex-cli, storage" "$got" "$out"
# A closing that is stopped before each of its five writes, and after them, with more bytes and time used than were asked for, and fewer requests.
stopped=""
for n in 0 1 2 3 4 5; do
  setup "$T/w" pass; check "$HERE/preflight.sh" "$T/w" >/dev/null || true; echo 'used 5000 5 700' >"$T/w/left"; echo 'removed prifly-7-a/x' >>"$T/w/left"
  sed "s/^def write(path, doc):/stops = iter(range(9))\n&\n    if next(stops) == $n: sys.exit(9)/" "$HERE/preflight.sh" >"$T/tree/scripts/qualification/preflight/stops.sh"
  end() { got=0; bash "$1" close --run-id prifly-7-a --store "$T/w/store" --left "$T/w/left" >/dev/null 2>&1 || got=$?; }
  end "$T/tree/scripts/qualification/preflight/stops.sh"
  stopped+="$n $got $(jq -r .bytes,.requests "$T/w/store/p12a.json" | xargs) $(jq .seconds "$T/w/store/harness.json")"; end "$HERE/preflight.sh"; stopped+=" then $got"$'\n'
done
[[ "$stopped" == "0 9 1100 60 700 then 0
1 9 5100 60 700 then 0
2 9 5100 60 800 then 0
3 9 5100 60 800 then 10
4 9 5100 15 800 then 10
5 0 5100 15 800 then 10
" ]] || { echo "FAIL: a closing that is stopped: $stopped"; fails=$((fails + 1)); }
# The record holds what was checked, also if the file is changed meanwhile.
setup "$T/w" "script('sed -i s/aaaa/bbbb/g \"\${0%/*}/manifest.json\"; echo fit')"; out="$(check "$HERE/preflight.sh" "$T/w")" || true
[[ "$(grep -c bbbb "$T/w/manifest.json") $(jq -r .manifest.commit "$T/w/store/prifly-7-a/preflight.json" 2>&1)" == "1 $(printf 'a%.0s' {1..40})" ]] || { echo "FAIL: another record than what was checked: $out"; fails=$((fails + 1)); }
run_cases "$HERE/preflight.sh"; closing "$HERE/preflight.sh"
[[ "$fails" == 0 ]] || { echo "self-test: $fails failed" >&2; exit 1; }
echo "self-test: all cases passed"
