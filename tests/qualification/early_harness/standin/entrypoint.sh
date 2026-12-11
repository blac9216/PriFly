#!/bin/sh
# Stand-in for the attempt's harness (test-launcher.sh). Same argv as the real entrypoint: HARNESS MODEL
# EFFORT. MODEL picks the behaviour: stand-in submits the typed result through the real /prifly/submit.sh
# after 0.5s; stand-in-silent never submits; stand-in-echo also prints its credential file and environment
# names to the pane, which the token checks must then find. Either way it prints the launcher's start
# marker first and then waits on its terminal like an interactive harness.
set -eu
[ $# -eq 3 ] || exit 2
echo "PRIFLY-ATTEMPT $PRIFLY_RUN $1 START"
echo "stand-in for $1, model $2, effort $3"
case $2 in
  stand-in) sleep 0.5; sh /prifly/submit.sh ;;
  stand-in-silent) ;;
  stand-in-echo) cat /prifly/cred; echo; sh /prifly/submit.sh ;;
  *) echo "stand-in: unknown model $2"; exit 2 ;;
esac
exec cat
