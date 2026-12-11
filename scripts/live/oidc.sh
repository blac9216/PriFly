#!/usr/bin/env bash
# Fetches the job's GitHub OIDC token for audience sts.amazonaws.com into a mode-600 file and masks it. The
# AWS CLI then assumes the role itself on each call, through AWS_WEB_IDENTITY_TOKEN_FILE, AWS_ROLE_ARN and
# AWS_ROLE_SESSION_NAME, so no stored AWS key exists: the role's temporary credentials live only on the
# ephemeral runner (the CLI may cache them under ~/.aws/cli/cache there). The role's trust policy pins the token's
# sub to this repository and the job's environment (#387). Re-run before a later batch of AWS calls: a token
# is short-lived. The token never reaches argv or the log.
# Usage: oidc.sh --token-file FILE   (environment: ACTIONS_ID_TOKEN_REQUEST_URL, ACTIONS_ID_TOKEN_REQUEST_TOKEN,
# which GitHub sets only in a job with id-token: write)   Exit: 0; 20 refused (no token available).
set -euo pipefail
[[ $# -eq 2 && "$1" == --token-file ]] || { echo "usage: oidc.sh --token-file FILE" >&2; exit 2; }
[[ -n "${ACTIONS_ID_TOKEN_REQUEST_URL:-}" && -n "${ACTIONS_ID_TOKEN_REQUEST_TOKEN:-}" ]] ||
  { echo "REFUSED: oidc: this job cannot request an OIDC token (id-token: write)"; exit 20; }
umask 077
tok="$(curl -fsS --proto '=https' -H @<(printf 'Authorization: bearer %s\n' "$ACTIONS_ID_TOKEN_REQUEST_TOKEN") \
  "$ACTIONS_ID_TOKEN_REQUEST_URL&audience=sts.amazonaws.com" | jq -r '.value // empty')"
[[ -n "$tok" ]] || { echo "REFUSED: oidc: no token returned"; exit 20; }
echo "::add-mask::$tok"
printf '%s' "$tok" >"$2"
