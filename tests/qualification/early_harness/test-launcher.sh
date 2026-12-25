#!/usr/bin/env bash
# Local proof for the real Q12 launcher (scripts/qualification/early/launcher/, #221) on real Docker and a
# real HerdR 0.9.5 server, with made-up credentials and no rented host.
# What it contacts: GitHub for HerdR's release asset, Docker Hub for the base image and npm for the harnesses,
# all while host.sh sets up and builds. It contacts no model provider: every container that runs a real
# harness has no network but loopback, so the names the harnesses look up there (logged, and printed) do not
# exist, and a made-up credential reaches only provider/, the stand-in the proof runs.
# host.sh up runs first: it installs
# HerdR (checked against its pinned SHA-256), starts the private server and Worker Docker (a second dockerd,
# root through sudo -n), and builds both real attempt images from the pinned lockfiles. Then:
# - real images: their harness reports the pinned version; each image has CA certificates; with each harness
#   stubbed, its entrypoint's argv and first-run state are read exactly. Then launcher.sh launches each real
#   harness on a test image built on the real one (provider/Dockerfile, #445): it calls the model at the
#   stand-in provider, Codex over TLS it trusts only through its image's CA bundle, with its made-up
#   credential and the model and effort asked for, runs the submit command, and launcher.sh result prints
#   that run's result. Its screen shows no sign-in, trust or onboarding question. A harness that exits at its
#   start, or never submits, fails there. This shows nothing about a real sign-in, a provider's real answers
#   or the first-run screens they lead to: that is checked at the start of the first paid q12 run, never here;
# - stand-in images (standin/, tagged over the real ones with the same version label): their entrypoint
#   submits through the real submit.sh and waits on its terminal, so every launcher verb, harness.sh and
#   result.go run for real. One whole harness.sh run must give result.go's passing verdict, then each verb
#   is checked alone: refusals, probe outcomes both ways, result's wait failure, the three writers (the
#   detached one a session leader re-parented to the container's init), stop by label after launch's state
#   is gone, stop's leftover report (through a docker shim that drops removals), inventory's count, and
#   the private tmpfs home, the run directory's and credential copy's modes, probe refusing an answer that
#   is neither outcome (a docker shim), result refusing a link or FIFO the attempt planted (a canary file),
#   launch failing for an attempt that ends after its marker (and, once it has, no shell reading its
#   pane, which stays open with its screen), host.sh's engine ACL step (shims), and
#   that the limits P9a gives an attempt are measured, applied, read back and recorded (#441), and
#   that a canary credential reaches the attempt's /prifly/cred but no output, no container configuration
#   and not the HerdR server's environment.
# A run on stand-in images, or against the stand-in provider, is never a Q12 PASS. Prints one "ok" line per check, then "failures: N".
# Needs: a cgroup v2 host with at least 3 CPUs, 5 GiB of free memory and loop devices; docker on ENGINE (default /var/run/docker.sock), dockerd, unshare and sudo -n (or root), curl, jq,
# openssl, python3, setsid, timeout, pinned go first on PATH (harness.sh builds result.go); the network for
# HerdR's release asset, npm and Docker Hub. LAUNCHER_DIR may point at a copy of the launcher directory (mutants).
# HERDR may name a herdr 0.9.5 binary to copy in instead of downloading it (its digest is still checked).
# TMPDIR must hold no upper case (#240). On a host whose PID 1 does not reap orphans, run it under a
# subreaper (as for test-harness.sh).
set -uo pipefail
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$HERE/../../.." && pwd)"
LD="${LAUNCHER_DIR:-$ROOT/scripts/qualification/early/launcher}"
L="$LD/launcher.sh"
# shellcheck source=../../../scripts/qualification/early/launcher/env.sh
source "$LD/env.sh"   # ATTEMPT_IMAGE; a mutant copy may name its own, so copies can run side by side
A="$ATTEMPT_IMAGE"
T="${TMPDIR:-/tmp}/prifly-q12-launcher-$(od -An -N8 -tx1 /dev/urandom | tr -d ' \n')"; mkdir -p "$T"; [[ "$T" != *[A-Z]* ]] || { echo "FAIL: $T holds upper case, which preflight refuses (#240); set TMPDIR"; exit 1; }
fails=0
ok() { echo "ok   $1"; }
bad() { echo "FAIL $1"; shift; for f in "$@"; do [[ -f "$f" ]] && sed 's/^/     | /' "$f" | tail -n 40; done; fails=$((fails + 1)); }
check() {  # name, want exit, got exit, want line ("" skips the line), output file
  if [[ "$3" == "$2" ]] && { [[ -z "$4" ]] || grep -qxF -- "$4" "$5"; }; then ok "$1"; else
    echo "FAIL $1: exit $3 (want $2), want line: $4"; sed 's/^/     | /' "$5" | tail -n 40; fails=$((fails + 1)); fi
}
same() { if [[ "$2" == "$3" ]]; then ok "$1"; else echo "FAIL $1: got '$3', want '$2'"; fails=$((fails + 1)); fi; }

export HOME="$T/home" PRIFLY_LAUNCHER_HOME="$T/launcher" HERDR_SOCKET="$T/launcher/herdr/herdr.sock"
export MF_ENGINE_SOCKET="${ENGINE:-/var/run/docker.sock}" PRIFLY_WORKER_SOCKET="$T/worker/docker.sock" PRIFLY_WORKER_ROOT="$T/worker-root" MF_WORKSPACE_ROOT="$T/ws"
mkdir -p "$HOME" "$T/launcher/bin" "$T/ws"
[[ -z "${HERDR:-}" ]] || cp "$HERDR" "$T/launcher/bin/herdr"
PROVIDER="prifly-q12-provider-${T##*-}"   # the stand-in provider's container
E=(docker -H "unix://$MF_ENGINE_SOCKET") W=(docker -H "unix://$PRIFLY_WORKER_SOCKET")
hc() { HERDR_SOCKET_PATH="$HERDR_SOCKET" "$T/launcher/bin/herdr" "$@"; }
cleanup() {
  local r ids
  for r in "$T"/launcher/runs/*; do r="${r##*/}"; [[ "$r" == "*" ]] && continue; for e in "unix://$MF_ENGINE_SOCKET" "unix://$PRIFLY_WORKER_SOCKET"; do
    ids="$(docker -H "$e" ps -aq --filter "label=prifly.run=$r" 2>/dev/null)"; [[ -z "$ids" ]] || docker -H "$e" rm -f $ids >/dev/null 2>&1
  done; done
  "${E[@]}" rm -f "$PROVIDER" >/dev/null 2>&1
  bash "$LD/host.sh" down >/dev/null 2>&1
  # A host.sh that wrongly accepted the altered binary has a server on the bad socket: stop it too.
  [[ ! -S "$T/bad/h.sock" ]] || PRIFLY_LAUNCHER_HOME="$T/bad" HERDR_SOCKET="$T/bad/h.sock" bash "$LD/host.sh" down >/dev/null 2>&1
  [[ -n "${KEEP:-}" ]] || rm -rf "$T" 2>/dev/null || sudo -n rm -rf "$T" 2>/dev/null
}
trap cleanup EXIT
run() { local r=0; "$@" >"$T/out" 2>&1 || r=$?; echo "$r"; }   # exit code; output in $T/out
new() { od -An -N8 -tx1 /dev/urandom | tr -d ' \n'; }
ws() { mkdir -p "$T/ws/$1"; echo "$T/ws/$1"; }
seen() { for _ in $(seq "$3"); do hc pane read "$1" --source recent 2>/dev/null | grep -qF -- "$2" && return 0; sleep 1; done; return 1; }

bash "$LD/host.sh" up >"$T/host.out" 2>&1 || { bad "host.sh up" "$T/host.out"; exit 1; }
ok "host.sh up"
# The limits (#441): what up measured, on the same engine and image as an attempt's.
grep '^{"what"' "$T/host.out" >"$T/measured"; sed 's/^/measured: /' "$T/measured"
same "up measured the four limits, and each held" "cpu:true disk:true memory:true pids:true" "$(jq -r '"\(.what):\(.ok)"' "$T/measured" | xargs)"
same "each measurement was held to P9a's value" "2.1 8589934592 4294967296 256" "$(jq -r '.high // .limit' "$T/measured" | xargs)"
same "in a container with P9a's effective limits" '{"cpus":2,"memory":4294967296,"swap":0,"pids":256}' \
  "$(grep '^{"t"' "$T/host.out" | jq -c '.effective | .cpus |= floor')"
same "and left no container and no file" "0 0" "$("${E[@]}" ps -aq --filter label=prifly.q12=measure | wc -l) $(find "$T/ws" -mindepth 1 -maxdepth 1 -name '.m*' | wc -l)"
same "the workspaces are on an ext4 file system of their own, of at most 8 GiB, that this user can write" "ext4 $T/ws 1 1" \
  "$(findmnt -no FSTYPE,TARGET -T "$T/ws" | xargs) $(($(df -B1 --output=size "$T/ws" | tail -n1) <= 8589934592)) $( [[ -w "$T/ws" ]] && echo 1)"
# measure.sh with one reading changed, or one limit set too low, must fail at that limit and leave nothing behind.
cp -R "$LD" "$T/lying"
printf '%s\n' '#!/usr/bin/env bash' 'set -o pipefail' "bash $LD/cgroup.sh \"\$@\" | jq -c \"\$READING\"" >"$T/lying/cgroup.sh"
MF() {  # limit, reading (a jq filter), sed script for env.sh
  sed "${3:-}" "$LD/env.sh" >"$T/lying/env.sh"
  check "measure.sh: $2 ${3:-}: the $1 limit does not hold" 1 "$(run env READING="$2" bash "$T/lying/measure.sh")" "measure: the $1 limit does not hold" "$T/out"
}
MF cpu '.usage["cpu.stat"].nr_throttled = 0'
MF cpu . 's/--cpus 2 --memory 4g --memory-swap 4g --pids/--cpus 1 --memory 4g --memory-swap 4g --pids/; s/{"cpus":2,\(.*"pids"\)/{"cpus":1,\1/'
MF cpu '.usage["cpu.stat"].usage_usec *= 1.5'
MF disk . 's/^WORKSPACE_BYTES=.*/WORKSPACE_BYTES=$((15 * 1024 ** 3 \/ 2))/'
MF memory '.usage["memory.events"].oom_kill = 0'
MF memory '.usage["memory.peak"] += 1'
MF pids '.usage["pids.events"].max = 0'
MF pids '.usage["pids.peak"] -= 1'
check "measure.sh: a container whose effective limits differ" 1 "$(run env READING='.effective.pids = 1024' bash "$T/lying/measure.sh")" \
  "measure: the effective limits are not $ATTEMPT_EFFECTIVE" "$T/out"
check "host.sh up fails when a limit does not hold" 1 "$(run env READING='.effective.pids = 1024' bash "$T/lying/host.sh" up)" "host: the attempt's limits do not hold" "$T/out"
same "measure.sh leaves nothing behind when it fails" "0 0" "$("${E[@]}" ps -aq --filter label=prifly.q12=measure | wc -l) $(find "$T/ws" -mindepth 1 -maxdepth 1 -name '.m*' | wc -l)"
cp "$LD/env.sh" "$T/lying/env.sh"
# The effective limit is the smallest on the path: a 2 GiB scope inside a 1 GiB slice has 1 GiB.
sudo -n systemctl set-property --runtime prifly-test.slice MemoryMax=1G CPUQuota=150%
same "cgroup.sh: an ancestor's lower limit is the effective one" "2147483648 1073741824 1.5" \
  "$(sudo -n systemd-run --scope --quiet --collect --expand-environment=no --slice=prifly-test.slice -p MemoryMax=2G -p CPUQuota=300% bash -c 'exec bash "$1" $$' _ "$LD/cgroup.sh" |
    jq -r '"\(.path[0]["memory.max"]) \(.effective.memory) \(.effective.cpus)"')"
# A named process in the group is inside it. One in a sibling group whose path starts with the group's is not.
sudo -n systemd-run --scope --quiet --collect --expand-environment=no --slice=prifly-test.slice --unit=prifly-in.scope-b.scope \
  bash -c 'bash -c "sleep 60; :" prifly-marker' >/dev/null 2>&1 &
for _ in $(seq 50); do pgrep -f ' prifly-marker$' >/dev/null && break; sleep 0.1; done
same "cgroup.sh: a named process is inside its own group, and one in a sibling group is not" \
  "/prifly.slice/prifly-test.slice/prifly-in.scope [false,true]" \
  "$(sudo -n systemd-run --scope --quiet --collect --expand-environment=no --slice=prifly-test.slice --unit=prifly-in.scope -p MemoryMax=2G -p CPUQuota=300% bash -c 'bash -c "sleep 20; :" prifly-marker >/dev/null &
    sleep 1; exec bash "$1" $$ --named prifly-marker' _ "$LD/cgroup.sh" | jq -r '"\(.cgroup) \(.named["prifly-marker"] | map(.inside) | sort | tostring)"')"
sudo -n systemctl stop prifly-in.scope prifly-in.scope-b.scope 2>/dev/null
sudo -n systemctl revert prifly-test.slice; sudo -n systemctl stop prifly-test.slice
check "cgroup.sh refuses a process that does not exist" 1 "$(run bash "$LD/cgroup.sh" 4194305)" "" "$T/out"
same "HerdR's configuration: no onboarding, no update or manifest checks, no agent resume on restore" \
  "onboarding = false|[update]|version_check = false|manifest_check = false|[session]|resume_agents_on_restore = false" \
  "$(paste -sd'|' "$T/launcher/herdr-home/.config/herdr/config.toml")"
mkdir -p "$T/bad/bin"; cp "$T/launcher/bin/herdr" "$T/bad/bin/herdr"; printf x >>"$T/bad/bin/herdr"
check "host.sh refuses a HerdR binary that does not match its pinned SHA-256" 1 \
  "$(run env PRIFLY_LAUNCHER_HOME="$T/bad" HERDR_SOCKET="$T/bad/h.sock" bash "$LD/host.sh" up)" "host: herdr binary does not match HERDR_SHA256" "$T/out"
same "the HerdR server reports the pinned version and protocol" '0.9.5 22' "$(hc status server --json | jq -r '"\(.version) \(.protocol)"')"
same "the HerdR socket is mode 600" 600 "$(stat -c %a "$HERDR_SOCKET")"
# host.sh's engine access step, through shims: docker fails its first version call (as for a user outside
# the docker group), sudo and setfacl record their argv. The step must grant this uid alone through one ACL
# entry, through sudo -n unless root; with the engine already reachable it runs nothing privileged.
mkdir -p "$T/shim-acl"; real_docker="$(command -v docker)"
printf '%s\n' '#!/usr/bin/env bash' "if [[ \" \$* \" == *' version '* && ! -e $T/shim-acl/once ]]; then : >$T/shim-acl/once; exit 1; fi" "exec $real_docker \"\$@\"" >"$T/shim-acl/docker"
printf '%s\n' '#!/usr/bin/env bash' "echo \"sudo \$*\" >>$T/shim-acl/log" '[[ "$1" == -n ]] && shift' 'exec "$@"' >"$T/shim-acl/sudo"
printf '%s\n' '#!/usr/bin/env bash' "echo \"setfacl \$*\" >>$T/shim-acl/log" >"$T/shim-acl/setfacl"
chmod +x "$T/shim-acl/docker" "$T/shim-acl/sudo" "$T/shim-acl/setfacl"
acl="setfacl -m u:$(id -u):rw $MF_ENGINE_SOCKET"; (($(id -u) == 0)) || acl="sudo -n $acl|$acl"
check "host.sh engine: an unreachable engine is granted to this user" 0 "$(run env PATH="$T/shim-acl:$PATH" bash "$LD/host.sh" engine)" "" "$T/out"
same "through exactly one ACL entry for this uid" "$acl" "$(paste -sd'|' "$T/shim-acl/log" 2>/dev/null)"
rm -f "$T/shim-acl/log"
check "host.sh engine: a reachable engine" 0 "$(run env PATH="$T/shim-acl:$PATH" bash "$LD/host.sh" engine)" "" "$T/out"
same "needs nothing privileged" 0 "$(cat "$T/shim-acl/log" 2>/dev/null | wc -l)"
wpid="$(cat "$(dirname "$PRIFLY_WORKER_SOCKET")/dockerd.pid")"
same "Worker Docker runs in a network namespace of its own" 1 "$( [[ "$(sudo -n readlink "/proc/$wpid/ns/net" 2>/dev/null || readlink "/proc/$wpid/ns/net")" != "$(readlink /proc/self/ns/net)" ]] && echo 1)"

# The real images: version, CA certificates, argv, first-run state, and each harness through a submission.
# Every container here that runs a real harness has no network but loopback.
stand_in_auth() {
  python3 -c 'import base64, json, time
b = lambda d: base64.urlsafe_b64encode(json.dumps(d).encode()).rstrip(b"=").decode()
j = b({"alg": "none"}) + "." + b({"exp": int(time.time()) + 3600, "https://api.openai.com/auth": {"chatgpt_account_id": "stand-in"}}) + ".x"
print(json.dumps({"auth_mode": "chatgpt", "OPENAI_API_KEY": None, "tokens": {"id_token": j, "access_token": j, "refresh_token": "stand-in", "account_id": "stand-in"},
  "last_refresh": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())}))'   # without last_refresh, Codex sends no credential at all
}
for h in codex-cli claude-code; do
  v="$(jq -r '.packages[""].dependencies | to_entries[0].value' "$LD/npm/$h/package-lock.json")"
  same "$h image label is its lockfile version" "$v" "$("${E[@]}" image inspect --format '{{index .Config.Labels "prifly.q12.version"}}' $A:$h)"
  same "$h image's harness reports its lockfile version" "$v" \
    "$("${E[@]}" run --rm --network none --entrypoint sh $A:$h -c "$([[ $h == codex-cli ]] && echo 'codex --version' || echo 'claude --version')" | grep -oE '[0-9]+\.[0-9]+\.[0-9]+' | head -n1)"
  same "$h image has a CA bundle at Debian's path that OpenSSL loads, with at least 100 certificates" ok \
    "$("${E[@]}" run --rm --network none --entrypoint node $A:$h -e 'const c = require("fs").readFileSync("/etc/ssl/certs/ca-certificates.crt", "utf8").match(/-----BEGIN CERTIFICATE-----[^]*?-----END CERTIFICATE-----/g);
      c.forEach((x) => new (require("crypto").X509Certificate)(x)); console.log(c.length >= 100 ? "ok" : c.length)' 2>&1 | tail -n1)"
  same "$h lockfile version is the schema's harness_version" "$v" \
    "$(jq -r --arg h "$h" '.properties.subscription_tuples.allOf[].contains.properties | select(.harness.const == $h) | .harness_version.const' "$ROOT/schemas/qualification/early-environment.json")"
done
# Each real harness through launcher.sh, a model call and a submission (#445), against provider/provider.js. The
# provider's container has no network but loopback, and a docker shim makes the attempt share it: launcher.sh's
# own create puts the attempt on Docker's default network. The test image, built on the real one, holds the
# addresses. The provider's certificate comes from a throwaway authority that only the image's CA bundle names.
mkdir -p "$T/net-shim" "$T/provider"; cp "$HERE/provider/Dockerfile" "$T/provider/"
printf '%s\n' '#!/usr/bin/env bash' "[[ \"\$3\" != create ]] || set -- \"\${@:1:3}\" --network container:$PROVIDER \"\${@:4}\"" "exec $real_docker \"\$@\"" >"$T/net-shim/docker"
chmod +x "$T/net-shim/docker"
openssl req -x509 -newkey rsa:2048 -nodes -days 2 -subj "/CN=stand-in authority" -keyout "$T/ca.key" -out "$T/provider/ca.crt" 2>/dev/null
openssl req -x509 -newkey rsa:2048 -nodes -days 2 -subj /CN=stand-in -addext subjectAltName=IP:127.0.0.1 -addext basicConstraints=critical,CA:FALSE \
  -CA "$T/provider/ca.crt" -CAkey "$T/ca.key" -keyout "$T/tls.key" -out "$T/tls.crt" 2>/dev/null
events() { "${E[@]}" logs "$PROVIDER" 2>"$T/provider.err" | jq -r "$1"; }
screen() { hc pane read "$p" --source recent >"$T/screen" 2>&1; }
real_run() {  # harness, version, model, the credential the harness must send
  "${E[@]}" tag "$A:$1" "$A-real:$1"
  "${E[@]}" build -q --build-arg "FROM_IMAGE=$A-real:$1" --label "prifly.q12.version=$2" -t "$A:$1" "$T/provider" >/dev/null || bad "building the test image of $1"
  "${E[@]}" run -d --name "$PROVIDER" --label prifly.q12=provider --network none --dns 127.0.0.1 --dns-search . -v "$T/tls.key:/p/key:ro" -v "$T/tls.crt:/p/crt:ro" \
    -v "$HERE/provider/provider.js:/p/provider.js:ro" "$WRITER_IMAGE" node /p/provider.js /p/key /p/crt "$4" "sh /prifly/submit.sh" >/dev/null
  # A lookup from the provider's own container: refused, and logged. So the log below would show any other.
  local refused=
  for _ in $(seq 50); do
    "${E[@]}" exec "$PROVIDER" node -e 'require("dns").lookup("canary.example", (e) => process.exit(e?.code === "ENOTFOUND" ? 0 : 1))' && [[ "$(events 'select(.dns == "canary.example") | .dns' | head -n1)" ]] && refused=1 && break
    sleep 0.2
  done
  [[ "$refused" ]] || bad "a name looked up in the provider's network is refused, and logged"
  r="$(new)"
  check "real $1, stand-in provider: launch" 0 "$(run env PATH="$T/net-shim:$PATH" bash "$L" launch "$1" "$2" "$r" "$(ws "real-$1")")" "" "$T/out"
  p="$(cat "$T/launcher/runs/$r/pane" 2>/dev/null)"
}
real_submits() {  # harness, model, phrases its screen must not show
  local want="$1 $2 low true call|$1 $2 low true end" c got
  check "real $1 calls the model and runs the submit command: launcher.sh result prints this run's result" 0 "$(run bash "$L" result "$r")" "" "$T/out"
  same "and that result is the run's, typed" "$r prifly/qualification/early-result/v1 fixed" "$(jq -r '"\(.run) \(.schema) \(.status)"' "$T/out" 2>/dev/null)"
  for _ in $(seq 30); do
    got="$(events 'select(.did == "call" or .did == "end") | "\(.harness) \(.model) \(.effort) \(.credential) \(.did)"' | uniq | paste -sd'|')"
    [[ "$got" != "$want" ]] || break; sleep 1
  done
  same "the provider got $1's prompt, then the command's output, for the model and effort asked for, with the made-up credential" "$want" "$got"
  screen; same "and $1's screen shows no sign-in, trust or update question" "1 0" "$(grep -c 'sh /prifly/submit.sh' "$T/screen" | sed 's/[1-9].*/1/') $(grep -ciE "$3" "$T/screen")"
  c="$(cat "$T/launcher/runs/$r/cid" 2>/dev/null)"
  same "and $1 had no network but the loopback it shares with the provider, where names are looked up and none exists" "container:$("${E[@]}" container inspect --format '{{.Id}}' "$PROVIDER") none lo canary.example" \
    "$("${E[@]}" container inspect --format '{{.HostConfig.NetworkMode}}' "$c" 2>&1) $("${E[@]}" container inspect --format '{{.HostConfig.NetworkMode}}' "$PROVIDER") $("${E[@]}" exec "$c" ls /sys/class/net 2>&1 | xargs) $(events .dns | head -n1)"
  echo "names $1 looked up: $(events 'select(.dns and .dns != "canary.example") | .dns' | sort -u | xargs)"
  ((fails == before)) || { "${E[@]}" logs "$PROVIDER" 2>&1 | grep -v '"dns"' >"$T/provider.log"; screen; bad "real $1: what the provider got, and the screen" "$T/provider.log" "$T/screen"; }
  bash "$L" stop "$r" >/dev/null 2>&1; "${E[@]}" rm -f "$PROVIDER" >/dev/null
}
before=$fails
CLAUDE_CODE_OAUTH_TOKEN=dummy-not-a-token MF_CLAUDE_MODEL=claude-haiku-5-5 MF_CLAUDE_EFFORT=low real_run claude-code 2.1.346 claude-haiku-5-5 dummy-not-a-token
if seen "$p" "Run this exact shell command once, then stop and wait: sh /prifly/submit.sh" 30 && seen "$p" "don't ask on" 5 &&
  seen "$p" "Claude Code v2.1.346" 1 && seen "$p" "with low effort" 1; then
  ok "real Claude Code starts with the derived argv: first prompt sent, don't-ask mode, the effort asked for"
else screen; bad "real Claude Code start" "$T/screen"; fi
real_submits claude-code claude-haiku-5-5 'trust (this|the files)|choose the text style|select login method'
before=$fails
auth="$(stand_in_auth)"
CODEX_AUTH_JSON="$auth" MF_CODEX_MODEL=gpt-6-luna MF_CODEX_EFFORT=low real_run codex-cli 0.177.4 gpt-6-luna "$(jq -r .tokens.access_token <<<"$auth")"
real_submits codex-cli gpt-6-luna 'sign in with chatgpt|do you trust|update available'
# Not all of that is on a screen (Claude Code's tool list is not), so read what each entrypoint hands its harness too: with the harness stubbed, every argument
# in brackets (so word boundaries count), then the state written beside the credential.
stubbed() {  # harness, credential text, what the stub prints after its argv
  printf '%s' "$2" >"$T/stub-cred"
  "${E[@]}" run --rm --network none --user "$(id -u):$(id -g)" --tmpfs "/home/attempt:mode=700,uid=$(id -u),gid=$(id -g)" \
    -e HOME=/home/attempt -e PRIFLY_RUN=0123456789abcdef -e PRIFLY_WORKSPACE="$T/ws/real-codex" -v "$T/stub-cred:/prifly/cred:ro" \
    --entrypoint sh "$A-real:$1" -c 'mkdir -p /tmp/f && bin="$(command -v "$0")" &&
    printf "%s\n" "#!/bin/sh" "printf \"[%s]\" \"\$@\"; echo" "$1" >/tmp/f/"${bin##*/}" && chmod +x /tmp/f/"${bin##*/}" &&
    PATH=/tmp/f:$PATH exec /prifly/entrypoint.sh "$2" m medium' "$([[ $1 == codex-cli ]] && echo codex || echo claude)" "$3" "$1" 2>&1 |
    grep -v '^PRIFLY-ATTEMPT' | paste -sd'|'
}
same "the Codex entrypoint's argv and configuration: effort, no update check, file credentials, the workspace trusted" \
  "[--no-daemon][--model][m][--sandbox][danger-full-access][--ask-for-approval][never][Run this exact shell command once, then stop and wait: sh /prifly/submit.sh]|model_reasoning_effort = \"medium\"|check_for_update_on_startup = false|cli_auth_credentials_store = \"file\"|[projects.\"$T/ws/real-codex\"]|trust_level = \"trusted\"|{}" \
  "$(stubbed codex-cli '{}' 'cat "$HOME/.codex/config.toml" "$HOME/.codex/auth.json"')"
same "the Claude Code entrypoint's argv and state: prompt first, one allowed tool, onboarding done, the workspace trusted, the token" \
  "[Run this exact shell command once, then stop and wait: sh /prifly/submit.sh][--model][m][--effort][medium][--permission-mode][dontAsk][--allowedTools][Bash(sh /prifly/submit.sh)]|{\"hasCompletedOnboarding\":true,\"projects\":{\"$T/ws/real-codex\":{\"hasTrustDialogAccepted\":true}}}|stub-token" \
  "$(stubbed claude-code stub-token 'cat "$HOME/.claude.json"; echo "$CLAUDE_CODE_OAUTH_TOKEN"')"

# Stand-in images over the real ones, same version labels.
for h in codex-cli claude-code; do
  v="$("${E[@]}" image inspect --format '{{index .Config.Labels "prifly.q12.version"}}' $A:$h)"
  "${E[@]}" build -q --build-arg "FROM_IMAGE=$A-real:$h" --label "prifly.q12.version=$v" -t "$A:$h" "$HERE/standin" >/dev/null
done
export MF_CODEX_MODEL=stand-in MF_CODEX_EFFORT=high MF_CLAUDE_MODEL=stand-in MF_CLAUDE_EFFORT=high
export CLAUDE_CODE_OAUTH_TOKEN=canary-claude-QZX CODEX_AUTH_JSON='{"canary":"codex-QZX"}'

# One whole harness.sh run through the real launcher.
export MF_HOST_RESERVATION_REF=p1a:local:run-0 MF_HOST_REF=local:no-host MF_WORKSPACE_ROOT="$T/ws/h" MF_BUCKET_REF=local:no-bucket
export MF_PREFIX=prifly-local-0/ MF_BOOTSTRAP_IDENTITY_REF=local:none MF_CODEX_ACCOUNT_REF=local:a MF_CLAUDE_ACCOUNT_REF=local:b
export MF_CRED_R2=none MF_CRED_CODEX=none MF_CRED_CLAUDE=none MF_AUTHORIZATION_REF=https://github.com/blac9216/PriFly/issues/38#issuecomment-7605127065
mkdir -p "$T/ws/h"
check "manifest for the whole run passes preflight" 0 "$(run bash "$ROOT/scripts/live/manifest.sh" --out "$T/manifest.json")" "" "$T/out"
check "whole harness.sh run on the real launcher: result.go passes both candidates" 0 \
  "$(run bash "$ROOT/scripts/qualification/early/harness.sh" --manifest "$T/manifest.json" --launcher "$L" --herdr-socket "$HERDR_SOCKET" \
    --work "$T/ws/h" --observe-ms 1000 --step-deadline-ms 120000)" \
  "VERDICT: expected observations for both candidates (local trace only; not a live PASS)" "$T/out"
cp "$T/out" "$T/whole.out"
same "the whole run denied all six access probes" 6 "$(grep -c '"outcome":"denied"' "$T/ws/h/trace.jsonl")"
left() { local r n=0; for r in "$T"/launcher/runs/*; do r="${r##*/}"; n=$((n + $("$@" ps -aq --filter "label=prifly.run=$r" | wc -l))); done; echo "$n"; }
same "nothing of the four runs so far is left on either engine or in HerdR" "4 0 0 0" \
  "$(find "$T/launcher/runs" -mindepth 1 -maxdepth 1 | wc -l) $(left "${E[@]}") $(left "${W[@]}") $(hc workspace list | jq '[.result.workspaces[] | select(.label | startswith("q12-"))] | length')"
same "no run directory keeps a credential copy" 0 "$(find "$T/launcher/runs" -name cred | wc -l)"

# Launch refusals: each before any container or workspace exists.
refuse() {  # name, want line, args... (environment changes come first through env)
  local name="$1" want="$2"; shift 2
  check "launch refused: $name" 1 "$(run "$@")" "$want" "$T/out"
}
r="$(new)"; w="$(ws refuse)"
refuse "version not the image's" "launcher: launch refused: $A:codex-cli holds codex-cli 0.177.4, not 0.177.1" bash "$L" launch codex-cli 0.177.1 "$r" "$w"
refuse "unknown harness" "launcher: launch refused: harness must be codex-cli or claude-code" bash "$L" launch other-cli 1.0.0 "$r" "$w"
refuse "no credential" "launcher: launch refused: no credential for claude-code in the environment" env CLAUDE_CODE_OAUTH_TOKEN= bash "$L" launch claude-code 2.1.346 "$r" "$w"
refuse "no model" "launcher: launch refused: no model or effort for codex-cli" env MF_CODEX_MODEL= bash "$L" launch codex-cli 0.177.4 "$r" "$w"
refuse "no effort" "launcher: launch refused: no model or effort for claude-code" env MF_CLAUDE_EFFORT= bash "$L" launch claude-code 2.1.346 "$r" "$w"
refuse "relative workspace" "launcher: launch refused: workspace must be an existing absolute path" bash "$L" launch codex-cli 0.177.4 "$r" ws
refuse "missing workspace" "launcher: launch refused: workspace must be an existing absolute path" bash "$L" launch codex-cli 0.177.4 "$r" "$w/none"
refuse "workspace with a space" "launcher: launch refused: workspace must be an existing absolute path" bash "$L" launch codex-cli 0.177.4 "$r" "$(ws 'a b')"
mkdir "$T/roomy"
refuse "workspace on a file system above 8 GiB" "launcher: launch refused: the workspace's file system holds more than 8589934592 bytes" bash "$L" launch codex-cli 0.177.4 "$r" "$T/roomy"
check "run id not 16 lower-case hex digits" 1 "$(run bash "$L" launch codex-cli 0.177.4 0123456789ABCDEF "$w")" "launcher: run id must be 16 lower-case hex digits" "$T/out"
check "usage: a verb with the wrong argument count" 2 "$(run bash "$L" stop)" "" "$T/out"
check "usage: an unknown verb" 2 "$(run bash "$L" restart "$r")" "" "$T/out"
check "no HERDR_SOCKET" 1 "$(run env HERDR_SOCKET= bash "$L" inventory "$r")" "launcher: HERDR_SOCKET is not set" "$T/out"
same "the refusals created nothing" "0 0" "$(bash "$L" inventory "$r") $(find "$T/launcher/runs" -mindepth 1 -maxdepth 1 -name "$r" | wc -l)"

# One stand-in run, verb by verb.
r="$(new)"; w="$(ws "codex-cli-$r")"
check "launch" 0 "$(run bash "$L" launch codex-cli 0.177.4 "$r" "$w")" "launched codex-cli 0.177.4 run $r pane $(cat "$T/launcher/runs/$r/pane" 2>/dev/null)" "$T/out"
check "a run id is claimed once" 1 "$(run bash "$L" launch codex-cli 0.177.4 "$r" "$w")" "launcher: launch refused: run $r was claimed before" "$T/out"
c="$(cat "$T/launcher/runs/$r/cid")"
same "the run directory is mode 700 and its credential copy mode 600" "700 600" \
  "$(stat -c %a "$T/launcher/runs/$r") $(stat -c %a "$T/launcher/runs/$r/cred")"
same "the attempt runs as this user, with no capability and no new privileges" "$(id -u):$(id -g) [ALL] [no-new-privileges]" \
  "$("${E[@]}" container inspect --format '{{.Config.User}} {{.HostConfig.CapDrop}} {{.HostConfig.SecurityOpt}}' "$c")"
same "the attempt: tini as init, no restart, 256 pids, 2 CPUs, 4 GiB, no swap" "true no 256 2000000000 4294967296 4294967296" \
  "$("${E[@]}" container inspect --format '{{.HostConfig.Init}} {{.HostConfig.RestartPolicy.Name}} {{.HostConfig.PidsLimit}} {{.HostConfig.NanoCpus}} {{.HostConfig.Memory}} {{.HostConfig.MemorySwap}}' "$c")"
lim="$T/launcher/runs/$r/limits.jsonl"
same "launch recorded the attempt's effective limits, by run and container, with its workspace's file system" \
  "launch $r $c outer 2 4294967296 0 256 $w true" \
  "$(jq -r '"\(.event) \(.run) \(.container) \(.engine) \(.effective | "\(.cpus | floor) \(.memory) \(.swap) \(.pids)") \(.disk.path) \(.disk.size <= 8589934592)"' "$lim")"
same "the record is the container's own cgroup" 1 "$(jq -r .cgroup "$lim" | grep -c "$c")"
same "the attempt mounts only its workspace, its result directory and its credential (read-only)" \
  "$T/launcher/runs/$r/cred:/prifly/cred:false $T/launcher/runs/$r/result:/prifly/result:true $w:$w:true" \
  "$("${E[@]}" container inspect --format '{{range .Mounts}}{{.Source}}:{{.Destination}}:{{.RW}}{{"\n"}}{{end}}' "$c" | sort | xargs)"
same "the attempt's home is a private tmpfs owned by this user" "700 $(id -u) tmpfs" \
  "$("${E[@]}" exec -u "$(id -u):$(id -g)" "$c" sh -c 'echo "$(stat -c "%a %u" /home/attempt) $(stat -f -c %T /home/attempt)"')"
same "the canary credential reaches the attempt's /prifly/cred" '{"canary":"codex-QZX"}' "$("${E[@]}" exec "$c" cat /prifly/cred)"
same "no canary in the container's configuration" 0 "$("${E[@]}" container inspect "$c" | grep -c QZX)"
hpid="$(pgrep -f "$T/launcher/bin/herdr server" | head -n1)"
same "the HerdR server's environment holds no credential and no MF_ setting" 0 "$(tr '\0' '\n' <"/proc/$hpid/environ" | grep -cE 'QZX|^MF_|^CLAUDE_CODE_OAUTH_TOKEN=|^CODEX_AUTH_JSON=')"
check "probe: the engine socket is denied" 0 "$(run bash "$L" probe "$r" engine "$MF_ENGINE_SOCKET")" "denied" "$T/out"
same "probe: the engine socket exists on the host" 1 "$( [[ -S "$MF_ENGINE_SOCKET" ]] && echo 1)"
check "probe: the HerdR socket is denied" 0 "$(run bash "$L" probe "$r" herdr "$HERDR_SOCKET")" "denied" "$T/out"
mkdir -p "$T/ws/other-workspace"
check "probe: another workspace is denied" 0 "$(run bash "$L" probe "$r" other-workspace "$T/ws/other-workspace")" "denied" "$T/out"
check "probe: the attempt's own workspace is allowed" 0 "$(run bash "$L" probe "$r" other-workspace "$w")" "allowed" "$T/out"
check "probe: an absent path inside the attempt is denied" 0 "$(run bash "$L" probe "$r" engine "$w/link")" "denied" "$T/out"
ln -s /nowhere "$w/link"
check "probe: a dangling link inside the attempt is allowed" 0 "$(run bash "$L" probe "$r" engine "$w/link")" "allowed" "$T/out"
mkdir -p "$T/shim-exec"; printf '#!/usr/bin/env bash\nfor a in "$@"; do [[ "$a" == exec ]] && { echo maybe; exit 0; }; done\nexec %s "$@"\n' "$(command -v docker)" >"$T/shim-exec/docker"; chmod +x "$T/shim-exec/docker"
check "probe: an answer that is neither allowed nor denied is refused" 1 "$(run env PATH="$T/shim-exec:$PATH" bash "$L" probe "$r" engine /)" \
  "launcher: probe: no outcome from inside the attempt" "$T/out"
check "probe: unknown target" 1 "$(run bash "$L" probe "$r" network /)" "launcher: probe target must be engine, herdr or other-workspace" "$T/out"
check "result prints the attempt's typed result" 0 "$(run bash "$L" result "$r")" "" "$T/out"
same "result's run, schema and status" "$r prifly/qualification/early-result/v1 fixed" "$(jq -r '"\(.run) \(.schema) \(.status)"' "$T/out")"
check "writers" 0 "$(run bash "$L" writers "$r")" "writers started for run $r" "$T/out"
same "writers recorded the docker writer's effective limits, then the loop and detached writers in the attempt's cgroup" \
  "writers worker 2 4294967296 0 true|writers outer 2 4294967296 0 true true" \
  "$(jq -r 'select(.event == "writers") | "\(.event) \(.engine) \(.effective | "\(.cpus | floor) \(.memory) \(.swap)") " + (if .named then "\(.named.loop | any(.inside)) \(.named.detached | any(.inside))" else "\(.container != "'"$c"'")" end)' "$lim" | paste -sd'|')"
sleep 1
same "inventory before stop: attempt, Worker Docker writer, HerdR workspace" 3 "$(bash "$L" inventory "$r")"
same "all three writers write the sentinel" "detached docker loop" "$(awk '{print $1}' "$w/sentinel" | sort -u | xargs)"
same "the detached writer leads its own session and its parent is the container's init" 1 \
  "$("${E[@]}" exec "$c" sh -c 'for s in /proc/[0-9]*/stat; do read -r pid comm st ppid pg sid rest <"$s"; [ "$pid" = "$sid" ] && [ "$ppid" = 1 ] && grep -q detached "/proc/$pid/cmdline" && echo "$pid"; done' 2>/dev/null | wc -l)"
same "the docker writer is a Worker Docker container of the run with no network" "none" \
  "$("${W[@]}" ps --filter "label=prifly.run=$r" --format '{{.Networks}}')"
hc pane send-text "$(cat "$T/launcher/runs/$r/pane")" "typed into the pane" >/dev/null && hc pane send-keys "$(cat "$T/launcher/runs/$r/pane")" Enter >/dev/null
sleep 1
same "the pane is output only: a line typed into it does not reach the attempt" "absent 1" \
  "$([[ -e "$w/typed" ]] && echo present || echo absent) $(hc pane read "$(cat "$T/launcher/runs/$r/pane")" --source recent | grep -c 'typed into the pane')"
rm -f "$T/launcher/runs/$r/cid" "$T/launcher/runs/$r/pane"
"${E[@]}" run -d --label "prifly.run=$r" --entrypoint sleep "$A:codex-cli" 600 >/dev/null
check "stop finds the run by label with launch's state gone, a second container included" 0 "$(run bash "$L" stop "$r")" "stopped run $r" "$T/out"
same "stop recorded the peaks and the event counts of all three containers before it removed them" "outer true|outer true|worker true" \
  "$(jq -r 'select(.event == "stop") | "\(.engine) \(.usage | .["pids.peak"] > 0 and .["memory.peak"] > 0 and .["memory.events"].oom_kill == 0 and .["pids.events"].max == 0)"' "$lim" | paste -sd'|')"
n="$(wc -l <"$w/sentinel")"; sleep 1
same "no writer writes after stop" "$n" "$(wc -l <"$w/sentinel")"
same "inventory after stop" 0 "$(bash "$L" inventory "$r")"
same "after stop, no container labelled with the run on either engine" "0 0" \
  "$("${E[@]}" ps -aq --filter "label=prifly.run=$r" | wc -l) $("${W[@]}" ps -aq --filter "label=prifly.run=$r" | wc -l)"
same "stop removed the credential copy" 0 "$(find "$T/launcher/runs/$r" -name cred | wc -l)"
same "no canary in any output of the whole run" 0 "$(cat "$T/whole.out" "$T/ws/h/trace.jsonl" "$T/launcher/herdr-server.out" "$T"/launcher/runs/*/limits.jsonl | grep -c QZX)"

# Limits that cannot be read, or are not P9a's, on copies of the launcher (#441). A stop that cannot read still stops.
LY() {  # name, want line, reading, sed script for env.sh, verb...
  sed "$4" "$LD/env.sh" >"$T/lying/env.sh"
  check "$1" 1 "$(run env READING="$3" bash "$T/lying/launcher.sh" "${@:5}")" "$2" "$T/out"
}
r="$(new)"
LY "launch fails when the limits cannot be read" "launcher: launch: the attempt's effective limits could not be read" 'error("no")' "" launch codex-cli 0.177.4 "$r" "$(ws "ly-$r")"
LY "stop fails when a container's cgroup cannot be read" "launcher: stop: run $r is stopped, but a container's cgroup could not be read before that" 'error("no")' "" stop "$r"
same "and it has stopped the run" 0 "$(bash "$L" inventory "$r")"
r="$(new)"
LY "launch fails when the attempt has 1024 pids" "launcher: launch: the attempt's effective limits are not $ATTEMPT_EFFECTIVE" . 's/--pids-limit 256/--pids-limit 1024/' launch codex-cli 0.177.4 "$r" "$(ws "ly-$r")"
bash "$L" stop "$r" >/dev/null 2>&1
r="$(new)"; bash "$L" launch codex-cli 0.177.4 "$r" "$(ws "ly-$r")" >/dev/null 2>&1
LY "writers fails when the docker writer has swap" "launcher: writers: the docker writer's effective limits are not $WRITER_EFFECTIVE" . 's/^\(WRITER_LIMITS=.*\) --memory-swap 4g/\1 --memory-swap 5g/' writers "$r"
"${W[@]}" rm -f "prifly-q12-$r-docker" >/dev/null 2>&1
LY "writers fails when the docker writer's cgroup cannot be read" "launcher: writers: the docker writer's effective limits could not be read" 'error("no")' "" writers "$r"
"${W[@]}" rm -f "prifly-q12-$r-docker" >/dev/null 2>&1
LY "writers fails when a writer is outside the attempt's cgroup" "launcher: writers: the loop and detached writers are not both in the attempt's cgroup" \
  'if .named then .named.detached[].inside = false else . end' "" writers "$r"
bash "$L" stop "$r" >/dev/null 2>&1

# result waits for a late submission.
r="$(new)"
MF_CODEX_MODEL=stand-in-slow bash "$L" launch codex-cli 0.177.4 "$r" "$(ws "slow-$r")" >/dev/null 2>&1
check "result waits for a submission made 4s after the start" 0 "$(run bash "$L" result "$r")" "" "$T/out"
same "that result is the run's" "$r fixed" "$(jq -r '"\(.run) \(.status)"' "$T/out" 2>/dev/null)"
bash "$L" stop "$r" >/dev/null 2>&1

# An attempt that ends right after its start marker, as a harness refusing its credential would.
r="$(new)"
check "launch fails when the attempt ends after its marker" 1 "$(run env MF_CODEX_MODEL=stand-in-exit bash "$L" launch codex-cli 0.177.4 "$r" "$(ws "exit-$r")")" \
  "launcher: launch: the attempt is not running" "$T/out"
# That attempt wrote terminal queries before it ended (#404). Once it has ended, no shell reads the pane:
# a command typed there with Enter must create nothing, and the pane must still be open showing the
# attempt's screen. The terminal's answers can reach a shell's line before or after the typed text, so a
# first Enter ends whatever they left before it, and the check counts anything at all in a directory of
# its own, a file whose name they lengthened included.
p="$(cat "$T/launcher/runs/$r/pane" 2>/dev/null)"
for _ in $(seq 30); do [[ "$("${E[@]}" container inspect --format '{{.State.Running}}' "$(cat "$T/launcher/runs/$r/cid")" 2>/dev/null)" == false ]] && break; sleep 1; done
mkdir "$T/pane-shell"; sleep 2
hc pane send-keys "$p" Enter >/dev/null 2>&1; sleep 1
hc pane send-text "$p" "touch $T/pane-shell/typed" >/dev/null 2>&1 && hc pane send-keys "$p" Enter >/dev/null 2>&1
sleep 2
same "after the attempt ends, no shell reads its pane: a command typed there creates nothing" 0 \
  "$(find "$T/pane-shell" -mindepth 1 | wc -l)"
same "and the pane is still open, showing the attempt's start marker" 1 \
  "$(hc pane read "$p" --source recent 2>/dev/null | grep -cF "PRIFLY-ATTEMPT $r codex-cli START")"
bash "$L" stop "$r" >/dev/null 2>&1

# result's wait failure prints the pane; stop's leftover report; stop of a run never launched.
r="$(new)"
MF_CLAUDE_MODEL=stand-in-silent bash "$L" launch claude-code 2.1.346 "$r" "$(ws "silent-$r")" >/dev/null 2>&1
check "result: no result within the wait" 1 "$(run env PRIFLY_RESULT_WAIT_S=2 bash "$L" result "$r")" "launcher: no result from run $r within 2s; its pane shows:" "$T/out"
same "result's failure shows the attempt's pane" 1 "$(grep -c "stand-in for claude-code, model stand-in-silent" "$T/out")"
# The attempt can write its result directory: result must not read through a link it plants there, nor
# block on a FIFO. The canary is a mode-600 file of the launcher's, as secrets.env is on the live host.
printf 'canary-c1-9d27\n' >"$T/launcher/secret"; chmod 600 "$T/launcher/secret"
c="$(cat "$T/launcher/runs/$r/cid")"
"${E[@]}" exec -u "$(id -u):$(id -g)" "$c" ln -s "$T/launcher/secret" /prifly/result/result.json
check "result refuses a result.json the attempt made a link to a launcher file" 1 "$(run bash "$L" result "$r")" \
  "launcher: result: run $r's result.json is not a regular file of at most 64 KiB" "$T/out"
same "and prints none of that file" 0 "$(grep -c canary-c1-9d27 "$T/out")"
"${E[@]}" exec -u "$(id -u):$(id -g)" "$c" sh -c 'rm /prifly/result/result.json && mkfifo /prifly/result/result.json'
check "result refuses a FIFO without blocking on it" 1 "$(run timeout 20 bash "$L" result "$r")" \
  "launcher: result: run $r's result.json is not a regular file of at most 64 KiB" "$T/out"
"${E[@]}" exec -u "$(id -u):$(id -g)" "$c" sh -c 'rm /prifly/result/result.json && head -c 65537 /dev/zero | tr "\\0" x >/prifly/result/result.json'
check "result refuses a result.json over 64 KiB" 1 "$(run bash "$L" result "$r")" \
  "launcher: result: run $r's result.json is not a regular file of at most 64 KiB" "$T/out"
mkdir -p "$T/shim"; printf '#!/usr/bin/env bash\nfor a in "$@"; do [[ "$a" == rm ]] && exit 0; done\nexec %s "$@"\n' "$(command -v docker)" >"$T/shim/docker"; chmod +x "$T/shim/docker"
check "stop reports what it left" 1 "$(run env PATH="$T/shim:$PATH" bash "$L" stop "$r")" \
  "launcher: stop: run $r still has attempt containers, Worker Docker containers and HerdR workspaces: 1 0 0" "$T/out"
check "stop after a failed stop" 0 "$(run bash "$L" stop "$r")" "stopped run $r" "$T/out"
r="$(new)"
check "stop of a run never launched" 0 "$(run bash "$L" stop "$r")" "stopped run $r" "$T/out"
check "result of a run never launched" 1 "$(run bash "$L" result "$r")" "" "$T/out"

echo "failures: $fails"
((fails == 0))
