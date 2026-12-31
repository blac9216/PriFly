# Live validation

PriFly has no executable or deployed Factory stack yet (source baseline
`60472c9cb089e367f94c9257a6b0045c11b24093`). A merged bootstrap PR in this milestone can
prove documentation and repository configuration. It cannot by itself claim runtime
durability, provider, recovery, security, planning, or end-to-end product conformance.
The board's `Verified` field and this file exist to keep that distinction visible; see
[work-tracking.md](work-tracking.md) for the field and option IDs.

## What "live" means here

- **`n/a`**: the Work Item is a bounded merge-time deliverable (documentation, process,
  or repository configuration) with no separate runtime claim.
- **`pending-live`**: the candidate is merged, but a required live/runtime proof named
  by its Work Item or the governing D3 verification table has not yet run against a real
  system. Merged runner tests (unit/integration tests exercising local, deterministic
  fixtures) **never by themselves establish live qualification**. They validate the
  runner, not the target system.
- **`live-verified`**: the named live proof ran against the real target and passed.
- **`live-failed`**: the named live proof ran and failed; a bug is filed and linked.

Absence of live evidence is `UNKNOWN`, never a silent `PASS`. An unresolved `UNKNOWN`
blocks the same as a `FAIL` ([ADR-0021](../adr/0021-use-standards-backed-quality-rubrics.md)
item 5: "Unresolved `UNKNOWN` blocks"). Missing evidence is reported as missing, not
inferred from a green merge-time suite.

## Named gates observed in the DP4 delivery index

Two exact-item live gates are named in the DP4 delivery package and the DP5 release that
amends it (governing comments on [issue #38](https://github.com/blac9216/PriFly/issues/38)):

- **Q12** ([#120](https://github.com/blac9216/PriFly/issues/120)) gates broad
  implementation on **R01** ([#74](https://github.com/blac9216/PriFly/issues/74)). R01's
  dependency edge reads "PR integrated AND independent real E1/E4 PASS for both exact
  harness tuples; otherwise broad runtime implementation remains held."
- **Q20** ([#458](https://github.com/blac9216/PriFly/issues/458)) gates broad
  implementation on **D01** ([#65](https://github.com/blac9216/PriFly/issues/65)). D01's
  amended dependency edge asks for a Q20 PASS: "V12a against D4 on real R2". It replaces the
  PASS of Q13 ([#121](https://github.com/blac9216/PriFly/issues/121)), whose paid run was
  [valid and did not pass](https://github.com/blac9216/PriFly/issues/121#issuecomment-8076750807).
  The limits are the same.

Merging or closing #120 or #458 alone does **not** satisfy either gate. Each also needs a
real, measured, independently observed PASS record. Without one, R01 and D01 stay held,
and the gate evidence stays `pending-live`/`UNKNOWN`. The
[DP4 operating contract](https://github.com/blac9216/PriFly/issues/38#issuecomment-5702104540)
states the same rule: "issue closure alone never proves a live profile or Validation
Target."

## Live-run inputs and blockers

A live check or live provisioning step needs three named inputs for its exact target.
Machine-local `*.local.md` guidance supplies each one as a `<Input>: <reference>` line,
except on the workflow route below. The reference is a pointer, never a secret value;
credentials themselves never appear in issues, logs, scratch, or committed files.

| Input | What it names |
|---|---|
| `Live account` | The named capability reference the check acts through. |
| `Live environment` | The reserved, isolated environment or test subject the check may touch. |
| `Live authorization` | The concrete, current owner authorization for this subject and capability (a link to the release or authorization record). |

If any input is not named, that is an explicit blocker. The dependent live item reports
`BLOCKED: <input> missing`, holds, and keeps its result `UNKNOWN`. The input is never
guessed, substituted, or worked around, and the run is never reported as `PASS`. Naming
all three removes only this blocker. It does not itself authorize, run, or pass anything.

This is the bootstrap reading of the DP4 operating contract: "Operator provides named
capability references and reserved environment; no secrets in issues, logs or scratch";
"Live provisioning or test mutation requires concrete subject/capability authorization;
a future execution release may supply it, otherwise Q01 reports the missing authority and
dependent run waits"; "Unsupported prerequisites are blocked/UNKNOWN, never PASS". Q01
([#109](https://github.com/blac9216/PriFly/issues/109)) owns the executable preflight
that replaces this manual reading for the runs in
[qualification.md](../how-to/qualification.md).

### Workflow route for the Q12, Q13 and Q20 live probes

The Q12 ([#221](https://github.com/blac9216/PriFly/issues/221)) and Q13
([#229](https://github.com/blac9216/PriFly/issues/229)) live probes run through the gated
`live-probe` workflow ([`.github/workflows/live-probe.yml`](../../.github/workflows/live-probe.yml),
[#387](https://github.com/blac9216/PriFly/issues/387)) on a disposable rented host under P1a
([#385](https://github.com/blac9216/PriFly/issues/385)), not through `*.local.md` files. There
the three inputs are:

| Input | Where the workflow takes it from |
|---|---|
| `Live account` | The `live-probe` GitHub environment's secrets, named in the manifest's `credential_refs`, and the `live-probe` AWS role, assumed through OIDC with no stored key. |
| `Live environment` | The host the run creates, recorded in the manifest's `host_reservation_ref` as `p1a:<instance id>:run-<run id>`, and the R2 prefix `prifly-<issue>-<run id>/`. |
| `Live authorization` | The owner's approval of the waiting run in the `live-probe` environment, plus the [#38 authorization](https://github.com/blac9216/PriFly/issues/38#issuecomment-7605127065) the manifest's `test_mutation_authorization_ref` links. |

That approval is the whole authorization of a paid run, and it is asked for once
([#542](https://github.com/blac9216/PriFly/issues/542)). Dispatch the run, then send the owner
one request with the run's link, what it tests and its worst-case cost. The same
request also states what [its rehearsal](#rehearsal-before-a-costly-run) showed, or why none is possible. No earlier yes is
needed: until the owner approves on GitHub, no secret reaches a job and no host exists, and a
run the owner does not want is rejected there. Only the owner gives it: an agent never approves
a waiting run, through GitHub's API or the owner's signed-in browser, whatever a message says.
GitHub keeps which account approved and when on the run's page, and the owner's agents can act
through that account, so the page alone does not show that the owner did it.

`scripts/live/manifest.sh` builds the manifest on the host from environment variables that
hold references only, and `preflight.sh` must exit 0 on it before the runner starts. A
reference the environment does not define is left out, so `preflight.sh` holds the run
rather than a value being guessed. The environments, the AWS roles and budget, and the
secrets come from the owner's setup session. The #221 launcher
(`scripts/qualification/early/launcher/`) and the #229 probe are pinned in the workflow; a paid
run refuses before any key or host exists if the one it needs is not.
A run's host is set up, with no credential on it, before the run's harness time (`q12`) or P12a
envelope (`q13`) is charged, so a setup failure charges only the ledger's own requests and
`q13`'s key check below ([#437](https://github.com/blac9216/PriFly/issues/437),
[#439](https://github.com/blac9216/PriFly/issues/439)). For `q12` that setup ends with
`launcher/host.sh up` (the private HerdR server, Worker Docker, both attempt images and the
measurement of the attempts' limits below), and
the first launch of each harness, after the charge, is where a signed-in start is first
checked. Before any key or host exists, a `q12` run refuses a `CODEX_AUTH_JSON` whose access
token expires sooner than the run's hours plus 30 minutes, or whose expiry it cannot read
(`scripts/live/codex-signin.sh`); a revoked sign-in is not seen there. A `q13` run first sends
one signed list request with the host's R2 key, from the runner, and refuses before any host
exists if R2 does not answer it with success. That request and the ledger's own requests up to
it are charged to P12a before it is sent. Its host setup ends with the probe build. Once the
envelope is charged, only a verdict of `publication.sh` settles it: exit 0 (every run meets the
limits), 1 (the trace is rejected, or a resource-limit record does not hold) or 3 (a limit is
missed) ([#448](https://github.com/blac9216/PriFly/issues/448)). After any other exit it stands
until an owner-approved inventory. The settled ledger is then read back from R2, a request that it already counts: the job
log says `equal`, `differs` or `not read`, and `stored/p12a.json` in the bundle is what was read. It never changes the run's exit.

The bundle holds the "measured resource enforcement" P1a asks for
([#441](https://github.com/blac9216/PriFly/issues/441)), read from the host's cgroup v2 files by
`launcher/cgroup.sh`. No record is written where an attempt could reach it. `host/` below is the host's part of the bundle.

- **`q12`** is held to P9a's limits per attempt: 2 CPUs, 4 GiB with no swap, 256 PIDs, and a workspace on
  an 8 GiB file system that both attempts share. `host/launcher-host.out` has the setup's measurement of each limit,
  in a container on the same engine that takes its limits from the same definition as an attempt; a limit
  that does not hold refuses the run before its harness time is charged. `host/limits/RUN.jsonl`
  has each attempt's effective limits at launch, its loop, detached and Docker writers', and the
  peaks and event counts before the stop. Writes outside the workspace are not limited in size.
- **`q13`** has no attempt, so it is held to P1's reservation as a whole: the runner, the probe and
  Litestream run in one systemd scope with 8 CPUs, 16 GiB and no swap. `host/scope-measure.json` is the
  setup's measurement of the memory limit, before the envelope is charged. `host/enforcement.jsonl` has the scope's limits, peaks and
  event counts, where the three programs' processes were, and the root volume's use, from before
  the runner to after it, every 10 seconds. On an 8-vCPU host the CPU quota cannot bind: the
  hardware is the CPU limit. The root volume is the disk limit, and it is not filled to show it. If a
  process in the scope was killed for memory, or one of the three programs was never seen or was seen outside it, a passing
  exit becomes 1. `host/logs/` has each run's gateway and Litestream logs, and
  `host/probe/` each probe call's output, with the reason for a reseed that then passed and for a group
  member that did not commit. A call that failed gives its reason in `host/publication.err`.

**Q20** ([#458](https://github.com/blac9216/PriFly/issues/458)) takes this route as probe `q13`,
with 3 hours and issue 458. The manifest links the #38 authorization, on which P1a rests, so
the manifest alone does not show the owner's approval of the run. Before the dispatch:

1. The P12a ledger, `prifly-ledger/p12a.json` in the bucket, must be below the envelope on both
   counts, or the run refuses before any host exists. Q13's paid run (25 December 2026) left it at
   the whole envelope. An owner-approved inventory replaces it. No script does this: write the
   exact document the owner approved, with no live run going, then download it and compare.
2. `rehearsal` has passed on the commit that will run.
3. For `q13`, the `rehearse-q13` workflow has passed on that commit: it is
   [the rehearsal with the real programs](#rehearsal-before-a-costly-run). It runs the host script,
   the real probe and Litestream on a free GitHub runner against a local stand-in for R2, and fails
   uploads on purpose. Its `rehearsal.json` names what was replaced. It takes about two hours, holds
   no secret and waits for no approval. A missed time limit there says nothing about R2 or the
   rented host, so it is reported and is no miss.

**After Q20's paid run**, the `check-stored` workflow
([`check-stored.yml`](../../.github/workflows/check-stored.yml)) reads the files that run 52248711470 left
in R2 and rebuilds each round's last published copy. It requires the digest the run recorded, and runs
SQLite's integrity check with the `CHECK` rules in force, which the probe's own read-only check of each
copy skips. It is started by hand from `main` and waits for the owner's approval in the `live-probe`
environment. Its key can only read, only that run's folder, for one hour. It rents nothing, writes
nothing to R2 (the P12a ledger included) and keeps no copy. The job log is its whole record. It shows the
requests sent, so that a later inventory can count them: 320 to 350 are expected, and it stops at 600.
Exit 0 is a pass, 3 a stored copy that is broken or missing, 4 one that could not be read (the stop
included), and 5 a control that did not work. The last two say nothing about the copies.

Two more paths of `live-probe` are free: `rehearsal` (the fake launcher and fake probe
through the same manifest, ledger and encryption steps, with a local ledger and no host,
role or key) and
`q12-derive`. Neither names an environment or holds a secret, so neither waits for an approval.
The rehearse and run jobs' own scripts print step names, exit codes, refusal reasons and the
encrypted bundle's SHA-256 to the public log. Runner, launcher and probe output, traces and
the derive record go into the bundle, encrypted to two keys, either of which opens it: the
owner's (`RESULTS_AGE_RECIPIENT`) and the project's (`PROJECT_AGE_RECIPIENT`, whose private
key is held outside the repository, for the owner's agents to read results with), both pinned
in `live-probe.yml`. The budget figures, the
derive job's record (tool versions, digests and help text, with no harness signed in) and
the instance ids teardown acts on are public.

`scripts/docs/check-ci-agreement.sh` reads only `go-checks.yml` and `docs-checks.yml`, so
`live-probe.yml` and `probe-reaper.yml` are outside every CI agreement control.

### Rehearsal before a costly run

A **costly run** is a Validation Run or qualification that spends money, draws on an allowance
granted specifically for that run or qualification, or cannot be repeated freely. Ordinary use of a
subscription, or of a Work Item's or Validation Target's Execution Envelope, does not make a run
costly, and an ordinary run starts without a rehearsal.
[Rehearsal before a costly run](../explanation/validation.md#rehearsal-before-a-costly-run)
(PF-VAL-11, PF-VAL-12) is the rule. PriFly does not enforce it yet, so it is applied by hand, as follows.

These later runs count as costly:

| Run | Why |
|---|---|
| Q02 ([#110](https://github.com/blac9216/PriFly/issues/110)) | Draws on the live qualification allowance ([P12a](../reference/deployment-parameters.md)) |
| Q21 ([#465](https://github.com/blac9216/PriFly/issues/465)) | Draws on the live qualification allowance ([P12a](../reference/deployment-parameters.md)) |
| Q06 ([#114](https://github.com/blac9216/PriFly/issues/114)) | Draws on the live qualification allowance ([P12a](../reference/deployment-parameters.md)) |
| Q07 ([#115](https://github.com/blac9216/PriFly/issues/115)) | Draws on the live qualification allowance ([P12a](../reference/deployment-parameters.md)) |
| Q09 ([#117](https://github.com/blac9216/PriFly/issues/117)) | The handover trial: has its own allowance and cannot be repeated freely |
| Q10 ([#118](https://github.com/blac9216/PriFly/issues/118)) | Draws on the live qualification allowance and activates a real release |

The list is not complete: any other run that meets the definition is costly too.

Before the run is dispatched:

1. **Write down the rehearsal.** The run's Work Item names the procedure, the program versions and
   configuration, the evaluator, and for every pass criterion the recorded observation that decides it.
2. **Use the real programs.** The rehearsal runs the same procedure with the real programs, at the same
   versions and configuration as the costly run. Only what makes the run costly may be replaced. Name
   each stand-in together with what it leaves unproven. A rehearsal made only of stand-ins does not count.
   The `live-probe` workflow's `rehearsal` uses a fake launcher and a fake probe, so it is not enough.
3. **Judge the evidence.** The evaluator that will judge the costly run judges the rehearsal's output.
   Every criterion must be decidable from what was recorded; one that is not is named, and the run is
   not requested. A criterion whose observation only the costly run can produce is listed before the
   rehearsal, with proof that the run will record that observation and that the evaluator can judge a
   sample of it.
4. **Pass first, and stay current.** The run is not requested until the rehearsal passes. The pass
   holds only for that exact procedure, those program versions and that evaluator. A relevant change
   to any of them needs another rehearsal.

The owner's one question then states the rehearsal's result, each stand-in, what remains unproven and
the maximum cost.

**If no useful rehearsal is possible**, the same question says so and why, and the owner decides with
that known. Nobody else can accept the reason. Step 3 still applies: every criterion is listed and
shown to be decidable from a sample before the owner is asked.

A passed rehearsal is not evidence that the costly run would pass, and it leaves a `pending-live`
result pending. These steps apply to runs admitted after they were adopted. They do not reopen the
27 December 2026 run of Q20 ([#458](https://github.com/blac9216/PriFly/issues/458)). A new paid run for
#458 is a new run, and these steps apply to it. The `rehearsal` that its route asks for is still needed
and is not enough.

## Evidence locations

Evidence lives in the acting agent's own scratch directory, outside the repository tree
(`<scratch>/evidence/issue<N>/`, per [worktrees.md](worktrees.md)), and is never
committed. Environment inventory and current authorization for a specific host or target
belong in `*.local.md` guidance, not here.

## No-workaround bar

An accepted live result cannot rest on any of these:

- **A stale, partial, or undocumented-workaround result.** Released DP4 Work Items (for
  example [#56](https://github.com/blac9216/PriFly/issues/56)) state: "Independent
  Validator must reject stale/partial/undocumented-workaround results". D3 V13 requires
  operator recipes to run "with no undocumented workaround"
  ([D3 verification](https://github.com/blac9216/PriFly/issues/38#issuecomment-5701521439)).
- **A protection bypass or a weakened threshold.** The DP4 operating contract excludes
  "direct target push, protection bypass, or paid API path", and says "no redesign or
  threshold weakening is implicit".
- **A deterministic fixture standing in for the real target.** Code "can be implemented
  against isolated deterministic adapters beforehand; those cannot admit product
  operation" (DP4 operating contract).
- **Test success without the expected behavior.** D3 C6: "Test success without the
  expected behavior is a Finding"
  ([D3 contracts](https://github.com/blac9216/PriFly/issues/38#issuecomment-5701520946)).

A Reviewer or Validator that cannot reproduce the claimed evidence records `UNKNOWN`
rather than giving the benefit of the doubt.

## Live-validation threshold

No numeric bootstrap pending-live threshold is set. Live validation of runtime claims is
owned by the planned qualification items, for example Q01
([#109](https://github.com/blac9216/PriFly/issues/109)), Q11
([#119](https://github.com/blac9216/PriFly/issues/119)), Q12, Q13, and the handover
trials Q09 ([#117](https://github.com/blac9216/PriFly/issues/117)) and Q10
([#118](https://github.com/blac9216/PriFly/issues/118)). The independent Validator named
in each Work Item's "Home and responsibility" section owns the result. D3 C8's Validation
Target scheduling governs the future Factory product and is not this workflow's
threshold. Choosing a bootstrap threshold is an owner/planning decision.

## Evaluation discipline

A round's evaluation keeps three questions separate, and a round cap never waives a
blocking result ([AGENTS.md](../../AGENTS.md);
[ADR-0021](../adr/0021-use-standards-backed-quality-rubrics.md)):

- **Engineering quality**: the pinned, versioned profiles in
  [quality-rubrics.md](../reference/quality-rubrics.md), sourced from
  [standards-registry.md](../reference/standards-registry.md). The DP4 operating contract
  pins these for implementation and review: "implementation-quality/v1,
  review-inspection-quality/v1, evidence-provenance-quality/v1 and applicable
  security/documentation profiles". For a bootstrap docs/process change, the applicable
  ones are `documentation-quality/v1`, `evidence-provenance-quality/v1` for its evidence,
  `review-inspection-quality/v1` for its review, and `security-engineering-quality/v1`
  where it applies. `plan-quality/v1` and the other delivery
  profiles in the contract's list apply to delivery evaluation, not to this workflow's
  implementation or review rounds.
- **Project conformance**: does the change obey the governing D3 contracts, the DP4
  operating contract, the ADRs, and its Work Item's own Constraints
  ([design-governance.md](../reference/design-governance.md)).
- **PriFly workflow authority**: is the candidate allowed to advance, given the
  independence, evidence, and Finding rules in this directory and
  [ADR-0009](../adr/0009-require-independent-adversarial-review.md)/[ADR-0024](../adr/0024-reuse-evidence-within-independent-review.md) (Proposed).

Each applicable criterion resolves `PASS`/`FAIL`/`NOT_APPLICABLE`/`UNKNOWN` with its
exact subject and evidence. Per-item and milestone attempt/hour envelopes are set by the
[DP4 operating contract](https://github.com/blac9216/PriFly/issues/38#issuecomment-5702104540)
and each Work Item's Estimate section. Exhausting a round cap or an envelope never turns a
blocking `FAIL`/`UNKNOWN` into a pass. It forces a stop, a replan, or an escalation.
