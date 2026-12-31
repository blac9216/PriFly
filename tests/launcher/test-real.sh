#!/usr/bin/env bash
# Runs internal/launcher against a real container engine (ENGINE names its socket), with an image that holds only
# standin/. It makes and removes its own containers and image, and touches no others. The herdr image's build needs the network.
# Exit: 0 only if every case ran and passed. A missing engine fails; nothing is skipped.
set -euo pipefail
cd "$(dirname "$0")/../.."
export ENGINE="${ENGINE:-/var/run/docker.sock}" RUN="$$" IMAGE
work="$(mktemp -d)"
sudo=; [ "$(id -u)" = 0 ] || sudo="sudo -n"
# The stack: the test is the controller, user 10003. The launcher is 10002. They exist only as numbers. sudo passes
# no variable on, so the test's are named below.
# PriFly's folder can't be below /tmp: the launcher would refuse every attempt.
PRIFLY_HOME="$($sudo mktemp -d /srv/prifly-test-XXXXXX)"
export PRIFLY_COMMIT=test PRIFLY_HOME LAUNCHER_BUILD="$work/build" ATTEMPT_FIRST=64100 ATTEMPT_LAST=64109 ENGINE_GROUP
stack() { docker --host "unix://$ENGINE" compose --project-name "prifly-test-$RUN" --file deploy/runtime/compose.yaml "$@"; }
trap 'stack down --volumes --rmi local >/dev/null 2>&1 || true
  $sudo rm -rf "$work" "$PRIFLY_HOME"
  docker --host "unix://$ENGINE" ps -aq --filter "name=prifly-test-$RUN-" | xargs -r docker --host "unix://$ENGINE" rm --force >/dev/null
  [ -z "${IMAGE:-}" ] || docker --host "unix://$ENGINE" image rm "$IMAGE" >/dev/null' EXIT
CGO_ENABLED=0 go build -o "$work/standin" ./tests/launcher/standin
IMAGE="$(tar -C "$work" -c standin | docker --host "unix://$ENGINE" import - "prifly-test-$RUN:standin")"
docker --host "unix://$ENGINE" version --format 'engine {{.Server.Version}}, API {{.Server.APIVersion}}'
docker --host "unix://$ENGINE" info --format 'cgroup v{{.CgroupVersion}} ({{.CgroupDriver}}), {{.OperatingSystem}}, kernel {{.KernelVersion}}'
ENGINE_GROUP="$(stat -c %g "$ENGINE")"
export DOCKER_ROOT; DOCKER_ROOT="$(docker --host "unix://$ENGINE" info --format '{{.DockerRootDir}}')"
chmod 755 "$work"; mkdir -p "$LAUNCHER_BUILD"
$sudo mkdir -p "$PRIFLY_HOME"/{launcher,permits,given,work/i1/{tree,cache}}
$sudo chown -R 10003 "$PRIFLY_HOME"; $sudo chown 10002 "$PRIFLY_HOME"/{launcher,permits}; $sudo chmod 700 "$PRIFLY_HOME/permits"
$sudo chown 64100 "$PRIFLY_HOME"/work/i1/{tree,cache}
CGO_ENABLED=0 go build -o "$LAUNCHER_BUILD/prifly-launcher" ./cmd/prifly-launcher
install -d -m 0700 "$LAUNCHER_BUILD/serve"
install -t "$LAUNCHER_BUILD/serve" "$LAUNCHER_BUILD/prifly-launcher"
$sudo setcap cap_dac_read_search+ep "$LAUNCHER_BUILD/serve/prifly-launcher"
tar -C "$LAUNCHER_BUILD/serve" --xattrs --xattrs-include=security.capability -cf "$LAUNCHER_BUILD/serve.tar" prifly-launcher
rm -r "$LAUNCHER_BUILD/serve"
stack up --detach --build --quiet-build
go test -c -tags engine -o "$work/launcher.test" ./tests/launcher
"$work/launcher.test" -test.timeout 5m -test.v -test.skip Stack | tee "$work/log"
$sudo setpriv --reuid 10003 --regid 64203 --groups "$ENGINE_GROUP" env "PATH=$PATH" HOME=/tmp \
  "ENGINE=$ENGINE" "RUN=$RUN" "IMAGE=$IMAGE" "PRIFLY_HOME=$PRIFLY_HOME" "ENGINE_GROUP=$ENGINE_GROUP" \
  "$work/launcher.test" -test.timeout 5m -test.v -test.run Stack | tee --append "$work/log"
for t in TestRealCreateAndList TestRealMisspelledSetting TestRealSettingsHold TestRealNoWayToTheDoor TestRealInputStaysOut TestRealStart TestRealDigest \
  TestStackRefusesOthers TestStackLauncherGoesAway TestStackSettings TestStackFolders; do
  grep -q "^--- PASS: $t " "$work/log" || { echo "$t did not pass" >&2; exit 1; }
done
