#!/usr/bin/env bash
# Runs internal/herdr's tests against the real HerdR server, pinned in scripts/qualification/early/launcher/env.sh.
# It downloads the pinned release asset (HERDR may name a copy instead), checks its SHA-256, and starts a private
# server in a new directory. Needs curl, the pinned Go, and sudo -n or root for one test: a server another user runs.
# Exit: 0 only if every test ran and passed. A missing or different HerdR fails; nothing is skipped.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."
source scripts/qualification/early/launcher/env.sh
T="$(mktemp -d)" SERVER=
trap '[[ -z "$SERVER" ]] || { kill "$SERVER"; wait "$SERVER"; } || true; rm -rf "$T"' EXIT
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
PRIFLY_TEST_HERDR_SOCKET="$T/s" PRIFLY_TEST_HERDR="$T/herdr" "$T/herdr.test" -test.v -test.timeout 2m -test.run '^Test(Real(Start|Watch|Restart)|Launch.*|Died)$' | tee "$T/log"
"${SUDO[@]}" "$T/herdr.test" -test.v -test.timeout 2m -test.run '^TestRealOtherUser$' | tee -a "$T/log"
for test in RealStart RealWatch RealRestart RealOtherUser Launch LaunchRefuses Died; do
  grep -q "^--- PASS: Test$test " "$T/log"
done
