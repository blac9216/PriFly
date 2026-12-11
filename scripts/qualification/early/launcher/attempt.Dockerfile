# The Q12 attempt image for one harness (#221): the pinned Node base, the harness installed from its
# lockfile with npm ci (npm checks every package's integrity against the lockfile), and two scripts.
# Built by host.sh on the outer engine, once per harness, with --build-arg HARNESS=codex-cli|claude-code
# and the build context set to this directory. The image carries no credential: launcher.sh bind-mounts the
# attempt's own credential file read-only at /prifly/cred when it creates the container.
# BASE is env.sh's ATTEMPT_BASE, passed by host.sh.
ARG BASE
FROM ${BASE}
ARG HARNESS
COPY npm/${HARNESS}/package.json npm/${HARNESS}/package-lock.json /opt/harness/
RUN cd /opt/harness && npm ci --no-audit --no-fund && npm cache clean --force
ENV PATH=/opt/harness/node_modules/.bin:$PATH DISABLE_AUTOUPDATER=1
COPY entrypoint.sh submit.sh /prifly/
LABEL prifly.q12.harness=${HARNESS}
