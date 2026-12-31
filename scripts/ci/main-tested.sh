#!/usr/bin/env bash
# Prints tested=true if the files of HEAD, a commit that was just pushed to main, are byte for byte those of the pull
# request head that it was merged from, and go-checks passed on exactly that head. In every other case, an answer that
# GitHub doesn't give or that can't be read included, it prints tested=false, and why on standard error.
#
# A changed go.sum is never tested=true: a run on main saves the module cache that the runs of all branches read.
#
# Usage: main-tested.sh REPOSITORY BEFORE   (OWNER/NAME, and the commit that main was before the push)
# Needs git with the remote origin, gh with a token that reads Actions and pull requests, and jq. Exit 0; 2 usage.
set -uo pipefail
(($# == 2)) || { echo "usage: main-tested.sh REPOSITORY BEFORE" >&2; exit 2; }
repo="$1" before="$2"
no() { echo "main-tested: the whole suite runs: $1" >&2; echo tested=false; exit 0; }

commit="$(git rev-parse --verify HEAD)" && tree="$(git rev-parse --verify 'HEAD^{tree}')" || no "HEAD can't be read"
git cat-file -e "$before^{commit}" 2>/dev/null || git fetch --quiet --no-tags --depth=1 origin "$before" 2>/dev/null ||
  no "the commit before, $before, can't be read"
old="$(git rev-parse --verify --quiet "$before:go.sum")" && new="$(git rev-parse --verify --quiet HEAD:go.sum)" || no "a go.sum can't be read"
[[ "$old" == "$new" ]] || no "go.sum changed"

# In a group, the pull request may still name the branch below it as its base, so its base isn't asked.
head="$(gh api "repos/$repo/commits/$commit/pulls" | jq -er --arg c "$commit" \
  '[.[] | select(.merge_commit_sha == $c and .merged_at != null)] | select(length == 1) | .[0].head.sha')" ||
  no "no single merged pull request for $commit"
[[ "$(gh api "repos/$repo/git/commits/$head" | jq -er .tree.sha)" == "$tree" ]] || no "the files of its head $head are others"
# The newest run counts, however it ended, and in it the newest attempt.
run="$(gh api "repos/$repo/actions/workflows/go-checks.yml/runs?event=pull_request&head_sha=$head&per_page=100" | jq -er --arg h "$head" \
  '.workflow_runs | max_by(.run_number) | select(.head_sha == $h and .status == "completed" and .conclusion == "success") | .id')" ||
  no "go-checks didn't pass on its head $head"
gh api "repos/$repo/actions/runs/$run/jobs?filter=latest&per_page=100" | jq -e \
  '[.jobs[] | select(.name == "go")] | length == 1 and .[0].conclusion == "success"' >/dev/null || no "run $run has no job go that passed"
echo "main-tested: the files are those of $head, which passed in run $run" >&2
echo tested=true
