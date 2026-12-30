#!/usr/bin/env bash
# Checks the body of the pull request that a workflow runs for (docs/process/work-tracking.md, "Readiness shape"). The body
# is read from GitHub's event file, never from a command line, because anybody may have written it.
# Exit codes: those of check-readiness.sh; 0 for an event with no pull request; 2 for an event that can't be read.
set -euo pipefail
event="${1:?usage: check-pr-body.sh EVENT_FILE}"
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
python3 - "$event" <<'PY' | {
import json, sys
try:
    with open(sys.argv[1], encoding="utf-8") as f:
        e = json.load(f)
except (OSError, ValueError) as err:
    sys.exit(f"check-pr-body: EVENT_UNREADABLE: {err}")
pr = e.get("pull_request")
print("none" if pr is None else e["repository"]["full_name"])
print("" if pr is None else pr.get("body") or "", end="")
PY
  IFS= read -r repo || { echo "check-pr-body: no event was read" >&2; exit 2; }
  if [[ "$repo" == none ]]; then echo "check-pr-body: no pull request, so nothing to check"; exit 0; fi
  bash "$here/check-readiness.sh" --root "$here/../.." --mode pr --repo "$repo" --body -
}
