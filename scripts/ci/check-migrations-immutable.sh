#!/usr/bin/env bash
# Fails unless every migration that has landed on main is unchanged in the commit under
# test (ADR-0020 §5 and §12: a migration is immutable once it lands on main).
#
# A landed migration is a file under internal/store/migrations/ in main's tip. Each one
# must exist at the same path in HEAD with the same Git blob, so the same bytes and so
# the same checksum. An edited, removed or renamed landed migration fails. One that landed
# after HEAD's branch left main is not removed, only not here yet: it is missing from the
# commit where the branch left (the merge base) too. A file that is here is always compared
# with main's tip. A migration
# main does not have yet is not compared: it is unshipped and may still be regenerated
# (ADR-0020 §5). Not checked here: a new migration whose ID is below main's latest, and
# pre-v1 consolidation, which removes landed migrations on purpose (ADR-0020 §3, §8-9);
# both stay with the Factory migration runner's checks.
#
# HEAD is the commit, not the working tree, so an uncommitted edit is not seen; CI checks
# out the commit it tests. By default the base is main's tip, fetched from origin into a
# scratch ref; on a push to main that is HEAD itself and the check is trivially green.
# --base REF compares against REF without fetching. A shallow checkout has no history, so
# there the merge base is read from origin into a scratch repository, commits alone.
#
# Exit 0: every landed migration unchanged. 1: one or more changed. 2: usage. 3: a Git
# command failed, or there is no merge base.
set -euo pipefail
DIR=internal/store/migrations
base=""
while (($#)); do
  case "$1" in
    --base) [[ $# -ge 2 && -n "$2" ]] || { echo "check-migrations-immutable: --base requires a value" >&2; exit 2; }
      base="$2"; shift 2 ;;
    *) echo "usage: $0 [--base REF]" >&2; exit 2 ;;
  esac
done
shallow="$(git rev-parse --is-shallow-repository)"
if [[ -z "$base" ]]; then
  depth=(); [[ "$shallow" != true ]] || depth=(--depth=1)
  git fetch --quiet --no-tags "${depth[@]}" origin +refs/heads/main:refs/prifly/migration-base ||
    { echo "check-migrations-immutable: cannot fetch main from origin" >&2; exit 3; }
  base=refs/prifly/migration-base
fi
git rev-parse --quiet --verify "$base^{commit}" >/dev/null ||
  { echo "check-migrations-immutable: $base is not a commit" >&2; exit 3; }
scratch="$(mktemp -d "${TMPDIR:-/tmp}/prifly-migrations.XXXXXX")"
# This exact mktemp-owned directory holds only the listings and the history below.
trap 'rm -rf -- "$scratch"' EXIT
landed="$scratch/landed"
git ls-tree -r -z --full-tree "$base" -- "$DIR" >"$landed" ||
  { echo "check-migrations-immutable: cannot list $DIR in $base" >&2; exit 3; }
history=(git)
tip="$(git rev-parse "$base^{commit}")"
head="$(git rev-parse 'HEAD^{commit}')"
if [[ "$shallow" == true ]]; then
  # The commits at which this checkout ends are on origin, though HEAD may not be.
  ends="$(git rev-list "$head" | grep -xFf "$(git rev-parse --git-path shallow)" || true)"
  objects="$(git rev-parse --path-format=absolute --git-path objects)"
  history=(git -C "$scratch/history")
  { git init --quiet --bare "$scratch/history" && "${history[@]}" remote add origin "$(git remote get-url origin)" &&
    "${history[@]}" fetch --quiet --no-tags --filter=tree:0 origin "$tip" $ends; } ||
    { echo "check-migrations-immutable: cannot fetch the history of $base and HEAD from origin" >&2; exit 3; }
  history=(env GIT_ALTERNATE_OBJECT_DIRECTORIES="$objects" "${history[@]}")
fi
left="$("${history[@]}" merge-base "$tip" "$head")" ||
  { echo "check-migrations-immutable: $base and HEAD have no common commit" >&2; exit 3; }
"${history[@]}" ls-tree -r -z --name-only --full-tree "$left" -- "$DIR" >"$scratch/left" ||
  { echo "check-migrations-immutable: cannot list $DIR in $left, where HEAD left $base" >&2; exit 3; }
count=0
changed=0
later=0
while IFS= read -r -d '' entry; do
  meta="${entry%%$'\t'*}"
  path="${entry#*$'\t'}"
  want="${meta##* }"
  count=$((count + 1))
  if ! got="$(git rev-parse --quiet --verify "HEAD:$path" 2>/dev/null)"; then
    if grep -qzxF -- "$path" "$scratch/left"; then
      echo "MIGRATION_REMOVED: $path is on main but not in HEAD"
      changed=$((changed + 1))
    else
      echo "not here yet: $path landed on main after HEAD left it"
      later=$((later + 1))
    fi
  elif [[ "$got" != "$want" ]]; then
    echo "MIGRATION_CHANGED: $path differs from main (blob $want on main, $got in HEAD)"
    changed=$((changed + 1))
  fi
done <"$landed"
echo "check-migrations-immutable: $count landed migrations, $changed changed or removed, $later not here yet" >&2
((changed == 0))
