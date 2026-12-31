# The image that an attempt's container runs: one harness, the lookup tools and prifly-worker, for one of the two harnesses. Built
# from the repository's root with --build-arg HARNESS=claude-code|codex-cli. Everything in it is pinned by a digest or a lockfile,
# and it holds no sign-in. Which versions a Worker may use is said in internal/codeintel/profile.json; another gives no answers.
FROM golang:1.27.5-bookworm@sha256:d545147393d9f53226bb60624f0f53a6173493c9d3eb456ec800e15b9152036e AS build
RUN CGO_ENABLED=0 GOBIN=/out go install golang.org/x/tools/gopls@v0.25.0
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/prifly-worker cmd/prifly-worker
COPY internal internal
COPY schemas schemas
RUN CGO_ENABLED=0 go build -trimpath -o /out/prifly-worker ./cmd/prifly-worker

FROM python:3.13-slim-bookworm@sha256:e7eb637a371cde6969075753238611dfda78dc9eeea4b5790708ebf4f1addee7 AS serena
COPY deploy/worker/serena.txt /
# With a fixed time, compiled files name their source by its bytes and not by the minute of the build.
RUN SOURCE_DATE_EPOCH=0 pip install --no-cache-dir --no-deps --only-binary :all: --require-hashes -r /serena.txt
# One package has no built file, and building it would fetch more that nobody pinned. It is Python only, so it is unpacked.
ADD --checksum=sha256:ccb3751f529c047e2d8a58440d86b205303cf0fe8146f784d1cbcd94f0a28010 https://files.pythonhosted.org/packages/f2/cf/77d3e19b7fabd03895caca7857ef51e4c409e0ca6b37ee6e9f7daa50b642/proxy_tools-0.1.0.tar.gz /p.tgz
RUN tar -xzf /p.tgz -C /usr/local/lib/python3.13/site-packages --strip-components=1 proxy_tools-0.1.0/proxy_tools

FROM node:22-bookworm-slim@sha256:bb1bfa8eeb0ecbb463fc52f1b689d147b73f53cc57ab6cf0d22eb27504e27070 AS harness
ARG HARNESS
COPY scripts/qualification/early/launcher/npm/${HARNESS}/package.json scripts/qualification/early/launcher/npm/${HARNESS}/package-lock.json /opt/harness/
RUN cd /opt/harness && npm ci --no-audit --no-fund

# Go's own image has Git, a C compiler and the root certificates.
FROM golang:1.27.5-bookworm@sha256:d545147393d9f53226bb60624f0f53a6173493c9d3eb456ec800e15b9152036e
ARG HARNESS
COPY --from=serena /usr/local /usr/local
COPY --from=harness /usr/local/bin/node /usr/local/bin/node
COPY --from=harness /opt/harness /opt/harness
COPY --from=build /out/ /usr/local/bin/
COPY deploy/worker/codex.toml /etc/codex/requirements.toml
# gopls leaves a program behind that writes into its HOME a little longer. /dev/shm is no part of the image.
RUN export HOME=/dev/shm && ldconfig && python3 -c 'import serena.agent' && serena --version && gopls version && git version && ls /opt/harness/node_modules/.bin \
  && rm -rf /var/cache/ldconfig # written anew, with the time, each time
ENV PATH=/opt/harness/node_modules/.bin:/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin GOTOOLCHAIN=local
LABEL prifly.harness=${HARNESS}
