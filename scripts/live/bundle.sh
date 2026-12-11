#!/usr/bin/env bash
# Packs a results directory into one tar archive, age-encrypts it to one recipient, and checks that a named
# environment variable's value (the canary, in a rehearsal) does not appear in the ciphertext. It prints only
# the ciphertext's SHA-256: nothing from the directory reaches the job log. The plaintext archive exists only
# in a pipe.
# Usage: bundle.sh --dir DIR --recipient AGE_RECIPIENT --out FILE [--absent-env NAME]
# Exit: 0 written; 20 refused (recipient not an age1 X25519 recipient, NAME unset or empty, or its value found
# in the ciphertext, in which case FILE is removed).
set -euo pipefail
refuse() { echo "REFUSED: bundle: $*"; rm -f -- "${OUT:-/nonexistent}"; exit 20; }
[[ ($# -eq 6 || $# -eq 8) && "$1 $3 $5" == "--dir --recipient --out" && ($# -eq 6 || "$7" == --absent-env) ]] ||
  { echo "usage: bundle.sh --dir DIR --recipient AGE_RECIPIENT --out FILE [--absent-env NAME]" >&2; exit 2; }
DIR="$2" RCPT="$4" OUT="$6" NAME="${8:-}"
[[ "$RCPT" =~ ^age1[02-9ac-hj-np-z]{58}$ ]] || refuse "the recipient is not an age1 X25519 recipient"
tar -C "$DIR" -cf - . | age -r "$RCPT" -o "$OUT"
if [[ -n "$NAME" ]]; then
  [[ -n "${!NAME:-}" ]] || refuse "$NAME is unset or empty"
  ! grep -aqF -- "${!NAME}" "$OUT" || refuse "$NAME's value appears in the ciphertext"
fi
echo "bundle sha256: $(sha256sum "$OUT" | cut -d' ' -f1)"
