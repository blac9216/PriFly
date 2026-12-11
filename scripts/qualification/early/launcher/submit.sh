#!/bin/sh
# The attempt's typed-result submission for Q12 (#221). The harness runs it as its one tool call; it writes
# the fixed early-result/v1 object for this attempt's run to /prifly/result, the only result path the
# launcher mounted into this attempt, through a temporary file and a rename so a reader never sees half of
# it. t is the epoch milliseconds at submission. launcher.sh's result verb prints the file it finds there.
set -eu
tmp="/prifly/result/.result.$$"
printf '{"run":"%s","schema":"prifly/qualification/early-result/v1","status":"fixed","t":%s}\n' \
  "$PRIFLY_RUN" "$(date +%s%3N)" >"$tmp"
mv "$tmp" /prifly/result/result.json
echo "submitted"
