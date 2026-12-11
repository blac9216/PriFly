#!/bin/sh
# Stand-in for the attempt's harness (test-launcher.sh). Same argv as the real entrypoint: HARNESS MODEL
# EFFORT. MODEL picks the behaviour: stand-in submits the typed result through the real /prifly/submit.sh
# after 0.5s; stand-in-slow after 4s; stand-in-silent never submits;
# stand-in-exit writes terminal queries after the marker and ends with status 1, as a harness probing its
# terminal and then refusing its credential would. The non-zero status is load-bearing: the pane's
# command must close its shell whatever the attempt's status, and a status of 0 would leave
# "docker ... start --attach CID && exec sleep infinity" green. Each prints the launcher's start marker
# first and then reads its terminal like an interactive harness, appending every line it receives to
# $PRIFLY_WORKSPACE/typed, so a check can see whether input typed into the pane reaches the attempt.
set -eu
[ $# -eq 3 ] || exit 2
echo "PRIFLY-ATTEMPT $PRIFLY_RUN $1 START"
echo "stand-in for $1, model $2, effort $3"
case $2 in
  stand-in) sleep 0.5; sh /prifly/submit.sh ;;
  stand-in-slow) (sleep 4; sh /prifly/submit.sh) & ;;
  stand-in-silent) ;;
  stand-in-exit) printf '\033[5n\033[6n\033[c\033[>c\033[>q'; exit 1 ;;
  *) echo "stand-in: unknown model $2"; exit 2 ;;
esac
while IFS= read -r line; do echo "$line" >>"$PRIFLY_WORKSPACE/typed"; done
exec sleep infinity
