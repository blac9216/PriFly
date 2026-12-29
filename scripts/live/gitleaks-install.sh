#!/usr/bin/env bash
# Installs the pinned gitleaks release, which internal/gittransport's tests run (#650), from its GitHub release archive,
# checked against the SHA-256 pinned here before gitleaks alone is extracted. This file is the one pin.
# Usage: gitleaks-install.sh --path-file FILE --into DIR   (appends DIR to FILE, such as $GITHUB_PATH)
# Exit: 0; 2 usage; non-zero on a digest mismatch (nothing is extracted).
set -euo pipefail
VERSION=8.30.1
ARCHIVE="gitleaks_${VERSION}_linux_x64.tar.gz"
SHA256=551f6fc83ea457d62a0d98237cbad105af8d557003051f41f3e7ca7b3f2470eb
[[ $# -eq 4 && "$1" == --path-file && "$3" == --into ]] || { echo "usage: gitleaks-install.sh --path-file FILE --into DIR" >&2; exit 2; }
test "$(uname -s)-$(uname -m)" = Linux-x86_64
mkdir -p "$4"
curl -fsSL --proto '=https' --proto-redir '=https' -o "$4/$ARCHIVE" "https://github.com/gitleaks/gitleaks/releases/download/v$VERSION/$ARCHIVE"
(cd "$4" && echo "$SHA256  $ARCHIVE" | sha256sum -c - >/dev/null)
tar -C "$4" -xzf "$4/$ARCHIVE" gitleaks
echo "$4" >>"$2"
