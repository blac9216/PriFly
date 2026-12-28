#!/usr/bin/env bash
# Mints one set of R2 temporary credentials by signing them here, scoped to one prefix, with a TTL of the run's
# hours, and writes them to a mode-600 env file. Each value is masked before it is written. Two sets per run
# (#387): "host" is scoped to prifly-ISSUE-RUN/ only and is the only set sent to the probe host; "job" is scoped
# to prifly-ledger/ only and never leaves the runner. A third, "read", is the host set's prefix with read access only
# (check-stored.yml). No request is sent, so a wrong token or key ID is not
# seen here: the first R2 request (run-live.sh's ledger read, before any host exists) is what fails.
# why: Cloudflare's temp-access-credentials REST endpoint does not take the parent token's Object Read & Write
# permission, which only the S3 API supports; signing locally keeps that bucket-scoped token (source register S74).
# The shape is the one in Cloudflare's own example: an HS256 JWT keyed with the parent's S3 secret access key,
# which is the SHA-256 hex digest of the token value; the temporary secret is the SHA-256 hex digest of the JWT,
# the session token is base64("jwt/" + JWT), and the access key ID is the parent's own.
# Usage: r2-mint.sh --scope host|job|read --issue N --run R --hours H --out FILE
# Environment: R2_PARENT_TOKEN (environment secret: the Cloudflare API token value, not its S3 secret; it and
# the secret derived from it reach no argv, file or output), R2_ACCOUNT_ID, R2_BUCKET and
# R2_PARENT_ACCESS_KEY_ID (environment variables; the last is that token's R2 access key ID).
# FILE: R2_ACCESS_KEY_ID, R2_SECRET_ACCESS_KEY, R2_SESSION_TOKEN, R2_ENDPOINT, R2_BUCKET, R2_PREFIX.
# Exit: 0; 20 refused (missing or malformed input, or signing failed).
set -euo pipefail
refuse() { echo "REFUSED: r2-mint: $*"; exit 20; }
[[ $# -eq 10 && "$1 $3 $5 $7 $9" == "--scope --issue --run --hours --out" ]] ||
  refuse "usage: r2-mint.sh --scope host|job|read --issue N --run R --hours H --out FILE"
SCOPE="$2" ISSUE="$4" RUN="$6" HOURS="$8" OUT="${10}"
[[ "$ISSUE" =~ ^[1-9][0-9]*$ && "$RUN" =~ ^[1-9][0-9]*$ && "$HOURS" =~ ^[1-9]$ ]] || refuse "issue, run and hours must be numbers"
ACCESS=object-read-write
case "$SCOPE" in
  host) PREFIX="prifly-$ISSUE-$RUN/" ;;
  job) PREFIX="prifly-ledger/" ;;
  read) PREFIX="prifly-$ISSUE-$RUN/" ACCESS=object-read-only ;;
  *) refuse "scope must be host, job or read" ;;
esac
for v in R2_PARENT_TOKEN R2_ACCOUNT_ID R2_BUCKET R2_PARENT_ACCESS_KEY_ID; do
  [[ -n "${!v:-}" ]] || refuse "$v is not set"
  [[ ! "${!v}" =~ [[:space:]] ]] || refuse "$v holds white space"  # it would be signed in and fail only at R2
done
umask 077
HOST="$R2_ACCOUNT_ID.r2.cloudflarestorage.com"
# One line: the temporary secret access key, a space, the session token.
minted="$(R2_PARENT_TOKEN="$R2_PARENT_TOKEN" python3 -I - \
  "$R2_BUCKET" "$PREFIX" "$R2_ACCOUNT_ID" "$R2_PARENT_ACCESS_KEY_ID" "$HOST" "$(date -u +%s)" $((HOURS * 3600)) "$ACCESS" <<'PY'
import base64, hashlib, hmac, json, os, sys
bucket, prefix, account, key_id, host, now, ttl, access = sys.argv[1:]
b64url = lambda b: base64.urlsafe_b64encode(b).rstrip(b"=")
compact = lambda o: json.dumps(o, separators=(",", ":")).encode()
claims = {"bucket": bucket, "scope": access, "paths": {"prefixPaths": [prefix], "objectPaths": []},
          "sub": account, "iss": key_id, "aud": host, "iat": int(now), "exp": int(now) + int(ttl)}
parent_secret = hashlib.sha256(os.environb[b"R2_PARENT_TOKEN"]).hexdigest().encode()
signed = b64url(compact({"alg": "HS256", "typ": "JWT"})) + b"." + b64url(compact(claims))
jwt = signed + b"." + b64url(hmac.new(parent_secret, signed, hashlib.sha256).digest())
print(hashlib.sha256(jwt).hexdigest(), base64.b64encode(b"jwt/" + jwt).decode())
PY
)" || refuse "the $SCOPE credentials were not signed"
: >"$OUT"
for kv in "R2_ACCESS_KEY_ID=$R2_PARENT_ACCESS_KEY_ID" "R2_SECRET_ACCESS_KEY=${minted% *}" "R2_SESSION_TOKEN=${minted#* }"; do
  echo "::add-mask::${kv#*=}"  # a workflow command: the runner masks the value and does not print this line
  printf '%s=%q\n' "${kv%%=*}" "${kv#*=}" >>"$OUT"
done
printf 'R2_ENDPOINT=%q\nR2_BUCKET=%q\nR2_PREFIX=%q\n' "https://$HOST" "$R2_BUCKET" "$PREFIX" >>"$OUT"
echo "r2-mint: $SCOPE credentials signed for $PREFIX, TTL ${HOURS}h"
