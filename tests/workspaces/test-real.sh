#!/usr/bin/env bash
# Runs tests/workspaces on this host's own folders, as root and as other users: no attempt can change the path of a
# mount. Needs the pinned Go, and sudo -n or root. Exit: 0 only if every test ran and passed.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."
T="$(mktemp -d)"
trap 'rm -rf "$T"' EXIT
SUDO=(); (($(id -u) == 0)) || SUDO=(sudo -n)
go vet -tags workspaces ./tests/workspaces
CGO_ENABLED=0 go test -c -tags workspaces -o "$T/t" ./tests/workspaces
"${SUDO[@]}" "$T/t" -test.v -test.timeout 5m -test.run '^TestReal' | tee "$T/log"
grep -q "^--- PASS: TestRealPathStaysTheSame " "$T/log"
