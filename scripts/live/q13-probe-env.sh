#!/usr/bin/env bash
# Runs one command, on the probe host, with the Q13 probe's operator environment (probe/main.go's header) and
# nothing else but PATH and HOME: host-run.sh's q13 arm calls "probe.sh build" and publication.sh through it,
# so the Q13_* names exist for those calls only, and the host's R2_* names and the harness credentials
# secrets.env also holds do not reach the runner, the probe or Litestream.
# Mapping: Q13_BUCKET_REF from MF_BUCKET_REF (the manifest's r2.bucket_ref, which the runner passes to fixture);
# Q13_S3_ENDPOINT, Q13_S3_BUCKET, Q13_S3_KEY_ID, Q13_S3_SECRET and Q13_S3_SESSION_TOKEN from the host's R2 key
# set (r2-mint.sh: R2_ENDPOINT, R2_BUCKET, R2_ACCESS_KEY_ID, R2_SECRET_ACCESS_KEY, R2_SESSION_TOKEN);
# Q13_LITESTREAM and Q13_PROBE_STATE from the arguments. Q13_S3_REGION is left unset, so the probe signs for
# "auto" (R2). The key set's prefix (R2_PREFIX) must be the manifest's (MF_PREFIX): the runner's run prefixes
# are under it, and the key reaches nothing else.
# Usage: q13-probe-env.sh --litestream EXE --state DIR -- COMMAND [ARG...]
# Exit: COMMAND's exit; 2 usage; 20 refused (an input is empty, or the prefixes differ), COMMAND not run.
set -euo pipefail
[[ $# -ge 6 && "$1 $3 $5" == "--litestream --state --" && "$2" == /* && "$4" == /* ]] ||
  { echo "usage: q13-probe-env.sh --litestream EXE --state DIR -- COMMAND [ARG...] (absolute EXE and DIR)" >&2; exit 2; }
LS="$2" STATE="$4"; shift 6
for v in MF_BUCKET_REF MF_PREFIX R2_ENDPOINT R2_BUCKET R2_PREFIX R2_ACCESS_KEY_ID R2_SECRET_ACCESS_KEY R2_SESSION_TOKEN; do
  [[ -n "${!v:-}" ]] || { echo "REFUSED: q13-probe-env: $v is not set"; exit 20; }
done
[[ "$R2_PREFIX" == "$MF_PREFIX" ]] || { echo "REFUSED: q13-probe-env: the host key's prefix $R2_PREFIX is not the manifest's $MF_PREFIX"; exit 20; }
exec env -i PATH="$PATH" HOME="$HOME" Q13_BUCKET_REF="$MF_BUCKET_REF" Q13_S3_ENDPOINT="$R2_ENDPOINT" Q13_S3_BUCKET="$R2_BUCKET" \
  Q13_S3_KEY_ID="$R2_ACCESS_KEY_ID" Q13_S3_SECRET="$R2_SECRET_ACCESS_KEY" Q13_S3_SESSION_TOKEN="$R2_SESSION_TOKEN" \
  Q13_LITESTREAM="$LS" Q13_PROBE_STATE="$STATE" "$@"
