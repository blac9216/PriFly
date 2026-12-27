#!/usr/bin/env bash
# The free rehearsal of a live probe (live-probe.yml, probe: rehearsal). It creates no host, assumes no role
# and mints no key. It runs the fake launcher (tests/qualification/early_harness/fake-launcher.sh) through
# harness.sh and the fake probe (tests/qualification/early_publication/fake-probe.sh) through publication.sh,
# on the same manifest, ledger and harness-time steps a q12 or q13 run uses: manifest.sh then preflight.sh,
# ledger.sh's pre-charge (which makes the same check as check-harness and check-p12a) and settle, and
# timed.sh's bound. The ledger store is a fresh local one seeded at zero use, not the R2 copy, so a rehearsal
# charges nothing. publication.sh runs on a virtual clock (PATH shims for date and sleep, as
# test-publication.sh does), so its 3 x 35 minute schedule took about a minute when measured locally;
# harness.sh runs on the real clock. The workflow then encrypts the output with bundle.sh, as for a paid run.
# Nothing here is a live PASS.
# Usage: rehearse.sh --work DIR --out DIR   (pinned go first on PATH; jq, python3, setsid, unshare -rm)
# Every runner's output goes to files under --out; this script prints one line per step: its name and exit.
# Exit: 0 when preflight exits 0 and both runners exit 0 (their expected local verdicts); 1 otherwise.
set -euo pipefail
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$HERE/../.." && pwd)" EARLY="$ROOT/scripts/qualification/early"
[[ $# -eq 4 && "$1 $3" == "--work --out" ]] || { echo "usage: rehearse.sh --work DIR --out DIR" >&2; exit 2; }
WORK="$2" OUT="$4"
[[ "$WORK" != *[A-Z]* ]] || { echo "rehearse: --work holds upper case, which preflight refuses in a path (#240)"; exit 2; }
mkdir -p "$WORK" "$OUT"
step() { echo "$1: exit $2" | tee -a "$OUT/steps.txt"; }
D=10000 A=$((4 * 10 + 2))  # step deadline 10 s, so the cleanup allowance is 4 x 10 s + 2 s
store="$WORK/ledger" h="$WORK/h" p="$WORK/p"
mkdir -p "$store" "$h/state" "$h/control" "$p/state" "$p/work" "$WORK/vclock"
echo '{"bytes":0,"requests":0}' >"$store/p12a.json"; echo '{"seconds":0}' >"$store/harness.json"
: >"$h/control/engine.sock"; : >"$h/control/herdr.sock"

export MF_HOST_RESERVATION_REF="p1a:rehearsal:run-${GITHUB_RUN_ID:-local}" MF_HOST_REF="rehearsal:no-host"
export MF_ENGINE_SOCKET="$h/control/engine.sock" MF_WORKSPACE_ROOT="$h" MF_BUCKET_REF="rehearsal:no-bucket"
export MF_PREFIX="prifly-rehearsal-${GITHUB_RUN_ID:-local}/" MF_BOOTSTRAP_IDENTITY_REF="rehearsal:no-identity"
export MF_CODEX_MODEL=rehearsal:model-a MF_CODEX_EFFORT=rehearsal:effort MF_CODEX_ACCOUNT_REF=rehearsal:account-a
export MF_CLAUDE_MODEL=rehearsal:model-b MF_CLAUDE_EFFORT=rehearsal:effort MF_CLAUDE_ACCOUNT_REF=rehearsal:account-b
export MF_CRED_R2=rehearsal-none MF_CRED_CODEX=rehearsal-none MF_CRED_CLAUDE=rehearsal-none
export MF_AUTHORIZATION_REF="https://github.com/blac9216/PriFly/issues/38#issuecomment-7605127065"
set +e; bash "$HERE/manifest.sh" --out "$OUT/manifest.json" >"$OUT/preflight.out" 2>&1; pre=$?; set -e
step preflight "$pre"
((pre == 0)) || exit 1

# Harness time: the q12 steps, with the fake launcher in place of the real one.
set +e
bash "$HERE/ledger.sh" precharge-harness --store "$store" --allowance-s "$A" --prior "$WORK/harness-prior.json" >>"$OUT/ledger.out" 2>&1
lh=$?
step "harness ledger pre-charge" "$lh"
hr=99
if ((lh == 0)); then
  # The fake launcher's inventory counts every process carrying FAKE_STATE, so only harness.sh gets it.
  bash "$HERE/timed.sh" --limit-s 3600 --allowance-s "$A" --record "$OUT/harness-time.json" -- \
    env FAKE_MODE=ok FAKE_STATE="$h/state" bash "$EARLY/harness.sh" --manifest "$OUT/manifest.json" \
    --launcher "$ROOT/tests/qualification/early_harness/fake-launcher.sh" --herdr-socket "$h/control/herdr.sock" \
    --work "$h" --observe-ms 300 --step-deadline-ms "$D" >"$OUT/harness.out" 2>&1
  hr=$?
  step "harness.sh (fake launcher)" "$hr"
  if [[ -s "$OUT/harness-time.json" ]]; then
    bash "$HERE/ledger.sh" settle-harness --store "$store" --prior "$WORK/harness-prior.json" \
      --seconds "$(jq -r .seconds "$OUT/harness-time.json")" >>"$OUT/ledger.out" 2>&1
    step "harness ledger settle" $?
  fi
  cp "$h/trace.jsonl" "$OUT/harness-trace.jsonl" 2>/dev/null
fi
set -e

# P12a: the q13 steps, with the fake probe in place of the real one, on a virtual clock.
# shellcheck disable=SC2016  # the shim bodies expand when the shims run
printf '#!/usr/bin/env bash\n%s\n' 'read -r c <"$VCLOCK"; c=$((c + 7)); echo "$c" >"$VCLOCK"; printf "%d.%03d000000\n" $((c / 1000)) $((c % 1000))' >"$WORK/vclock/date"
# shellcheck disable=SC2016
printf '#!/usr/bin/env bash\n%s\n' 'read -r c <"$VCLOCK"; s="${1/./}"; echo $((c + 10#$s)) >"$VCLOCK"' >"$WORK/vclock/sleep"
chmod +x "$WORK/vclock/date" "$WORK/vclock/sleep"
echo 1789000000000 >"$p/clock"
set +e
bash "$HERE/ledger.sh" precharge-p12a --store "$store" --procedure "$EARLY/publication.json" --prior "$p/ledger.json" >>"$OUT/ledger.out" 2>&1
lp=$?
step "p12a ledger pre-charge" "$lp"
pr=99
if ((lp == 0)); then
  PATH="$WORK/vclock:$PATH" VCLOCK="$p/clock" FAKE_STATE="$p/state" FAKE_MODE="" bash "$EARLY/publication.sh" \
    --manifest "$OUT/manifest.json" --probe "$ROOT/tests/qualification/early_publication/fake-probe.sh" \
    --ledger "$p/ledger.json" --work "$p/work" >"$OUT/publication.out" 2>"$OUT/publication.err"
  pr=$?
  step "publication.sh (fake probe, virtual clock)" "$pr"
  if ((pr == 0 || pr == 1 || pr == 3)); then  # a verdict, as in run-live.sh, so publication.sh's final ledger settles
    bash "$HERE/ledger.sh" settle-p12a --store "$store" --final "$p/ledger.json" --requests 0 >>"$OUT/ledger.out" 2>&1
    step "p12a ledger settle" $?
  fi
  cp "$p/work/trace.jsonl" "$OUT/publication-trace.jsonl" 2>/dev/null
fi
set -e
cp "$store/p12a.json" "$OUT/p12a-after.json"; cp "$store/harness.json" "$OUT/harness-after.json"
# The canary: a random value the workflow makes for this rehearsal, that grants nothing, read into the bundle and
# nowhere else.
[[ -z "${PROBE_CANARY:-}" ]] || printf '%s\n' "$PROBE_CANARY" >"$OUT/canary.txt"
((hr == 0 && pr == 0))
