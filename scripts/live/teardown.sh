#!/usr/bin/env bash
# live-probe.yml's teardown job, and the action half of probe-reaper.yml. It runs in the probe-reaper
# environment, which has no required reviewer, with the delete-only probe-reaper role assumed through OIDC.
# Usage:
#   teardown.sh --run RUN_ID
#       terminates every instance whose prifly-probe tag is RUN_ID:HOURS, revokes the probe group's ingress
#       rules described prifly-run-RUN_ID-expires-EPOCH, waits for the instances to terminate, and fails
#       unless none of them is left in any other state
#   teardown.sh --reap [--dry-run]
#       lists the probe hosts and ingress rules reap.sh selects (aged or unreadable tags), and removes them
#       unless --dry-run
# Environment: AWS_REGION, AWS_ROLE_ARN (the probe-reaper role), PROBE_SECURITY_GROUP, GITHUB_RUN_ID.
# Prints counts and the ids it acts on, which name AWS resources and hold no secret. Exit: 0; 1 a tagged
# instance is still not terminated, or an AWS call failed.
set -euo pipefail
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
MODE="" RUN="" DRY=0
case "${1:-}" in
  --run) [[ $# -eq 2 && "$2" =~ ^[1-9][0-9]*$ ]] && MODE=run RUN="$2" ;;
  --reap) if [[ $# -eq 1 ]]; then MODE=reap; elif [[ $# -eq 2 && "$2" == --dry-run ]]; then MODE=reap DRY=1; fi ;;
esac
[[ -n "$MODE" ]] || { echo "usage: teardown.sh --run RUN_ID | --reap [--dry-run]" >&2; exit 2; }
for v in AWS_REGION AWS_ROLE_ARN PROBE_SECURITY_GROUP; do [[ -n "${!v:-}" ]] || { echo "teardown: $v is not set"; exit 1; }; done
work="$(mktemp -d)"; trap 'rm -rf -- "$work"' EXIT
export AWS_WEB_IDENTITY_TOKEN_FILE="$work/oidc-token" AWS_ROLE_SESSION_NAME="prifly-probe-reaper-$GITHUB_RUN_ID" AWS_DEFAULT_REGION="$AWS_REGION"
bash "$HERE/oidc.sh" --token-file "$AWS_WEB_IDENTITY_TOKEN_FILE"
live='Name=instance-state-name,Values=pending,running,stopping,stopped'

if [[ "$MODE" == run ]]; then
  mapfile -t ids < <(aws ec2 describe-instances --filters "Name=tag:prifly-probe,Values=$RUN:*" "$live" \
    --query 'Reservations[].Instances[].InstanceId' --output text | tr '\t' '\n' | grep . || true)
  aws ec2 describe-security-group-rules --filters "Name=group-id,Values=$PROBE_SECURITY_GROUP" --output json >"$work/rules.json"
  mapfile -t rules < <(jq -r --arg p "prifly-run-$RUN-expires-" '.SecurityGroupRules[]
    | select(.IsEgress == false and ((.Description // "") | startswith($p))) | .SecurityGroupRuleId' "$work/rules.json")
else
  aws ec2 describe-instances --filters Name=tag-key,Values=prifly-probe "$live" --output json >"$work/instances.json"
  aws ec2 describe-security-group-rules --filters "Name=group-id,Values=$PROBE_SECURITY_GROUP" --output json >"$work/rules.json"
  bash "$HERE/reap.sh" --instances "$work/instances.json" --rules "$work/rules.json" --now "$(date +%s)" >"$work/reap"
  mapfile -t ids < <(sed -n 's/^instance //p' "$work/reap")
  mapfile -t rules < <(sed -n 's/^rule //p' "$work/reap")
fi
echo "instances: ${#ids[@]}${ids[*]:+ (${ids[*]})}"
echo "ingress rules: ${#rules[@]}${rules[*]:+ (${rules[*]})}"
((DRY)) && { echo "dry run: nothing removed"; exit 0; }
((${#ids[@]} == 0)) || aws ec2 terminate-instances --instance-ids "${ids[@]}" >/dev/null
((${#rules[@]} == 0)) || aws ec2 revoke-security-group-ingress --group-id "$PROBE_SECURITY_GROUP" --security-group-rule-ids "${rules[@]}" >/dev/null
if ((${#ids[@]})); then
  bash "$HERE/oidc.sh" --token-file "$AWS_WEB_IDENTITY_TOKEN_FILE"
  aws ec2 wait instance-terminated --instance-ids "${ids[@]}" || true
fi
if [[ "$MODE" == run ]]; then
  bash "$HERE/oidc.sh" --token-file "$AWS_WEB_IDENTITY_TOKEN_FILE"
  left="$(aws ec2 describe-instances --filters "Name=tag:prifly-probe,Values=$RUN:*" \
    'Name=instance-state-name,Values=pending,running,shutting-down,stopping,stopped' \
    --query 'length(Reservations[].Instances[])' --output text)"
  [[ "$left" == 0 ]] || { echo "teardown: $left instance(s) tagged with run $RUN are not terminated"; exit 1; }
  echo "teardown: no instance tagged with run $RUN remains"
fi
