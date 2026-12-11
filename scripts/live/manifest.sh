#!/usr/bin/env bash
# Builds an early-environment manifest (schemas/qualification/early-environment.json) for one live-probe run
# from environment variables that hold references only, never secret values, then runs preflight.sh on it.
# The harness versions are not inputs: they are the schema's own harness_version constants, so the manifest
# names the versions preflight.sh and result.go accept. Missing values are left out, so preflight.sh holds
# (exit 10..13) rather than this script guessing them.
# Usage: manifest.sh --out FILE
# Variables (each a reference in the schema's ref form unless noted):
#   MF_HOST_RESERVATION_REF  the P1a record: instance id plus run id
#   MF_HOST_REF  MF_ENGINE_SOCKET (path)  MF_WORKSPACE_ROOT (path)  MF_BUCKET_REF  MF_PREFIX (prifly-ISSUE-RUN/)
#   MF_BOOTSTRAP_IDENTITY_REF
#   MF_CODEX_MODEL  MF_CODEX_EFFORT  MF_CODEX_ACCOUNT_REF  MF_CLAUDE_MODEL  MF_CLAUDE_EFFORT  MF_CLAUDE_ACCOUNT_REF
#   MF_CRED_R2  MF_CRED_CODEX  MF_CRED_CLAUDE   names of the environment secrets that hold each credential
#   MF_AUTHORIZATION_REF  the https link to the owner's test-mutation authorization (#38)
# Exit: preflight.sh's code (0 every reference named, which is not a PASS); 2 usage or schema unreadable.
set -euo pipefail
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$HERE/../.."
SCHEMA="$ROOT/schemas/qualification/early-environment.json"
[[ $# -eq 2 && "$1" == --out ]] || { echo "usage: manifest.sh --out FILE" >&2; exit 2; }
OUT="$2"
read -r CODEX_V CLAUDE_V < <(jq -r '[.properties.subscription_tuples.allOf[].contains.properties
  | {(.harness.const): .harness_version.const}] | add | "\(.["codex-cli"]) \(.["claude-code"])"' "$SCHEMA") ||
  { echo "manifest: cannot read the harness_version constants from $SCHEMA" >&2; exit 2; }
jq -n --arg codexv "$CODEX_V" --arg claudev "$CLAUDE_V" '
  def v($n): env[$n] // "" | if . == "" then null else . end;
  def put($k; $v): if $v == null then . else .[$k] = $v end;
  def cred($n): if v($n) == null then null else {mechanism: "github-environment-secret", ref: v($n)} end;
  def tuple($h; $ver; $p): {harness: $h, harness_version: $ver, interactive_mode: "interactive", auth_mode: "subscription"}
    | put("model_id"; v($p + "_MODEL")) | put("effort"; v($p + "_EFFORT")) | put("account_ref"; v($p + "_ACCOUNT_REF"));
  {schema: "prifly/qualification/early-environment/v1"}
  | put("host_reservation_ref"; v("MF_HOST_RESERVATION_REF"))
  | .isolated_host = ({} | put("host_ref"; v("MF_HOST_REF")) | put("engine_socket_path"; v("MF_ENGINE_SOCKET"))
      | put("workspace_root_path"; v("MF_WORKSPACE_ROOT")))
  | .r2 = ({} | put("bucket_ref"; v("MF_BUCKET_REF")) | put("prefix"; v("MF_PREFIX")))
  | put("bootstrap_identity_ref"; v("MF_BOOTSTRAP_IDENTITY_REF"))
  | .subscription_tuples = [tuple("codex-cli"; $codexv; "MF_CODEX"), tuple("claude-code"; $claudev; "MF_CLAUDE")]
  | .credential_refs = ({} | put("r2"; cred("MF_CRED_R2")) | put("codex-cli"; cred("MF_CRED_CODEX"))
      | put("claude-code"; cred("MF_CRED_CLAUDE")))
  | put("test_mutation_authorization_ref"; v("MF_AUTHORIZATION_REF"))
  | .envelope = {ref: "docs/reference/deployment-parameters.md P12a", scope: "shared-cumulative"}' >"$OUT"
exec bash "$ROOT/scripts/qualification/early/preflight.sh" --manifest "$OUT"
