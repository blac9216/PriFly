# The image of the stack's herdr service: prifly-herdr and the pinned HerdR program. Built from the repository's root.
FROM golang:1.27.5-bookworm@sha256:d545147393d9f53226bb60624f0f53a6173493c9d3eb456ec800e15b9152036e AS build
WORKDIR /src
COPY go.mod go.sum ./
COPY cmd/prifly-herdr cmd/prifly-herdr
COPY internal/buildinfo internal/buildinfo
COPY internal/herdr internal/herdr
COPY internal/launcher internal/launcher
# The controller launches nothing unless both services are of its own commit.
ARG COMMIT
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-X github.com/blac9216/PriFly/internal/buildinfo.Commit=${COMMIT:?}" -o /prifly-herdr ./cmd/prifly-herdr

FROM debian:bookworm-slim@sha256:8fc23199a66929a35c183c2592c022cd5a99f07fd512fc0e1b9cee4b7329fe2c
COPY --from=build /prifly-herdr /usr/local/bin/prifly-herdr
# What each pane runs: the program that the launcher's own image holds.
COPY --from=program prifly-launcher /usr/local/bin/prifly-launcher
# prifly-herdr checks this program's SHA-256 before each start.
ADD --chmod=755 https://github.com/herdrdev/herdr/releases/download/v0.9.5/herdr-linux-x86_64 /usr/local/bin/herdr
# The folder that holds prifly-herdr's own socket. A new volume takes its owner and mode.
RUN install -d -o 10001 -g 10001 -m 750 /run/prifly-herdr
ENTRYPOINT ["/usr/local/bin/prifly-herdr", "-herdr=/usr/local/bin/herdr", "-private=/var/lib/prifly-herdr", "-socket=/run/prifly-herdr/s", \
  "-launcher-program=/usr/local/bin/prifly-launcher", "-launcher-socket=/run/launcher/s"]
