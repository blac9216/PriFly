#!/usr/bin/env bash
# live-probe.yml's derive job (probe rehearsal or q12-derive), on a standard runner with no secret. It installs
# the input versions of HerdR, Codex CLI and Claude Code into DIR, records each version and digest, their
# --help output, the container engine's argv and API version, and the cgroup mode. No harness is signed in.
# Usage: derive.sh --herdr V --codex V --claude V --out DIR
# Sources: HerdR from its GitHub release asset herdr-linux-x86_64 at tag vV. herdr.dev/latest.json, the
# manifest HerdR's install script and `herdr update` read, publishes a SHA-256 per asset for the current
# release and, under its releases object, for some earlier ones (0.8.0, 0.8.2 and 0.9.0 to 0.9.5 on
# 2026-12-11), but this script does not read it: the digest recorded here is the downloaded asset's. Whoever
# moves env.sh's HERDR_SHA256 from this record compares that digest by hand with the manifest's entry for
# the derived version, where it has one (S70 in docs/reference/source-register.md). Codex CLI and
# Claude Code from npm (@openai/codex, @anthropic-ai/claude-code), recording the registry's dist.integrity
# and the sha256 of the installed entry point. The provisional launcher argv for #221 is drafted from this
# record; this job does not invent one.
# Output: DIR/versions.json and DIR/help/, DIR/engine.txt, DIR/cgroup.txt.
# Exit: 0; non-zero when an install failed, or 1 when a tool does not report its input version.
set -euo pipefail
[[ $# -eq 8 && "$1 $3 $5 $7" == "--herdr --codex --claude --out" ]] ||
  { echo "usage: derive.sh --herdr V --codex V --claude V --out DIR" >&2; exit 2; }
HV="$2" CV="$4" LV="$6" OUT="$8"
for v in "$HV" "$CV" "$LV"; do [[ "$v" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "derive: versions are X.Y.Z"; exit 2; }; done
mkdir -p "$OUT/help" "$OUT/bin" "$OUT/npm"
exec 3>&1 >"$OUT/derive.log" 2>&1
curl -fsSL --proto '=https' --proto-redir '=https' -o "$OUT/bin/herdr" \
  "https://github.com/herdrdev/herdr/releases/download/v$HV/herdr-linux-x86_64"
chmod +x "$OUT/bin/herdr"
npm install --prefix "$OUT/npm" --no-audit --no-fund "@openai/codex@$CV" "@anthropic-ai/claude-code@$LV"
codex="$OUT/npm/node_modules/.bin/codex" claude="$OUT/npm/node_modules/.bin/claude"
got() { "$1" --version 2>&1 | head -n1; }
jq -n --arg hv "$HV" --arg cv "$CV" --arg lv "$LV" \
  --arg hgot "$(got "$OUT/bin/herdr")" --arg cgot "$(got "$codex")" --arg lgot "$(got "$claude")" \
  --arg hsum "$(sha256sum "$OUT/bin/herdr" | cut -d' ' -f1)" \
  --arg csum "$(sha256sum "$(readlink -f "$codex")" | cut -d' ' -f1)" \
  --arg lsum "$(sha256sum "$(readlink -f "$claude")" | cut -d' ' -f1)" \
  --arg cint "$(npm view "@openai/codex@$CV" dist.integrity)" --arg lint "$(npm view "@anthropic-ai/claude-code@$LV" dist.integrity)" \
  --arg date "$(date -u +%Y-%m-%dT%H:%M:%SZ)" --arg run "${GITHUB_SERVER_URL:-}/${GITHUB_REPOSITORY:-}/actions/runs/${GITHUB_RUN_ID:-local}" '
  {derived_at: $date, run: $run, tools: [
    {name: "herdr", requested: $hv, reported: $hgot, source: "github.com/herdrdev/herdr release v\($hv) herdr-linux-x86_64", sha256: $hsum},
    {name: "codex-cli", requested: $cv, reported: $cgot, source: "npm @openai/codex@\($cv)", integrity: $cint, entry_sha256: $csum},
    {name: "claude-code", requested: $lv, reported: $lgot, source: "npm @anthropic-ai/claude-code@\($lv)", integrity: $lint, entry_sha256: $lsum}]}' >"$OUT/versions.json"
"$OUT/bin/herdr" --help >"$OUT/help/herdr.txt" 2>&1 || true
"$codex" --help >"$OUT/help/codex.txt" 2>&1 || true
"$claude" --help >"$OUT/help/claude.txt" 2>&1 || true
{ docker version --format '{{json .}}'; echo "dockerd argv: $(ps -o args= -C dockerd)"; } >"$OUT/engine.txt" 2>&1 || true
{ echo "cgroup: $(stat -fc %T /sys/fs/cgroup)"; uname -a; } >"$OUT/cgroup.txt"
rm -rf "${OUT:?}/npm" "${OUT:?}/bin"
fail=0
for t in herdr:"$HV" codex-cli:"$CV" claude-code:"$LV"; do
  jq -e --arg n "${t%%:*}" --arg v "${t#*:}" '.tools[] | select(.name == $n) | .reported | contains($v)' "$OUT/versions.json" >/dev/null ||
    { echo "derive: ${t%%:*} does not report version ${t#*:}" >&3; fail=1; }
done
echo "derive: exit $fail" >&3
exit "$fail"
