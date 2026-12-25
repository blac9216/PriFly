#!/usr/bin/env bash
# Runs on the disposable probe host, over SSH from live-probe.yml's run job, for probe q12 or q13. It reads
# two files the job sent: ~/prifly/refs.env (references and settings only) and ~/prifly/secrets.env (mode 600:
# the credentials the launcher or probe needs, from environment secrets and the host's R2 key set). q13 takes two
# calls (#437): q13-setup, before the job has charged the P12a ledger or sent secrets.env, does everything up to the
# runner; then q13 runs the runner alone. q12 is one call. The setup
# records the host tuple, installs jq, Docker and the pinned Go, builds the manifest with manifest.sh, and only
# if preflight.sh exits 0 on it runs the one runner the probe names. Everything it and the runner print
# goes to files under --out, which the job copies back into the encrypted bundle.
# Usage: host-run.sh --probe q12|q13-setup|q13 --out DIR
# refs.env: the MF_* references manifest.sh reads, plus LIVE_LAUNCHER or LIVE_PROBE (a path in this tree),
# STEP_DEADLINE_MS, OBSERVE_MS, HERDR_SOCKET (q12). q13 also needs ~/prifly/ledger.json, the prior P12a use.
# q12: launcher/host.sh up (HerdR server, Worker Docker, attempt images; DIR/launcher-host.out), then
# harness.sh under timed.sh (TERM at 3600 s, KILL after 4 x the step deadline + 2 s), recorded in
# DIR/harness-time.json. q13-setup (#400): litestream-install.sh fetches the pinned Litestream archive and checks its
# digest before extracting it (DIR/litestream-install.out); "probe.sh build" pays the probe's build before the
# runner's first bounded call (DIR/probe-build.out), with PATH and HOME alone, since a build needs no
# credential (and with TMPDIR unset both times, the runner's probe calls find the binary it built);
# PATH and the Litestream executable go to ~/prifly/setup.env, which q13 refuses without. q13:
# publication.sh --ledger ~/prifly/ledger.json, through q13-probe-env.sh, which maps MF_BUCKET_REF and the
# host's R2_* key set to the probe's Q13_* names, with Q13_PROBE_STATE under the work root, for that call only.
# The final ledger is copied to DIR/ledger-final.json. This script's own output is DIR/host-run.out, or
# DIR/host-setup.out for q13-setup.
# Exit: the runner's exit; 0 q13-setup finished; 20 refused before the runner started.
set -euo pipefail
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$HERE/../.." && pwd)" EARLY="$ROOT/scripts/qualification/early"
[[ $# -eq 4 && "$1 $3" == "--probe --out" && "$2" =~ ^(q12|q13-setup|q13)$ ]] || { echo "usage: host-run.sh --probe q12|q13-setup|q13 --out DIR" >&2; exit 2; }
PROBE="$2" OUT="$4"
mkdir -p "$OUT/tuple"
if [[ "$PROBE" == q13-setup ]]; then exec >"$OUT/host-setup.out" 2>&1; else exec >"$OUT/host-run.out" 2>&1; fi
refuse() { echo "REFUSED: host-run: $*"; exit 20; }
set -a
# shellcheck disable=SC1090,SC1091  # files the run job wrote
source "$HOME/prifly/refs.env"
# shellcheck disable=SC1090,SC1091
[[ "$PROBE" == q13-setup ]] || source "$HOME/prifly/secrets.env"
set +a

if [[ "$PROBE" == q13 ]]; then
  [[ -s "$HOME/prifly/setup.env" ]] || refuse "q13-setup did not finish on this host"
  # shellcheck disable=SC1090,SC1091  # PATH and LS, written by q13-setup below
  source "$HOME/prifly/setup.env"
  set +e
  bash "$HERE/q13-probe-env.sh" --litestream "$LS" --state "$MF_WORKSPACE_ROOT/q13-probe-state" -- \
    bash "$EARLY/publication.sh" --manifest "$OUT/manifest.json" --probe "$ROOT/$LIVE_PROBE" \
    --ledger "$HOME/prifly/ledger.json" --work "$MF_WORKSPACE_ROOT" >"$OUT/publication.out" 2>"$OUT/publication.err"
  rc=$?; set -e
  cp "$HOME/prifly/ledger.json" "$OUT/ledger-final.json"
  cp "$MF_WORKSPACE_ROOT/trace.jsonl" "$OUT/publication-trace.jsonl" 2>/dev/null || true
  echo "runner exit: $rc"
  exit "$rc"
fi

# The host tuple P1a binds evidence to (#385); kernel, cgroup mode, engine, filesystem and resources.
tok="$(curl -fsS -X PUT -H 'X-aws-ec2-metadata-token-ttl-seconds: 300' http://169.254.169.254/latest/api/token || true)"
for k in instance-id instance-type ami-id placement/region; do
  echo "$k: $(curl -fsS -H "X-aws-ec2-metadata-token: $tok" "http://169.254.169.254/latest/meta-data/$k" || echo unknown)"
done >"$OUT/tuple/instance.txt"
{ uname -a; cat /etc/os-release; echo "cgroup: $(stat -fc %T /sys/fs/cgroup)"; nproc; free -b; df -B1 /; findmnt -no FSTYPE,OPTIONS /; id; } >"$OUT/tuple/host.txt" 2>&1
sudo apt-get -qq update && sudo DEBIAN_FRONTEND=noninteractive apt-get -qq install -y jq docker.io python3 acl >/dev/null
sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0 >/dev/null 2>&1 || true
{ dpkg-query -W jq docker.io python3; sudo docker version --format '{{json .}}'; ps -o args= -C dockerd; } >"$OUT/tuple/engine.txt" 2>&1
PATH="$(bash "$HERE/go-toolchain.sh" --into "$HOME/prifly/go"):$PATH"
go version >>"$OUT/tuple/host.txt"

bash "$HERE/manifest.sh" --out "$OUT/manifest.json" >"$OUT/preflight.out" 2>&1 || refuse "preflight exit $?"
mkdir -p "$MF_WORKSPACE_ROOT"
case "$PROBE" in
  q12)
    [[ -n "${LIVE_LAUNCHER:-}" && -x "$ROOT/$LIVE_LAUNCHER" ]] || refuse "no launcher (#221) at LIVE_LAUNCHER"
    bash "$EARLY/launcher/host.sh" up >"$OUT/launcher-host.out" 2>&1 || refuse "launcher host setup exit $?"
    A=$((4 * STEP_DEADLINE_MS / 1000 + 2))
    set +e
    bash "$HERE/timed.sh" --limit-s 3600 --allowance-s "$A" --record "$OUT/harness-time.json" -- \
      bash "$EARLY/harness.sh" --manifest "$OUT/manifest.json" --launcher "$ROOT/$LIVE_LAUNCHER" \
      --herdr-socket "$HERDR_SOCKET" --work "$MF_WORKSPACE_ROOT" --observe-ms "$OBSERVE_MS" \
      --step-deadline-ms "$STEP_DEADLINE_MS" >"$OUT/harness.out" 2>&1
    rc=$?; set -e
    cp "$MF_WORKSPACE_ROOT/trace.jsonl" "$OUT/harness-trace.jsonl" 2>/dev/null || true ;;
  q13-setup)
    [[ -n "${LIVE_PROBE:-}" && -x "$ROOT/$LIVE_PROBE" ]] || refuse "no probe (#229) at LIVE_PROBE"
    LS="$(bash "$HERE/litestream-install.sh" --into "$HOME/prifly/litestream" 2>"$OUT/litestream-install.out")" ||
      refuse "litestream install exit $?"
    env -i PATH="$PATH" HOME="$HOME" "$ROOT/$LIVE_PROBE" build >"$OUT/probe-build.out" 2>&1 || refuse "probe build exit $?"
    printf 'PATH=%q\nLS=%q\n' "$PATH" "$LS" >"$HOME/prifly/setup.env"
    echo "setup finished"
    exit 0 ;;
esac
echo "runner exit: $rc"
exit "$rc"
