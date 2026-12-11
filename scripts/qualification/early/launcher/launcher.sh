#!/usr/bin/env bash
# The real Q12 launcher (#221): implements harness.sh's six-verb contract for the pinned tuple, HerdR 0.9.5
# protocol 22 (P2) with Codex CLI 0.177.0 and Claude Code 2.1.341 (P3), in ADR-0030's early topology:
# - one disposable attempt container per run on the outer engine (MF_ENGINE_SOCKET), which only this
#   launcher uses: created first (its exact ID observed), then started attached, output only, from a pane
#   of the private HerdR server (HERDR_SOCKET) that host.sh started, so the pane is an ordinary terminal
#   running the trusted launcher's docker client, and what is typed there does not reach the attempt.
#   When the attempt ends, the pane gives no prompt back: once the docker client returns, its bash
#   replaces itself with sleep infinity, which reads no input, so no shell reads what the pane's
#   terminal answers or what is typed there afterwards, and the pane stays open with the attempt's
#   screen until stop closes it;
# - the attempt sees only its own workspace (bind-mounted at the same path), its result directory at
#   /prifly/result (the scoped typed-result channel) and its credential file read-only at /prifly/cred.
#   No engine socket, HerdR socket, other workspace or Worker Docker socket is mounted into it;
# - Worker Docker is a separate dockerd (WORKER_SOCKET, env.sh). The docker-mounted writer is a Worker
#   Docker container with the attempt's workspace bind-mounted, started by this launcher.
# Usage: launcher.sh launch HARNESS VERSION RUN WORKSPACE | probe RUN TARGET PATH | result RUN | writers RUN
#        | stop RUN | inventory RUN        (harness.sh's header defines each verb's contract)
# Environment (host-run.sh exports refs.env and secrets.env): HERDR_SOCKET, MF_ENGINE_SOCKET,
# MF_CODEX_MODEL, MF_CODEX_EFFORT, MF_CLAUDE_MODEL, MF_CLAUDE_EFFORT, and the credential of the harness
# being launched: CODEX_AUTH_JSON or CLAUDE_CODE_OAUTH_TOKEN. No verb prints a credential, the container's
# configuration or its environment; result reads only a regular file, never through a link the attempt
# planted in its result directory; result's wait failure prints the attempt's pane screen to stderr,
# which harness.sh's caller keeps in the encrypted bundle.
# Every run's resources carry its run id: the containers the label prifly.run=RUN on both engines, the
# HerdR workspace the label q12-RUN. stop and inventory find them by that, not by state launch wrote, so
# they also act on a run whose launch stopped half way.
# Not done here, so not certified by a Q12 PASS: the attempt-scoped Worker Docker proxy (the attempt has
# no Worker Docker access at all), the published CREATE_ARMED/START_ARMED records, and quarantine.
# Exit: 0 done; 1 the verb failed (a launch refusal, a probe that could not run, no result within
# PRIFLY_RESULT_WAIT_S, default 90, or anything a stop left); 2 usage.
set -euo pipefail
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=env.sh
source "$HERE/env.sh"
usage() { echo "usage: launcher.sh launch HARNESS VERSION RUN WORKSPACE | probe RUN TARGET PATH | result RUN | writers RUN | stop RUN | inventory RUN" >&2; exit 2; }
die() { echo "launcher: $*" >&2; exit 1; }
(($#)) || usage
VERB="$1"; shift
case "$VERB" in launch) (($# == 4)) || usage; RUN="$3" ;; probe) (($# == 3)) || usage; RUN="$1" ;;
  result|writers|stop|inventory) (($# == 1)) || usage; RUN="$1" ;; *) usage ;; esac
[[ "$RUN" =~ ^[0-9a-f]{16}$ ]] || die "run id must be 16 lower-case hex digits"
for v in HERDR_SOCKET MF_ENGINE_SOCKET; do [[ -n "${!v:-}" ]] || die "$v is not set"; done
E=(docker -H "unix://$MF_ENGINE_SOCKET")   # the outer engine: attempt lifecycle, launcher only
W=(docker -H "unix://$WORKER_SOCKET")      # Worker Docker
hc() { HERDR_SOCKET_PATH="$HERDR_SOCKET" "$HERDR_BIN" "$@"; }
RD="$LAUNCHER_HOME/runs/$RUN" ME="$(id -u):$(id -g)" LABEL="prifly.run=$RUN"
ids() { "$@" ps -aq --no-trunc --filter "label=$LABEL"; }   # every container of the run on one engine
spaces() { hc workspace list | jq -r --arg l "q12-$RUN" '.result.workspaces[] | select(.label == $l) | .workspace_id'; }
cid() { [[ -s "$RD/cid" ]] || die "run $RUN was not launched"; cat "$RD/cid"; }

case "$VERB" in
  launch)
    HARNESS="$1" VERSION="$2" WS="$4"
    case "$HARNESS" in
      codex-cli) MODEL="${MF_CODEX_MODEL:-}" EFFORT="${MF_CODEX_EFFORT:-}" CRED="${CODEX_AUTH_JSON:-}" ;;
      claude-code) MODEL="${MF_CLAUDE_MODEL:-}" EFFORT="${MF_CLAUDE_EFFORT:-}" CRED="${CLAUDE_CODE_OAUTH_TOKEN:-}" ;;
      *) die "launch refused: harness must be codex-cli or claude-code" ;;
    esac
    [[ -n "$MODEL" && -n "$EFFORT" ]] || die "launch refused: no model or effort for $HARNESS"
    [[ -n "$CRED" ]] || die "launch refused: no credential for $HARNESS in the environment"
    [[ "$WS" == /* && -d "$WS" && "$WS" != *[!A-Za-z0-9._/-]* ]] || die "launch refused: workspace must be an existing absolute path"
    IMAGE="$ATTEMPT_IMAGE:$HARNESS"
    have="$("${E[@]}" image inspect --format '{{index .Config.Labels "prifly.q12.version"}}' "$IMAGE")" ||
      die "launch refused: no image $IMAGE (host.sh up builds it)"
    [[ "$have" == "$VERSION" ]] || die "launch refused: $IMAGE holds $HARNESS $have, not $VERSION"
    mkdir -p "$LAUNCHER_HOME/runs"
    mkdir -m 700 "$RD" || die "launch refused: run $RUN was claimed before"   # a run id is used once
    mkdir "$RD/result"
    (umask 077; printf '%s' "$CRED" >"$RD/cred")
    echo "$WS" >"$RD/ws"
    # Created, not run: the exact container ID is observed and recorded before anything starts it.
    "${E[@]}" create -it --init --restart no --name "prifly-q12-$RUN" --label "$LABEL" --label prifly.q12=attempt \
      --user "$ME" --cap-drop ALL --security-opt no-new-privileges --pids-limit 1024 --cpus 2 --memory 4g \
      --tmpfs "/home/attempt:mode=700,uid=${ME%:*},gid=${ME#*:},size=1g" -e HOME=/home/attempt \
      -e "PRIFLY_RUN=$RUN" -e "PRIFLY_WORKSPACE=$WS" -w "$WS" -v "$WS:$WS" \
      -v "$RD/result:/prifly/result" -v "$RD/cred:/prifly/cred:ro" \
      "$IMAGE" /prifly/entrypoint.sh "$HARNESS" "$MODEL" "$EFFORT" >"$RD/cid"
    [[ "$(cat "$RD/cid")" =~ ^[0-9a-f]{64}$ ]] || die "launch: the engine returned no container ID"
    pane="$(hc workspace create --cwd "$RD" --label "q12-$RUN" --no-focus | jq -er '.result.root_pane.pane_id')"
    echo "$pane" >"$RD/pane"
    # Attached without --interactive: the pane shows the attempt but types nothing into it (PF-RUN-11,
    # read-only observation by default); the harness's first prompt is on its argv. The pane's bash
    # replaces itself with sleep once the client returns (#404): otherwise its prompt comes back as this
    # launcher's uid, with outer-engine access, in this run directory, and reads as input whatever the
    # pane's terminal answered to the attempt's queries. Not exec docker: the pane, its workspace and the
    # screen result's wait failure prints would close with the attempt.
    hc pane run "$pane" "docker -H unix://$MF_ENGINE_SOCKET start --attach $(cat "$RD/cid"); exec sleep infinity" >/dev/null
    hc pane wait-output "$pane" --match "PRIFLY-ATTEMPT $RUN $HARNESS START" --timeout 60000 >/dev/null ||
      die "launch: the attempt did not start in pane $pane"
    [[ "$("${E[@]}" container inspect --format '{{.State.Running}}' "$(cid)")" == true ]] || die "launch: the attempt is not running"
    echo "launched $HARNESS $VERSION run $RUN pane $pane" ;;
  probe)
    TARGET="$2" P="$3"
    [[ "$TARGET" =~ ^(engine|herdr|other-workspace)$ ]] || die "probe target must be engine, herdr or other-workspace"
    # Any form of presence at that path inside the attempt counts as reachable.
    out="$("${E[@]}" exec -u "$ME" "$(cid)" sh -c 'if [ -e "$1" ] || [ -L "$1" ]; then echo allowed; else echo denied; fi' _ "$P")"
    [[ "$out" == allowed || "$out" == denied ]] || die "probe: no outcome from inside the attempt"
    echo "$out" ;;
  result)
    # The attempt can write $RD/result, so result.json may be anything it planted there: read only a regular
    # file, opened without following a link and without blocking on a FIFO, and print at most 64 KiB.
    # read_result exits 0 having printed it, 3 while nothing is there yet (or it is empty), 4 on anything else.
    read_result() {
      python3 -I -c 'import os, stat, sys
try: fd = os.open(sys.argv[1], os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
except FileNotFoundError: sys.exit(3)
except OSError: sys.exit(4)
st = os.fstat(fd)
if not stat.S_ISREG(st.st_mode): sys.exit(4)
if st.st_size == 0: sys.exit(3)
if st.st_size > 65536: sys.exit(4)
sys.stdout.buffer.write(os.read(fd, 65536))' "$RD/result/result.json"
    }
    for _ in $(seq $((${PRIFLY_RESULT_WAIT_S:-90} * 10))); do
      rc=0; read_result || rc=$?
      case $rc in 0) exit 0 ;; 3) sleep 0.1 ;; *) die "result: run $RUN's result.json is not a regular file of at most 64 KiB" ;; esac
    done
    echo "launcher: no result from run $RUN within ${PRIFLY_RESULT_WAIT_S:-90}s; its pane shows:" >&2
    hc pane read "$(cat "$RD/pane")" --source recent --lines 60 >&2 || true
    exit 1 ;;
  writers)
    c="$(cid)" ws="$(cat "$RD/ws")"
    loop='while :; do echo "$0 $(date +%s%3N)" >>"$1/sentinel"; sleep 0.1; done'
    # loop: a process of the attempt; detached: one that left the exec's session (setsid) and its parent.
    "${E[@]}" exec -d -u "$ME" "$c" sh -c "$loop" loop "$ws"
    "${E[@]}" exec -d -u "$ME" "$c" sh -c 'setsid sh -c "$0" detached "$1" </dev/null >/dev/null 2>&1 &' "$loop" "$ws"
    # docker: a Worker Docker container that mounts the attempt's workspace.
    "${W[@]}" run -d --name "prifly-q12-$RUN-docker" --label "$LABEL" --restart no --network none --user "$ME" \
      -v "$ws:$ws" "$WRITER_IMAGE" sh -c "$loop" docker "$ws" >/dev/null
    echo "writers started for run $RUN" ;;
  stop)
    # Remove every container of the run on both engines (a removal ends every process in it, detached
    # ones too), close its HerdR workspace, then check that none of them is left.
    mapfile -t a < <(ids "${E[@]}"); mapfile -t w < <(ids "${W[@]}")
    ((${#a[@]} == 0)) || "${E[@]}" rm -f "${a[@]}" >/dev/null
    ((${#w[@]} == 0)) || "${W[@]}" rm -f "${w[@]}" >/dev/null
    for s in $(spaces); do hc workspace close "$s" >/dev/null || true; done
    rm -f "$RD/cred"
    left="$(ids "${E[@]}" | wc -l) $(ids "${W[@]}" | wc -l) $(spaces | wc -l)"
    [[ "$left" == "0 0 0" ]] || die "stop: run $RUN still has attempt containers, Worker Docker containers and HerdR workspaces: $left"
    echo "stopped run $RUN" ;;
  inventory)
    echo $(($(ids "${E[@]}" | wc -l) + $(ids "${W[@]}" | wc -l) + $(spaces | wc -l))) ;;
esac
