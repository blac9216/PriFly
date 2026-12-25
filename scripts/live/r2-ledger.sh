#!/usr/bin/env bash
# Moves one ledger document between R2 (prifly-ledger/NAME) and a local store directory, with the job's R2
# keys only, or sends one list request with the host's keys (#437), and counts each R2 request it sends in STORE/.requests so the run can charge the ledger's own
# requests to P12a (ledger.sh settle-p12a or add-requests). It never touches the AWS role variables, and
# prints nothing the R2 calls return. AWS_MAX_ATTEMPTS=1 turns the CLI's retries off, so one call is one
# request.
# Usage: r2-ledger.sh get|put NAME --store DIR --keys FILE   (FILE from r2-mint.sh --scope job)
#        r2-ledger.sh list host-prefix --store DIR --keys FILE   (FILE from r2-mint.sh --scope host)
#            one ListObjectsV2 of at most one key under FILE's own prefix: does R2 accept that key set there?
# A get of a missing document fails: the setup session seeds p12a.json and harness.json. Exit: 0; 20 failed.
set -euo pipefail
[[ $# -eq 6 && "$1 $2" =~ ^((get|put)\ (p12a|harness)\.json|list\ host-prefix)$ && "$3 $5" == "--store --keys" ]] ||
  { echo "usage: r2-ledger.sh get|put p12a.json|harness.json --store DIR --keys FILE, or list host-prefix --store DIR --keys FILE" >&2; exit 2; }
OP="$1" NAME="$2" STORE="$4" KEYS="$6"
# shellcheck disable=SC1090  # a key file written by r2-mint.sh
source "$KEYS"
echo $(($(cat "$STORE/.requests" 2>/dev/null || echo 0) + 1)) >"$STORE/.requests"  # counted before it is sent
r2() { env -u AWS_WEB_IDENTITY_TOKEN_FILE -u AWS_ROLE_ARN -u AWS_ROLE_SESSION_NAME -u AWS_PROFILE \
  AWS_ACCESS_KEY_ID="$R2_ACCESS_KEY_ID" AWS_SECRET_ACCESS_KEY="$R2_SECRET_ACCESS_KEY" AWS_SESSION_TOKEN="$R2_SESSION_TOKEN" \
  AWS_MAX_ATTEMPTS=1 AWS_REGION=auto AWS_REQUEST_CHECKSUM_CALCULATION=when_required AWS_RESPONSE_CHECKSUM_VALIDATION=when_required \
  aws s3api --endpoint-url "$R2_ENDPOINT" "$@" >/dev/null 2>&1; }
if [[ "$OP" == get ]]; then
  r2 get-object --bucket "$R2_BUCKET" --key "prifly-ledger/$NAME" "$STORE/$NAME" || { echo "REFUSED: r2-ledger: get $NAME failed"; exit 20; }
elif [[ "$OP" == list ]]; then
  r2 list-objects-v2 --bucket "$R2_BUCKET" --prefix "$R2_PREFIX" --max-keys 1 || { echo "REFUSED: r2-ledger: the list under $R2_PREFIX failed"; exit 20; }
else
  r2 put-object --bucket "$R2_BUCKET" --key "prifly-ledger/$NAME" --body "$STORE/$NAME" || { echo "ABORTED: r2-ledger: put $NAME failed"; exit 20; }
fi
