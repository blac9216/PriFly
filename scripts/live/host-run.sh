#!/usr/bin/env bash
# Runs on the disposable probe host, over SSH from live-probe.yml's run job, for probe q12 or q13. It reads
# two files the job sent: ~/prifly/refs.env (references and settings only) and ~/prifly/secrets.env (mode 600:
# the credentials the launcher or probe needs, from environment secrets and the host's R2 key set). Each probe takes
# two calls (#437, #439). PROBE-setup, before the job has charged a ledger or sent secrets.env, does everything up to
# the runner: it records the host tuple, installs jq, Docker and the pinned Go, builds the manifest with manifest.sh,
# refuses unless preflight.sh exits 0 on it, and prepares what the runner needs, leaving it in ~/prifly/setup.env. Then
# PROBE runs the one runner the probe names, and refuses if setup.env is not there. Everything they and the runner
# print goes to files under --out, which the job copies back into the encrypted bundle.
# Usage: host-run.sh --probe q12-setup|q12|q13-setup|q13 --out DIR
# refs.env: the MF_* references manifest.sh reads, plus LIVE_LAUNCHER or LIVE_PROBE (a path in this tree),
# STEP_DEADLINE_MS, OBSERVE_MS, HERDR_SOCKET (q12). q13 also needs ~/prifly/ledger.json, the prior P12a use.
# q12-setup: launcher/host.sh up (HerdR server, Worker Docker, attempt images; DIR/launcher-host.out); the two
# servers must outlive this call's SSH session. q12: harness.sh under timed.sh (TERM at 3600 s, KILL after 4 x the
# step deadline + 2 s), recorded in DIR/harness-time.json.
# q13-setup (#400): litestream-install.sh fetches the pinned Litestream archive and checks its
# digest before extracting it (DIR/litestream-install.out); "probe.sh build" pays the probe's build before the
# runner's first bounded call (DIR/probe-build.out), with PATH and HOME alone, since a build needs no
# credential (and with TMPDIR unset both times, the runner's probe calls find the binary it built). q13:
# publication.sh --ledger ~/prifly/ledger.json, through q13-probe-env.sh, which maps MF_BUCKET_REF and the
# host's R2_* key set to the probe's Q13_* names, with Q13_PROBE_STATE under the work root, for that call only.
# The run for Q20 (#458) is this same q13.
# The final ledger is copied to DIR/ledger-final.json, and after every exit of publication.sh each run's serve.log,
# litestream.log and litestream.yml go to DIR/logs/run1..3 (never a database), and each probe call's output, probe.N, to
# DIR/probe: only there does a verify that passed say why it reseeded, or a group why one member did not commit (#527).
# This script's own output is DIR/host-run.out, or DIR/host-setup.out for a setup.
# Resource limits (#441, P1a). q12: launcher/host.sh and launcher.sh apply, measure and record P9a's limits; each
# run's records are copied to DIR/limits/RUN.jsonl. q13 has no attempt, so P1's reservation bounds the whole probe:
# before it reads secrets.env, the q13 call starts itself again in a systemd scope with Q13_SCOPE's limits, so
# every process of the runner, the probe and Litestream starts in that scope. On an 8-vCPU host the 8-CPU quota cannot bind, and the
# hardware is the CPU limit; the 80 GiB root volume is the disk limit. q13-setup shows the memory limit binds, in a
# scope with the same limits (DIR/scope-measure.json). q13 appends launcher/cgroup.sh's record of its scope, with the
# root volume's use and where the runner's, the probe's and Litestream's processes are, to DIR/enforcement.jsonl
# before the runner, every 10 s, and after it. If those records do not hold (checked at the end), a passing exit becomes 1.
# Exit: the runner's exit; 0 a setup finished; 20 refused before the runner started.
set -euo pipefail
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$HERE/../.." && pwd)" EARLY="$ROOT/scripts/qualification/early"
[[ $# -eq 4 && "$1 $3" == "--probe --out" && "$2" =~ ^q1[23](-setup)?$ ]] || { echo "usage: host-run.sh --probe q12-setup|q12|q13-setup|q13 --out DIR" >&2; exit 2; }
PROBE="$2" OUT="$4"
Q13_MEMORY="${Q13_MEMORY:-$((16 * 1024 ** 3))}"  # rehearse-q13.sh sets a lower one; run-live.sh sets none
Q13_SCOPE=(-p CPUQuota=800% -p "MemoryMax=$Q13_MEMORY" -p MemorySwapMax=0 -p OOMPolicy=continue)
scoped() {  # NAME COMMAND...: runs COMMAND as this user in a new systemd scope NAME with Q13_SCOPE's limits
  # Without --expand-environment=no, systemd 258 and later expand dollar signs in COMMAND (the host has 255).
  sudo -n systemd-run --scope --quiet --collect --expand-environment=no --unit="$1" "${Q13_SCOPE[@]}" -- \
    setpriv --reuid "$(id -u)" --regid "$(id -g)" --init-groups env HOME="$HOME" PATH="$PATH" PRIFLY_SCOPE="$1" Q13_MEMORY="$Q13_MEMORY" "${@:2}"
}
if [[ "$PROBE" == q13 && "${PRIFLY_SCOPE:-}" != prifly-q13 ]]; then
  rc=0; scoped prifly-q13 bash "$HERE/host-run.sh" "$@" || rc=$?
  [[ -e "$OUT/host-run.out" ]] || { echo "REFUSED: host-run: the scope did not start"; rc=20; }
  exit "$rc"
fi
mkdir -p "$OUT/tuple"
if [[ "$PROBE" == *-setup ]]; then exec >"$OUT/host-setup.out" 2>&1; else exec >"$OUT/host-run.out" 2>&1; fi
refuse() { echo "REFUSED: host-run: $*"; exit 20; }
set -a
# shellcheck disable=SC1090,SC1091  # files the run job wrote
source "$HOME/prifly/refs.env"
# shellcheck disable=SC1090,SC1091
[[ "$PROBE" == *-setup ]] || source "$HOME/prifly/secrets.env"
set +a

if [[ "$PROBE" != *-setup ]]; then
  [[ -s "$HOME/prifly/setup.env" ]] || refuse "$PROBE-setup did not finish on this host"
  # shellcheck disable=SC1090,SC1091  # PATH, and for q13 LS, written by the setup below
  source "$HOME/prifly/setup.env"
  set +e
  if [[ "$PROBE" == q12 ]]; then
    A=$((4 * STEP_DEADLINE_MS / 1000 + 2))
    bash "$HERE/timed.sh" --limit-s 3600 --allowance-s "$A" --record "$OUT/harness-time.json" -- \
      bash "$EARLY/harness.sh" --manifest "$OUT/manifest.json" --launcher "$ROOT/$LIVE_LAUNCHER" \
      --herdr-socket "$HERDR_SOCKET" --work "$MF_WORKSPACE_ROOT" --observe-ms "$OBSERVE_MS" \
      --step-deadline-ms "$STEP_DEADLINE_MS" >"$OUT/harness.out" 2>&1
    rc=$?; set -e; echo "runner exit: $rc"
    cp "$MF_WORKSPACE_ROOT/trace.jsonl" "$OUT/harness-trace.jsonl" 2>/dev/null || true
    mkdir -p "$OUT/limits"
    for f in "$HOME"/prifly/launcher/runs/*/limits.jsonl; do
      cp "$f" "$OUT/limits/$(basename "$(dirname "$f")").jsonl" || echo "no limit records of an attempt"
    done
  else
    enforced() { bash "$EARLY/launcher/cgroup.sh" $$ --disk / --named publication.sh 'prifly-q13-probe-*' litestream >>"$OUT/enforcement.jsonl"; }
    enforced || refuse "the scope's limits could not be read"
    jq -e --argjson m "$Q13_MEMORY" '(.cgroup | endswith("/prifly-q13.scope")) and .effective.cpus == 8 and .effective.memory == $m and .effective.swap == 0' \
      "$OUT/enforcement.jsonl" >/dev/null || refuse "the scope's effective limits are not Q13_SCOPE's"
    timedatectl show >"$OUT/tuple/clock-before.txt" || true
    while sleep 10; do enforced || true; done & sampler=$!
    bash "$HERE/q13-probe-env.sh" --litestream "$LS" --state "$MF_WORKSPACE_ROOT/q13-probe-state" -- \
      bash "$EARLY/publication.sh" --manifest "$OUT/manifest.json" --probe "$ROOT/$LIVE_PROBE" \
      --ledger "$HOME/prifly/ledger.json" --work "$MF_WORKSPACE_ROOT" >"$OUT/publication.out" 2>"$OUT/publication.err"
    rc=$?; set -e; echo "runner exit: $rc"
    cp "$HOME/prifly/ledger.json" "$OUT/ledger-final.json"
    cp "$MF_WORKSPACE_ROOT/trace.jsonl" "$OUT/publication-trace.jsonl" 2>/dev/null || true
    kill "$sampler"; wait "$sampler" 2>/dev/null || true
    timedatectl show >"$OUT/tuple/clock-after.txt" || true
    for n in 1 2 3; do for f in serve.log litestream.log litestream.yml; do
      [[ ! -f "$MF_WORKSPACE_ROOT/run$n/$f" ]] || { mkdir -p "$OUT/logs/run$n" && cp "$MF_WORKSPACE_ROOT/run$n/$f" "$OUT/logs/run$n/"; } || echo "copying run$n/$f failed"
    done; done
    { mkdir -p "$OUT/probe" && find "$MF_WORKSPACE_ROOT" -maxdepth 1 -type f -name 'probe.[0-9]*' -exec cp -t "$OUT/probe" {} +; } || echo "copying the probe's outputs failed"
    # Held: the last record was read, no process in the scope was killed for memory, each of the three was seen, and never outside.
    if ! { enforced && jq -se '(last.usage["memory.events"].oom_kill == 0) and ([.[].named | to_entries[]] | group_by(.key)
        | length == 3 and all(map(.value[]) | length > 0 and all(.inside)))' "$OUT/enforcement.jsonl" >/dev/null; }; then
      ((rc != 0)) || rc=1
      echo "the records of the scope's limits do not hold: exit $rc"
    fi
  fi
  exit "$rc"
fi

# The host tuple P1a binds evidence to (#385); kernel, cgroup mode, engine, filesystem and resources.
tok="$(curl -fsS -X PUT -H 'X-aws-ec2-metadata-token-ttl-seconds: 300' http://169.254.169.254/latest/api/token || true)"
for k in instance-id instance-type ami-id placement/region; do
  echo "$k: $(curl -fsS -H "X-aws-ec2-metadata-token: $tok" "http://169.254.169.254/latest/meta-data/$k" || echo unknown)"
done >"$OUT/tuple/instance.txt"
{ uname -a; cat /etc/os-release; echo "cgroup: $(stat -fc %T /sys/fs/cgroup)"; nproc; free -b; df -B1 /; findmnt -no FSTYPE,OPTIONS /; id; } >"$OUT/tuple/host.txt" 2>&1
# The image's own apt job may hold a lock (#444). DPkg::Lock::Timeout makes apt-get wait for the dpkg locks only, not for
# the package-list lock update takes or the archive lock install takes, so a call that fails is also tried again.
# An update whose mirror cannot be reached exits 0 without its lists (#448), so they are fetched again before each repeated
# install; that fetch may fail too, and only the install decides. A mirror that accepts a connection and never answers
# holds one update for many times Acquire::http::Timeout (24 with its default 3 retries and Ubuntu's four suites on two hosts), so all the calls share one deadline, and a call still running then is ended.
APT_LIMIT_S=1500
APT_END=$((SECONDS + APT_LIMIT_S))
apt_try() {  # COMMAND...: one call, waiting at most 10 s for a dpkg lock; TERM at the deadline and KILL 10 s later
  local left=$((APT_END - SECONDS))
  ((left > 0)) || return 1  # timeout reads 0 as no limit
  sudo DEBIAN_FRONTEND=noninteractive timeout -k 10 "$left" apt-get -qq -o DPkg::Lock::Timeout=10 -o Acquire::Retries=3 -o Acquire::http::Timeout=10 "$@" >/dev/null
}
apt_get() {  # COMMAND...: at most 30 tries, 10 s apart
  local n
  for ((n = 1; ; n++)); do
    [[ $n -eq 1 || "$1" != install ]] || apt_try update || true
    apt_try "$@" && return
    ((SECONDS < APT_END)) || refuse "apt-get $1 had not succeeded when apt-get's $APT_LIMIT_S s ran out"
    ((n < 30)) || refuse "apt-get $1 failed 30 times"
    sleep 10
  done
}
apt_get update
apt_get install -y jq docker.io python3 acl
sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0 >/dev/null 2>&1 || true
{ dpkg-query -W jq docker.io python3; sudo docker version --format '{{json .}}'; ps -o args= -C dockerd; } >"$OUT/tuple/engine.txt" 2>&1
PATH="$(bash "$HERE/go-toolchain.sh" --into "$HOME/prifly/go"):$PATH"
go version >>"$OUT/tuple/host.txt"

bash "$HERE/manifest.sh" --out "$OUT/manifest.json" >"$OUT/preflight.out" 2>&1 || refuse "preflight exit $?"
mkdir -p "$MF_WORKSPACE_ROOT"
LS=""
case "$PROBE" in
  q12-setup)
    [[ -n "${LIVE_LAUNCHER:-}" && -x "$ROOT/$LIVE_LAUNCHER" ]] || refuse "no launcher (#221) at LIVE_LAUNCHER"
    bash "$EARLY/launcher/host.sh" up >"$OUT/launcher-host.out" 2>&1 || refuse "launcher host setup exit $?" ;;
  q13-setup)
    [[ -n "${LIVE_PROBE:-}" && -x "$ROOT/$LIVE_PROBE" ]] || refuse "no probe (#229) at LIVE_PROBE"
    LS="$(bash "$HERE/litestream-install.sh" --into "$HOME/prifly/litestream" 2>"$OUT/litestream-install.out")" ||
      refuse "litestream install exit $?"
    # shellcheck disable=SC2016  # the scope's shell expands these
    scoped prifly-q13-measure bash -c 'rc=0; tail /dev/zero || rc=$?; echo "tail exit: $rc" >&2; exec bash "$1" $$' _ "$EARLY/launcher/cgroup.sh" \
      >"$OUT/scope-measure.json" || refuse "the scope's memory limit could not be measured"
    # The peak must reach the limit to within 1%, and never pass it.
    jq -e --argjson m "$Q13_MEMORY" '.effective.memory == $m and .effective.cpus == 8 and .effective.swap == 0 and .usage["memory.events"].oom_kill > 0
      and .usage["memory.peak"] <= $m and .usage["memory.peak"] >= $m * 0.99' "$OUT/scope-measure.json" >/dev/null || refuse "the scope's limits do not hold"
    env -i PATH="$PATH" HOME="$HOME" "$ROOT/$LIVE_PROBE" build >"$OUT/probe-build.out" 2>&1 || refuse "probe build exit $?" ;;
esac
# The host before the runner: the volume and the mounts, and what the host itself uses (P1a), over 5 s.
{ lsblk -b; df -B1 / "$MF_WORKSPACE_ROOT"; findmnt -T "$MF_WORKSPACE_ROOT"; free -b; vmstat -w 5 2; ps -eo rss,time,comm --sort=-rss | head -n 25; } >"$OUT/tuple/idle.txt" 2>&1
printf 'PATH=%q\nLS=%q\n' "$PATH" "$LS" >"$HOME/prifly/setup.env"
echo "setup finished"
