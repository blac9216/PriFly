#!/usr/bin/env bash
# Installs the pinned age release (the results bundle's encryption, and the scripts/live proof) from its
# GitHub release archive, checked against the SHA-256 pinned here before it is extracted. This file is the
# one pin. Only age/age and age/age-keygen are extracted: the archive also holds age-inspect and four
# age-plugin-* executables, which nothing here calls, and which would otherwise reach the job's PATH.
# Usage: age-install.sh [--path-file FILE] --into DIR   (prints DIR/age, for PATH, or with --path-file
# appends it to FILE, such as $GITHUB_PATH)   Exit: 0; 2 usage; non-zero on a digest mismatch (nothing is
# extracted).
set -euo pipefail
VERSION=v1.3.2
ARCHIVE="age-$VERSION-linux-amd64.tar.gz"
SHA256=cbe24006683f8eb669266162894b9a522a1af52f2665fbc63a4bb032ed26ac10
PATHFILE=/dev/stdout
if [[ $# -eq 4 && "$1" == --path-file ]]; then PATHFILE="$2"; shift 2; fi
[[ $# -eq 2 && "$1" == --into ]] || { echo "usage: age-install.sh [--path-file FILE] --into DIR" >&2; exit 2; }
DIR="$2"
test "$(uname -s)-$(uname -m)" = Linux-x86_64
mkdir -p "$DIR"
curl -fsSL --proto '=https' --proto-redir '=https' -o "$DIR/$ARCHIVE" "https://github.com/FiloSottile/age/releases/download/$VERSION/$ARCHIVE"
(cd "$DIR" && echo "$SHA256  $ARCHIVE" | sha256sum -c - >/dev/null)
tar -C "$DIR" -xzf "$DIR/$ARCHIVE" age/age age/age-keygen
echo "$DIR/age" >>"$PATHFILE"
