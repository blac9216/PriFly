#!/usr/bin/env bash
# Mints one set of R2 temporary credentials through Cloudflare's temp-access-credentials API, scoped to one
# prefix, with a TTL of the run's hours, and writes them to a mode-600 env file. Each value is masked before
# it is written. Two sets per run (#387): "host" is scoped to prifly-ISSUE-RUN/ only and is the only set sent
# to the probe host; "job" is scoped to prifly-ledger/ only and never leaves the runner. The API response is
# never printed.
# Usage: r2-mint.sh --scope host|job --issue N --run R --hours H --out FILE
# Environment: R2_PARENT_TOKEN (environment secret: the Cloudflare API token value, sent as the bearer),
# R2_ACCOUNT_ID, R2_BUCKET and R2_PARENT_ACCESS_KEY_ID (environment variables; the last is that token's
# R2 access key ID, the parentAccessKeyId the API needs).
# FILE: R2_ACCESS_KEY_ID, R2_SECRET_ACCESS_KEY, R2_SESSION_TOKEN, R2_ENDPOINT, R2_BUCKET, R2_PREFIX.
# Exit: 0; 20 refused (missing input or a failed call; only the HTTP status is printed).
set -euo pipefail
refuse() { echo "REFUSED: r2-mint: $*"; exit 20; }
[[ $# -eq 10 && "$1 $3 $5 $7 $9" == "--scope --issue --run --hours --out" ]] ||
  refuse "usage: r2-mint.sh --scope host|job --issue N --run R --hours H --out FILE"
SCOPE="$2" ISSUE="$4" RUN="$6" HOURS="$8" OUT="${10}"
[[ "$ISSUE" =~ ^[1-9][0-9]*$ && "$RUN" =~ ^[1-9][0-9]*$ && "$HOURS" =~ ^[1-9]$ ]] || refuse "issue, run and hours must be numbers"
case "$SCOPE" in host) PREFIX="prifly-$ISSUE-$RUN/" ;; job) PREFIX="prifly-ledger/" ;; *) refuse "scope must be host or job" ;; esac
for v in R2_PARENT_TOKEN R2_ACCOUNT_ID R2_BUCKET R2_PARENT_ACCESS_KEY_ID; do [[ -n "${!v:-}" ]] || refuse "$v is not set"; done
umask 077
body="$(jq -nc --arg b "$R2_BUCKET" --arg p "$R2_PARENT_ACCESS_KEY_ID" --arg x "$PREFIX" --argjson ttl $((HOURS * 3600)) \
  '{bucket: $b, parentAccessKeyId: $p, permission: "object-read-write", prefixes: [$x], ttlSeconds: $ttl}')"
resp="$(mktemp)"; trap 'rm -f -- "$resp"' EXIT
code="$(curl -sS --proto '=https' -o "$resp" -w '%{http_code}' -X POST \
  -H @<(printf 'Authorization: Bearer %s\nContent-Type: application/json\n' "$R2_PARENT_TOKEN") \
  --data-binary "$body" "https://api.cloudflare.com/client/v4/accounts/$R2_ACCOUNT_ID/r2/temp-access-credentials")" || code=000
# shellcheck disable=SC2015  # either test failing refuses
[[ "$code" == 200 ]] && jq -e '.success == true and (.result | .accessKeyId and .secretAccessKey and .sessionToken)' "$resp" >/dev/null ||
  refuse "the $SCOPE credentials were not minted (HTTP $code)"
: >"$OUT"
for k in accessKeyId:R2_ACCESS_KEY_ID secretAccessKey:R2_SECRET_ACCESS_KEY sessionToken:R2_SESSION_TOKEN; do
  v="$(jq -r ".result.${k%%:*}" "$resp")"
  echo "::add-mask::$v"  # a workflow command: the runner masks the value and does not print this line
  printf '%s=%q\n' "${k#*:}" "$v" >>"$OUT"
done
printf 'R2_ENDPOINT=%q\nR2_BUCKET=%q\nR2_PREFIX=%q\n' "https://$R2_ACCOUNT_ID.r2.cloudflarestorage.com" "$R2_BUCKET" "$PREFIX" >>"$OUT"
echo "r2-mint: $SCOPE credentials minted for $PREFIX, TTL ${HOURS}h"
