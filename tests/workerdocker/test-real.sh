#!/usr/bin/env bash
# Looks at the service in deploy/worker-engine/, started as a project of its own on the engine that docker reaches. Needs
# docker with Compose, and sudo -n or root. Exit: 0 only if every case ran and passed.
set -euo pipefail
cd "$(dirname "$0")/../.."
SUDO=(); (($(id -u) == 0)) || SUDO=(sudo -n)
PRIFLY_HOME="$("${SUDO[@]}" mktemp -d /srv/prifly-test-XXXXXX)" P="prifly-test-$$"; export PRIFLY_HOME
STACK=(docker compose -p "$P" -f deploy/worker-engine/compose.yaml)
trap '"${STACK[@]}" down --volumes >/dev/null 2>&1 || true; "${SUDO[@]}" rm -rf "$PRIFLY_HOME"' EXIT
is() { [[ "$2" == "$3" ]] || { echo "FAIL: $1: $2, want $3" >&2; "${STACK[@]}" logs --tail 40 >&2; exit 1; }; echo "ok   $1: $2"; }
inside() { "${STACK[@]}" exec -T worker-engine "$@"; }
engine() { inside docker -H unix:///run/worker-engine/s "$@"; }
"${SUDO[@]}" mkdir "$PRIFLY_HOME"/{work,view}
"${STACK[@]}" up -d --quiet-pull
up() { for _ in $(seq 150); do ! id="$(engine info -f "{{.ID}}" 2>/dev/null)" || { echo "$id"; return; }; sleep 0.2; done; echo "it isn't up"; }
id="$(up)"
is "the socket's owner and mode" "$(inside stat -c '%u:%g %a' /run/worker-engine/s)" "0:10003 660"
is "it is the engine that runs PriFly" "$([[ "$id" == "$(docker info -f '{{.ID}}')" ]] && echo yes || echo no)" no
at="$("${STACK[@]}" ps -q worker-engine)"
is "its mounts" "$(docker inspect -f '{{range .Mounts}}{{.Type}}:{{.Destination}}{{println}}{{end}}' "$at" | sort | xargs)" "bind:$PRIFLY_HOME/view bind:$PRIFLY_HOME/work volume:/run/worker-engine volume:/var/lib/docker"
is "its network and limits" "$(docker inspect -f '{{with .HostConfig}}{{.NetworkMode}} {{.NanoCpus}} {{.Memory}} {{.MemorySwap}} {{.PidsLimit}}{{end}}' "$at")" "none 2000000000 4294967296 4294967296 2048"
inside sh -c 'tar -C / -c bin lib | docker -H unix:///run/worker-engine/s import - t' >/dev/null
engine network create --internal -o com.docker.network.bridge.gateway_mode_ipv4=isolated n >/dev/null
echo hello | "${SUDO[@]}" tee "$PRIFLY_HOME/work/f" >/dev/null
reads() { engine run --rm --network n --memory 64m --cpus 1 --pids-limit 32 -v "$PRIFLY_HOME/work:/w" t cat /w/f; }
is "a container of it reads, with control groups $(stat -fc %T /sys/fs/cgroup)" "$(reads)" hello
"${SUDO[@]}" kill -9 "$(docker inspect -f '{{.State.Pid}}' "$at")"
for _ in $(seq 150); do [[ "$(docker inspect -f '{{.RestartCount}}' "$at")" == 0 ]] || break; sleep 0.2; done
is "its ID after it was killed" "$(up)" "$id"
is "a container of it reads after that" "$(reads)" hello
