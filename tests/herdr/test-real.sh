#!/usr/bin/env bash
# Runs internal/herdr's tests, and a Worker's whole path in a pane, against the real HerdR server, pinned in scripts/qualification/early/launcher/env.sh.
# It downloads the pinned release asset (HERDR may name a copy instead), checks its SHA-256, and starts a private
# server in a new directory. Needs curl, the pinned Go, and sudo -n or root for one test: a server another user runs.
# Then it builds and runs deploy/runtime/compose.yaml, both services, as its own project on the engine that docker
# reaches (ENGINE names its socket), uses it as the controller would, and removes it.
# Exit: 0 only if every test ran and passed. A missing or different HerdR fails; nothing is skipped.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."
source scripts/qualification/early/launcher/env.sh
T="$(mktemp -d)" SERVER= PROGRAM= CONTAINER= IMAGE= PRIFLY_HOME=
export PRIFLY_COMMIT="test-$$" ENGINE="${ENGINE:-/var/run/docker.sock}" PRIFLY_HOME LAUNCHER_BUILD="$T/build" ATTEMPT_FIRST=64100 ATTEMPT_LAST=64109 ENGINE_GROUP DOCKER_ROOT
ENGINE_GROUP="$(stat -c %g "$ENGINE")" DOCKER_ROOT="$(docker info -f '{{.DockerRootDir}}')"
SUDO=(); (($(id -u) == 0)) || SUDO=(sudo -n)
PRIFLY_HOME="$("${SUDO[@]}" mktemp -d /srv/prifly-test-XXXXXX)" # not below /tmp: the launcher would refuse every attempt
STACK=(docker compose -p "prifly-test-$$" -f deploy/runtime/compose.yaml)
trap '[[ -z "$CONTAINER" ]] || docker rm "$CONTAINER" >/dev/null; [[ -z "$PROGRAM" ]] || kill "$PROGRAM" 2>/dev/null || true; [[ -z "$SERVER" ]] || { kill "$SERVER"; wait "$SERVER"; } || true; "${STACK[@]}" down --volumes --rmi local >"$T/out" 2>&1 || cat "$T/out"; [[ -z "$IMAGE" ]] || docker rmi "$IMAGE" >/dev/null; "${SUDO[@]}" rm -rf "$T" "$PRIFLY_HOME"' EXIT
if [[ -n "${HERDR:-}" ]]; then cp "$HERDR" "$T/herdr"; else
  curl -fsSL --proto '=https' --proto-redir '=https' -o "$T/herdr" \
    "https://github.com/herdrdev/herdr/releases/download/v$HERDR_VERSION/herdr-linux-x86_64"
fi
echo "$HERDR_SHA256  $T/herdr" | sha256sum -c -
chmod 755 "$T/herdr"
mkdir -p "$T/.config/herdr"
printf '%s\n' 'onboarding = false' '[update]' 'version_check = false' 'manifest_check = false' >"$T/.config/herdr/config.toml"
env -i HOME="$T" PATH=/usr/bin:/bin SHELL=/bin/bash HERDR_SOCKET_PATH="$T/s" "$T/herdr" server </dev/null >"$T/out" 2>&1 &
SERVER=$!
for _ in $(seq 100); do [[ ! -S "$T/s" ]] || break; sleep 0.1; done
go vet -tags herdr ./internal/herdr ./internal/attempts/saved
CGO_ENABLED=0 go test -c -tags herdr -o "$T/herdr.test" ./internal/herdr
# -test.run passes when it matches nothing, so each test's own PASS line is required. A compiled test has no time
# limit unless it is given one.
PRIFLY_TEST_HERDR_SOCKET="$T/s" PRIFLY_TEST_HERDR="$T/herdr" "$T/herdr.test" -test.v -test.timeout 2m -test.run '^Test(Real(Start|Watch|Restart|Service)|Launch.*|Died)$' | tee "$T/log"
PRIFLY_TEST_HERDR="$T/herdr" go test -count=1 -v -run '^TestRun$' ./cmd/prifly-herdr | tee -a "$T/log"
"${SUDO[@]}" "$T/herdr.test" -test.v -test.timeout 2m -test.run '^TestRealOtherUser$' | tee -a "$T/log"
PRIFLY_TEST_HERDR_SOCKET="$T/s" go test -count=1 -v -tags herdr -run '^TestAPaneEndsNoAttempt$' ./internal/attempts/saved | tee -a "$T/log"
# The test builds the command itself, as root: with a cache of its own, and without asking git about another user's clone.
"${SUDO[@]}" env PATH="$PATH" HOME="$T" GOCACHE="$T/cache" GOMODCACHE="$(go env GOMODCACHE)" GOFLAGS=-buildvcs=false \
  go test -count=1 -v -run '^TestAnotherUserNeedsTheMount$' ./internal/attempts/saved | tee -a "$T/log"
for test in APaneEndsNoAttempt AnotherUserNeedsTheMount RealStart RealWatch RealRestart RealService RealOtherUser Launch LaunchRefuses LaunchFindsAServer LaunchAfterAnEarlyKill Died Run; do
  grep -q "^--- PASS: Test$test " "$T/log"
done

fail() { echo "FAIL: $1" >&2; "${STACK[@]}" logs >&2; exit 1; }
inside() { "${STACK[@]}" exec -T -e HERDR_SOCKET_PATH=/var/lib/prifly-herdr/s herdr "$@"; }
said() { # said N TEXT: waits until the service has logged TEXT N times
  for _ in $(seq 100); do (($("${STACK[@]}" logs | grep -c "$2") < $1)) || return 0; sleep 0.2; done
  fail "not $1 times in 20 seconds: $2"
}
# running NAME ARGUMENT prints the ID and the user of the process that runs /usr/local/bin/NAME ARGUMENT...
running() { inside sh -c 'for p in /proc/[0-9]*; do
  tr "\0" " " <$p/cmdline | grep -q "^/usr/local/bin/$0 $1" && echo "${p#/proc/} $(stat -c %u $p)"; done' "$@"; }
# prifly-herdr is killed after it is ready, and at 20 moments of its start. Its server ends with it, and the next one
# is ready at once.
go build -o "$T/prifly-herdr" ./cmd/prifly-herdr
install -d -m 700 "$T/d"
begin() { "$T/prifly-herdr" -herdr="$T/herdr" -private="$T/d" -socket="$T/own" -controller=10003 -launcher=10002 2>"$T/log" & PROGRAM=$!; }
killed() {
  kill -9 "$PROGRAM"; wait "$PROGRAM" 2>/dev/null || true
  for _ in $(seq 100); do pgrep -fx "$T/herdr server" | grep -qvx "$SERVER" || return 0; sleep 0.05; done
  fail "its server still runs 5 seconds after prifly-herdr was killed"
}
settled() { # one server runs, the one that was reported
  begin
  for _ in $(seq 200); do ! grep -q "ready: HerdR" "$T/log" || break
    kill -0 "$PROGRAM" 2>/dev/null || fail "prifly-herdr ended before it was ready: $(cat "$T/log")"; sleep 0.05; done
  [[ "$(pgrep -fx "$T/herdr server" | grep -vx "$SERVER")" == "$(sed -n 's/.*, process //p' "$T/log")" ]] ||
    fail "not exactly the reported server runs: $(cat "$T/log")"
}
settled
for after in 0 $(seq -f '0.%03g' 5 15 275); do
  killed
  begin; sleep "$after"
  killed
  settled
done
kill "$PROGRAM"; wait "$PROGRAM" || fail "prifly-herdr did not end well"
echo "ok   prifly-herdr came back with one server after it was killed at any moment"
# Once it can't accept a connection, here because it may open nothing more, it ends, and its server too.
settled
prlimit --pid "$PROGRAM" --nofile=3:3
curl -s --max-time 5 --unix-socket "$T/own" http://x/ >"$T/out" || true
for _ in $(seq 100); do kill -0 "$PROGRAM" 2>/dev/null || break; sleep 0.05; done
! kill -0 "$PROGRAM" 2>/dev/null || fail "prifly-herdr goes on, and nobody can connect"
! wait "$PROGRAM" || fail "prifly-herdr said that it ended well"
grep -q "can't connect any more" "$T/log" || fail "it ended for another reason: $(cat "$T/log")"
[[ "$(pgrep -fx "$T/herdr server")" == "$SERVER" ]] || fail "its server still runs"
echo "ok   prifly-herdr ended with its server when it could accept nobody"

chmod 755 "$T"
# As deploy/runtime/compose.yaml says.
BUILT=(-ldflags "-X github.com/blac9216/PriFly/internal/buildinfo.Commit=$PRIFLY_COMMIT")
CGO_ENABLED=0 go build "${BUILT[@]}" -o "$LAUNCHER_BUILD/" ./cmd/prifly-launcher
install -d -m 700 "$T/serve"; install -t "$T/serve" "$LAUNCHER_BUILD/prifly-launcher"
"${SUDO[@]}" setcap cap_chown,cap_dac_read_search,cap_fowner+ep "$T/serve/prifly-launcher"
tar -C "$T/serve" --xattrs --xattrs-include=security.capability -cf "$LAUNCHER_BUILD/serve.tar" prifly-launcher
"${SUDO[@]}" mkdir "$PRIFLY_HOME"/{launcher,permits,given,view,work}; "${SUDO[@]}" chmod 700 "$PRIFLY_HOME"/{permits,given}
"${SUDO[@]}" chown 10003 "$PRIFLY_HOME" "$PRIFLY_HOME"/{given,view,work}; "${SUDO[@]}" chown 10002 "$PRIFLY_HOME"/{launcher,permits}
for n in {0..9}; do # attempt 3 and the later ones, with their Work Items' folders
  "${SUDO[@]}" install -d -m 700 -o 10003 "$PRIFLY_HOME/work/$(printf 'wi_%032x' $((n + 3)))"
  "${SUDO[@]}" install -d -o 10003 "$PRIFLY_HOME/work/$(printf 'wi_%032x' $((n + 3)))"/{tree,cache}
done
! docker build --progress plain --target build -f deploy/runtime/herdr.Dockerfile . >"$T/out" 2>&1 || fail "the herdr image was built without its commit"
grep -q "COMMIT: parameter" "$T/out" || fail "it wasn't refused for its commit: $(cat "$T/out")"
"${STACK[@]}" up -d --build 2>"$T/out" || { cat "$T/out"; exit 1; }
said 1 "ready: HerdR $HERDR_VERSION"
[[ "$(inside stat -c '%u %a' /var/lib/prifly-herdr /run/prifly-herdr | xargs)" == "10001 700 10001 750" ]] || fail "a folder has another owner or mode"
# The controller starts, looks at, lists and closes a pane. A container that runs nothing stands in for attempt a1's.
CONTAINER="$(docker create --label prifly.attempt=a1 --network none "prifly-test-$$-launcher")"
as() { # as USER TEST: runs one test in a container that has nothing but prifly-herdr's socket
  docker run --rm --network none --user "$1:10001" -v "prifly-test-$$_herdr:/run/prifly-herdr" -v "$T/herdr.test:/herdr.test:ro" \
    -e PRIFLY_TEST_CONTAINER="$CONTAINER" --entrypoint /herdr.test "prifly-test-$$-herdr" -test.v -test.timeout 1m -test.run "^Test$2\$" | tee "$T/log"
  grep -q "^--- PASS: Test$2 " "$T/log" || fail "$2 as user $1"
}
# The launcher answers that no permit allows the start. Then it is away: typed keys must neither end the pane nor stop it.
as 10003 StackPane; as 10003 StackBack
"${STACK[@]}" stop launcher 2>"$T/out"
as 10003 StackAway
typed="$(inside herdr pane list | grep -o '"pane_id":"[^"]*"' | cut -d '"' -f 4)"
inside herdr pane send-keys "$typed" ctrl+c ctrl+s >"$T/out"
"${STACK[@]}" start launcher 2>"$T/out"
as 10003 StackBack
for user in 64009 10001 10002; do as "$user" StackRefuses; done
docker rm "$CONTAINER" >"$T/out"; CONTAINER= # no saved step allows it, so it would stop every launch below
mounts() { docker inspect -f "{{range .Mounts}}$2{{println}}{{end}}" "$("${STACK[@]}" ps -q "$1")" | sort | xargs; }
# -xtype looks at each file itself. -type overlooks a socket that is mounted on a file.
sockets="$(inside sh -c 'find / -path /proc -prune -o -xtype s -print 2>/dev/null || true' | grep -v '^/var/lib/prifly-herdr/' | sort | xargs)"
[[ "$sockets" == "/run/launcher/s /run/prifly-herdr/s" ]] || fail "herdr reaches other sockets: $sockets"
[[ "$(mounts herdr '{{.Destination}} {{.RW}}')" == "/run/launcher false /run/prifly-herdr true" ]] || fail "herdr has other mounts: $(mounts herdr '{{.Destination}} {{.RW}}')"
echo "ok   only the controller can start, look at, list and close a pane, and the pane reaches the launcher and not the engine"
# What the launcher is told about its host is what the engine mounted, and the operator's numbers.
told=" $(docker inspect -f '{{join .Args " "}}' "$("${STACK[@]}" ps -q launcher)") "
for place in $(mounts launcher '{{.Destination}}={{.Source}}') "folders=$PRIFLY_HOME" "first=$ATTEMPT_FIRST" "last=$ATTEMPT_LAST"; do
  case "$place" in
    /run/engine.sock=*) place="host-engine=${place#*=}" ;;
    /run/launcher=*) place="host-socket=${place#*=}/s" ;;
    /permits=* | /host=* | "$PRIFLY_HOME"=*) continue ;;
  esac
  [[ "$told" == *" -$place "* ]] || fail "the launcher was not told $place, but$told"
done
echo "ok   the launcher's settings name the real sockets and users"
# The controller launches attempts, and says what became of each one.
CGO_ENABLED=0 go build -o "$T/" ./tests/launcher/standin ./cmd/prifly-worker
IMAGE="$(tar -C "$T" -c standin prifly-worker | docker import -)"
for test in app:TestStackBuilds app:TestStackWorker attempts/arms:TestStackAttempts attempts/arms:TestStackRetire; do # the last two break the services
CGO_ENABLED=0 go test -c "${BUILT[@]}" -tags engine -o "$T/stack.test" "./internal/${test%:*}"
docker run --rm --network none --user 10003:10001 --group-add "$ENGINE_GROUP" -v "prifly-test-$$_herdr:/run/prifly-herdr" -v "$ENGINE:/engine.sock" \
  -v "$PRIFLY_HOME/launcher:/run/launcher:ro" -v "$PRIFLY_HOME/given:/given" -v "$PRIFLY_HOME/work:/work:ro" -v "$PRIFLY_HOME/work:$PRIFLY_HOME/work" -v "$PRIFLY_HOME/view:$PRIFLY_HOME/view" -v "$PWD/internal:$PWD/internal:ro" -w "$PWD/internal/${test%:*}" \
  -v "$T/stack.test:/stack.test:ro" --tmpfs /tmp:mode=1777 -e STACK="prifly-test-$$" -e IMAGE="$IMAGE" -e PRIFLY_HOME="$PRIFLY_HOME" --entrypoint /stack.test \
  "prifly-test-$$-herdr" -test.v -test.timeout 5m -test.run "^${test#*:}\$" | tee "$T/log"
grep -q "^--- PASS: ${test#*:} " "$T/log" || fail "$test on the real services"
# The next one begins with no attempt of this one. It uses the same names, and the launcher gives none its folders twice.
docker ps -aq --filter "ancestor=$IMAGE" | xargs -r docker rm -f >"$T/out"
"${SUDO[@]}" find "$PRIFLY_HOME/given" -mindepth 1 -delete
"${SUDO[@]}" chown -R 10003 "$PRIFLY_HOME/work"
"${STACK[@]}" restart launcher 2>"$T/out"
done
said 2 "ready: HerdR $HERDR_VERSION" # that test restarted it once

n=2
for name in "prifly-herdr -herdr" "herdr server"; do # kill each in turn, while a pane runs
  inside herdr workspace create >/dev/null
  inside herdr pane list | grep -q '"pane_id"' || fail "no pane to begin with"
  read -r pid user < <(running $name)
  [[ "$user" == 10001 ]] || fail "$name runs as user $user"
  inside sh -c "kill -9 $pid" || true # the exec can end with the container
  said $((++n)) "ready: HerdR $HERDR_VERSION"
  inside herdr pane list | grep -q '"panes":\[\]' || fail "a pane came back after the end of $name"
done
said 1 "the server died: signal: killed"
echo "ok   the service came back fresh after each kill, as user 10001"
