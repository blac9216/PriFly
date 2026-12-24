#!/usr/bin/env bash
# Packs a results directory into one tar archive, age-encrypts it to two recipients, either of whose keys opens
# it alone (the owner's and the project's, #431), and checks that a named environment variable's value (the
# canary, in a rehearsal) does not appear in the ciphertext. It prints only the ciphertext's SHA-256: nothing
# from the directory reaches the job log. The plaintext archive exists only in a pipe.
# Usage: bundle.sh --dir DIR --recipient AGE_RECIPIENT --recipient AGE_RECIPIENT --out FILE [--absent-env NAME]
# Exit: 0 written; 20 refused (a recipient not an age1 X25519 recipient, both the same, NAME unset or empty, or
# its value found in the ciphertext, in which case FILE is removed).
set -euo pipefail
refuse() { echo "REFUSED: bundle: $*"; rm -f -- "${OUT:-/nonexistent}"; exit 20; }
[[ ($# -eq 8 || $# -eq 10) && "$1 $3 $5 $7" == "--dir --recipient --recipient --out" && ($# -eq 8 || "$9" == --absent-env) ]] ||
  { echo "usage: bundle.sh --dir DIR --recipient AGE_RECIPIENT --recipient AGE_RECIPIENT --out FILE [--absent-env NAME]" >&2; exit 2; }
DIR="$2" R1="$4" R2="$6" OUT="$8" NAME="${10:-}"
for r in "$R1" "$R2"; do
  [[ "$r" =~ ^age1[02-9ac-hj-np-z]{58}$ ]] || refuse "a recipient is not an age1 X25519 recipient"
done
[[ "$R1" != "$R2" ]] || refuse "the two recipients are the same"
tar -C "$DIR" -cf - . | age -r "$R1" -r "$R2" -o "$OUT"
if [[ -n "$NAME" ]]; then
  [[ -n "${!NAME:-}" ]] || refuse "$NAME is unset or empty"
  ! grep -aqF -- "${!NAME}" "$OUT" || refuse "$NAME's value appears in the ciphertext"
fi
echo "bundle sha256: $(sha256sum "$OUT" | cut -d' ' -f1)"
