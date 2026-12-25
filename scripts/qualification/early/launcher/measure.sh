#!/usr/bin/env bash
# Measures, on the probe host, that the limits launcher.sh gives an attempt hold (#441; P1a, P9a). host.sh up runs it
# last, before any attempt exists. It starts one container with the attempt's limits (env.sh's ATTEMPT_LIMITS), on
# the same engine and image, with a directory of the workspace file system mounted, and in it exceeds each limit:
#   cpu     4 busy loops for 5 s: the CPUs used must be within CPU_LOW..CPU_HIGH, with throttling counted;
#   disk    files are allocated in the workspace until one is refused, then data is written until the write is
#           refused for lack of space: the total must be at least DISK_LOW and at most WORKSPACE_BYTES;
#   memory  a process grows until it is killed: the kernel must count an OOM kill, with the peak at least MEMORY_LOW
#           and at most the limit;
#   pids    processes are started until one is refused: the peak must be the limit exactly, with a refusal counted.
# Prints the container's cgroup record, then one line of JSON per measurement: what, ok, the numbers and the
# bounds they were held to. The container and the files are removed on every exit.
# Usage: measure.sh        Environment: MF_ENGINE_SOCKET, MF_WORKSPACE_ROOT (the mounted workspace file system)
# Exit: 0 every limit held; 1 one did not, or could not be measured.
set -euo pipefail
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=env.sh
source "$HERE/env.sh"
CPU_LOW=1.8 CPU_HIGH=2.1 MEMORY_LOW=$((4000 * 1024 ** 2)) DISK_LOW=$((7 * 1024 ** 3))
MEMORY_HIGH="$(jq .memory <<<"$ATTEMPT_EFFECTIVE")" PIDS="$(jq .pids <<<"$ATTEMPT_EFFECTIVE")"
E=(docker -H "unix://$MF_ENGINE_SOCKET")
die() { echo "measure: $*" >&2; exit 1; }
M="$MF_WORKSPACE_ROOT/.measure" C=""
trap '[[ -z "$C" ]] || "${E[@]}" rm -f "$C" >/dev/null 2>&1; rm -rf "$M"' EXIT
mkdir "$M"
C="$("${E[@]}" run -d --init "${ATTEMPT_LIMITS[@]}" --label prifly.q12=measure --user "$(id -u):$(id -g)" --cap-drop ALL \
  --security-opt no-new-privileges --network none -v "$M:$M" -w "$M" --entrypoint sleep "$ATTEMPT_IMAGE:codex-cli" infinity)"
pid="$("${E[@]}" container inspect --format '{{.State.Pid}}' "$C")"
rec() { bash "$HERE/cgroup.sh" "$pid" --disk "$M"; }
within() { "${E[@]}" exec "$C" sh -c "$1" 2>&1; }
hold() { echo "$2"; jq -e .ok <<<"$2" >/dev/null || die "the $1 limit does not hold"; }

r="$(rec)"; echo "$r"
jq -e --argjson w "$ATTEMPT_EFFECTIVE" '.effective == $w' <<<"$r" >/dev/null || die "the effective limits are not $ATTEMPT_EFFECTIVE"

"${E[@]}" exec -d "$C" sh -c 'for i in 1 2 3 4; do timeout 9 sh -c "while :; do :; done" & done; wait'
sleep 1; a="$(rec)"; sleep 5; b="$(rec)"
hold cpu "$(jq -nc --argjson a "$a" --argjson b "$b" --argjson lo $CPU_LOW --argjson hi $CPU_HIGH '
  def d(k): $b.usage["cpu.stat"][k] - $a.usage["cpu.stat"][k];
  {what: "cpu", loops: 4, ms: ($b.t - $a.t), cpus: (d("usage_usec") / 1000 / ($b.t - $a.t)), throttled: d("nr_throttled"), low: $lo, high: $hi}
  | .ok = (.cpus >= $lo and .cpus <= $hi and .throttled > 0)')"
sleep 5   # the loops end

said="$(within 'i=0; while fallocate -l 64M "f$i" 2>/dev/null; do i=$((i + 1)); done; cat /dev/zero >rest' || true)"
took="$(du -sB1 "$M" | cut -f1)"
hold disk "$(jq -nc --arg said "$said" --argjson took "$took" --argjson lo $DISK_LOW --argjson hi "$WORKSPACE_BYTES" '
  {what: "disk", bytes: $took, refusal: $said, low: $lo, high: $hi}
  | .ok = ($took >= $lo and $took <= $hi and ($said | test("No space left on device")))')"
within 'rm -f f* rest'

rc=0; within 'exec tail /dev/zero' >/dev/null || rc=$?
hold memory "$(rec | jq -c --argjson rc $rc --argjson lo $MEMORY_LOW --argjson hi "$MEMORY_HIGH" '
  {what: "memory", exit: $rc, peak: .usage["memory.peak"], oom_kill: .usage["memory.events"].oom_kill, low: $lo, high: $hi}
  | .ok = (.exit == 137 and .oom_kill > 0 and .peak >= $lo and .peak <= $hi)')"

# Last: with the limit reached, the engine cannot start another process in the container either.
rc=0; within 'i=0; while [ $i -lt 1000 ]; do sleep 60 & i=$((i + 1)); done' >/dev/null || rc=$?
hold pids "$(rec | jq -c --argjson rc $rc --argjson n "$PIDS" '
  {what: "pids", exit: $rc, peak: .usage["pids.peak"], refused: .usage["pids.events"].max, limit: $n}
  | .ok = (.exit != 0 and .peak == $n and .refused > 0)')"
