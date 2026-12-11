# A stand-in Q12 attempt image for test-launcher.sh: the real attempt image (FROM_IMAGE, built by host.sh)
# with its entrypoint replaced, so the launcher, HerdR, both engines and the real submit.sh run while no
# harness starts and no provider or credential is used. test-launcher.sh tags it over the real image with
# the same version label; a run on it is never a Q12 PASS.
ARG FROM_IMAGE
FROM ${FROM_IMAGE}
COPY entrypoint.sh /prifly/entrypoint.sh
