#!/usr/bin/env bash
# Regression tests for check-register-pins.sh over scratch copies of the files it reads. Every case
# asserts both the exit status and a diagnostic. The tool and Action values the cases change are read
# from the copies at run time, so those cases follow a pin move made the way rule 3 asks (pin and row
# together); the Go module cases name today's module versions and h1: values, and move with them.
# All cases run; the script exits 1 if any failed.
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO="$(cd "$SCRIPT_DIR/../.." && pwd)"
fixture_dir="$(mktemp -d "${TMPDIR:-/tmp}/prifly-register-pins-tests.XXXXXX")"
# This exact mktemp-owned directory contains only generated fixtures.
trap 'rm -r -- "$fixture_dir"' EXIT
passed=0
failed=0
F="$fixture_dir"
reg="$F/docs/reference/source-register.md"
age="$F/scripts/live/age-install.sh"
ls="$F/scripts/live/litestream-install.sh"
probe="$F/scripts/qualification/early/probe/main.go"
env="$F/scripts/qualification/early/launcher/env.sh"
codex="$F/scripts/qualification/early/launcher/npm/codex-cli/package.json"
claude="$F/scripts/qualification/early/launcher/npm/claude-code/package.json"
wfd="$F/.github/workflows"
gomod="$F/go.mod"
gosum="$F/go.sum"
FILES=(docs/reference/source-register.md scripts/live/age-install.sh scripts/live/litestream-install.sh
  scripts/qualification/early/probe/main.go scripts/qualification/early/launcher/env.sh
  scripts/qualification/early/launcher/npm/codex-cli/package.json
  scripts/qualification/early/launcher/npm/claude-code/package.json go.mod go.sum)

reset_fixture() {
  rm -rf -- "${F:?}/docs" "$F/scripts" "$F/.github" "$gomod" "$gosum"
  local f
  for f in "${FILES[@]}"; do mkdir -p "$(dirname "$F/$f")"; cp "$REPO/$f" "$F/$f"; done
  mkdir -p "$wfd"
  cp "$REPO"/.github/workflows/*.yml "$wfd/"
}

# sub FILE OLD NEW [LINE-PREFIX]: replace the one occurrence of OLD (in the one line starting with
# LINE-PREFIX, if given). Refuses, failing the run, unless there is exactly one, so a case cannot go
# green by editing nothing.
sub() {
  python3 -I - "$@" <<'PY'
import sys
p, old, new = sys.argv[1:4]
pre = sys.argv[4] if len(sys.argv) > 4 else None
s = open(p, encoding="utf-8").read()
if pre is None:
    assert s.count(old) == 1, ("sub", p, old, s.count(old))
    s = s.replace(old, new)
else:
    L = s.split("\n")
    k = [i for i, l in enumerate(L) if l.startswith(pre)]
    assert len(k) == 1, ("sub prefix", p, pre, len(k))
    assert L[k[0]].count(old) == 1, ("sub in line", p, pre, old, L[k[0]].count(old))
    L[k[0]] = L[k[0]].replace(old, new)
    s = "\n".join(L)
open(p, "w", encoding="utf-8").write(s)
PY
}
# dup FILE LINE-PREFIX: append a copy of the one line starting with LINE-PREFIX right after it.
dup() {
  python3 -I - "$@" <<'PY'
import sys
p, pre = sys.argv[1:3]
L = open(p, encoding="utf-8").read().split("\n")
k = [i for i, l in enumerate(L) if l.startswith(pre)]
assert len(k) == 1, ("dup", p, pre, len(k))
L.insert(k[0] + 1, L[k[0]])
open(p, "w", encoding="utf-8").write("\n".join(L))
PY
}
# del FILE LINE-PREFIX: delete the one line starting with LINE-PREFIX.
del() {
  python3 -I - "$@" <<'PY'
import sys
p, pre = sys.argv[1:3]
L = open(p, encoding="utf-8").read().split("\n")
k = [i for i, l in enumerate(L) if l.startswith(pre)]
assert len(k) == 1, ("del", p, pre, len(k))
del L[k[0]]
open(p, "w", encoding="utf-8").write("\n".join(L))
PY
}

# check_case NAME EXIT TEXT [ARG...]: run the checker (default args: --root <fixture>) and require
# exit status EXIT and a line of its output containing TEXT verbatim.
check_case() {
  local name="$1" expected="$2" text="$3" observed=0
  shift 3
  (($#)) || set -- --root "$F"
  bash "$SCRIPT_DIR/check-register-pins.sh" "$@" >"$F/output" 2>&1 || observed=$?
  if [[ "$observed" != "$expected" ]] || ! grep -qF -- "$text" "$F/output"; then
    echo "FAIL: $name (expected exit $expected with '$text'; observed exit $observed)" >&2
    cat "$F/output" >&2
    failed=$((failed + 1))
    return 0
  fi
  echo "PASS: $name"
  passed=$((passed + 1))
}

m='REGISTER_PIN_MISMATCH:'
reset_fixture
val() { sed -nE "s/^$1=([^[:space:]]*).*/\\1/p" "$2"; }
AGE_V="$(val VERSION "$age")"; AGE_S="$(val SHA256 "$age")"
LS_V="$(val VERSION "$ls")"; LS_S="$(val SHA256 "$ls")"
LS_X="$(sed -nE 's/^[[:space:]]*litestreamSHA256 = "([0-9a-f]{64})".*/\1/p' "$probe")"
HD_V="$(val HERDR_VERSION "$env")"; HD_P="$(val HERDR_PROTOCOL "$env")"; HD_S="$(val HERDR_SHA256 "$env")"
BASE="$(val ATTEMPT_BASE "$env")"; BASE_N="${BASE%@*}"; BASE_D="${BASE##*@sha256:}"
CX_V="$(sed -nE 's/.*"@openai\/codex": "([^"]*)".*/\1/p' "$codex")"
CC_V="$(sed -nE 's/.*"@anthropic-ai\/claude-code": "([^"]*)".*/\1/p' "$claude")"
uses_of() { grep -hoE "uses: $1@[0-9a-f]{40}" "$wfd"/*.yml | head -n1 | sed 's/.*@//'; }
CO="$(uses_of actions/checkout)"; CA="$(uses_of actions/cache)"
UP="$(uses_of actions/upload-artifact)"; DN="$(uses_of actions/download-artifact)"
for v in AGE_V AGE_S LS_V LS_S LS_X HD_V HD_P HD_S BASE_N BASE_D CX_V CC_V CO CA UP DN; do
  [[ -n "${!v}" ]] || { echo "FAIL: could not read $v from the copies" >&2; exit 1; }
done
flip() { tr '0-9a-f' '1-9a-f0' <<<"$1"; }   # another value of the same shape
bump() { sed -E 's/[0-9]+$/9&/' <<<"$1"; }    # another version of the same shape
Z40="$(printf '1%.0s' {1..40})"

check_case 'unmodified copies agree' 0 'check-register-pins: 37 restated pins match'
check_case 'unmodified copies name the rows that state no h1:' 0 'not checked, the row states no h1: github.com/google/pprof'
check_case 'unmodified copies check every Action' 0 '`actions/download-artifact` row commit matches 1 uses: line(s)'

check_case 'empty root is a usage error' 2 'usage:' --root ''
check_case 'nonexistent root is a usage error' 2 'usage:' --root "$F/absent"
check_case 'unknown argument is a usage error' 2 'usage:' --root "$F" --bogus

# --- each row value changed alone ---
reset_fixture; sub "$reg" "age-$AGE_V-" "age-$(bump "$AGE_V")-" '| age CLI ('
check_case 'age CLI row version changed' 1 "$m age CLI row archive version $(bump "$AGE_V") != scripts/live/age-install.sh VERSION $AGE_V"
reset_fixture; sub "$reg" "$AGE_S" "$(flip "$AGE_S")" '| age CLI ('
check_case 'age CLI row SHA-256 changed' 1 "$m age CLI row archive SHA-256 $(flip "$AGE_S") != scripts/live/age-install.sh SHA256 $AGE_S"
reset_fixture; sub "$reg" "litestream-$LS_V-" "litestream-$(bump "$LS_V")-" '| Litestream (separate replication daemon; run by'
check_case 'Litestream row archive version changed' 1 "$m Litestream row archive version $(bump "$LS_V") != scripts/live/litestream-install.sh VERSION"
reset_fixture; sub "$reg" "$LS_S" "$(flip "$LS_S")" '| Litestream (separate replication daemon; run by'
check_case 'Litestream row archive SHA-256 changed' 1 "$m Litestream row archive SHA-256 $(flip "$LS_S") != scripts/live/litestream-install.sh SHA256"
reset_fixture; sub "$reg" "$LS_X" "$(flip "$LS_X")" '| Litestream (separate replication daemon; run by'
check_case 'Litestream row executable SHA-256 changed' 1 "$m Litestream row executable SHA-256 $(flip "$LS_X") != scripts/qualification/early/probe/main.go litestreamSHA256"
reset_fixture; sub "$reg" "| $HD_V," "| $(bump "$HD_V")," '| HerdR (`docker` job'
check_case 'HerdR row version changed' 1 "$m HerdR row version $(bump "$HD_V") != scripts/qualification/early/launcher/env.sh HERDR_VERSION"
reset_fixture; sub "$reg" "protocol $HD_P;" "protocol $(bump "$HD_P");" '| HerdR (`docker` job'
check_case 'HerdR row protocol changed' 1 "$m HerdR row protocol $(bump "$HD_P") != scripts/qualification/early/launcher/env.sh HERDR_PROTOCOL"
reset_fixture; sub "$reg" "$HD_S" "$(flip "$HD_S")" '| HerdR (`docker` job'
check_case 'HerdR row SHA-256 changed' 1 "$m HerdR row SHA-256 $(flip "$HD_S") != scripts/qualification/early/launcher/env.sh HERDR_SHA256"
reset_fixture; sub "$reg" "\`$BASE_N\`" "\`${BASE_N}x\`" '| The attempt base image ('
check_case 'attempt base row image name changed' 1 "$m attempt base image row image name ${BASE_N}x != scripts/qualification/early/launcher/env.sh ATTEMPT_BASE"
reset_fixture; sub "$reg" "$BASE_D" "$(flip "$BASE_D")" '| The attempt base image ('
check_case 'attempt base row index digest changed' 1 "$m attempt base image row index digest $(flip "$BASE_D") != scripts/qualification/early/launcher/env.sh ATTEMPT_BASE"
reset_fixture; sub "$reg" "\`@openai/codex@$CX_V\`" "\`@openai/codex@$(bump "$CX_V")\`" '| Codex CLI (`docker` job'
check_case 'Codex CLI row version changed' 1 "$m Codex CLI row @openai/codex version $(bump "$CX_V") != scripts/qualification/early/launcher/npm/codex-cli/package.json dependencies $CX_V"
reset_fixture; sub "$reg" "\`@openai/codex@$CX_V-linux-x64\`" "\`@openai/codex@$(bump "$CX_V")-linux-x64\`" '| Codex CLI (`docker` job'
check_case 'Codex CLI row platform version changed' 1 "$m Codex CLI row names \`@openai/codex@$(bump "$CX_V")-linux-x64\`, not version $CX_V"
reset_fixture; sub "$reg" "\`@anthropic-ai/claude-code@$CC_V\`" "\`@anthropic-ai/claude-code@$(bump "$CC_V")\`" '| Claude Code (`docker` job'
check_case 'Claude Code row version changed' 1 "$m Claude Code row @anthropic-ai/claude-code version $(bump "$CC_V") != scripts/qualification/early/launcher/npm/claude-code/package.json dependencies $CC_V"
reset_fixture; sub "$reg" "\`@anthropic-ai/claude-code-linux-x64-musl@$CC_V\`" "\`@anthropic-ai/claude-code-linux-x64-musl@$(bump "$CC_V")\`" '| Claude Code (`docker` job'
check_case 'Claude Code row musl package version changed' 1 "$m Claude Code row names \`@anthropic-ai/claude-code-linux-x64-musl@$(bump "$CC_V")\`, not version $CC_V"
for a in checkout:CO cache:CA upload-artifact:UP download-artifact:DN; do
  n="${a%%:*}"; cv="${a##*:}"; c="${!cv}"
  reset_fixture; sub "$reg" "Commit \`$c\`" "Commit \`$(flip "$c")\`" "| \`actions/$n\` ("
  check_case "actions/$n row commit changed" 1 "but the \`actions/$n\` row names commit $(flip "$c")"
done
reset_fixture; sub "$reg" '`h1:r6RSZLFSMm6rzKepZ7ZAYkKCu14f3/Me8c7uKYh7C8c=`' '`h1:r6RSZLFSMm6rzKepZ7ZAYkKCu14f3/Me8c7uKYh7C8d=`' '| `filippo.io/age` ('
check_case 'age module row h1: changed' 1 "$m filippo.io/age row states v1.3.2 h1:r6RSZLFSMm6rzKepZ7ZAYkKCu14f3/Me8c7uKYh7C8d=, but go.sum has h1:r6RSZLFSMm6rzKepZ7ZAYkKCu14f3/Me8c7uKYh7C8c= for v1.3.2"
reset_fixture; sub "$reg" '`v1.64.0`' '`v1.63.0`' '| `modernc.org/sqlite` (SQLite driver; built by'
check_case 'SQLite driver row version changed' 1 "$m modernc.org/sqlite row states v1.63.0, but go.mod requires v1.64.0"
also=$(grep -c 'no line for modernc.org/sqlite v1.63.0' "$F/output" || true)
[[ "$also" == 1 ]] && { echo 'PASS: SQLite driver row version changed also names the go.sum line'; passed=$((passed + 1)); } ||
  { echo 'FAIL: SQLite driver row version changed also names the go.sum line' >&2; failed=$((failed + 1)); }
reset_fixture; sub "$reg" '`v0.56.0`' '`v0.55.0`' '| `golang.org/x/crypto` ('
check_case 'x/crypto row version changed' 1 "$m golang.org/x/crypto row states v0.55.0, but go.mod requires v0.56.0"
reset_fixture; sub "$reg" '`v1.7.1` `h1:GCZVGXdaN8gTqB1Mf' '`v1.7.2` `h1:GCZVGXdaN8gTqB1Mf' '| `modernc.org/libc`, '
check_case 'second module of a multi-module row changed' 1 "$m modernc.org/mathutil row states v1.7.2"
reset_fixture; sub "$reg" '`v0.45.0`, `h1:' '`v0.44.0`, `h1:' '| `golang.org/x/term`, '
check_case 'go.sum-only module row version changed' 1 "$m golang.org/x/term row states v0.44.0 h1:NwWyBmoJCbfTHpxrWoZ9C6/VxOf7ic219I8xZZFdrf0=, but go.sum has no line for golang.org/x/term v0.44.0"

# --- each pin moved alone, its row unchanged ---
reset_fixture; sub "$age" "VERSION=$AGE_V" "VERSION=$(bump "$AGE_V")"
check_case 'age-install.sh VERSION moved' 1 "$m age CLI row archive version $AGE_V != scripts/live/age-install.sh VERSION $(bump "$AGE_V")"
reset_fixture; sub "$age" "SHA256=$AGE_S" "SHA256=$(flip "$AGE_S")"
check_case 'age-install.sh SHA256 moved' 1 "$m age CLI row archive SHA-256 $AGE_S != scripts/live/age-install.sh SHA256 $(flip "$AGE_S")"
reset_fixture; sub "$ls" "VERSION=$LS_V" "VERSION=$(bump "$LS_V")"
check_case 'litestream-install.sh VERSION moved' 1 "$m Litestream row archive version $LS_V != scripts/live/litestream-install.sh VERSION $(bump "$LS_V")"
reset_fixture; sub "$ls" "SHA256=$LS_S" "SHA256=$(flip "$LS_S")"
check_case 'litestream-install.sh SHA256 moved' 1 "$m Litestream row archive SHA-256 $LS_S != scripts/live/litestream-install.sh SHA256 $(flip "$LS_S")"
reset_fixture; sub "$probe" "\"$LS_X\"" "\"$(flip "$LS_X")\""
check_case 'litestreamSHA256 moved' 1 "$m Litestream row executable SHA-256 $LS_X != scripts/qualification/early/probe/main.go litestreamSHA256 $(flip "$LS_X")"
reset_fixture; sub "$env" "HERDR_VERSION=$HD_V" "HERDR_VERSION=$(bump "$HD_V")"
check_case 'HERDR_VERSION moved' 1 "$m HerdR row version $HD_V != scripts/qualification/early/launcher/env.sh HERDR_VERSION $(bump "$HD_V")"
reset_fixture; sub "$env" "HERDR_PROTOCOL=$HD_P" "HERDR_PROTOCOL=$(bump "$HD_P")"
check_case 'HERDR_PROTOCOL moved' 1 "$m HerdR row protocol $HD_P != scripts/qualification/early/launcher/env.sh HERDR_PROTOCOL $(bump "$HD_P")"
reset_fixture; sub "$env" "HERDR_SHA256=$HD_S" "HERDR_SHA256=$(flip "$HD_S")"
check_case 'HERDR_SHA256 moved' 1 "$m HerdR row SHA-256 $HD_S != scripts/qualification/early/launcher/env.sh HERDR_SHA256 $(flip "$HD_S")"
reset_fixture; sub "$env" "@sha256:$BASE_D" "@sha256:$(flip "$BASE_D")"
check_case 'ATTEMPT_BASE digest moved' 1 "$m attempt base image row index digest $BASE_D != scripts/qualification/early/launcher/env.sh ATTEMPT_BASE $(flip "$BASE_D")"
reset_fixture; sub "$env" "ATTEMPT_BASE=$BASE_N@" "ATTEMPT_BASE=${BASE_N}x@"
check_case 'ATTEMPT_BASE image name moved' 1 "$m attempt base image row image name $BASE_N != scripts/qualification/early/launcher/env.sh ATTEMPT_BASE ${BASE_N}x"
reset_fixture; sub "$codex" "\"$CX_V\"" "\"$(bump "$CX_V")\""
check_case 'Codex CLI package.json moved' 1 "$m Codex CLI row @openai/codex version $CX_V != scripts/qualification/early/launcher/npm/codex-cli/package.json dependencies $(bump "$CX_V")"
reset_fixture; sub "$claude" "\"$CC_V\"" "\"$(bump "$CC_V")\""
check_case 'Claude Code package.json moved' 1 "$m Claude Code row @anthropic-ai/claude-code version $CC_V != scripts/qualification/early/launcher/npm/claude-code/package.json dependencies $(bump "$CC_V")"
reset_fixture; sub "$wfd/probe-reaper.yml" "actions/checkout@$CO" "actions/checkout@$Z40"
check_case "probe-reaper.yml's checkout moved" 1 "$m .github/workflows/probe-reaper.yml:"
grep -qF "uses actions/checkout@$Z40, but the \`actions/checkout\` row names commit $CO" "$F/output" &&
  { echo "PASS: probe-reaper.yml's checkout moved names both commits"; passed=$((passed + 1)); } ||
  { echo "FAIL: probe-reaper.yml's checkout moved names both commits" >&2; failed=$((failed + 1)); }
reset_fixture; sub "$wfd/go-checks.yml" "actions/cache@$CA # v6.1.0
        with:
          path: ~/go/pkg/mod
          key: go-mod-\${{ runner.os }}-\${{ hashFiles('go.sum') }}
      - name: Record" "actions/cache@$Z40 # v6.1.0
        with:
          path: ~/go/pkg/mod
          key: go-mod-\${{ runner.os }}-\${{ hashFiles('go.sum') }}
      - name: Record"
check_case "one of go-checks.yml's five cache lines moved" 1 "uses actions/cache@$Z40, but the \`actions/cache\` row names commit $CA"
reset_fixture; sub "$wfd/live-probe.yml" "actions/upload-artifact@$UP # v7.0.2
        with:
          name: derive-record" "actions/upload-artifact@$Z40 # v7.0.2
        with:
          name: derive-record"
check_case "one of live-probe.yml's three upload-artifact lines moved" 1 "uses actions/upload-artifact@$Z40, but the \`actions/upload-artifact\` row names commit $UP"
reset_fixture; sub "$wfd/live-probe.yml" "actions/download-artifact@$DN" "actions/download-artifact@$Z40"
check_case "live-probe.yml's download-artifact moved" 1 "uses actions/download-artifact@$Z40, but the \`actions/download-artifact\` row names commit $DN"
reset_fixture; sub "$gosum" 'filippo.io/age v1.3.2 h1:r6RSZLFSMm6rzKepZ7ZAYkKCu14f3/Me8c7uKYh7C8c=' 'filippo.io/age v1.3.2 h1:r6RSZLFSMm6rzKepZ7ZAYkKCu14f3/Me8c7uKYh7C8d='
check_case 'go.sum h1: moved' 1 "$m filippo.io/age row states v1.3.2 h1:r6RSZLFSMm6rzKepZ7ZAYkKCu14f3/Me8c7uKYh7C8c=, but go.sum has h1:r6RSZLFSMm6rzKepZ7ZAYkKCu14f3/Me8c7uKYh7C8d= for v1.3.2"
reset_fixture; sub "$gomod" 'modernc.org/sqlite v1.64.0' 'modernc.org/sqlite v1.65.0'
check_case 'go.mod requirement moved, go.sum still holding the old line' 1 "$m modernc.org/sqlite row states v1.64.0, but go.mod requires v1.65.0"

# --- Actions with no row, rows with no Action ---
reset_fixture; sub "$wfd/docs-checks.yml" "      - name: File-mode enforcement probe" "      - uses: actions/setup-go@$Z40
      - name: File-mode enforcement probe"
check_case 'a fifth Action with no row fails' 1 "$m no \`actions/setup-go\` row in docs/reference/source-register.md"
reset_fixture; del "$reg" '| `actions/upload-artifact` ('
check_case 'upload-artifact row deleted' 1 "$m no \`actions/upload-artifact\` row in docs/reference/source-register.md"
reset_fixture; del "$reg" '| `actions/download-artifact` ('
check_case 'download-artifact row deleted' 1 "$m no \`actions/download-artifact\` row in docs/reference/source-register.md"
reset_fixture; del "$wfd/live-probe.yml" "        uses: actions/download-artifact@$DN"
check_case 'a row whose Action no workflow uses fails' 1 "$m no uses: line in .github/workflows/ for \`actions/download-artifact\`, which has an inventory row"
reset_fixture; dup "$reg" '| `actions/cache` ('
check_case 'repeated Action row fails' 1 "$m more than one \`actions/cache\` row in docs/reference/source-register.md"
reset_fixture; sub "$wfd/probe-reaper.yml" "uses: actions/checkout@$CO" "uses: actions/checkout@v7"
check_case 'a uses: line at a tag fails' 1 "probe-reaper.yml:40: uses: line is not 'uses: owner/repo@<40-hex commit>'"
reset_fixture; sub "$wfd/main-checks.yml" "uses: ./.github/workflows/go-checks.yml" "uses: ./.github/workflows/other.yml"
check_case 'another local uses: fails' 1 "main-checks.yml:36: uses: line is not 'uses: owner/repo@<40-hex commit>'"
reset_fixture; sub "$wfd/probe-reaper.yml" "uses: actions/checkout@$CO # v7.0.1" "uses: \"actions/checkout@$CO\" # v7.0.1"
check_case 'a quoted uses: value is read' 0 '`actions/checkout` row commit matches 15 uses: line(s)'
reset_fixture; sub "$wfd/probe-reaper.yml" "        uses: actions/checkout@$CO # v7.0.1" "        { uses: actions/checkout@$Z40 }"
check_case 'a flow-style uses: is refused, not skipped' 1 "probe-reaper.yml:40: uses: line is not 'uses: owner/repo@<40-hex commit>'"
reset_fixture; sub "$wfd/probe-reaper.yml" "        uses: actions/checkout@$CO # v7.0.1" "        uses: actions/checkout@$CO # v7.0.1
        # uses: actions/checkout@$Z40"
check_case 'a commented-out uses: line is ignored' 0 '`actions/checkout` row commit matches 15 uses: line(s)'
reset_fixture; sub "$reg" "Commit \`$CA\`" "Commit \`$(tr 'a-f' 'A-F' <<<"$CA")\`" '| `actions/cache` ('
check_case 'malformed row commit fails' 1 "$m commit in the \`actions/cache\` row is malformed"
reset_fixture; rm -r -- "$wfd"
check_case 'no workflow files fails' 1 "$m no workflow files in"

# --- fail closed: rows ---
reset_fixture; dup "$reg" '| age CLI ('
check_case 'repeated age CLI row fails' 1 "$m more than one age CLI row in docs/reference/source-register.md"
reset_fixture; del "$reg" '| HerdR (`docker` job'
check_case 'missing HerdR row fails' 1 "$m no HerdR row in docs/reference/source-register.md"
reset_fixture; sub "$reg" '### Current dependency inventory' '### Dependency inventory'
check_case 'missing inventory heading fails' 1 "$m 0 '### Current dependency inventory' headings"
reset_fixture; sub "$reg" " | MIT ([S65](#source-s65)) | " " | MIT ([S65](#source-s65)) | extra | " '| `actions/cache` ('
check_case 'a row with a sixth cell fails' 1 "$m table line with 6 cells, not 5"
reset_fixture; sub "$reg" "SHA-256 \`$AGE_S\`" "SHA-256 \`$AGE_S\` and SHA-256 \`$(flip "$AGE_S")\`" '| age CLI ('
check_case 'second SHA-256 in the age CLI row fails' 1 "$m 2 SHA-256 values in the age CLI row, not 1"
reset_fixture; sub "$reg" "SHA-256 \`$HD_S\`" "SHA-256 \`$(tr 'a-f' 'A-F' <<<"$HD_S")\`" '| HerdR (`docker` job'
check_case 'malformed row SHA-256 fails' 1 "$m SHA-256 in the HerdR row is malformed"
reset_fixture; sub "$reg" "\`$BASE_N\`, index digest" "\`$BASE_N\` index digest" '| The attempt base image ('
check_case 'an attempt base row in another shape fails' 1 "$m no leading '\`<image>\`, index digest \`sha256:<hex>\`' in the attempt base image row"
reset_fixture; sub "$reg" "\`@openai/codex@$CX_V\`" "\`@openai/codex@$CX_V\` and \`@openai/codex@$CX_V\`" '| Codex CLI (`docker` job'
check_case 'a repeated package version in a row fails' 1 "$m more than one \`@openai/codex@<version>\` in the Codex CLI row"

# --- fail closed: pins ---
reset_fixture; del "$age" 'SHA256='
check_case 'missing age-install.sh SHA256 fails' 1 "$m no SHA256 assignment in scripts/live/age-install.sh"
reset_fixture; sub "$ls" "VERSION=$LS_V" "VERSION=$LS_V
  VERSION=$(bump "$LS_V")"
check_case 'a second VERSION assignment fails' 1 "$m more than one VERSION assignment in scripts/live/litestream-install.sh"
reset_fixture; sub "$env" "HERDR_SHA256=$HD_S" "export HERDR_SHA256=$HD_S"
check_case 'an exported pin is not a plain assignment' 1 "$m HERDR_SHA256 in scripts/qualification/early/launcher/env.sh is not a plain top-level assignment"
reset_fixture; sub "$age" "SHA256=$AGE_S" "SHA256=$(tr 'a-f' 'A-F' <<<"$AGE_S")"
check_case 'malformed pin fails' 1 "$m SHA256 in scripts/live/age-install.sh is malformed"
reset_fixture; sub "$claude" "\"$CC_V\"" "\"^$CC_V\""
check_case 'an npm range is not a pin' 1 "$m @anthropic-ai/claude-code version in scripts/qualification/early/launcher/npm/claude-code/package.json is malformed: '^$CC_V'"
reset_fixture; sub "$codex" '"dependencies": {' '"dependencies": {"left-pad": "1.3.0", '
check_case 'a second npm dependency fails' 1 "$m the dependencies of scripts/qualification/early/launcher/npm/codex-cli/package.json are not exactly @openai/codex"
reset_fixture; sub "$probe" "litestreamSHA256 = \"$LS_X\"" "litestreamSHA256 = strings.ToLower(\"$LS_X\")"
check_case 'a computed litestreamSHA256 fails' 1 "$m litestreamSHA256 in scripts/qualification/early/probe/main.go is not a string constant"
reset_fixture; rm "$env"
check_case 'missing env.sh fails' 1 "$m missing $env"

# --- fail closed: Go modules ---
reset_fixture; sub "$reg" '`h1:p575VVQ6ted4pL+it6M00V/f2qTZITO0zgmdKCkd5+A=`' '`h1:p575VVQ6ted4pL`' '| `filippo.io/hpke` ('
check_case 'malformed module h1: fails' 1 "$m filippo.io/hpke h1: in its row is malformed: 'h1:p575VVQ6ted4pL'"
reset_fixture; del "$reg" '| `filippo.io/hpke` ('
check_case 'a go.mod module with no row fails' 1 "$m go.mod requires filippo.io/hpke, and no inventory row names it"
reset_fixture; dup "$reg" '| `filippo.io/hpke` ('
check_case 'a module named by two rows fails' 1 "$m filippo.io/hpke is named by 2 inventory rows, not one"
reset_fixture; sub "$reg" '| `filippo.io/edwards25519`, ' '| `filippo.io/hpke`, `filippo.io/edwards25519`, '
del "$reg" '| `filippo.io/hpke` ('
check_case 'a go.mod module named only by a row with no h1: fails' 1 "$m go.mod requires filippo.io/hpke, and its row states no version-and-h1: pair for it"
reset_fixture; sub "$reg" '| `golang.org/x/term`, `c2sp.org/CCTV/age` (' '| `golang.org/x/term`, `c2sp.org/CCTV/age`, `golang.org/x/net` ('
check_case 'a row naming more modules than pairs fails' 1 "$m the row for golang.org/x/term, c2sp.org/CCTV/age, golang.org/x/net names 3 modules but states 2 version-and-h1: pairs"
reset_fixture; sub "$reg" '`v1.6.0` `h1:' '`h1:' '| `modernc.org/libc`, '
check_case 'an h1: with no version beside it fails' 1 "$m the row for modernc.org/libc, modernc.org/mathutil, modernc.org/memory, github.com/google/uuid, github.com/dustin/go-humanize, github.com/remyoudompheng/bigfft states 6 h1: values but pairs 5 with a version"
reset_fixture; sub "$gosum" 'golang.org/x/sync v0.24.0 h1:' 'golang.org/x/sync v0.24.0 sha1:'
check_case 'an unreadable go.sum line fails' 1 "$m unreadable go.sum line: 'golang.org/x/sync v0.24.0 sha1:"
reset_fixture; sub "$gomod" '	filippo.io/age v1.3.2' '	filippo.io/age v1.3.2 extra'
check_case 'an unreadable go.mod require line fails' 1 "$m unreadable require line in go.mod: 'filippo.io/age v1.3.2 extra'"
reset_fixture; sub "$gomod" '	golang.org/x/sys v0.49.0' '	golang.org/x/sys v0.49.0
	golang.org/x/sys v0.49.0'
check_case 'a module go.mod requires twice fails' 1 "$m go.mod requires golang.org/x/sys more than once"

# --- cases added by the implementer's own mutation sweep of the checker ---
reset_fixture; sub "$reg" '### Vulnerability disposition' '### Current dependency inventory'
check_case 'a second inventory heading fails' 1 "$m 2 '### Current dependency inventory' headings"
reset_fixture; del "$reg" '| Tool | Exact identity (observed) |'
check_case 'a missing table header fails' 1 "$m 1 table headers under '### Current dependency inventory', not 2"
reset_fixture; sub "$reg" '| `actions/cache` (CI module cache only; not in the build output) |' '|`actions/cache` (CI module cache only; not in the build output) |'
check_case 'an unreadable table line fails' 1 "$m unreadable table line in docs/reference/source-register.md: |\`actions/cache\`"
reset_fixture; sub "$reg" "SHA-256 \`$HD_S\`" "SHA-256 \`$HD_S\`, SHA-256 \`$(flip "$HD_S")\`" '| HerdR (`docker` job'
check_case 'second SHA-256 in the HerdR row fails' 1 "$m 2 SHA-256 values in the HerdR row, not 1"
reset_fixture; sub "$reg" "SHA-256 \`$LS_X\`" "SHA-256 \`$LS_X\` (once SHA-256 \`$(flip "$LS_X")\`)" '| Litestream (separate replication daemon; run by'
check_case 'third SHA-256 in the Litestream row fails' 1 "$m 3 SHA-256 values in the Litestream row, not 2"
reset_fixture; sub "$reg" "Node.js v22" "sha256:$(flip "$BASE_D"), Node.js v22" '| The attempt base image ('
check_case 'second sha256: in the attempt base row fails' 1 "$m 2 sha256: digests in the attempt base image row, not 1"
reset_fixture; sub "$age" "SHA256=$AGE_S" "SHA256=$AGE_S
SHA256+=x"
check_case 'an appending assignment counts as a second pin' 1 "$m more than one SHA256 assignment in scripts/live/age-install.sh"
reset_fixture; printf '%s\n' 'require example.com/extra v1.0.0' >>"$gomod"
check_case 'a one-line require is read' 1 "$m go.mod requires example.com/extra, and no inventory row names it"
reset_fixture; sed -i '$d' "$gomod"; [[ "$(tail -n1 "$gomod")" != ")" ]] || sed -i '$d' "$gomod"
check_case 'an unclosed require block fails' 1 "$m go.mod's require block is not closed"
reset_fixture; sub "$reg" '`v0.4.0`, `h1:' '`0.4.0`, `h1:' '| `filippo.io/hpke` ('
check_case 'malformed module version fails' 1 "$m filippo.io/hpke version in its row is malformed: '0.4.0'"
reset_fixture; sub "$wfd/probe-reaper.yml" "actions/checkout@$CO" "actions/checkout@$Z40"; mv "$wfd/probe-reaper.yml" "$wfd/probe-reaper.yaml"
check_case 'a .yaml workflow is read' 1 "$m .github/workflows/probe-reaper.yaml:40: uses actions/checkout@$Z40"

reset_fixture; sub "$reg" "\`age-$AGE_V-linux-amd64.tar.gz\`" "\`age-$AGE_V-linux-amd64.tar.gz\` (was \`age-$AGE_V-linux-amd64.tar.gz\`)" '| age CLI ('
check_case 'a repeated archive name in the age CLI row fails' 1 "$m more than one age-<version>-linux-amd64.tar.gz archive in the age CLI row"
reset_fixture; sub "$probe" "litestreamSHA256 = \"$LS_X\"" "litestreamSHA256 = \"$LS_X\"
	litestreamSHA256 = \"$LS_X\""
check_case 'a second litestreamSHA256 definition fails' 1 "$m more than one litestreamSHA256 definition in scripts/qualification/early/probe/main.go"

# --- review round 1, C1: every spelling that sets a pin, not only NAME= ---
F1L='func checkLitestream(path string) (string, error) {'
for spell in 'true && VERSION=v0.0.1' 'read -r VERSION <<<v0.0.1' 'printf -v VERSION %s v0.0.1' 'for VERSION in v0.0.1; do :; done' 'unset VERSION'; do
  reset_fixture; sub "$age" "SHA256=$AGE_S" "SHA256=$AGE_S
$spell"
  check_case "a pin reset by '$spell' fails" 1 "$m scripts/live/age-install.sh:13: names VERSION outside its one definition"
done
reset_fixture; sub "$env" "HERDR_PROTOCOL=$HD_P" "HERDR_PROTOCOL=$HD_P; HERDR_SHA256=$(flip "$HD_S")"
check_case 'a pin set after ; on another pin line fails' 1 "$m scripts/qualification/early/launcher/env.sh:5: names HERDR_SHA256 outside its one definition"
reset_fixture; sub "$age" "SHA256=$AGE_S" "SHA256=$AGE_S
echo \" #\"; VERSION=v0.0.1"
check_case 'a trailing # inside quotes does not hide a reset' 1 "$m scripts/live/age-install.sh:13: names VERSION outside its one definition"
reset_fixture; sub "$age" "SHA256=$AGE_S" "SHA256=$AGE_S
echo \"\$VERSION \${SHA256}\" '\$VERSION'
NOTE=plain   # reads VERSION and SHA256 only"
check_case 'reads, and a plain assignment comment naming a pin, are not refused' 0 'check-register-pins: 37 restated pins match'
reset_fixture; sub "$probe" "$F1L" "$F1L
	var litestreamSHA256 string = \"$(flip "$LS_X")\""
check_case 'litestreamSHA256 shadowed by var fails' 1 "declares or assigns litestreamSHA256 outside its one definition: 'var litestreamSHA256 string"
reset_fixture; sub "$probe" "$F1L" "$F1L
	litestreamSHA256, _ := \"$(flip "$LS_X")\", 0"
check_case 'litestreamSHA256 shadowed by a tuple := fails' 1 "declares or assigns litestreamSHA256 outside its one definition: 'litestreamSHA256, _ :="
reset_fixture; sub "$probe" "$F1L" "func checkLitestream(path string, litestreamSHA256 string) (string, error) {"
check_case 'litestreamSHA256 shadowed by a parameter fails' 1 "declares or assigns litestreamSHA256 outside its one definition: 'func checkLitestream(path string, litestreamSHA256 string)"
reset_fixture; printf '%s\n' 'package main' '' 'func init() { _ = 0 }' 'var litestreamSHA256x = 0' 'func shadow() { var litestreamSHA256 = "x"; _ = litestreamSHA256 }' >"$(dirname "$probe")/zz_shadow.go"
check_case 'a shadow in another file of the package fails' 1 "scripts/qualification/early/probe/zz_shadow.go:5: declares or assigns litestreamSHA256"
reset_fixture; printf '%s\n' 'package main' 'func shadow() { var litestreamSHA256 = "x"; _ = litestreamSHA256 }' >"$(dirname "$probe")/zz_shadow_test.go"
check_case 'a test file of the package is not read' 0 'check-register-pins: 37 restated pins match'
reset_fixture; sub "$probe" 'litestreamVersion = "'"$LS_V"'"' 'litestreamVersion = "'"$(bump "$LS_V")"'"'
check_case 'litestreamVersion moved' 1 "$m Litestream row archive version $LS_V != scripts/qualification/early/probe/main.go litestreamVersion $(bump "$LS_V")"

# --- review round 1, C2: a key a YAML loader reads as uses that the line reader would not ---
reset_fixture; sub "$wfd/probe-reaper.yml" "        uses: actions/checkout@$CO # v7.0.1" "        \"use\\x73\": actions/checkout@$Z40"
check_case 'a double-quoted escaped uses key fails' 1 "probe-reaper.yml:40: a quoted, explicit (? or :) or alias mapping key is not read"
reset_fixture; sub "$wfd/probe-reaper.yml" "        uses: actions/checkout@$CO # v7.0.1" "        \"use\\u0073\": actions/checkout@$Z40"
check_case 'a unicode-escaped uses key fails' 1 "probe-reaper.yml:40: a quoted, explicit (? or :) or alias mapping key is not read"
reset_fixture; sub "$wfd/probe-reaper.yml" "        uses: actions/checkout@$CO # v7.0.1" "        ? uses
        : actions/checkout@$Z40"
check_case 'an explicit ? key fails' 1 "probe-reaper.yml:40: a quoted, explicit (? or :) or alias mapping key is not read"
grep -qF 'probe-reaper.yml:41: a quoted, explicit' "$F/output" &&
  { echo 'PASS: an explicit : value line fails too'; passed=$((passed + 1)); } ||
  { echo 'FAIL: an explicit : value line fails too' >&2; failed=$((failed + 1)); }
reset_fixture; sub "$wfd/probe-reaper.yml" "        uses: actions/checkout@$CO # v7.0.1" "        *k : actions/checkout@$Z40"
check_case 'an alias used as a key fails' 1 "probe-reaper.yml:40: a quoted, explicit (? or :) or alias mapping key is not read"
reset_fixture; sub "$wfd/probe-reaper.yml" "        uses: actions/checkout@$CO # v7.0.1" "        with: { \"use\\x73\": actions/checkout@$Z40 }"
check_case 'a quoted key inside a flow mapping fails' 1 "probe-reaper.yml:40: a quoted, explicit (? or :) or alias mapping key is not read"

reset_fixture; sub "$wfd/probe-reaper.yml" "        uses: actions/checkout@$CO # v7.0.1" "        Uses: actions/checkout@$Z40"
check_case 'a uses key in another case is refused, not skipped' 1 "probe-reaper.yml:40: uses: line is not 'uses: owner/repo@<40-hex commit>'"
reset_fixture; python3 -I - "$wfd/probe-reaper.yml" "$CO" "$Z40" <<'PY'
import sys
p, co, z = sys.argv[1:4]
s = open(p, encoding="utf-8").read()
old = "        uses: actions/checkout@" + co + " # v7.0.1"
assert s.count(old) == 1
s = s.replace(old, "        uses: actions/checkout@" + co + " # v7.0.1" + chr(0x2028) + '        "use' + chr(92) + 'x73": actions/checkout@' + z)
open(p, "w", encoding="utf-8").write(s)
PY
check_case 'a line separator inside a workflow line fails' 1 "probe-reaper.yml: holds a NEL, LS or PS character"
reset_fixture; python3 -I - "$wfd/probe-reaper.yml" "$CO" "$Z40" <<'PY'
import sys
p, co, z = sys.argv[1:4]
s = open(p, encoding="utf-8").read()
old = "        uses: actions/checkout@" + co + " # v7.0.1"
assert s.count(old) == 1
s = s.replace(old, "        name: x" + chr(13) + '        "use' + chr(92) + 'x73": actions/checkout@' + z)
open(p, "w", encoding="utf-8", newline="").write(s)
PY
check_case 'a lone carriage return starts a line the reader reads' 1 "a quoted, explicit (? or :) or alias mapping key is not read: \"use"

# --- review round 2, C5: bash comments, quote and escape removal, Go name lists before a type ---
reset_fixture; sub "$age" "SHA256=$AGE_S" "SHA256=$AGE_S
echo done   # a comment on a line that is not a plain assignment names VERSION"
check_case 'a comment on a command line is read' 1 "$m scripts/live/age-install.sh:13: names VERSION outside its one definition"
reset_fixture; sub "$age" "SHA256=$AGE_S" "SHA256=$AGE_S
true a\\ #; VERSION=v0.0.1"
check_case 'a # after an escaped space does not hide a reset (X1)' 1 "$m scripts/live/age-install.sh:13: names VERSION outside its one definition"
reset_fixture; sub "$age" "SHA256=$AGE_S" "SHA256=$AGE_S
true \${PATH:+ #}; VERSION=v0.0.1"
check_case 'a # inside \${...} does not hide a reset (X2)' 1 "$m scripts/live/age-install.sh:13: names VERSION outside its one definition"
reset_fixture; sub "$env" "HERDR_SHA256=$HD_S" "HERDR_SHA256=$HD_S
NOTE=a\\ #; HERDR_SHA256=$(flip "$HD_S")"
check_case 'an escaped space in an assignment does not start a comment (X5)' 1 "$m scripts/qualification/early/launcher/env.sh:8: names HERDR_SHA256 outside its one definition"
reset_fixture; sub "$age" "SHA256=$AGE_S" "SHA256=$AGE_S
printf -v VERSIO\\N %s v0.0.1"
check_case 'a name spelled with a backslash is read (X3)' 1 "$m scripts/live/age-install.sh:13: names VERSION outside its one definition"
reset_fixture; sub "$age" "SHA256=$AGE_S" "SHA256=$AGE_S
declare \"VER\"SION=v0.0.1"
check_case 'a name spelled across quotes is read (X4)' 1 "$m scripts/live/age-install.sh:13: names VERSION outside its one definition"
reset_fixture; sub "$age" "SHA256=$AGE_S" "SHA256=$AGE_S
declare \$'VER\\x53ION=v0.0.1'"
check_case "a \$'...' string in a pin file fails (X6)" 1 "$m scripts/live/age-install.sh:13: a \$' or \$\" string is not read in a pin file"
reset_fixture; sub "$age" "SHA256=$AGE_S" "SHA256=$AGE_S
echo \$\"VERSION\""
check_case "a \$\"...\" string in a pin file fails" 1 "$m scripts/live/age-install.sh:13: a \$' or \$\" string is not read in a pin file"
reset_fixture; sub "$probe" "got != litestreamSHA256 {" "func(litestreamSHA256, _ string) bool { return got != litestreamSHA256 }(\"$(flip "$LS_X")\", \"\") {"
check_case 'a parameter list naming litestreamSHA256 before a type fails (G4)' 1 "declares or assigns litestreamSHA256 outside its one definition: 'if func(litestreamSHA256, _ string)"
reset_fixture; sub "$probe" "$F1L" "$F1L
	var litestreamSHA256, _ string"
check_case 'a var list naming litestreamSHA256 before a type fails (G6)' 1 "declares or assigns litestreamSHA256 outside its one definition: 'var litestreamSHA256, _ string'"
reset_fixture; sub "$probe" "$F1L" "$F1L
	var litestreamSHA256 (string)"
check_case 'a name followed by ( fails' 1 "declares or assigns litestreamSHA256 outside its one definition: 'var litestreamSHA256 (string)'"

echo "test-check-register-pins: $passed cases passed, $failed failed"
((failed == 0))
