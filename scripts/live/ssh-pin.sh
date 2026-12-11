#!/usr/bin/env bash
# The paid run's SSH trust (#395): the runner mints the host's key, so the first connection already knows it.
#   ssh-pin.sh keys --work DIR --run RUN --hours H
#     Mints two per-run ed25519 keys under DIR: ssh-key (the runner's client key) and host-key (the host's
#     key). Writes DIR/user-data.sh, the instance's user-data, and DIR/ssh-config, the only configuration
#     every ssh call of run-live.sh reads (ssh -F, so no user or system ssh_config applies).
#   ssh-pin.sh pin --work DIR --ip IP
#     Writes DIR/known_hosts as the one line "IP ssh-ed25519 KEY" for host-key.pub, once the address is known.
# The user-data is a shell script, which cloud-init runs after its ssh module has written the image's own
# host keys, so it replaces the ed25519 key and runs systemctl try-reload-or-restart ssh.service, which
# reloads a running ssh and leaves a stopped one to read the new key when it starts. Until then the host
# answers with the image's key and the connection fails; run-live.sh retries. That this takes on the pinned
# image is a live check (#387's verification list), not measured here. The client accepts only an
# ssh-ed25519 host key, checks strictly, and reads only DIR/known_hosts; with that file named, ssh adds no key
# to it (UpdateHostKeys defaults to no). The private host key is readable on the host through IMDS and by any
# account principal allowed ec2:DescribeInstanceAttribute; it protects one run, whose host already holds that
# run's secrets. Exit: 0; 2 on usage, a malformed address, or a host-key.pub that is not ed25519; any other
# non-zero if ssh-keygen fails or a file cannot be read or written.
set -euo pipefail
usage() { echo "usage: ssh-pin.sh keys --work DIR --run RUN --hours H | pin --work DIR --ip IP" >&2; exit 2; }
case "${1:-}" in
  keys)
    [[ $# -eq 7 && "$2 $4 $6" == "--work --run --hours" && "$7" =~ ^[1-9][0-9]*$ ]] || usage
    W="$3" RUN="$5" HOURS="$7"
    ssh-keygen -q -t ed25519 -N '' -C "prifly-run-$RUN" -f "$W/ssh-key"
    ssh-keygen -q -t ed25519 -N '' -C "prifly-host-$RUN" -f "$W/host-key"
    {
      echo '#!/bin/bash'
      echo "shutdown -h +$((HOURS * 60))"
      echo 'install -d -m 700 -o ubuntu -g ubuntu /home/ubuntu/.ssh'
      echo "echo '$(cat "$W/ssh-key.pub")' >>/home/ubuntu/.ssh/authorized_keys"
      echo 'chown ubuntu:ubuntu /home/ubuntu/.ssh/authorized_keys && chmod 600 /home/ubuntu/.ssh/authorized_keys'
      echo "install -m 600 -o root -g root /dev/null /etc/ssh/ssh_host_ed25519_key"
      echo "cat >/etc/ssh/ssh_host_ed25519_key <<'PRIFLY_HOST_KEY'"
      cat "$W/host-key"
      echo 'PRIFLY_HOST_KEY'
      echo "echo '$(cat "$W/host-key.pub")' >/etc/ssh/ssh_host_ed25519_key.pub"
      echo 'chmod 644 /etc/ssh/ssh_host_ed25519_key.pub'
      echo 'systemctl try-reload-or-restart ssh.service'
    } >"$W/user-data.sh"
    {
      echo 'Host *'
      echo "  IdentityFile \"$W/ssh-key\""
      echo '  IdentitiesOnly yes'
      echo '  BatchMode yes'
      echo '  StrictHostKeyChecking yes'
      echo "  UserKnownHostsFile \"$W/known_hosts\""
      echo '  GlobalKnownHostsFile /dev/null'
      echo '  HostKeyAlgorithms ssh-ed25519'
      echo '  ConnectTimeout 10'
      echo '  ServerAliveInterval 30'
    } >"$W/ssh-config"
    ;;
  pin)
    [[ $# -eq 5 && "$2 $4" == "--work --ip" ]] || usage
    W="$3" IP="$5"
    [[ "$IP" =~ ^(25[0-5]|2[0-4][0-9]|1[0-9][0-9]|[1-9]?[0-9])(\.(25[0-5]|2[0-4][0-9]|1[0-9][0-9]|[1-9]?[0-9])){3}$ ]] ||
      { echo "ssh-pin.sh: '$IP' is not an IPv4 address" >&2; exit 2; }
    read -r type key _ <"$W/host-key.pub"
    [[ "$type" == ssh-ed25519 && -n "$key" ]] || { echo "ssh-pin.sh: host-key.pub is not an ed25519 key" >&2; exit 2; }
    echo "$IP $type $key" >"$W/known_hosts"
    ;;
  *) usage ;;
esac
