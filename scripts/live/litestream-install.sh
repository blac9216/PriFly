#!/usr/bin/env bash
# Installs the pinned Litestream release, the daemon the Q13 probe runs (#229), from its GitHub release
# archive, checked against the SHA-256 pinned here before anything is extracted. This file is the one pin of the
# archive: the probe host (host-run.sh) and the probe's local proof (test-probe.sh) both install through it. The
# probe itself checks the extracted executable against its own digest (litestreamSHA256 in probe/main.go).
# Usage: litestream-install.sh --into DIR   (prints DIR/litestream, the absolute path of the executable)
# Exit: 0; 2 usage; 3 the archive's digest is not the pinned one (nothing is extracted); any other non-zero
# on a failed download or extraction.
set -euo pipefail
VERSION=0.5.20
ARCHIVE="litestream-$VERSION-linux-x86_64.tar.gz"
SHA256=4e1688865b0b3e064de9ca3c6b4145389c4835b05c416e584f034b9c3bf424f6
[[ $# -eq 2 && "$1" == --into && "$2" == /* ]] || { echo "usage: litestream-install.sh --into DIR (absolute)" >&2; exit 2; }
DIR="$2"
test "$(uname -s)-$(uname -m)" = Linux-x86_64
mkdir -p "$DIR"
curl -fsSL --proto '=https' --proto-redir '=https' -o "$DIR/$ARCHIVE" "https://github.com/benbjohnson/litestream/releases/download/v$VERSION/$ARCHIVE"
(cd "$DIR" && echo "$SHA256  $ARCHIVE" | sha256sum -c --quiet - >/dev/null 2>&1) ||
  { echo "litestream-install: $ARCHIVE is not the pinned archive ($SHA256); nothing extracted" >&2; exit 3; }
tar -C "$DIR" -xzf "$DIR/$ARCHIVE" litestream
echo "$DIR/litestream"
