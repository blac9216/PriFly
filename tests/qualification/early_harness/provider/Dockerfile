# A real Q12 attempt image pointed at the stand-in provider, for test-launcher.sh (#445): FROM_IMAGE is the image
# host.sh built, with its harness, entrypoint and submit.sh unchanged. The attempt shares the network of the
# provider's container (provider.js), which has a loopback interface and nothing else. What is added: the
# address each harness calls, and ca.crt, the authority of the provider's certificate, at the end of the
# image's own CA bundle, the only place Codex can find it. An image without a bundle is not given one, so
# Codex fails there as it would on the probe host. A run on this image is never a Q12 PASS.
ARG FROM_IMAGE
FROM ${FROM_IMAGE}
COPY ca.crt /tmp/ca.crt
RUN f=/etc/ssl/certs/ca-certificates.crt; if [ -s "$f" ]; then cat /tmp/ca.crt >>"$f"; fi; rm /tmp/ca.crt
RUN mkdir -p /etc/codex && echo 'chatgpt_base_url = "https://127.0.0.1:9443/backend-api/"' >/etc/codex/config.toml
ENV CODEX_REFRESH_TOKEN_URL_OVERRIDE=https://127.0.0.1:9443/oauth/token ANTHROPIC_BASE_URL=http://127.0.0.1:9000
