#!/usr/bin/env bash
# Regression tests for main-tested.sh, in a scratch repository and with a stand-in for gh that answers from files, and for
# the concurrency group of go-checks.yml. All cases run; the script exits 1 if any failed.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
scratch="$(mktemp -d "${TMPDIR:-/tmp}/prifly-main-tested.XXXXXX")"
trap 'rm -rf -- "$scratch"' EXIT
passed=0 failed=0 repo="$scratch/repo" api="$scratch/api"
g() { git -C "$repo" -c user.name=t -c user.email=t@example.invalid "$@"; }
mkdir -p "$scratch/bin"
cat >"$scratch/bin/gh" <<'GH'
#!/usr/bin/env bash
[[ "$1" == api && $# == 2 ]] || exit 9
case "$2" in
  repos/o/r/commits/*/pulls) f=pulls ;;
  repos/o/r/git/commits/*) f="commit-${2##*/}" ;;
  "repos/o/r/actions/workflows/go-checks.yml/runs?event=pull_request&head_sha="*) f=runs ;;
  "repos/o/r/actions/runs/7/jobs?filter=latest&per_page=100") f=jobs ;;
  *) exit 9 ;;
esac
cat "$API/$f" 2>/dev/null || { echo '{"message": "Not Found"}'; exit 1; }
GH
chmod +x "$scratch/bin/gh"

# merged: main has one commit after BEFORE, whose files are those of head H, on which run 7 passed.
merged() {
  rm -rf "$repo" "$api"; mkdir -p "$api"; git init --quiet -b main "$repo"
  echo a >"$repo/go.sum"; echo a >"$repo/f"; g add -A; g commit --quiet -m before; BEFORE="$(g rev-parse HEAD)"
  echo b >"$repo/f"; g add -A; g commit --quiet -m merged
  H=1111111111111111111111111111111111111111
  pull="{\"merge_commit_sha\": \"$(g rev-parse HEAD)\", \"merged_at\": \"2026-12-31T00:00:00Z\", \"head\": {\"sha\": \"$H\"}}"
  echo "[$pull]" >"$api/pulls"
  echo "{\"tree\": {\"sha\": \"$(g rev-parse 'HEAD^{tree}')\"}}" >"$api/commit-$H"
  run="{\"id\": 7, \"run_number\": 70, \"head_sha\": \"$H\", \"status\": \"completed\", \"conclusion\": \"success\"}"
  echo "{\"workflow_runs\": [$run]}" >"$api/runs"
  echo '{"jobs": [{"name": "go-suite", "conclusion": "success"}, {"name": "go", "conclusion": "success"}]}' >"$api/jobs"
}
check_case() {  # NAME ANSWER TEXT: main-tested.sh prints tested=ANSWER alone, and TEXT on standard error
  local observed=0 out; out="$(cd "$repo" && API="$api" PATH="$scratch/bin:$PATH" bash "$ROOT/scripts/ci/main-tested.sh" o/r "$BEFORE" 2>"$scratch/err")" || observed=$?
  if [[ "$observed $out" == "0 tested=$2" ]] && grep -qF -- "$3" "$scratch/err"; then echo "ok: $1"; passed=$((passed + 1)); else
    echo "FAIL: $1 (exit $observed, $out)" >&2; cat "$scratch/err" >&2; failed=$((failed + 1)); fi
}
merged; check_case "the files of a head that passed" true "the files are those of $H, which passed in run 7"
merged; echo '{"tree": {"sha": "2222"}}' >"$api/commit-$H"; check_case "another tree" false "the files of its head $H are others"
merged; rm "$api/commit-$H"; check_case "a head that isn't there" false "the files of its head $H are others"
merged; echo '[]' >"$api/pulls"; check_case "no pull request" false "no single merged pull request"
merged; echo "[${pull/merge_commit_sha/x}]" >"$api/pulls"; check_case "another pull request that has the commit" false "no single merged pull request"
merged; echo "[$pull, $pull]" >"$api/pulls"; check_case "two pull requests" false "no single merged pull request"
merged; echo "[${pull/\"2026-12-31T00:00:00Z\"/null}]" >"$api/pulls"; check_case "a pull request that wasn't merged" false "no single merged pull request"
merged; echo '<html>' >"$api/pulls"; check_case "an answer that isn't one" false "no single merged pull request"
for bad in '/"success"/"failure"' '/"success"/"cancelled"' '/"completed"/"in_progress"' "/$H/3333"; do
  merged; IFS=/ read -r _ from to <<<"$bad"; echo "{\"workflow_runs\": [${run/$from/$to}]}" >"$api/runs"
  check_case "a run with $to for $from" false "go-checks didn't pass on its head $H"
done
merged; newer="${run/\"success\"/\"failure\"}"; echo "{\"workflow_runs\": [$run, ${newer/70/71}]}" >"$api/runs"; check_case "a newer run that failed" false "go-checks didn't pass"
merged; echo '{"workflow_runs": []}' >"$api/runs"; check_case "no run of this workflow" false "go-checks didn't pass"
merged; rm "$api/runs"; check_case "no answer about the runs" false "go-checks didn't pass"
merged; echo '{"jobs": [{"name": "go-suite", "conclusion": "success"}]}' >"$api/jobs"; check_case "a run without the job go" false "run 7 has no job go that passed"
merged; sed -i 's/"go", "conclusion": "success"/"go", "conclusion": "skipped"/' "$api/jobs"; check_case "a job go that was skipped" false "run 7 has no job go that passed"
merged; rm "$api/jobs"; check_case "no answer about the jobs" false "run 7 has no job go that passed"
merged; echo c >"$repo/go.sum"; g add -A; g commit --quiet --amend -m merged; check_case "a changed go.sum" false "go.sum changed"
merged; BEFORE=0000000000000000000000000000000000000000; check_case "a commit before that can't be read" false "can't be read"

# Which runs end each other: the group, worked out from the workflow's own text.
if python3 - "$ROOT/.github/workflows/go-checks.yml" <<'PY'
import re, sys
text = open(sys.argv[1]).read()
group = re.search(r"^  group: (.+)$", text, re.M)[1]
assert re.search(r"^  cancel-in-progress: true$", text, re.M)
def of(pull, run):  # GitHub's || and format, for a run of a pull request, or of main (pull None)
    known = {"github.event.pull_request.number": pull, "github.run_id": run}
    def one(term):
        call = re.fullmatch(r"format\('([^']*)', (\S+)\)", term)
        return call[1].replace("{0}", str(known[call[2]])) if call else known[term]
    return re.sub(r"\$\{\{ (.+?) \}\}", lambda m: str(next((v for v in map(one, m[1].split(" || ")) if v), "")), group)
assert of(5, 101) == of(5, 102), "a newer push ends the older run"
assert of(5, 101) != of(6, 102), "two pull requests"
assert of(None, 101) != of(None, 102), "two pushes to main"
assert of(5, 101) != of(None, 5), "a run of main whose number is a pull request's"
PY
then echo "ok: only an older run of the same pull request is ended"; passed=$((passed + 1)); else echo "FAIL: the concurrency group" >&2; failed=$((failed + 1)); fi
echo "passed: $passed, failed: $failed"
((failed == 0))
