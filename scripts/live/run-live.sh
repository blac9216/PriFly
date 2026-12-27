#!/usr/bin/env bash
# The paid part of live-probe.yml's run job, probe q12 or q13, on the GitHub runner after the owner approved
# the live-probe environment. Order: refuse unless the probe's launcher (#221) or probe (#229) is in this tree;
# for q12, refuse a Codex sign-in that expires before the run would end (codex-signin.sh);
# mint the two R2 key sets; read and check the run's ledger; assume the live-probe role through OIDC; create
# the tagged host (a dry run first) that terminates itself at the run's hours; open port 22 to this runner's
# own address only (the rule's description carries the run and its expiry); connect with the host key this
# run minted and installed through user-data (ssh-pin.sh); send the tree and references; have host-run.sh set the
# host up; pre-charge the ledger; send the credentials; have host-run.sh run the harness or probe; copy its results
# back; settle the ledger, and for q13 read the stored one back (#527). Teardown is a separate job in the probe-reaper environment.
# The host's setup runs with no credential on the host and before the charge (#437, #439), so a setup failure leaves
# q13's P12a envelope and q12's harness time uncharged. What a pre-charge gives back is decided by the settle alone:
# q13's only if publication.sh exits with a verdict (P12b: no early credit), q12's only if harness.sh's exit was seen.
# The verdicts are 0 (every run meets the limits), 1 (the trace is rejected, or a limits record does not hold) and 3 (a
# limit is missed, #448); 2 is not one, since the evaluator could not read the trace or crashed.
# Before any q13 host exists, the run also charges the ledger's requests so far and one more, then sends that one: a
# list under the run's own prefix, signed with the host's key set, so a key R2 refuses ends the run there.
# Usage: run-live.sh --probe q12|q13 --hours H --issue N --work DIR --out DIR
# Environment: from live-probe.yml (pinned settings, the live-probe environment's variables and secrets).
# Only the step names, exits, refusals and whether the settled q13 ledger reads back equal (DIR/stored has what was read; it
# never changes the exit) reach stdout (the job log), and on a non-zero exit a last line that names the
# step it came from; every command's output goes to DIR/run-live.out, which is bundled and encrypted.
# Exit: host-run.sh's exit; 20 refused before any host existed; any other non-zero exit once a host may exist
# (teardown removes it).
set -euo pipefail
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$HERE/../.." && pwd)"
[[ $# -eq 10 && "$1 $3 $5 $7 $9" == "--probe --hours --issue --work --out" ]] ||
  { echo "usage: run-live.sh --probe q12|q13 --hours H --issue N --work DIR --out DIR" >&2; exit 2; }
PROBE="$2" HOURS="$4" ISSUE="$6" WORK="$8" OUT="${10}" RUN="$GITHUB_RUN_ID"
refuse() { echo "REFUSED: $*" >&3; echo "REFUSED: $*"; exit 20; }
mkdir -p "$WORK" "$OUT" "$WORK/store"; chmod 700 "$WORK"
exec 3>&1 >"$OUT/run-live.out" 2>&1
STEP="checks before the first step"
step() { STEP="$1"; echo "$1" >&3; echo "== $1"; }
trap 'rc=$?; ((rc == 0)) || echo "ended at step: $STEP (exit $rc)" >&3' EXIT

case "$PROBE" in
  q12) EXE="${LIVE_LAUNCHER:-}" what="launcher (#221)" ;;
  q13) EXE="${LIVE_PROBE:-}" what="probe (#229)" ;;
  *) refuse "run-live.sh runs q12 or q13 only" ;;
esac
[[ -n "$EXE" && -x "$ROOT/$EXE" ]] || refuse "no $what is pinned in live-probe.yml, so no host is created"
[[ "$HOURS" =~ ^[1-4]$ && "$ISSUE" =~ ^[1-9][0-9]*$ ]] || refuse "hours and issue"
# A spend needs a budget pass of this attempt: "Re-run failed jobs" keeps an earlier attempt's budget result.
[[ -n "${BUDGET_ATTEMPT:-}" && "$BUDGET_ATTEMPT" == "${GITHUB_RUN_ATTEMPT:-}" ]] ||
  refuse "budget admitted attempt '${BUDGET_ATTEMPT:-}', not this attempt ${GITHUB_RUN_ATTEMPT:-}; re-run all jobs"
for v in AWS_REGION AWS_ROLE_ARN PROBE_AMI_PARAMETER PROBE_SECURITY_GROUP INSTANCE_TYPE STEP_DEADLINE_MS; do
  [[ -n "${!v:-}" ]] || refuse "$v is not set"
done
A=$((4 * STEP_DEADLINE_MS / 1000 + 2))
store="$WORK/store" keys="$WORK/job-keys.env" hostkeys="$WORK/host-keys.env"

if [[ "$PROBE" == q12 ]]; then
  step "check the Codex sign-in's expiry"
  bash "$HERE/codex-signin.sh" --hours "$HOURS" >&3
fi

step "mint R2 keys (host prefix, ledger prefix)"
bash "$HERE/r2-mint.sh" --scope job --issue "$ISSUE" --run "$RUN" --hours "$HOURS" --out "$keys" >&3
bash "$HERE/r2-mint.sh" --scope host --issue "$ISSUE" --run "$RUN" --hours "$HOURS" --out "$hostkeys" >&3

step "read and check the ledger"
if [[ "$PROBE" == q12 ]]; then
  bash "$HERE/r2-ledger.sh" get harness.json --store "$store" --keys "$keys"
  bash "$HERE/ledger.sh" check-harness --store "$store" --allowance-s "$A" || refuse "harness-time ledger"
else
  bash "$HERE/r2-ledger.sh" get p12a.json --store "$store" --keys "$keys"
  # Charged and put before the list is sent: the get above, this put and the list. .requests then starts again, for the
  # settle to add the pre-charge's put and its own.
  bash "$HERE/ledger.sh" add-requests --store "$store" --requests $(($(cat "$store/.requests") + 2)) || refuse "P12a ledger"
  bash "$HERE/ledger.sh" check-p12a --store "$store" --procedure "$ROOT/scripts/qualification/early/publication.json" || refuse "P12a ledger"
  bash "$HERE/r2-ledger.sh" put p12a.json --store "$store" --keys "$keys"
  step "check the host's R2 key (one list request)"
  bash "$HERE/r2-ledger.sh" list host-prefix --store "$store" --keys "$hostkeys" || refuse "R2 did not answer the host key's list"
  rm "$store/.requests"
fi

step "assume the live-probe role (OIDC)"
export AWS_WEB_IDENTITY_TOKEN_FILE="$WORK/oidc-token" AWS_ROLE_SESSION_NAME="prifly-live-probe-$RUN" AWS_DEFAULT_REGION="$AWS_REGION"
bash "$HERE/oidc.sh" --token-file "$AWS_WEB_IDENTITY_TOKEN_FILE" >&3
aws sts get-caller-identity --query Arn --output text

step "create the host"
# The client key, the host's own key, the user-data that installs both, and the ssh configuration (#395).
bash "$HERE/ssh-pin.sh" keys --work "$WORK" --run "$RUN" --hours "$HOURS"
ami="$(aws ssm get-parameters --names "$PROBE_AMI_PARAMETER" --query 'Parameters[0].Value' --output text)"
[[ "$ami" =~ ^ami-[0-9a-f]+$ ]] || refuse "the image parameter $PROBE_AMI_PARAMETER did not resolve"
echo "image: $ami"
root_dev="$(aws ec2 describe-images --image-ids "$ami" --query 'Images[0].RootDeviceName' --output text)"
# One tag: the roles' policies condition launch and termination on the key prifly-probe, so the run id and
# its hours share its value. The default VPC's default subnet gives the host a public address.
launch=(ec2 run-instances --image-id "$ami" --instance-type "$INSTANCE_TYPE" --count 1
  --security-group-ids "$PROBE_SECURITY_GROUP"
  --instance-initiated-shutdown-behavior terminate --metadata-options HttpTokens=required
  --block-device-mappings "DeviceName=$root_dev,Ebs={VolumeSize=80,VolumeType=gp3,DeleteOnTermination=true}"
  --user-data "file://$WORK/user-data.sh"
  --tag-specifications "ResourceType=instance,Tags=[{Key=prifly-probe,Value=$RUN:$HOURS}]")
set +e; aws "${launch[@]}" --dry-run 2>"$WORK/dry-run.err"; set -e
grep -q DryRunOperation "$WORK/dry-run.err" || { cat "$WORK/dry-run.err"; refuse "the run-instances dry run did not answer DryRunOperation"; }
iid="$(aws "${launch[@]}" --query 'Instances[0].InstanceId' --output text)"
echo "instance: $iid"
aws ec2 wait instance-running --instance-ids "$iid"
ip="$(aws ec2 describe-instances --instance-ids "$iid" --query 'Reservations[0].Instances[0].PublicIpAddress' --output text)"
bash "$HERE/ssh-pin.sh" pin --work "$WORK" --ip "$ip" || { echo "FAILED: the host's public address" >&3; exit 1; }

step "open port 22 to this runner only"
me="$(curl -fsS --proto '=https' https://checkip.amazonaws.com | tr -d '[:space:]')"
[[ "$me" =~ ^[0-9]{1,3}(\.[0-9]{1,3}){3}$ ]] || { echo "FAILED: this runner's egress address" >&3; exit 1; }
bash "$HERE/oidc.sh" --token-file "$AWS_WEB_IDENTITY_TOKEN_FILE" >&3
aws ec2 authorize-security-group-ingress --group-id "$PROBE_SECURITY_GROUP" \
  --ip-permissions "IpProtocol=tcp,FromPort=22,ToPort=22,IpRanges=[{CidrIp=$me/32,Description=prifly-run-$RUN-expires-$(($(date +%s) + HOURS * 3600))}]"

step "send the tree and references"
# Every connection checks the host's key against the one this run minted (ssh-pin.sh); until the user-data
# has installed it, the host answers with the image's key and the attempt fails and is retried.
S=(-F "$WORK/ssh-config")
for _ in $(seq 30); do ssh "${S[@]}" "ubuntu@$ip" true && break; sleep 10; done
ssh "${S[@]}" "ubuntu@$ip" 'mkdir -p -m 700 ~/prifly/tree ~/prifly/out'
git -C "$ROOT" archive --format=tar HEAD | ssh "${S[@]}" "ubuntu@$ip" 'tar -C ~/prifly/tree -xf -'
{
  for v in LIVE_LAUNCHER LIVE_PROBE STEP_DEADLINE_MS OBSERVE_MS HERDR_SOCKET MF_ENGINE_SOCKET MF_WORKSPACE_ROOT \
    MF_BOOTSTRAP_IDENTITY_REF MF_CODEX_MODEL MF_CODEX_EFFORT MF_CODEX_ACCOUNT_REF MF_CLAUDE_MODEL MF_CLAUDE_EFFORT \
    MF_CLAUDE_ACCOUNT_REF MF_CRED_R2 MF_CRED_CODEX MF_CRED_CLAUDE MF_AUTHORIZATION_REF MF_BUCKET_REF; do
    printf '%s=%q\n' "$v" "${!v:-}"
  done
  printf 'MF_HOST_RESERVATION_REF=%q\nMF_HOST_REF=%q\nMF_PREFIX=%q\n' "p1a:$iid:run-$RUN" "aws-ec2:$iid" "prifly-$ISSUE-$RUN/"
} >"$WORK/refs.env"
ssh "${S[@]}" "ubuntu@$ip" 'cat >~/prifly/refs.env' <"$WORK/refs.env"
send_credentials() {
  step "send the credentials"
  ( umask 077
    cat "$hostkeys"
    printf 'CLAUDE_CODE_OAUTH_TOKEN=%q\nCODEX_AUTH_JSON=%q\n' "${CLAUDE_CODE_OAUTH_TOKEN:-}" "${CODEX_AUTH_JSON:-}"
  ) | ssh "${S[@]}" "ubuntu@$ip" 'umask 077; cat >~/prifly/secrets.env'
}
host_run() {  # host-run.sh's --probe value: runs it on the host, sets rc to its exit and copies its results back
  set +e
  # shellcheck disable=SC2029  # q12 or q13, with -setup or without, expanded here on purpose
  ssh "${S[@]}" "ubuntu@$ip" "bash ~/prifly/tree/scripts/live/host-run.sh --probe $1 --out ~/prifly/out"
  rc=$?; set -e
  echo "host-run exit: $rc" >&3
  mkdir -p "$OUT/host"
  ssh "${S[@]}" "ubuntu@$ip" 'tar -C ~/prifly/out -cf - .' | tar -C "$OUT/host" -xf - || echo "copying the host's results failed"
}
charge_q12_requests() {  # a q12 run's ledger requests, this get and put included, go to P12a
  bash "$HERE/r2-ledger.sh" get p12a.json --store "$store" --keys "$keys"
  bash "$HERE/ledger.sh" add-requests --store "$store" --requests $(($(cat "$store/.requests") + 1))
  bash "$HERE/r2-ledger.sh" put p12a.json --store "$store" --keys "$keys"
}

step "set up the host"
host_run "$PROBE-setup"
if ((rc != 0)); then
  echo "the host's setup did not finish, so nothing is charged for the harness or probe"
  [[ "$PROBE" != q12 ]] || charge_q12_requests
  cp "$store"/*.json "$OUT/"
  exit "$rc"
fi

step "pre-charge the ledger"
if [[ "$PROBE" == q12 ]]; then
  bash "$HERE/ledger.sh" precharge-harness --store "$store" --allowance-s "$A" --prior "$WORK/harness-prior.json"
  bash "$HERE/r2-ledger.sh" put harness.json --store "$store" --keys "$keys"
else
  bash "$HERE/ledger.sh" precharge-p12a --store "$store" --procedure "$ROOT/scripts/qualification/early/publication.json" --prior "$WORK/p12a-prior.json"
  bash "$HERE/r2-ledger.sh" put p12a.json --store "$store" --keys "$keys"
  ssh "${S[@]}" "ubuntu@$ip" 'cat >~/prifly/ledger.json' <"$WORK/p12a-prior.json"
fi
send_credentials

step "run on the host"
host_run "$PROBE"

step "settle the ledger"
if [[ "$PROBE" == q12 ]]; then
  if [[ -s "$OUT/host/harness-time.json" ]]; then
    bash "$HERE/ledger.sh" settle-harness --store "$store" --prior "$WORK/harness-prior.json" --seconds "$(jq -r .seconds "$OUT/host/harness-time.json")"
    bash "$HERE/r2-ledger.sh" put harness.json --store "$store" --keys "$keys"
  else
    echo "harness.sh's exit was not seen: the 3600 s plus ${A}s pre-charge stands"
  fi
  charge_q12_requests
elif [[ ($rc -eq 0 || $rc -eq 1 || $rc -eq 3) && -s "$OUT/host/ledger-final.json" ]]; then
  bash "$HERE/ledger.sh" settle-p12a --store "$store" --final "$OUT/host/ledger-final.json" --requests $(($(cat "$store/.requests") + 2))  # the put and the read-back
  bash "$HERE/r2-ledger.sh" put p12a.json --store "$store" --keys "$keys"
  back="not read"
  if mkdir -p "$OUT/stored" && bash "$HERE/r2-ledger.sh" get p12a.json --store "$OUT/stored" --keys "$keys"; then
    cmp "$store/p12a.json" "$OUT/stored/p12a.json" && back=equal || back=differs
  fi
  echo "settled ledger read back: $back" >&3
else
  echo "no verdict of publication.sh with its final ledger was seen: the full envelope charge stands until an owner-approved inventory (P12b)"
fi
cp "$store"/*.json "$OUT/" 2>/dev/null || true
STEP="run on the host"  # the exit is host-run.sh's, not the ledger step's
exit "$rc"
