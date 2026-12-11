#!/usr/bin/env bash
# Chooses what the probe reaper (probe-reaper.yml) removes; it only reads two files and prints, and the
# workflow acts on its output. Every probe host carries the tag prifly-probe-run (the run id) and
# prifly-max-hours (the run's hours); every ingress rule the run job adds to the probe security group carries
# prifly-probe-run and prifly-expires (epoch seconds).
# Usage: reap.sh --instances FILE --rules FILE --now EPOCH
#   --instances: aws ec2 describe-instances output (Reservations[].Instances[]), filtered to the tag key
#   --rules: aws ec2 describe-security-group-rules output (SecurityGroupRules[]) for the probe group
# Output: "instance ID" for each tagged instance not yet shutting-down or terminated whose LaunchTime plus
# prifly-max-hours hours is at or before now, or whose prifly-max-hours is missing or not a whole number
# from 1 to 24; then "rule ID" for each ingress rule whose prifly-expires is at or before now, missing, or
# not a whole number. Egress rules are never listed. Exit: 0; 2 usage or unreadable input.
set -euo pipefail
[[ $# -eq 6 && "$1 $3 $5" == "--instances --rules --now" && "$6" =~ ^[1-9][0-9]{8,10}$ ]] ||
  { echo "usage: reap.sh --instances FILE --rules FILE --now EPOCH" >&2; exit 2; }
jq -r --argjson now "$6" '
  def tag($k): [(.Tags // [])[] | select(.Key == $k) | .Value][0];
  def launched: .LaunchTime | sub("\\.[0-9]+"; "") | sub("\\+00:00$"; "Z") | fromdateiso8601;
  .Reservations[].Instances[]
  | select(.State.Name | IN("shutting-down", "terminated") | not)
  | select(tag("prifly-probe-run") != null)
  | (tag("prifly-max-hours") // "") as $h
  | select(($h | test("^([1-9]|1[0-9]|2[0-4])$") | not) or (launched + ($h | tonumber) * 3600 <= $now))
  | "instance \(.InstanceId)"' "$2"
jq -r --argjson now "$6" '
  def tag($k): [(.Tags // [])[] | select(.Key == $k) | .Value][0];
  .SecurityGroupRules[] | select(.IsEgress == false)
  | (tag("prifly-expires") // "") as $e
  | select(($e | test("^[1-9][0-9]{8,10}$") | not) or (($e | tonumber) <= $now))
  | "rule \(.SecurityGroupRuleId)"' "$4"
