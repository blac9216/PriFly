#!/usr/bin/env bash
# Runs internal/herdr's tests against the real HerdR server, pinned in scripts/qualification/early/launcher/env.sh.
# It downloads the pinned release asset (HERDR may name a copy instead), checks its SHA-256, and starts a private
# server in a new directory. Needs curl, the pinned Go, and sudo -n or root for one test: a server another user runs.
# Then it builds and runs the herdr service of deploy/runtime/compose.yaml, as its own project on the engine that
# docker reaches, and removes it.
# Exit: 0 only if every test ran and passed. A missing or different HerdR fails; nothing is skipped.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."
source scripts/qualification/early/launcher/env.sh
T="$(mktemp -d)" SERVER= PROGRAM=
export PRIFLY_HOME="$T" LAUNCHER_BUILD="$T" ENGINE_GROUP=0 ATTEMPT_FIRST=1 ATTEMPT_LAST=1 # for the launcher, which is not started
STACK=(docker compose -p "prifly-test-$$" -f deploy/runtime/compose.yaml)
trap '[[ -z "$PROGRAM" ]] || kill "$PROGRAM" 2>/dev/null || true; [[ -z "$SERVER" ]] || { kill "$SERVER"; wait "$SERVER"; } || true; "${STACK[@]}" down --volumes --rmi local >"$T/out" 2>&1 || cat "$T/out"; rm -rf "$T"' EXIT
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
go vet -tags herdr ./internal/herdr
go test -c -tags herdr -o "$T/herdr.test" ./internal/herdr
SUDO=(); (($(id -u) == 0)) || SUDO=(sudo -n)
# -test.run passes when it matches nothing, so each test's own PASS line is required. A compiled test has no time
# limit unless it is given one.
PRIFLY_TEST_HERDR_SOCKET="$T/s" PRIFLY_TEST_HERDR="$T/herdr" "$T/herdr.test" -test.v -test.timeout 2m -test.run '^Test(Real(Start|Watch|Restart|Service)|Launch.*|Died)$' | tee "$T/log"
PRIFLY_TEST_HERDR="$T/herdr" go test -count=1 -v -run '^TestRun$' ./cmd/prifly-herdr | tee -a "$T/log"
"${SUDO[@]}" "$T/herdr.test" -test.v -test.timeout 2m -test.run '^TestRealOtherUser$' | tee -a "$T/log"
for test in RealStart RealWatch RealRestart RealService RealOtherUser Launch LaunchRefuses LaunchFindsAServer Died Run; do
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
begin() { "$T/prifly-herdr" "$T/herdr" "$T/d" 2>"$T/log" & PROGRAM=$!; }
killed() {
  kill -9 "$PROGRAM"; wait "$PROGRAM" 2>/dev/null || true
  for _ in $(seq 100); do pgrep -fx "$T/herdr server" | grep -qvx "$SERVER" || return 0; sleep 0.05; done
  fail "its server still runs 5 seconds after prifly-herdr was killed"
}
settled() { # one server runs, the one that was reported
  begin
  for _ in $(seq 200); do ! grep -q "ready: HerdR" "$T/log" || break; sleep 0.05; done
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

"${STACK[@]}" up -d --build herdr 2>"$T/out" || { cat "$T/out"; exit 1; }
said 1 "ready: HerdR $HERDR_VERSION"
[[ "$(inside stat -c '%u %a' /var/lib/prifly-herdr /run/prifly-herdr | xargs)" == "10001 700 10001 750" ]] || fail "a folder has another owner or mode"
n=1
for name in "prifly-herdr /usr" "herdr server"; do # kill each in turn, while a pane runs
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
