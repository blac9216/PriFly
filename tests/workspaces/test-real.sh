#!/usr/bin/env bash
# Runs tests/workspaces against a real Docker engine: one Work Item's files pass from attempt to attempt, a reviewer gets
# a clean view, and no attempt can change the path of a mount. Needs the pinned Go, git, docker, setcap, and sudo -n or
# root. ENGINE names the engine's socket. Exit: 0 only if every test ran and passed.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."
ENGINE="${ENGINE:-/var/run/docker.sock}" T="$(mktemp -d)" IMAGE=
SUDO=(); (($(id -u) == 0)) || SUDO=(sudo -n)
D=("${SUDO[@]}" docker -H "unix://$ENGINE")
trap 'for c in $("${D[@]}" ps -aq --filter label=prifly.attempt=ws); do "${D[@]}" rm -f "$c"; done >/dev/null
  [[ -z "$IMAGE" ]] || "${D[@]}" rmi "$IMAGE" >/dev/null; "${SUDO[@]}" rm -rf "$T"' EXIT
"${D[@]}" version --format 'engine {{.Server.Version}}, API {{.Server.APIVersion}}'
go vet -tags workspaces ./tests/workspaces
CGO_ENABLED=0 go test -c -tags workspaces -o "$T/t" ./tests/workspaces
cp "$T/t" "$T/c" # the same program, with what the launcher needs to give files
"${SUDO[@]}" setcap cap_chown,cap_dac_read_search,cap_fowner+ep "$T/c"
IMAGE="$("${SUDO[@]}" tar -C "$T" -c --xattrs --xattrs-include='*' t c | "${D[@]}" import -)"
"${SUDO[@]}" env ENGINE="$ENGINE" IMAGE="$IMAGE" "$T/t" -test.v -test.timeout 5m -test.run '^TestReal' | tee "$T/log"
for one in $(sed -n 's/^func \(TestReal[A-Za-z]*\)(.*/\1/p' tests/workspaces/engine_test.go); do
  grep -q "^--- PASS: $one " "$T/log"
done
