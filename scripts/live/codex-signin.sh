#!/usr/bin/env bash
# Refuses a Codex sign-in that would not last a q12 run (#433): the access token in CODEX_AUTH_JSON must expire no
# sooner than the run's hours plus 30 minutes from now. It is decoded here; no request is sent, and
# nothing but the expiry is checked, so a revoked sign-in passes. Nothing from the secret is printed, its expiry
# time included.
# why: Codex CLI refreshes the sign-in by itself once the token is within 5 minutes of its expiry, and by the age of
# last_refresh when it cannot read the expiry (source register S81). A refresh in an attempt is lost with the
# host. The 30 minutes cover those 5 and a clock that is off.
# Usage: codex-signin.sh --hours H    Environment: CODEX_AUTH_JSON (Codex's auth.json, an environment secret).
# Exit: 0 it lasts; 2 usage; 20 refused (unset, unreadable, or expiring too soon).
set -euo pipefail
refuse() { echo "REFUSED: codex-signin: $*"; exit 20; }
[[ $# -eq 2 && "$1" == --hours && "$2" =~ ^[1-9]$ ]] || { echo "usage: codex-signin.sh --hours H" >&2; exit 2; }
[[ -n "${CODEX_AUTH_JSON:-}" ]] || refuse "CODEX_AUTH_JSON is not set"
# Read the way Codex reads it: three non-empty parts, the second unpadded base64url, a whole-number exp. The upper
# bound (year 9999) refuses an exp in milliseconds; the lower keeps the difference printed below within the 64 bits
# bash compares, where a hugely negative exp would wrap round and pass. A parse error's text is dropped, so that none
# of the secret can reach a log through it.
left="$(CODEX_AUTH_JSON="$CODEX_AUTH_JSON" python3 -I - "$(date -u +%s)" 2>/dev/null <<'PY'
import base64, json, os, re, sys
parts = json.loads(os.environ["CODEX_AUTH_JSON"])["tokens"]["access_token"].split(".")
assert len(parts) >= 3 and all(parts[:3]) and re.fullmatch(r"[A-Za-z0-9_-]+", parts[1])
exp = json.loads(base64.urlsafe_b64decode(parts[1] + "=" * (-len(parts[1]) % 4)))["exp"]
assert type(exp) is int and 0 < exp <= 253402300799
print(exp - int(sys.argv[1]))
PY
)" || refuse "the access token's expiry in CODEX_AUTH_JSON cannot be read; store a fresh Codex sign-in"
((left > 0)) || refuse "the Codex access token has expired; store a fresh Codex sign-in in CODEX_AUTH_JSON"
((left >= $2 * 3600 + 1800)) ||
  refuse "the Codex access token expires before the run's $2 h plus 30 min; store a fresh Codex sign-in in CODEX_AUTH_JSON"
