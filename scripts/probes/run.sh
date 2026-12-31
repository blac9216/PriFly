#!/bin/sh
# Runs the probes against the commit that is checked out: those of the target branch, so that a candidate can't change its own
# examiner. If the candidate changed them, its own run first, and both have to hold. This script is part of the examiner, so take
# it from the target branch too:
#	git show TARGET:scripts/probes/run.sh | sh -s TARGET [RECORD]
# RECORD is that of an earlier run, which may count again; one that can't be read doesn't. It prints one record, that of the target's
# probes. Without one nothing held, whatever the code: if Git doesn't find this script, `sh` has nothing to do and ends with 0.
# Exit codes: 0 everything held, 1 something didn't, 2 it can't be said what ran, 3 the target's probes don't build with this
# candidate (UNKNOWN).
set -eu

# ends CODE: nothing is left behind, and a code of Git or of the system says only that it can't be said what ran.
ends() {
	cd "$top"
	git worktree remove --force "$at/tree" 2>/dev/null || true
	rm -rf "$at"
	case $1 in 0 | 1 | 2 | 3) exit "$1" ;; esac
	exit 2
}

# runs PROGRAM [ARGUMENT...]: what ends well without a record of what held didn't run to its end.
runs() {
	"$@" >"$at/out" || return
	grep -q '"outcome": "HELD"' "$at/out"
}

# A shell may read this script piece by piece from the same standard input that a program of the candidate reads. So all of it is one
# function, which the shell has read whole before it starts anything, and what it starts has nothing to read.
main() {
	base=$(git rev-parse --verify "${1:-}^{commit}") || exit 2
	head=$(git rev-parse --verify HEAD) || exit 2
	own='internal/probes cmd/prifly-probes'
	top=$(git rev-parse --show-toplevel) || exit 2
	at=$(mktemp -d) || exit 2
	trap 'ends $?' EXIT
	trap 'exit 2' HUP INT TERM
	if [ -n "${2:-}" ]; then cp "$2" "$at/last" || rm -f "$at/last"; fi
	git worktree add -q --detach "$at/tree" "$head"
	cd "$at/tree"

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
		git checkout -q "$base" -- $own || exit 2
	fi
	go build -o "$at/probes" ./cmd/prifly-probes || exit 3
	s=0
	if [ -f "$at/last" ]; then set -- -last "$at/last"; else set --; fi
	runs "$at/probes" -pack "$base" "$@" || s=$?
	cat "$at/out"
	exit $s
}
main "$@" </dev/null
