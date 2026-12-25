#!/usr/bin/env bash
# Prepares (up) or clears (down) the probe host for launcher.sh (#221). host-run.sh runs up before
# harness.sh for probe q12; nothing in it is a probe step. up: installs HerdR 0.9.5 (P2) after checking
# its SHA-256 (env.sh), writes its configuration (no update or manifest checks, no agent resume on restore),
# starts the private HerdR server on HERDR_SOCKET with an environment that holds no credential, and checks
# that it reports protocol 22; lets this user reach the outer engine (MF_ENGINE_SOCKET) through an ACL
# entry for this user alone; starts Worker Docker, a second dockerd on WORKER_SOCKET with its own data root,
# exec root and containerd namespace, in a network namespace of its own (unshare --net) with no bridge and
# no iptables rules, since a second dockerd in the host's namespace deletes the outer engine's docker0
# bridge at start (measured with Docker 29.9.3) and its containers need no network; builds both attempt images on the
# outer engine from attempt.Dockerfile and the npm lockfiles; and loads the writer image into Worker
# Docker. It puts MF_WORKSPACE_ROOT, which the attempt workspaces are made in, on a file system of its own of 8 GiB
# (env.sh's WORKSPACE_BYTES, #441), an ext4 image on a loop device, so P9a's limit on workspace growth holds for
# all of them together. It prints what it set up (versions, protocol, image IDs, cgroup mode, the mount) for the bundle,
# then measure.sh's records, and fails if a limit does not hold.
# down: stops the HerdR server and Worker Docker, and unmounts the workspace file system and deletes it. engine: only up's outer-engine access step, alone.
# Usage: host.sh up|down|engine
# Environment: HERDR_SOCKET, MF_ENGINE_SOCKET, MF_WORKSPACE_ROOT (up and down; an existing directory); PRIFLY_ATTEMPT_BASE replaces env.sh's ATTEMPT_BASE (only for a
# local proof behind a TLS-intercepting proxy, whose CA the pinned base lacks; the base used is printed).
# Root-owned steps use sudo -n when this user is not root.
# Exit: 0; 1 a step failed (named on stderr); 2 usage.
set -euo pipefail
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=env.sh
source "$HERE/env.sh"
[[ $# -eq 1 && ("$1" == up || "$1" == down || "$1" == engine) ]] || { echo "usage: host.sh up|down|engine" >&2; exit 2; }
die() { echo "host: $*" >&2; exit 1; }
for v in HERDR_SOCKET MF_ENGINE_SOCKET; do [[ -n "${!v:-}" ]] || die "$v is not set"; done
SUDO=(); (($(id -u) == 0)) || SUDO=(sudo -n)
E=(docker -H "unix://$MF_ENGINE_SOCKET") W=(docker -H "unix://$WORKER_SOCKET")
HHOME="$LAUNCHER_HOME/herdr-home" WROOT="${PRIFLY_WORKER_ROOT:-/var/lib/prifly-worker}"
WRUN="$(dirname "$WORKER_SOCKET")"
hc() { HERDR_SOCKET_PATH="$HERDR_SOCKET" "$HERDR_BIN" "$@"; }
# This user reaches the outer engine, if it cannot already, through one ACL entry on the socket for this
# uid alone: never a mode change, and never the docker group, both of which would reach other users.
engine_access() {
  "${E[@]}" version >/dev/null 2>&1 || "${SUDO[@]}" setfacl -m "u:$(id -u):rw" "$MF_ENGINE_SOCKET"
  "${E[@]}" version >/dev/null || die "the outer engine at $MF_ENGINE_SOCKET is not reachable"
}
if [[ "$1" == engine ]]; then engine_access; exit 0; fi

[[ -d "${MF_WORKSPACE_ROOT:-}" ]] || die "MF_WORKSPACE_ROOT is not a directory"
if [[ "$1" == down ]]; then
  hc server stop >/dev/null 2>&1 || true
  IMG="$LAUNCHER_HOME/workspace.img"
  [[ ! -e "$IMG" ]] || { "${SUDO[@]}" umount "$MF_WORKSPACE_ROOT" && rm -f "$IMG"; } || true
  [[ ! -s "$WRUN/dockerd.pid" ]] || "${SUDO[@]}" kill "$(cat "$WRUN/dockerd.pid")" 2>/dev/null || true
  exit 0
fi

mkdir -p "$LAUNCHER_HOME/bin" "$HHOME/.config/herdr" "$(dirname "$HERDR_SOCKET")"
chmod 700 "$LAUNCHER_HOME" "$(dirname "$HERDR_SOCKET")"
# ext4 keeps no blocks back for root (-m 0), and its root directory belongs to this user.
if ! mountpoint -q "$MF_WORKSPACE_ROOT"; then
  truncate -s "$WORKSPACE_BYTES" "$LAUNCHER_HOME/workspace.img"
  mkfs.ext4 -q -F -m 0 -E "root_owner=$(id -u):$(id -g)" "$LAUNCHER_HOME/workspace.img" &&
    "${SUDO[@]}" mount -o loop,nodev,nosuid "$LAUNCHER_HOME/workspace.img" "$MF_WORKSPACE_ROOT" || die "mounting the workspace file system failed"
fi
if [[ ! -x "$HERDR_BIN" ]]; then
  curl -fsSL --proto '=https' --proto-redir '=https' -o "$HERDR_BIN.part" \
    "https://github.com/herdrdev/herdr/releases/download/v$HERDR_VERSION/herdr-linux-x86_64"
  mv "$HERDR_BIN.part" "$HERDR_BIN"
fi
[[ "$(sha256sum "$HERDR_BIN" | cut -d' ' -f1)" == "$HERDR_SHA256" ]] || die "herdr binary does not match HERDR_SHA256"
chmod 755 "$HERDR_BIN"
printf '%s\n' 'onboarding = false' '[update]' 'version_check = false' 'manifest_check = false' \
  '[session]' 'resume_agents_on_restore = false' >"$HHOME/.config/herdr/config.toml"
# The server, and every pane shell it starts, gets this environment and no other: no credential, no MF_*.
env -i HOME="$HHOME" PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin SHELL=/bin/bash \
  TERM=xterm-256color LANG=C.UTF-8 HERDR_SOCKET_PATH="$HERDR_SOCKET" \
  setsid "$HERDR_BIN" server </dev/null >"$LAUNCHER_HOME/herdr-server.out" 2>&1 &
for _ in $(seq 50); do hc status server --json 2>/dev/null | jq -e '.running' >/dev/null && break; sleep 0.2; done
status="$(hc status server --json)" || die "the HerdR server did not start"
jq -e --arg v "$HERDR_VERSION" --argjson p "$HERDR_PROTOCOL" '.running and .version == $v and .protocol == $p' \
  <<<"$status" >/dev/null || die "the HerdR server reports $(jq -c '{version, protocol}' <<<"$status")"
[[ "$(stat -c %a "$HERDR_SOCKET")" == 600 ]] || die "the HerdR socket is not mode 600"

engine_access

if ! "${W[@]}" version >/dev/null 2>&1; then
  "${SUDO[@]}" mkdir -p "$WRUN" "$WROOT"
  "${SUDO[@]}" setsid unshare --net dockerd --host "unix://$WORKER_SOCKET" --group "$(id -g)" --data-root "$WROOT/data" \
    --exec-root "$WRUN/exec" --pidfile "$WRUN/dockerd.pid" --bridge none --iptables=false --ip6tables=false \
    --containerd-namespace prifly-worker --containerd-plugins-namespace prifly-worker-plugins \
    </dev/null >"$LAUNCHER_HOME/worker-dockerd.out" 2>&1 &
  for _ in $(seq 100); do "${W[@]}" version >/dev/null 2>&1 && break; sleep 0.2; done
fi
"${W[@]}" version >/dev/null || die "Worker Docker did not start on $WORKER_SOCKET"

base="${PRIFLY_ATTEMPT_BASE:-$ATTEMPT_BASE}"
for h in codex-cli claude-code; do
  v="$(jq -r '.packages[""].dependencies | to_entries[0].value' "$HERE/npm/$h/package-lock.json")"
  "${E[@]}" build -q -f "$HERE/attempt.Dockerfile" --build-arg "BASE=$base" --build-arg "HARNESS=$h" \
    --label "prifly.q12.version=$v" -t "$ATTEMPT_IMAGE:$h" "$HERE" >/dev/null || die "building $ATTEMPT_IMAGE:$h failed"
done
{ "${E[@]}" image inspect "$ATTEMPT_BASE" >/dev/null 2>&1 || "${E[@]}" pull -q "$ATTEMPT_BASE" >/dev/null; } && "${E[@]}" tag "$ATTEMPT_BASE" "$WRITER_IMAGE" &&
  "${E[@]}" save "$WRITER_IMAGE" | "${W[@]}" load -q >/dev/null || die "loading $WRITER_IMAGE into Worker Docker failed"

echo "herdr: $(jq -c '{version, protocol, socket}' <<<"$status")"
echo "outer engine: $("${E[@]}" version --format '{{.Server.Version}} API {{.Server.APIVersion}}')"
echo "worker docker: $("${W[@]}" version --format '{{.Server.Version}} API {{.Server.APIVersion}}') on $WORKER_SOCKET"
echo "attempt base: $base"
for h in codex-cli claude-code; do
  echo "image $ATTEMPT_IMAGE:$h: $("${E[@]}" image inspect --format '{{.Id}} {{index .Config.Labels "prifly.q12.version"}}' "$ATTEMPT_IMAGE:$h")"
done
echo "cgroup: $(stat -fc %T /sys/fs/cgroup)"
echo "workspaces: $(findmnt -no TARGET,SOURCE,FSTYPE,OPTIONS -T "$MF_WORKSPACE_ROOT") $(df -B1 --output=size "$MF_WORKSPACE_ROOT" | tail -n1) bytes"
bash "$HERE/measure.sh" || die "the attempt's limits do not hold"
