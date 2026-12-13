#!/usr/bin/env bash
# Regression tests for check-migrations-immutable.sh, run in a scratch Git repository with
# a main branch and one head commit per case. Every case asserts both the exit status and
# a line of the output. All cases run; the script exits 1 if any failed.
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
CHECK="$SCRIPT_DIR/check-migrations-immutable.sh"
scratch="$(mktemp -d "${TMPDIR:-/tmp}/prifly-migrations-immutable.XXXXXX")"
# This exact mktemp-owned directory holds only the scratch repositories.
trap 'rm -r -- "$scratch"' EXIT
passed=0
failed=0
D=internal/store/migrations
A=20260101000000000001_one.sql
B=20260101000000000002_two.sql

g() { git -C "$repo" -c user.name=t -c user.email=t@example.invalid "$@"; }

# new_repo: a repository whose main holds two landed migrations and an unrelated file.
new_repo() {
  repo="$scratch/r$((passed + failed))"
  git init --quiet -b main "$repo"
  mkdir -p "$repo/$D"
  printf 'CREATE TABLE a (x INTEGER);\n' >"$repo/$D/$A"
  printf 'CREATE TABLE b (x INTEGER);\n' >"$repo/$D/$B"
  printf 'readme\n' >"$repo/README"
  g add -A && g commit --quiet -m main && g checkout --quiet -b head
}

# check_case NAME EXIT TEXT [ARG...]: commit the head's working tree, run the checker
# from the repository root (default args: --base main), and require exit status EXIT and
# a line of its output containing TEXT verbatim.
check_case() {
  local name="$1" expected="$2" text="$3" observed=0
  shift 3
  (($#)) || set -- --base main
  [[ "$*" != "--no-arguments" ]] || set --
  g add -A && g commit --quiet --allow-empty -m head
  (cd "$repo" && bash "$CHECK" "$@") >"$scratch/output" 2>&1 || observed=$?
  if [[ "$observed" != "$expected" ]] || ! grep -qF -- "$text" "$scratch/output"; then
    echo "FAIL: $name (expected exit $expected with '$text'; observed exit $observed)" >&2
    cat "$scratch/output" >&2
    failed=$((failed + 1))
    return 0
  fi
  echo "ok: $name"
  passed=$((passed + 1))
}

new_repo
check_case "unchanged" 0 "2 landed migrations, 0 changed or removed"

new_repo; printf 'CREATE TABLE c (x INTEGER);\n' >"$repo/$D/20260101000000000003_three.sql"
check_case "a new migration is not compared" 0 "2 landed migrations, 0 changed or removed"

new_repo; printf 'other\n' >"$repo/README"
check_case "a change outside the migrations" 0 "2 landed migrations, 0 changed or removed"

new_repo; printf ' ' >>"$repo/$D/$A"
check_case "an edited landed migration" 1 "MIGRATION_CHANGED: $D/$A differs from main"

new_repo; printf 'CREATE TABLE a (x INTEGER);\n' >"$repo/$D/$B"
check_case "a landed migration given another's contents" 1 "MIGRATION_CHANGED: $D/$B differs from main"

new_repo; rm "$repo/$D/$B"
check_case "a removed landed migration" 1 "MIGRATION_REMOVED: $D/$B is on main but not in HEAD"

new_repo; mv "$repo/$D/$A" "$repo/$D/20260101000000000001_renamed.sql"
check_case "a renamed landed migration" 1 "MIGRATION_REMOVED: $D/$A is on main but not in HEAD"

new_repo; printf ' ' >>"$repo/$D/$A"; rm "$repo/$D/$B"
check_case "every change is reported" 1 "2 landed migrations, 2 changed or removed"

new_repo; printf ' ' >>"$repo/$D/$B"
(cd "$repo" && mkdir -p sub && printf 'x\n' >sub/f)
g add -A && g commit --quiet -m head
(cd "$repo/sub" && bash "$CHECK" --base main) >"$scratch/output" 2>&1 && observed=0 || observed=$?
if [[ "$observed" == 1 ]] && grep -qF "MIGRATION_CHANGED: $D/$B" "$scratch/output"; then
  echo "ok: run from a subdirectory"; passed=$((passed + 1))
else
  echo "FAIL: run from a subdirectory (observed exit $observed)" >&2; cat "$scratch/output" >&2; failed=$((failed + 1))
fi

repo="$scratch/empty"; git init --quiet -b main "$repo"; printf 'x\n' >"$repo/README"
g add -A && g commit --quiet -m main && g checkout --quiet -b head
mkdir -p "$repo/$D" && printf 'CREATE TABLE a (x INTEGER);\n' >"$repo/$D/$A"
check_case "main has no migrations yet" 0 "0 landed migrations, 0 changed or removed"

new_repo; printf ' ' >>"$repo/$D/$A"; g add -A && g commit --quiet -m edit
tree="$(g rev-parse "main:$D")"
rm -f "$repo/.git/objects/${tree:0:2}/${tree:2}"
check_case "main's migrations cannot be listed" 3 "cannot list $D in main"

new_repo
check_case "a base that is not a commit" 3 "no-such-ref is not a commit" --base no-such-ref
new_repo
check_case "an unknown argument" 2 "usage:" --bogus
new_repo
check_case "--base without a value" 2 "--base requires a value" --base
new_repo
check_case "--base with an empty value" 2 "--base requires a value" --base ""
new_repo
check_case "no origin to fetch main from" 3 "cannot fetch main from origin" --no-arguments

echo "passed: $passed, failed: $failed"
((failed == 0))
