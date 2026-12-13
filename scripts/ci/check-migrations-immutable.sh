#!/usr/bin/env bash
# Fails unless every migration that has landed on main is unchanged in the commit under
# test (ADR-0020 §5 and §12: a migration is immutable once it lands on main).
#
# A landed migration is a file under internal/store/migrations/ in main's tip. Each one
# must exist at the same path in HEAD with the same Git blob, so the same bytes and so
# the same checksum. An edited, removed or renamed landed migration fails. A migration
# main does not have yet is not compared: it is unshipped and may still be regenerated
# (ADR-0020 §5). Not checked here: a new migration whose ID is below main's latest, and
# pre-v1 consolidation, which removes landed migrations on purpose (ADR-0020 §3, §8-9);
# both stay with the Factory migration runner's checks.
#
# HEAD is the commit, not the working tree, so an uncommitted edit is not seen; CI checks
# out the commit it tests. By default the base is main's tip, fetched from origin into a
# scratch ref; on a push to main that is HEAD itself and the check is trivially green.
# --base REF compares against REF without fetching.
#
# Exit 0: every landed migration unchanged. 1: one or more changed. 2: usage. 3: a Git
# command failed.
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
if [[ -z "$base" ]]; then
  git fetch --quiet --no-tags --depth=1 origin +refs/heads/main:refs/prifly/migration-base ||
    { echo "check-migrations-immutable: cannot fetch main from origin" >&2; exit 3; }
  base=refs/prifly/migration-base
fi
git rev-parse --quiet --verify "$base^{commit}" >/dev/null ||
  { echo "check-migrations-immutable: $base is not a commit" >&2; exit 3; }
landed="$(mktemp "${TMPDIR:-/tmp}/prifly-migrations.XXXXXX")"
# This exact mktemp-owned file holds only the listing below.
trap 'rm -f -- "$landed"' EXIT
git ls-tree -r -z --full-tree "$base" -- "$DIR" >"$landed" ||
  { echo "check-migrations-immutable: cannot list $DIR in $base" >&2; exit 3; }
count=0
changed=0
while IFS= read -r -d '' entry; do
  meta="${entry%%$'\t'*}"
  path="${entry#*$'\t'}"
  want="${meta##* }"
  count=$((count + 1))
  if ! got="$(git rev-parse --quiet --verify "HEAD:$path" 2>/dev/null)"; then
    echo "MIGRATION_REMOVED: $path is on main but not in HEAD"
    changed=$((changed + 1))
  elif [[ "$got" != "$want" ]]; then
    echo "MIGRATION_CHANGED: $path differs from main (blob $want on main, $got in HEAD)"
    changed=$((changed + 1))
  fi
done <"$landed"
echo "check-migrations-immutable: $count landed migrations, $changed changed or removed" >&2
((changed == 0))
