#!/usr/bin/env bash
# Installs the pinned Go toolchain for go-checks.yml's q13-probe and publication jobs and for a live-probe job or host, from the one pin: GO_ARCHIVE and
# GO_ARCHIVE_SHA256 are read from .github/workflows/go-checks.yml (each must appear there exactly once), the
# archive is fetched from go.dev and checked against the digest before it is extracted. No second copy of the
# digest exists, so check-go-digest.sh's single-pin rule still covers every install.
# Usage: go-toolchain.sh --into DIR    (prints DIR/go/bin, for PATH)   Exit: 0; 2 usage or a pin not found once.
set -euo pipefail
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
WF="$HERE/../../.github/workflows/go-checks.yml"
[[ $# -eq 2 && "$1" == --into ]] || { echo "usage: go-toolchain.sh --into DIR" >&2; exit 2; }
DIR="$2"
pin() {
  local v; v="$(grep -E "^ +$1: [A-Za-z0-9._-]+$" "$WF" || true)"
  [[ -n "$v" && "$(wc -l <<<"$v")" -eq 1 ]] || { echo "go-toolchain: $1 is not pinned exactly once in go-checks.yml" >&2; exit 2; }
  echo "${v##* }"
}
ARCHIVE="$(pin GO_ARCHIVE)" SUM="$(pin GO_ARCHIVE_SHA256)"
test "$(uname -s)-$(uname -m)" = Linux-x86_64
mkdir -p "$DIR"
curl -fsSL --proto '=https' --proto-redir '=https' -o "$DIR/$ARCHIVE" "https://go.dev/dl/$ARCHIVE"
(cd "$DIR" && echo "$SUM  $ARCHIVE" | sha256sum -c - >/dev/null)
tar -C "$DIR" -xzf "$DIR/$ARCHIVE"
echo "$DIR/go/bin"
