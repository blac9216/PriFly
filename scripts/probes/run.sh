#!/bin/sh
# Runs the probes against the commit that is checked out: those of the target branch, so that a candidate can't change its own
# examiner. If the candidate changed them, its own run first, and both have to hold. This script is part of the examiner, so take
# it from the target branch too:
#	git show TARGET:scripts/probes/run.sh | sh -s TARGET [RECORD]
# RECORD is that of an earlier run, which may count again. It prints one record, that of the target's probes.
# Exit codes: 0 everything held, 1 something didn't, 2 it can't be said what ran, 3 the target's probes don't build with this
# candidate (UNKNOWN).
set -eu
base=$(git rev-parse --verify "$1^{commit}")
head=$(git rev-parse --verify HEAD)
own='internal/probes cmd/prifly-probes'
top=$(git rev-parse --show-toplevel)
at=$(mktemp -d)
trap 'cd "$top"; git worktree remove --force "$at/tree" 2>/dev/null || true; rm -rf "$at"' EXIT
trap 'exit 1' HUP INT TERM
if [ -n "${2:-}" ]; then cp "$2" "$at/last"; fi
git worktree add -q --detach "$at/tree" "$head"
cd "$at/tree"

# runs PROGRAM [ARGUMENT...]: what ends well without a record of what held didn't run to its end.
runs() {
	"$@" >"$at/out" || return
	grep -q '"outcome": "HELD"' "$at/out"
}

there=$(git ls-tree --name-only "$base" cmd/prifly-probes)
if ! git diff --quiet "$base" "$head" -- $own; then
	go build -o "$at/own" ./cmd/prifly-probes || exit 1
	runs "$at/own" || { cat "$at/out" >&2; exit 1; }
	if [ -z "$there" ]; then
		echo "the target has no probes yet, so only the candidate's own ran" >&2
		cat "$at/out"
		exit 0
	fi
	git rm -rqf $own
	git checkout -q "$base" -- $own
fi
go build -o "$at/probes" ./cmd/prifly-probes || exit 3
s=0
if [ -f "$at/last" ]; then set -- -last "$at/last"; else set --; fi
runs "$at/probes" -pack "$base" "$@" || s=$?
cat "$at/out"
exit $s
