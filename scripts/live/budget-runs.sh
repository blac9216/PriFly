#!/usr/bin/env bash
# Writes budget.sh's runs file: one {"name", "budget"} per budget job of every live-probe.yml run created in
# this calendar month (UTC), across every attempt, except the current attempt's own. The name is the run's
# display_title, which is the run-name live-probe.yml writes. Reads through the Actions API with gh and the
# job's GITHUB_TOKEN (actions: read); it holds no other credential.
# Usage: budget-runs.sh --out FILE    (environment: GITHUB_REPOSITORY, GITHUB_RUN_ID, GITHUB_RUN_ATTEMPT, GH_TOKEN)
# Each list is read 100 entries a page until a page comes back short. A run with no budget job yet (one still
# pending behind the concurrency group) contributes nothing: its own budget job counts this one when it runs.
set -euo pipefail
[[ $# -eq 2 && "$1" == --out ]] || { echo "usage: budget-runs.sh --out FILE" >&2; exit 2; }
OUT="$2" month="$(date -u +%Y-%m)" tmp="$(mktemp -d)"
trap 'rm -rf -- "$tmp"' EXIT
page=1
while :; do
  gh api -X GET "repos/$GITHUB_REPOSITORY/actions/workflows/live-probe.yml/runs" \
    -f created=">=$month-01" -F per_page=100 -F page="$page" >"$tmp/runs-$page.json"
  [[ "$(jq '.workflow_runs | length' "$tmp/runs-$page.json")" -eq 100 ]] || break
  page=$((page + 1))
done
jq -r --arg m "$month" '.workflow_runs[] | select(.created_at | startswith($m)) | [.id, .display_title] | @json' \
  "$tmp"/runs-*.json >"$tmp/runs"
: >"$tmp/jobs"
while IFS= read -r run; do
  id="$(jq -r '.[0]' <<<"$run")" name="$(jq -r '.[1]' <<<"$run")" p=1
  while :; do
    gh api -X GET "repos/$GITHUB_REPOSITORY/actions/runs/$id/jobs" -f filter=all -F per_page=100 -F page="$p" >"$tmp/jobs-page.json"
    jq -c --arg name "$name" --argjson self "$GITHUB_RUN_ID" --argjson attempt "$GITHUB_RUN_ATTEMPT" '.jobs[]
      | select(.name == "budget") | select((.run_id == $self and .run_attempt == $attempt) | not)
      | {name: $name, budget: (if .status == "completed" then (.conclusion // "unknown") else .status end)}' \
      "$tmp/jobs-page.json" >>"$tmp/jobs"
    [[ "$(jq '.jobs | length' "$tmp/jobs-page.json")" -eq 100 ]] || break
    p=$((p + 1))
  done
done <"$tmp/runs"
jq -s '.' "$tmp/jobs" >"$OUT"
