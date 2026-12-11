#!/usr/bin/env bash
# Writes budget.sh's runs file: one {"name", "budget"} per budget job attempt admitted in this calendar month
# (UTC) by any live-probe.yml run, except the current attempt's own. P1a charges a run to the month whose
# budget job admitted it, so an attempt counts when its budget job started in this month, or has not completed
# yet (queued, waiting or running). Hours a run spends after the month ends stay with the month that admitted
# it. The runs searched are those created on or after the day 64 days before this month's first day: a run
# created in an earlier month can still be admitted in this one, behind the concurrency group or through
# "Re-run all jobs". GitHub allows a re-run up to 30 days after the initial run, and the re-run can wait
# behind a run that holds the concurrency group while it waits up to 30 days for the owner's approval (both
# from GitHub's docs, not measured), so a budget job can start about 61 days after its run was created; the
# rest is slack. The name is the run's display_title, which is the run-name live-probe.yml writes. Reads
# through the Actions API with gh and the job's GITHUB_TOKEN (actions: read); it holds no other credential.
# Usage: budget-runs.sh --out FILE    (environment: GITHUB_REPOSITORY, GITHUB_RUN_ID, GITHUB_RUN_ATTEMPT, GH_TOKEN)
# Each list is read 100 entries a page until a page comes back short. A run with no budget job yet (one still
# pending behind the concurrency group) contributes nothing: its own budget job counts this one when it runs.
# A budget job that completed with no start time counts too, so a missing field never drops an admission.
set -euo pipefail
[[ $# -eq 2 && "$1" == --out ]] || { echo "usage: budget-runs.sh --out FILE" >&2; exit 2; }
OUT="$2" now="$(date -u +%s)" tmp="$(mktemp -d)"
trap 'rm -rf -- "$tmp"' EXIT
month="$(date -u -d "@$now" +%Y-%m)"
from="$(date -u -d "$month-01 -64 days" +%Y-%m-%d)"
page=1
while :; do
  gh api -X GET "repos/$GITHUB_REPOSITORY/actions/workflows/live-probe.yml/runs" \
    -f created=">=$from" -F per_page=100 -F page="$page" >"$tmp/runs-$page.json"
  [[ "$(jq '.workflow_runs | length' "$tmp/runs-$page.json")" -eq 100 ]] || break
  page=$((page + 1))
done
jq -r '.workflow_runs[] | [.id, .display_title] | @json' "$tmp"/runs-*.json >"$tmp/runs"
: >"$tmp/jobs"
while IFS= read -r run; do
  id="$(jq -r '.[0]' <<<"$run")" name="$(jq -r '.[1]' <<<"$run")" p=1
  while :; do
    gh api -X GET "repos/$GITHUB_REPOSITORY/actions/runs/$id/jobs" -f filter=all -F per_page=100 -F page="$p" >"$tmp/jobs-page.json"
    jq -c --arg name "$name" --arg m "$month" --argjson self "$GITHUB_RUN_ID" --argjson attempt "$GITHUB_RUN_ATTEMPT" '.jobs[]
      | select(.name == "budget") | select((.run_id == $self and .run_attempt == $attempt) | not)
      | select(.status != "completed" or (.started_at | type) != "string" or (.started_at | startswith($m)))
      | {name: $name, budget: (if .status == "completed" then (.conclusion // "unknown") else .status end)}' \
      "$tmp/jobs-page.json" >>"$tmp/jobs"
    [[ "$(jq '.jobs | length' "$tmp/jobs-page.json")" -eq 100 ]] || break
    p=$((p + 1))
  done
done <"$tmp/runs"
jq -s '.' "$tmp/jobs" >"$OUT"
