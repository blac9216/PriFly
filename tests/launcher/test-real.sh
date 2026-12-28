#!/usr/bin/env bash
# Runs internal/launcher against a real container engine (ENGINE names its socket), with an image that holds only
# standin/. It makes and removes its own containers and image, and touches no others. It needs no network.
# Exit: 0 only if every case ran and passed. A missing engine fails; nothing is skipped.
set -euo pipefail
cd "$(dirname "$0")/../.."
export ENGINE="${ENGINE:-/var/run/docker.sock}" RUN="$$" IMAGE
work="$(mktemp -d)"
trap 'rm -rf "$work"
  docker --host "unix://$ENGINE" ps -aq --filter "name=prifly-test-$RUN-" | xargs -r docker --host "unix://$ENGINE" rm --force >/dev/null
  [ -z "${IMAGE:-}" ] || docker --host "unix://$ENGINE" image rm "$IMAGE" >/dev/null' EXIT
CGO_ENABLED=0 go build -o "$work/standin" ./tests/launcher/standin
IMAGE="$(tar -C "$work" -c standin | docker --host "unix://$ENGINE" import - "prifly-test-$RUN:standin")"
docker --host "unix://$ENGINE" version --format 'engine {{.Server.Version}}, API {{.Server.APIVersion}}'
docker --host "unix://$ENGINE" info --format 'cgroup v{{.CgroupVersion}} ({{.CgroupDriver}}), {{.OperatingSystem}}, kernel {{.KernelVersion}}'
go test -count=1 -tags engine -v ./tests/launcher | tee "$work/log"
for t in TestRealCreateAndList TestRealMisspelledSetting TestRealSettingsHold TestRealInputStaysOut TestRealStart; do
  grep -q "^--- PASS: $t " "$work/log" || { echo "$t did not pass" >&2; exit 1; }
done
