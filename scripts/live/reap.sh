#!/usr/bin/env bash
# Chooses what the probe reaper (probe-reaper.yml) removes; it only reads two files and prints, and the
# workflow acts on its output. Every probe host carries one tag, prifly-probe = RUN_ID:HOURS (the roles'
# policies condition launch and termination on that key). The run job cannot tag a security-group rule (the
# policy allows CreateTags only at RunInstances), so each ingress rule it adds carries the description
# prifly-run-RUN_ID-expires-EPOCH instead.
# Usage: reap.sh --instances FILE --rules FILE --now EPOCH
#   --instances: aws ec2 describe-instances output (Reservations[].Instances[]), filtered to the tag key
#   --rules: aws ec2 describe-security-group-rules output (SecurityGroupRules[]) for the probe group
# Output: "instance ID" for each tagged instance not yet shutting-down or terminated whose LaunchTime plus
# HOURS hours is at or before now, or whose tag value is not RUN_ID:HOURS with HOURS a whole number from 1
# to 24; then "rule ID" for each ingress rule whose description's EPOCH is at or before now, or whose
# description is not of that form (the probe group holds no other ingress). Egress rules are never listed.
# Exit: 0; 2 usage or unreadable input.
set -euo pipefail
[[ $# -eq 6 && "$1 $3 $5" == "--instances --rules --now" && "$6" =~ ^[1-9][0-9]{8,10}$ ]] ||
  { echo "usage: reap.sh --instances FILE --rules FILE --now EPOCH" >&2; exit 2; }
jq -r --argjson now "$6" '
  def tag($k): [(.Tags // [])[] | select(.Key == $k) | .Value][0];
  def launched: .LaunchTime | sub("\\.[0-9]+"; "") | sub("\\+00:00$"; "Z") | fromdateiso8601;
  .Reservations[].Instances[]
  | select(.State.Name | IN("shutting-down", "terminated") | not)
  | tag("prifly-probe") as $t | select($t != null)
  | ($t | capture("^[1-9][0-9]*:(?<h>[1-9]|1[0-9]|2[0-4])$").h // "") as $h
  | select($h == "" or (launched + ($h | tonumber) * 3600 <= $now))
  | "instance \(.InstanceId)"' "$2"
jq -r --argjson now "$6" '
  .SecurityGroupRules[] | select(.IsEgress == false)
  | ((.Description // "") | capture("^prifly-run-[1-9][0-9]*-expires-(?<e>[1-9][0-9]{8,10})$").e // "") as $e
  | select($e == "" or (($e | tonumber) <= $now))
  | "rule \(.SecurityGroupRuleId)"' "$4"
