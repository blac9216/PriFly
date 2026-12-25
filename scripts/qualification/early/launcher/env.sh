# shellcheck shell=bash disable=SC2034  # every name here is read by the scripts that source it
# Settings shared by launcher.sh and host.sh (#221). Sourced, never run. Each pin here moves with P2/P3 in
# docs/reference/deployment-parameters.md and with the npm/*/package-lock.json files.
HERDR_VERSION=0.9.5   # P2; protocol 22
HERDR_PROTOCOL=22
# SHA-256 of herdr-linux-x86_64 at v0.9.5: the value herdr.dev/latest.json publishes for that release.
HERDR_SHA256=14d9e8bc8b4a9e0118d77c32266f76d461f09b40342eb23752960bd89f59929d
# The attempt image's base, by digest (the node:22-bookworm-slim index on 2026-12-11).
ATTEMPT_BASE=node:22-bookworm-slim@sha256:bb1bfa8eeb0ecbb463fc52f1b689d147b73f53cc57ab6cf0d22eb27504e27070
ATTEMPT_IMAGE=prifly-q12-attempt   # tagged :codex-cli and :claude-code on the outer engine
WRITER_IMAGE=prifly-q12-writer:base   # ATTEMPT_BASE, loaded into Worker Docker for the docker writer
# P9a's limits (#441), defined here once: for the attempt (launcher.sh) and for the container that measures them
# (measure.sh). --memory-swap equal to --memory gives no swap. ATTEMPT_EFFECTIVE is what cgroup.sh must read back.
ATTEMPT_LIMITS=(--cpus 2 --memory 4g --memory-swap 4g --pids-limit 256)
ATTEMPT_EFFECTIVE='{"cpus":2,"memory":4294967296,"swap":0,"pids":256}'
WORKSPACE_BYTES=$((8 * 1024 ** 3))   # the size of the file system every attempt workspace is on
# The shared Docker pool's limits, which the one Worker Docker writer gets. P9a sets no PID limit for the pool.
WRITER_LIMITS=(--cpus 2 --memory 4g --memory-swap 4g)
WRITER_EFFECTIVE='{"cpus":2,"memory":4294967296,"swap":0}'
# The launcher's own state, outside MF_WORKSPACE_ROOT so no attempt workspace holds it: the HerdR binary,
# the private HerdR server's home, and one directory per run (credential copy, result directory).
LAUNCHER_HOME="${PRIFLY_LAUNCHER_HOME:-$HOME/prifly/launcher}"
HERDR_BIN="${PRIFLY_HERDR_BIN:-$LAUNCHER_HOME/bin/herdr}"
# Worker Docker: a second dockerd with its own socket, data root, exec root and containerd namespace.
WORKER_SOCKET="${PRIFLY_WORKER_SOCKET:-/run/prifly-worker/docker.sock}"
