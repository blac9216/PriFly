#!/usr/bin/env bash
# The Q13 probe executable publication.sh is given (--probe): builds probe/ with the pinned Go toolchain,
# CGO_ENABLED=0 so the SQLite driver and everything else it links is pure Go, and execs it with the same
# argv. The runner binds this file's SHA-256 into the trace header, and this file binds the probe: SOURCES
# is the SHA-256 of the sha256sum listing of every file the probe and its record layout are built from: go.mod,
# go.sum, probe/'s non-test .go files and its coordination record schema, and internal/store's non-test .go files,
# migrations and record schemas. A tree that differs is refused before anything is built or run. The verbs, their environment and the run daemon are
# documented in probe/main.go. "probe.sh build" builds without running, so a host can pay the first build
# (the driver is large) before the runner's first bounded call.
# Exit: the probe's exit; 3 the sources differ from SOURCES; 4 the build failed.
set -euo pipefail
SOURCES=1066468186f3bac9427a02d8c2da2a4251226a68ff90b69c4677f636b9d44be0
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$HERE/../../.." && pwd)"
sources() { (cd "$ROOT" && { find go.mod go.sum scripts/qualification/early/probe internal/store -maxdepth 1 -type f \( -name 'go.*' -o -name '*.go' \) ! -name '*_test.go' -print0
  find scripts/qualification/early/probe/coordination internal/store/migrations internal/store/schemas -maxdepth 1 -type f -print0; } |
  LC_ALL=C sort -z | xargs -0 sha256sum) | sha256sum | cut -c1-64; }
[[ "$(sources)" == "$SOURCES" ]] || { echo "probe.sh: probe sources are not the ones this file binds ($SOURCES)" >&2; exit 3; }
BIN="${TMPDIR:-/tmp}/prifly-q13-probe-$SOURCES"
if [[ ! -x "$BIN" ]]; then
  (cd "$ROOT" && CGO_ENABLED=0 GOFLAGS=-mod=readonly go build -trimpath -o "$BIN.$$" ./scripts/qualification/early/probe && mv "$BIN.$$" "$BIN") >&2 ||
    { echo "probe.sh: build failed" >&2; exit 4; }
fi
exec "$BIN" "$@"
