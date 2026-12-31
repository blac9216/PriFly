# Product and dependency sources

Kind: reference

## Sources, provenance, and standards access

### Product sources

Source precedence is explicit owner direction; the [accepted PRD](product-requirements.md);
the appropriately updated canonical design and active decision relationships; then qualified
implementation behavior. Historical artifacts provide provenance,
not permission to restore a replaced requirement. External technical documentation describes
dependencies; it does not decide PriFly's scope.

The P/S source identifiers below are retained from the owner-supplied PRD for stable references.
Historical read dates and conversation provenance are claims inherited from that source, not
claims that this repository reconciliation independently inspected those conversations or every
external page. [Traceability](traceability.md) pins the original supplied Candidate 2.1 bytes
and identifies their accepted canonical successor.
[Standards registry](standards-registry.md) governs editions and access limitations; technology
admission requires evidence for the selected version/configuration.

### source-p1

**P1 — Prior repository baseline.** [PriFly at a4778bac9567dee6d358478cdee2e16e1771f39a](https://github.com/blac9216/PriFly/tree/a4778bac9567dee6d358478cdee2e16e1771f39a).
Historical architecture, planning, execution, persistence, recovery and contracts. It is comparison
material, not the authority for a mechanism replaced by the revised PRD.

### source-p2

**P2 — Historical architecture decisions.** [Decision register at the baseline](https://github.com/blac9216/PriFly/blob/a4778bac9567dee6d358478cdee2e16e1771f39a/docs/adr/README.md).
The source PRD also cites earlier architecture-review candidates; those private review transcripts
are not independently reproduced or verified here. Accepted bodies remain history with explicit
amendment/supersession relationships.

### source-p3

**P3 — Adopted quality inventory.** [Prior quality rubrics](https://github.com/blac9216/PriFly/blob/a4778bac9567dee6d358478cdee2e16e1771f39a/docs/reference/quality-rubrics.md)
and [standards registry](https://github.com/blac9216/PriFly/blob/a4778bac9567dee6d358478cdee2e16e1771f39a/docs/reference/standards-registry.md).
Local profile/criterion identities are retained. Normalized questions are not verbatim clauses
or a claim of complete standards conformance.

### source-p4

**P4 — Owner product direction.** The [accepted PRD v2.1](product-requirements.md) and the owner's reconciliation request
govern phase releases, foundation/feature packages, execution estimates, Serena, fresh correction
attempts, review history, configurable projections and Initiative-to-milestone mapping. The PRD
attributes earlier direction to its design conversation; that conversation is not available as
independent evidence in this repository.

### source-p5

**P5 — Revision and documentation framework provenance.** The PRD describes Candidate 1 and
an edit discussion as earlier revision inputs. This decomposition uses the [accepted v2.1 baseline](product-requirements.md), not inferred
missing attachments. The adopted [design-docs framework](https://github.com/blac9216/.devcontainer/tree/main/ai/skills/design-docs)
supplies canonical layout and immutable decision-history rules; it does not grant Factory authority.

### source-p6

**P6 — Workflow inspiration, selectively adapted.** The source cites
[plan-work](https://github.com/blac9216/.devcontainer/tree/main/ai/skills/plan-work),
[github-workflow](https://github.com/blac9216/.devcontainer/tree/main/ai/skills/github-workflow) and
[github-pr-review](https://github.com/blac9216/.devcontainer/tree/main/ai/skills/github-pr-review).
Useful outcomes include concrete plans, review conversation and adversarial probes.
Their repository procedures are not imported as PriFly runtime authority, mandatory provider
hierarchy or Reviewer-owned merge behavior.

### PRD structure and runtime/tool sources

The following external bibliography is inherited from Candidate 2.1. Official public documentation
can support scope/capability claims, but cannot establish PriFly integration conformance. Mutable
tool URLs require version-specific qualification before admission. No fresh inspection of every
unchanged source or licensed full text is claimed.

### source-s01
**S01 — Atlassian: Product requirements documents.** [PRD guidance](https://www.atlassian.com/agile/product-management/requirements). Used for customary purpose, goals, scope, requirements, stories, and product alignment structure; not a formal mandatory PRD standard.

### source-s02
**S02 — Atlassian: Product requirements template.** [Template](https://www.atlassian.com/software/confluence/templates/product-requirements). Supports explicit goals, assumptions, requirements, design context, questions, and excluded scope. The product definition intentionally expands the usual short template with operational detail.

### source-s03
**S03 — HerdR agent automation.** [Official automation documentation](https://herdr.dev/docs/agent-automation/). Public runtime/automation behavior; runtime state is not a semantic Worker acceptance result.

### source-s04
**S04 — HerdR socket API.** [Official API documentation](https://herdr.dev/docs/socket-api/). CLI/socket control surface; the selected authentication, identity, cancellation, and packaging topology still requires qualification.

### source-s05
**S05 — HerdR session state.** [Session-state documentation](https://herdr.dev/docs/session-state/). Relevant to restart/resume reconciliation; session restoration does not restore Factory workflow authority.

### source-s06
**S06 — HerdR agents.** [Agent documentation](https://herdr.dev/docs/agents). Relevant to admitted agent/harness support. A documented adapter is not automatically an admitted PriFly Route.

### source-s07
**S07 — Docker Engine security.** [Official security documentation](https://docs.docker.com/engine/security/). Supports the explicit limitation that Docker daemon access is powerful and is not a hostile-worker containment guarantee.

### source-s08
**S08 — Docker bind mounts.** [Official bind-mount documentation](https://docs.docker.com/engine/storage/bind-mounts/). Relevant to daemon-side filesystem paths in a separate Worker Docker deployment.

### source-s09
**S09 — Serena.** [Programming-language support](https://oraios.github.io/serena/01-about/020_programming-languages.html) and [tool documentation](https://oraios.github.io/serena/01-about/035_tools.html). Supports optional semantic navigation/editing subject to admitted language/backend/tool versions.

### Engineering standards and authoritative guidance

The editions below are the source baseline for this design, not a commitment to adopt every future update automatically. Public ISO/IEEE pages usually provide scope and status rather than all normative text. Where full text is unavailable, the candidate does not invent clause locators or claim clause-complete compliance. NASA guidance is official public guidance, not a mandate to apply all aerospace organizational processes unchanged to a personal project.

### source-s11
**S11 — ISO/IEC/IEEE 12207:2026, Software life cycle processes.** [Official ISO record](https://www.iso.org/standard/90219.html). Lifecycle framing and coverage; not a specific methodology or a substitute for artifact-level criteria.

### source-s12
**S12 — ISO/IEC/IEEE 29148:2018, Requirements engineering.** [Official ISO record](https://www.iso.org/standard/72089.html). Requirements engineering and information quality. A draft successor is not silently substituted for the pinned edition.

### source-s13
**S13 — NASA SWE-050, Software Requirements.** [Official handbook guidance](https://swehb.nasa.gov/spaces/SWEHBVD/pages/102695421/SWE-050%2B-%2BSoftware%2BRequirements). Public operational support for well-formed, usable, traceable requirements and requirement sets.

### source-s14
**S14 — ISO/IEC 25010:2023, Product quality model.** [Official ISO record](https://www.iso.org/standard/78176.html). Quality dimensions used to drive contextual requirements and evaluation, not universal numeric thresholds.

### source-s15
**S15 — Quality in use and quality requirements.** [ISO/IEC 25019:2023](https://www.iso.org/standard/78177.html) and [ISO/IEC 25030:2019](https://www.iso.org/standard/72116.html). Context of use, quality expectations, and their definition/governance.

### source-s16
**S16 — ISO/IEC 25023:2016, Measurement of system and software product quality.** [Official ISO record](https://www.iso.org/standard/35747.html). Candidate measures; acceptable ranges are context-dependent rather than universally assigned by the standard.

### source-s17
**S17 — ISO/IEC 25040:2024, Quality evaluation framework.** [Official ISO record](https://www.iso.org/standard/83467.html). Supports a declared evaluation subject, criteria, methods, evidence, and conclusion.

### source-s18
**S18 — Project/software plan quality.** [ISO/IEC/IEEE 16326:2019](https://www.iso.org/standard/75276.html) and [NASA SWE-013, Software Plans](https://swehb.nasa.gov/spaces/SWEHBVD/pages/102695397/SWE-013%2B-%2BSoftware%2BPlans). Plan content and the public complete/correct/workable/consistent/verifiable quality model.

### source-s19
**S19 — Architecture description.** [ISO/IEC/IEEE 42010:2022](https://www.iso.org/standard/74393.html) and [NASA SWE-057, Software Architecture](https://swehb.nasa.gov/spaces/SWEHBVD/pages/102695442/SWE-057%2B-%2BSoftware%2BArchitecture). Stakeholders/concerns/views and operational architecture-content guidance.

### source-s20
**S20 — ISO/IEC/IEEE 42030:2019, Architecture evaluation framework.** [Official ISO record](https://www.iso.org/standard/73436.html). Evaluation of architecture against purpose, concerns, and evidence.

### source-s21
**S21 — ISO/IEC/IEEE 16085:2021, Risk management.** [Official ISO record](https://www.iso.org/standard/74371.html). Lifecycle risk information, assessment, treatment, and monitoring.

### source-s22
**S22 — Verification, validation, and test processes.** [IEEE 1012-2024](https://standards.ieee.org/ieee/1012/7324/) and [ISO/IEC/IEEE 29119-2:2021](https://www.iso.org/standard/79428.html). V&V and generic testing processes. This design does not infer a universal mandatory duplicate-test rule from these sources.

### source-s23
**S23 — NIST SP 800-218, SSDF Version 1.1.** [Final publication record](https://csrc.nist.gov/pubs/sp/800/218/final). Secure-development practices integrated into the selected lifecycle; tailoring and unfulfilled practices remain explicit.

### source-s24
**S24 — W3C PROV-DM.** [W3C Recommendation](https://www.w3.org/TR/prov-dm/). Entity/activity/agent and derivation provenance model; not a truth certification.

### source-s25
**S25 — GAO-20-195G, Cost Estimating and Assessment Guide.** [Official publication](https://www.gao.gov/products/gao-20-195g). Basis, assumptions, data, method, uncertainty, documentation, and actuals update practices for estimates, tailored to the estimate scope.

### source-s26
**S26 — Lifecycle and user information.** [ISO/IEC/IEEE 15289:2019](https://www.iso.org/standard/74909.html), [26514:2022](https://www.iso.org/standard/77451.html), and [26515:2018](https://www.iso.org/standard/70880.html). Information purpose/content and user-information development. Structured records can meet information needs without duplicating giant documents.

### source-s27
**S27 — NASA operational engineering guidance.** The following public handbook pages support the associated normalized profiles:

- [SWE-028 — Verification Planning](https://swehb.nasa.gov/spaces/7150/pages/16450576/SWE-028%2B-%2BVerification%2BPlanning).
- [SWE-029 — Validation Planning](https://swehb.nasa.gov/spaces/7150/pages/16449860/SWE-029%2B-%2BValidation%2BPlanning).
- [SWE-034 — Acceptance Criteria](https://swehb.nasa.gov/spaces/7150/pages/16450634/SWE-034%2B-%2BAcceptance%2BCriteria).
- [SWE-087 — Software Peer Reviews and Inspections](https://swehb.nasa.gov/spaces/SWEHBVD/pages/102695472/SWE-087%2B-%2BSoftware%2BPeer%2BReviews%2Band%2BInspections%2Bfor%2BRequirements%2BPlans%2BDesign%2BCode%2Band%2BTest%2BProcedures).
- [SWE-061 — Coding Standards](https://swehb.nasa.gov/spaces/SWEHBVD/pages/102695445/SWE-061%2B-%2BCoding%2BStandards).
- [SWE-053 — Manage Requirements Changes](https://swehb.nasa.gov/spaces/SWEHBVD/pages/102695435/SWE-053%2B-%2BManage%2BRequirements%2BChanges).

These references support the method/criteria/evidence/change questions. They do not establish that every organizational NASA requirement is universally applicable to every PriFly Project.

### source-s28
**S28 — W3C WCAG 2.2.** [Recommendation](https://www.w3.org/TR/WCAG22/). Conditional web-content/UI accessibility requirements at a declared conformance level.

### source-s29
**S29 — OWASP ASVS 5.0.0.** [Official project](https://owasp.org/www-project-application-security-verification-standard/). Conditional application security verification using selected versioned requirement IDs.

### source-s30
**S30 — SLSA 1.2.** [Versioned specification](https://slsa.dev/spec/v1.2/). Conditional source/build supply-chain assurance with a selected track/level and evidence expectations.

### source-s31
**S31 — DORA software delivery metrics.** [Official guide](https://dora.dev/guides/dora-metrics/), consulted 14 September 2026. Diagnostic delivery performance measures; not a universal pass/fail product or employee score.

### Provider and persistence sources

### source-s32
**S32 — GitHub REST pull requests API.** [Official API reference](https://docs.github.com/en/rest/pulls/pulls). The merge request's `sha` parameter refers to the PR head, not an atomic expected base. Merge results and configured methods must be recorded honestly.

### source-s33
**S33 — GitHub protected branches.** [Official branch-protection documentation](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-protected-branches/about-protected-branches). PR requirements, status checks, freshness, and merge controls. Availability and behavior must be qualified for the actual repository/profile; no mandatory queue assumption.

### source-s34
**S34 — Litestream synchronization.** [Official sync reference](https://litestream.io/reference/sync/). Blocking sync and remote transaction-position reporting relevant to a pinned durability adapter. Command output/version details must be qualified rather than assumed permanent.

### source-s35
**S35 — Litestream restore.** [Official restore reference](https://litestream.io/reference/restore/). Restore positions, retained LTX boundaries, and retention/compaction limitations relevant to exact published-frontier lifetime.

### source-s36
**S36 — Cloudflare R2 consistency.** [Official consistency reference](https://developers.cloudflare.com/r2/reference/consistency/). Supports reasoning about storage observations; the precise conditional-write/CAS adapter still requires implementation tests.

### source-s37
**S37 — Cloudflare R2 pricing.** [Official pricing reference](https://developers.cloudflare.com/r2/pricing/). Storage, operation, and egress treatment. The product definition does not freeze price figures or claim the selected architecture has no operating cost.

### source-s38
**S38 — HerdR session organization and terminal control.** [Concepts](https://herdr.dev/docs/concepts/) and [CLI reference](https://herdr.dev/docs/cli-reference/), checked 15 September 2026. Support named sessions, workspaces/tabs/panes, explicit no-focus creation, and separate read-only observation versus writable control streams. Session-restoration behavior was also rechecked against [S05](#source-s05). The owner/Worker layout and PriFly viewer remain product requirements to implement and qualify.

### source-s39
**S39 — GitHub review events and approval eligibility.** [PR reviews API](https://docs.github.com/en/rest/pulls/reviews) and [approving a PR with required reviews](https://docs.github.com/en/pull-requests/how-tos/review-pull-requests/approving-a-pull-request-with-required-reviews), checked 15 September 2026. Establish native review-event semantics and the restriction on author self-approval; a comment is not a native approval.

### source-s40
**S40 — GitHub planning representations.** [About milestones](https://docs.github.com/en/issues/using-labels-and-milestones-to-track-work/about-milestones) and [About Projects](https://docs.github.com/en/issues/planning-and-tracking-with-projects/learning-about-projects/about-projects), checked 15 September 2026. Establish repository-scoped milestones and configurable Project views. Mapping an Initiative to milestone(s) is the owner's PriFly product decision, not a GitHub-prescribed ontology.

### source-s41
**S41 — age encryption.** [Maintainer repository and README](https://github.com/FiloSottile/age), checked 15 September 2026. Supports the selected file-encryption format and tooling/library. PriFly's private-repository manifest, independent-key custody, startup validation, and rotation mechanics are the approved product design; implementation must qualify its pinned version.

### source-s42
**S42 — Mermaid sequence diagram syntax.** [Official sequence diagram reference](https://mermaid.js.org/syntax/sequenceDiagram.html), checked 15 September 2026. In message text, semicolons are syntax-sensitive and can be escaped as `#59;`; Candidate 2 instead uses punctuation that avoids that delimiter where practical. Parser/render tests and visual review are separate from merely checking Markdown fences.

### Source update and evidence discipline

An evaluator uses the pinned source version and normalized profile. When wording is materially ambiguous, it retrieves the official detail or admitted official guidance. If the detail is unavailable, it records the access/interpretation limit and criterion-unknown where necessary. A blog, model memory, or new draft cannot silently replace the source.

Changing a source version requires a reviewed mapping of criterion changes and impact on active baselines/evaluations. Historical evaluations keep the versions they used. Source registry maintenance must distinguish source identity verification, full-text access, normalization review, and implementation conformance—four different claims.

### Focused prompt and AI-code-trap research — Candidate 2.1

The following primary/maintainer sources were consulted on **16 September 2026** only for the prompt/context and attack-profile amendment. They do not change unrelated product decisions, activate new industry rubric criteria, or certify these prompts. Vendor observations and historical research are not universal defect-rate claims about all current models.

### source-s43
**S43 — Anthropic, Prompting best practices.** [Official guide](https://platform.claude.com/docs/en/build-with-claude/prompt-engineering/claude-prompting-best-practices), especially “Overeagerness,” “Avoid focusing on passing tests and hardcoding,” and “Minimizing hallucinations in agentic coding.” Describes model-specific overengineering and test-fitting tendencies. PriFly adapts the risk, not a blanket prohibition on useful abstraction or required defensive checks.

### source-s44
**S44 — Anthropic, Skill authoring best practices.** [Official guide](https://platform.claude.com/docs/en/agents-and-tools/agent-skills/best-practices), especially progressive disclosure, shallow reference structure, tool naming/environment requirements, and evaluation-driven iteration. Supports explicit dependencies and clean-context evaluation; executable bindings remain PriFly admission requirements.

### source-s45
**S45 — Anthropic, Effective context engineering for AI agents.** [Engineering article](https://www.anthropic.com/engineering/effective-context-engineering-for-ai-agents), published 29 September 2025. Supports selected high-signal context, well-defined tools, and just-in-time retrieval rather than a monolithic manual. PriFly retains deterministic job/authority selection.

### source-s46
**S46 — OpenAI, Prompt engineering.** [Official guide](https://developers.openai.com/api/docs/guides/prompt-engineering). Supports explicit instructions, relevant context, examples, version-aware prompting and evaluations. Does not establish a universal best prompt or eliminate runtime checks.

### source-s47
**S47 — OpenAI, Harness engineering: leveraging Codex in an agent-first world.** [Engineering report](https://openai.com/index/harness-engineering/), published 11 February 2026. Reports structured navigable context and drift from copied repository patterns in one engineering setting. PriFly does not import its autonomous merge or recurring cleanup workflow.

### source-s48
**S48 — Agent Skills specification.** [Maintainer specification](https://agentskills.io/specification). Describes skill metadata, body/resources, compatibility and progressive disclosure; tool-allowlist support depends on the host. PriFly requires actual runtime bindings and authority enforcement independently of metadata.

### source-s49
**S49 — Google Engineering Practices, What to look for in a code review.** [Official guidance](https://google.github.io/eng-practices/review/reviewer/looking-for.html), especially complexity, tests, comments, style, and context. Supports review of unjustified generality while distinguishing personal preference from a blocking issue. General engineering guidance, not an AI-only defect taxonomy.

### source-s50
**S50 — Spracklen et al., We Have a Package for You!** [USENIX Security 2025 publication](https://www.usenix.org/conference/usenixsecurity25/presentation/spracklen). Empirical investigation of hallucinated package recommendations and their supply-chain implications. Its reported rates are specific to its models/tasks; PriFly adopts package/API verification rather than extrapolating those rates to current Routes.

### source-s51
**S51 — Zhang et al., LLM Hallucinations in Practical Code Generation.** [Research paper, arXiv:2409.20550v1](https://arxiv.org/html/2409.20550v1), published 30 September 2024. Repository-level study distinguishes conflicts with requirements, factual/library/API knowledge, and project context. Supports concrete context/contract probes; it is not evidence that every generated patch or modern model has the same failure distribution.

### source-s52
**S52 — Anthropic, Best practices for Claude Code.** [Official guide](https://code.claude.com/docs/en/best-practices), especially runnable verification, specific context, and self-contained task specifications. PriFly retains its own phase gates, independent review, evidence reuse, and dispatch boundaries rather than copying an entire vendor workflow.

### Dependency inventory, update policy and dispositions

This is the committed dependency inventory, update policy and license/vulnerability disposition
record for the Go module at the repository root. It carries the A06 outcome "dependency inventory
and update policy identify modernc/Litestream candidates without claiming qualification"
([#57](https://github.com/blac9216/PriFly/issues/57)) and V13's "Exact dependency
list/license/vulnerability dispositions and no mutable tools/containers"
([D3 verification](https://github.com/blac9216/PriFly/issues/38#issuecomment-5701521439)).
The pins themselves live in `go.mod` and `.github/workflows/`; this section records how exactly
those pins are dispositioned and is valid only for the identities it names. Facts were read on
16 September 2026 against source commit `d94090a8991ec0570df9d5bc412a096cc4cbc7f5`. On
17 September 2026, for [#170](https://github.com/blac9216/PriFly/issues/170), which replaced
`actions/setup-go` in CI, the Go toolchain row, the Actions row, S53, S57 and the CI toolchain
paragraph were re-read, S59 was added, S58 was marked historical, and the "Outside this
inventory" paragraph and update-policy rule 1 were changed. Later on 17 September 2026, for
[#165](https://github.com/blac9216/PriFly/issues/165), S60 to S63 and the CI and host tool
inventory were added against source commit `8a021e9644a1137eb1c30af8de15df124b3f8de6`, and the
Go toolchain row (for [#189](https://github.com/blac9216/PriFly/issues/189)), the Actions row, the
"Outside this inventory" paragraph and update-policy rule 1 were changed again. Later still on
17 September 2026, for [#202](https://github.com/blac9216/PriFly/issues/202), the Launchpad
`noble` publications and copyright file of `gawk` were read, and S61 and the `awk` row were
changed to name both `noble` `awk` candidates. Later again on 17 September 2026, for
[#203](https://github.com/blac9216/PriFly/issues/203), S64 and S65 were added against source
commit `a6a63e5105dee0f2cb4d4ae834dee9f846271455`, the Go module rows and the `actions/cache` row
replaced the former "None" module row, and the vulnerability disposition was re-run. On
11 December 2026, for [#229](https://github.com/blac9216/PriFly/issues/229) (the Q13 probe),
S66 to S68 were added against base commit `71e8450`, the SQLite driver's closure, the moved
`golang.org/x/sys` and `golang.org/x/tools`, and the Litestream executable were added to the
inventory, the candidate rows were changed, and the vulnerability disposition was re-run.
Later on 11 December 2026, for [#399](https://github.com/blac9216/PriFly/issues/399), the Go
toolchain moved from go1.27.1 to go1.27.5: S53, the Go toolchain row and the BoringCrypto note
were re-read, S69 was added, the `golang.org/x/crypto` row's vulnerability cell was changed, and
the vulnerability disposition was re-run.
Also on 11 December 2026, for [#221](https://github.com/blac9216/PriFly/issues/221) and
[#388](https://github.com/blac9216/PriFly/issues/388) (the Q12 launcher and the agent pins on
derive day), S70 to S73 were added for HerdR, the two harnesses and the attempt image's base.
Also on 11 December 2026, for [#400](https://github.com/blac9216/PriFly/issues/400) (the Q13
probe's host wiring), S74 was added for R2's temporary credentials, and the Litestream row's
archive pin moved to `scripts/live/litestream-install.sh`.
Also on 11 December 2026, for [#405](https://github.com/blac9216/PriFly/issues/405), S75 to S77
were added for the runner image the `go` job reported at `6494fe9`, the age CLI and the attempt
images' npm installs; the runner image row's disposition, the `curl` row's disposition, the
"Outside this inventory" paragraph and the note under the CI and host tool table were changed;
that table gained rows for the Docker Engine and CLI, `sudo`, the age CLI, HerdR, the attempt base
image, Codex CLI and Claude Code; and HerdR, Codex CLI and Claude Code were added to the candidate
table, whose version column now names the profile entry, and to the paragraph under it.
Also on 11 December 2026, for [#410](https://github.com/blac9216/PriFly/issues/410), S76 and the age
CLI row were re-measured for age v1.3.2, which `scripts/live/age-install.sh` now pins in place of
v1.2.1.
Also on 11 December 2026, for [#412](https://github.com/blac9216/PriFly/issues/412), S78 and S79
were added and the inventory gained rows for `actions/upload-artifact` and
`actions/download-artifact`, which `live-probe.yml` has pinned since
[#387](https://github.com/blac9216/PriFly/issues/387) without a row; and
`scripts/docs/check-register-pins.sh` now fails the documentation suite when a row's restated pin
differs from the pin the tree holds.
On 13 December 2026, for [#388](https://github.com/blac9216/PriFly/issues/388) (the agent pins moved to
the releases current that day, the owner's answer of 13 December), S71, S72 and S77 were re-measured for
Codex CLI 0.177.4 and Claude Code 2.1.346, S70 gained that day's re-read of HerdR's manifest, and the
Codex CLI and Claude Code rows of the tool and candidate tables were changed to match.
Also on 13 December 2026, for [#414](https://github.com/blac9216/PriFly/issues/414) (the record
schemas, with the JSON Schema validator the owner approved that day), S80 was added; the inventory
gained rows for `github.com/santhosh-tekuri/jsonschema/v6`, `golang.org/x/text` (moved out of the
requirement-graph row, because it is now built) and `github.com/dlclark/regexp2`; the SQLite driver
rows and its candidate row now say `internal/store` builds the driver too, as it has since PR
[#417](https://github.com/blac9216/PriFly/pull/417); and the vulnerability disposition was re-run.
On 24 December 2026, for [#429](https://github.com/blac9216/PriFly/issues/429) (R2's temporary
credentials signed locally), S74 was re-read and rewritten.
Also on 24 December 2026, for [#433](https://github.com/blac9216/PriFly/issues/433) (a q12 run's
Codex sign-in checked for expiry), S81 was added.
On 26 December 2026, for [#452](https://github.com/blac9216/PriFly/issues/452) (the Q13 probe's reader of
replica files), S82 was added, the inventory gained a row for `github.com/superfly/ltx` and
`github.com/pierrec/lz4/v4`, and the vulnerability scan was re-run.
Also on 26 December 2026, for [#494](https://github.com/blac9216/PriFly/issues/494) (the `go` job's steps
moved to the jobs `go-suite` and `q13-probe`), the rows that name a job were changed to name the one that
runs the tool now, and S59 says where its step is. No identity, license or vulnerability finding changed.
On 27 December 2026, for [#38](https://github.com/blac9216/PriFly/issues/38) (requests repeated after a
temporary storage failure), S83 was added.
On 28 December 2026, for [#570](https://github.com/blac9216/PriFly/issues/570) (the stack's private HerdR
server), S84 and S85 were added, the tool table gained rows for its two base images and for Docker Compose
and Buildx, and the runner image, Docker Engine and HerdR rows name it.
On 30 December 2026, for #743 (the three early publication proofs moved from `go-suite` to the job
`publication`), the rows that name a job were changed to name it too. No identity, license or
vulnerability finding changed. The same was done for #753, when the jobs `q13-accept` and `docker` were added.
On 30 December 2026, for [#694](https://github.com/blac9216/PriFly/issues/694), the row for the Workers' images was added.
A license identifier is the cited official source's classification, not legal advice. A fact
that was not verified is `UNKNOWN`.
On the same day, for #804 (the Workers' own engine), S86 and a row for its image were added.

### source-s53
**S53 — Go toolchain go1.27.5.** [Official release index](https://go.dev/dl/?mode=json&include=all), [linux/amd64 archive](https://go.dev/dl/go1.27.5.linux-amd64.tar.gz), [license classification for `std@go1.27.5`](https://pkg.go.dev/std@go1.27.5?tab=licenses), [license at the tag](https://go.googlesource.com/go/+/refs/tags/go1.27.5/LICENSE) and [BoringCrypto license at the tag](https://go.googlesource.com/go/+/refs/tags/go1.27.5/src/crypto/internal/boring/LICENSE), read 11 December 2026 for [#399](https://github.com/blac9216/PriFly/issues/399). Supplies the toolchain version, the go.dev archive digest and the licenses below. The index is a rolling page; on the read date it listed go1.27.5 as stable and as its newest release, and the archive downloaded from go.dev passed `sha256sum -c` against the linux/amd64 digest in the index's `sha256` field. Both license files in that archive are byte-identical to go1.27.1's, the toolchain this entry named from 16 September 2026 until #399. The recorded digest identifies only the go.dev linux/amd64 archive. CI's `go` job and the local Go-suite recipe in [testing.md](../process/testing.md) both install that archive, and both check the download against the digest pinned in `.github/workflows/go-checks.yml` ([S59](#source-s59)), not against a live read of the index.

### source-s54
**S54 — govulncheck and the Go vulnerability database.** [`golang.org/x/vuln` v1.8.0](https://pkg.go.dev/golang.org/x/vuln@v1.8.0), its [license classification](https://pkg.go.dev/golang.org/x/vuln@v1.8.0?tab=licenses) and [checksum-database record](https://sum.golang.org/lookup/golang.org/x/vuln@v1.8.0), and the [database module index](https://vuln.go.dev/index/modules.json), read 16 September 2026. A clean result is bounded by the database's modification time and govulncheck's source-mode reachability analysis. It is not proof that no vulnerability exists.

### source-s55
**S55 — `modernc.org/sqlite` v1.64.0.** [Package documentation](https://pkg.go.dev/modernc.org/sqlite@v1.64.0), [license classification](https://pkg.go.dev/modernc.org/sqlite@v1.64.0?tab=licenses) and [module proxy record](https://proxy.golang.org/modernc.org/sqlite/@v/v1.64.0.info) (time 2026-12-01, origin `gitlab.com/cznic/sqlite` at `6a88625bbbb68b6e93f486ee2a6b04e00126e683`), read 11 December 2026. Candidate identity and license only; not qualification evidence.

### source-s56
**S56 — Litestream v0.5.20.** [Official release](https://github.com/benbjohnson/litestream/releases/tag/v0.5.20) and [license at the tag](https://github.com/benbjohnson/litestream/blob/v0.5.20/LICENSE), the Apache License 2.0 text, read 11 December 2026. The tag is lightweight and names commit `f0d0c5de5cb274932a64e719302478e2710988ba` (`git ls-remote` of the official repository). Candidate identity and license only. [S34](#source-s34) and [S35](#source-s35) describe its behavior; neither source is qualification evidence.

### source-s57
**S57 — Pinned GitHub Actions.** [`actions/checkout` license](https://github.com/actions/checkout/blob/3d3c42e5aac5ba805825da76410c181273ba90b1/LICENSE) at the commit `.github/workflows/` pins, classified by the GitHub license API at that ref, read 16 September 2026 and re-read 17 September 2026. `actions/setup-go` was also pinned and classified MIT on 16 September 2026; since [#170](https://github.com/blac9216/PriFly/issues/170) no workflow uses it ([S58](#source-s58)).

### source-s58
**S58 — Former CI Go toolchain installer (historical).** Historical since [#170](https://github.com/blac9216/PriFly/issues/170): no workflow uses `actions/setup-go`, and the current CI install is [S59](#source-s59). This entry is retained for its stable identifier and as the record of why the installer was replaced; it describes no current pin. [`actions/setup-go` installer at the pinned commit](https://github.com/actions/setup-go/blob/b7ad1dad31e06c5925ef5d2fc7ad053ef454303e/src/installer.ts), [`versions-manifest.json` at `actions/go-versions` commit `98ce2ae5799f67db39142219d880a369fc6a4891`](https://github.com/actions/go-versions/blob/98ce2ae5799f67db39142219d880a369fc6a4891/versions-manifest.json), [release `1.27.1-33583469715`](https://github.com/actions/go-versions/releases/tag/1.27.1-33583469715) with its [release API record](https://api.github.com/repos/actions/go-versions/releases/tags/1.27.1-33583469715), and the `go` job log of [go-checks run 35162949684](https://github.com/blac9216/PriFly/actions/runs/35162949684), read 16 September 2026. At that commit the installer first looks in the runner's tool cache. On a miss it reads `versions-manifest.json` from the `main` branch of `actions/go-versions`, downloads the listed asset and computes no digest of it. If that path fails or the manifest lists no match, it falls back to downloading the go.dev archive, again without a digest check. Its only SHA-256 use names a cache directory for a custom download URL. The run's log reads "Acquiring 1.27.1 from https://github.com/actions/go-versions/releases/download/1.27.1-33583469715/go-1.27.1-linux-x64.tar.gz". The manifest entry lists `filename`, `arch`, `platform` and `download_url` and publishes no digest. The release API record publishes a `digest` for the asset.

### source-s59
**S59 — CI Go toolchain install step.** The `Install pinned Go toolchain (verify SHA-256, then extract)` step of the `go` job in `.github/workflows/go-checks.yml`, added by [#170](https://github.com/blac9216/PriFly/issues/170), and the `go` job log of [go-checks run 35165818590](https://github.com/blac9216/PriFly/actions/runs/35165818590), read 17 September 2026. The step fails unless the runner reports `Linux-x86_64` and `GO_ARCHIVE` matches the `go` directive in `go.mod`. It downloads `https://go.dev/dl/` plus `GO_ARCHIVE` over HTTPS only, including redirects, checks that file with `sha256sum -c` against `GO_ARCHIVE_SHA256`, and only then extracts the same file and puts its `go/bin` first on `PATH`. That run tested an earlier head of PR #171 whose install step, `run` block and `env` values included, is identical to the merged one. Its log reads "go1.27.1.linux-amd64.tar.gz: OK", and the next step's `go version` reads "go version go1.27.1 linux/amd64" from the extracted `go/bin`. Since [#494](https://github.com/blac9216/PriFly/issues/494) the step is in the `go-suite` job, unchanged.

### source-s60
**S60 — CI runner image observed by the bootstrap checks.** The `Set up job` logs of the `design-docs` job of [docs-checks run 35168447818](https://github.com/blac9216/PriFly/actions/runs/35168447818/job/105034709829) and the `go` job of [go-checks run 35168447780](https://github.com/blac9216/PriFly/actions/runs/35168447780/job/105034709702), both for commit `8a021e9644a1137eb1c30af8de15df124b3f8de6` on `main`; the image's [software list at tag `ubuntu24/20260907.300`](https://github.com/actions/runner-images/blob/ubuntu24/20260907.300/images/ubuntu/Ubuntu2404-Readme.md), which both logs name as "Included Software"; its [toolset at that tag](https://github.com/actions/runner-images/blob/ubuntu24/20260907.300/images/ubuntu/toolsets/toolset-2404.json); and the `actions/runner-images` license, classified MIT by the GitHub license API. Read 17 September 2026. Both logs read "Image: ubuntu-24.04" and "Version: 20260907.300.1", and "Download action repository 'actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1' (SHA:3d3c42e5aac5ba805825da76410c181273ba90b1)". Every `run` step logs "shell: /usr/bin/bash -e {0}". The software list reads "Bash 5.2.21(1)-release" and "Python 3.12.3", and its apt package table lists `coreutils` `9.4-3ubuntu6.3`, `curl` `8.5.0-2ubuntu10.13` and `tar` `1.35+dfsg-3ubuntu0.4`. Neither the software list nor the toolset names an `awk` package. The image a later run receives is whatever `ubuntu-latest` resolves to then.

### source-s61
**S61 — Ubuntu 24.04 package records for the runner-image tools.** The Launchpad API's published sources in the Ubuntu `noble` primary archive for `bash`, `coreutils`, `curl`, `gawk`, `mawk`, `python3.12` and `tar`; the Debian copyright files of [`bash` 5.2.21-2ubuntu4](https://changelogs.ubuntu.com/changelogs/pool/main/b/bash/bash_5.2.21-2ubuntu4/copyright), [`coreutils` 9.4-3ubuntu6.3](https://changelogs.ubuntu.com/changelogs/pool/main/c/coreutils/coreutils_9.4-3ubuntu6.3/copyright), [`curl` 8.5.0-2ubuntu10.13](https://changelogs.ubuntu.com/changelogs/pool/main/c/curl/curl_8.5.0-2ubuntu10.13/copyright), [`tar` 1.35+dfsg-3ubuntu0.4](https://changelogs.ubuntu.com/changelogs/pool/main/t/tar/tar_1.35+dfsg-3ubuntu0.4/copyright), [`gawk` 1:5.2.1-2ubuntu0.1](https://changelogs.ubuntu.com/changelogs/pool/main/g/gawk/gawk_5.2.1-2ubuntu0.1/copyright) and [`mawk` 1.3.4.20240123-1build1](https://changelogs.ubuntu.com/changelogs/pool/main/m/mawk/mawk_1.3.4.20240123-1build1/copyright); and the [Python 3.12 license page](https://docs.python.org/3.12/license.html). Read 17 September 2026. The `noble` Security pocket publishes `coreutils` 9.4-3ubuntu6.3 (31 August 2026), `curl` 8.5.0-2ubuntu10.13 (24 August 2026), `tar` 1.35+dfsg-3ubuntu0.4 (22 July 2026), `gawk` 1:5.2.1-2ubuntu0.1 (22 July 2026; also in Updates, and the Release pocket carries 1:5.2.1-2build3) and `python3.12` 3.12.3-1ubuntu0.17 (10 September 2026); `bash` 5.2.21-2ubuntu4 and `mawk` 1.3.4.20240123-1build1 are published only in the Release pocket. The copyright files' main `Files: *` licenses are GPL-3+ for `bash`, `coreutils`, `gawk` and `tar`, `curl` for `curl` and GPL-2.0-only for `mawk`; the Python page names the "Python Software Foundation License Version 2". A matching Security-pocket version means no newer Ubuntu security update was published for that package at the read date; it is not a CVE scan.

### source-s62
**S62 — gitleaks v8.30.1.** The [release tag `v8.30.1`](https://github.com/gitleaks/gitleaks/releases/tag/v8.30.1), which resolves to commit `83d9cd684c87d95d656c1458ef04895a7f1cbd8e`; its [`go.mod`](https://github.com/gitleaks/gitleaks/blob/v8.30.1/go.mod), which names module `github.com/zricethezav/gitleaks/v8`; the repository license, classified MIT by the GitHub license API; the repository's published security advisories; and the [GitHub Advisory Database](https://github.com/advisories) queried for that module in the `go` ecosystem. Read 17 September 2026. Both advisory reads returned no entries. `gitleaks version` on the machine that produced this change's evidence printed `8.30.1`. gitleaks runs as the local sanitize scan in [testing.md](../process/testing.md), and in `internal/gittransport` ([#650](https://github.com/blac9216/PriFly/issues/650)), whose tests run it in the `go-suite` job. For those, `scripts/live/gitleaks-install.sh` pins the SHA-256 of the release archive `gitleaks_8.30.1_linux_x64.tar.gz`. On 28 December 2026 that digest equalled the one in the release's `gitleaks_8.30.1_checksums.txt`, and the extracted executable printed `8.30.1`.

### source-s63
**S63 — Advisory reads for `actions/checkout`.** The tag [`v7.0.1`](https://github.com/actions/checkout/releases/tag/v7.0.1), which resolves to commit `3d3c42e5aac5ba805825da76410c181273ba90b1`, the commit `.github/workflows/` pins; the repository's published security advisories; and the [GitHub Advisory Database](https://github.com/advisories) queried for `actions/checkout` in the `actions` ecosystem. Read 17 September 2026. Both advisory reads returned no entries.

### source-s64
**S64 — `filippo.io/age` v1.3.2 and its required modules.** For each of `filippo.io/age` v1.3.2, `filippo.io/hpke` v0.4.0, `golang.org/x/crypto` v0.56.0, `golang.org/x/sys` v0.47.0, `golang.org/x/term` v0.45.0 and `c2sp.org/CCTV/age` v0.0.0-20260829155415-4448f2097b2d: the [module proxy](https://proxy.golang.org/) `.info` record, the [checksum database](https://sum.golang.org/) lookup record, the pkg.go.dev license tab (for example [`filippo.io/age@v1.3.2?tab=licenses`](https://pkg.go.dev/filippo.io/age@v1.3.2?tab=licenses)) and the license files in the downloaded module; and the [vulnerability database index](https://vuln.go.dev/index/modules.json) with its entries [GO-2026-5932](https://pkg.go.dev/vuln/GO-2026-5932), [GO-2026-6354](https://pkg.go.dev/vuln/GO-2026-6354) and [GO-2026-6355](https://pkg.go.dev/vuln/GO-2026-6355). Read 17 September 2026. The proxy records name upstream commits `b74dce4cdbe35b5e5f66c06d9612b72f89028758` (age), `73de0d40e4c029b58240bf5c64b480d44cdc8587` (hpke), `86efde54dc7069251a8b007026c500d28e4239ce` (crypto), `9e7e939dcafac07e8ab4cffa6e5fc74908413f00` (sys), `9f69229da31ca6a34b522f59dbe07cad5ea21587` (term) and `4448f2097b2daa812c91a26141f9f36c2096b9ca` (CCTV, subdirectory `age`). Each checksum record equals the module's two `go.sum` lines. pkg.go.dev classifies the first five BSD-3-Clause; for `c2sp.org/CCTV/age` its license-tab request redirects to the module page and no classification is shown, and the module holds only `internal/LICENSE`. For the requirement-graph-only modules `filippo.io/edwards25519` v1.2.0, `filippo.io/nistec` v0.0.4, `github.com/rogpeppe/go-internal` v1.16.0, `golang.org/x/net` v0.57.0, `golang.org/x/text` v0.41.0 and `golang.org/x/tools` v0.49.0, read the same day: the proxy `.info` records name upstream commits `b182a6575cfd9f4fbb1d1d4e487a6b00a3ec06f7`, `31a9bd87262540dbced1e04ca8c209958eb9b1f8`, `49d4e9ddb921430d6bb9ed28aeafc16676a18c65`, `b8f09f6f062ceb4531b7af4bd17a5c8fe9c4b2b5`, `acdba6655fd45cdb5ab73c9d6a8981333bd65a39` and `18332fec72972efbb8ab9881984fec2d8cfc2b58`; pkg.go.dev classifies all six BSD-3-Clause; no checksum record was compared, because none has `go.sum` lines, and no license file was read, because resolving the graph fetches only their `go.mod` files and no module zip; the vulnerability index names, as each entry's fixed version, versions at or below those selected, and has no entry for go-internal or `x/tools`. The hpke, crypto, sys and term `LICENSE` files are byte-identical to go1.27.1's `LICENSE` ([S53](#source-s53)). GO-2026-6354 and GO-2026-6355 affect `golang.org/x/crypto/ssh` below v0.56.0; GO-2026-5932 affects the `golang.org/x/crypto/openpgp` packages in every version and has no fix.

### source-s65
**S65 — `actions/cache` v6.1.0.** The tag [`v6.1.0`](https://github.com/actions/cache/releases/tag/v6.1.0), which resolves to commit `55cc8345863c7cc4c66a329aec7e433d2d1c52a9`; the repository license, classified MIT by the GitHub license API; the repository's published security advisories; and the [GitHub Advisory Database](https://github.com/advisories) queried for `actions/cache` in the `actions` ecosystem. Read 17 September 2026. Both advisory reads returned no entries.

### source-s66
**S66 — `modernc.org/sqlite` v1.64.0's module closure in this repository.** `go get modernc.org/sqlite@v1.64.0` and `go mod tidy` with go1.27.1 and the default `GOPROXY` and `GOSUMDB`, which check every new `go.sum` line against the [checksum database](https://sum.golang.org/) before writing it, then `go mod verify`; `go list -m all` and `go list -deps -test ./...` for which modules are selected and which are built; the license files in each downloaded module, including the driver's `LICENSE-3RD-PARTY.md`, which classifies every component linked into a program importing it; and `SELECT sqlite_version()` through the driver. Read 11 December 2026. The driver lifts `golang.org/x/sys` from v0.47.0 to v0.49.0 (minimum version selection) and `golang.org/x/tools` in the requirement graph from v0.49.0 to v0.52.0. Built (by the Q13 probe only): `modernc.org/sqlite` v1.64.0, `modernc.org/libc` v1.80.1, `modernc.org/mathutil` v1.7.1, `modernc.org/memory` v1.12.1, `github.com/google/uuid` v1.6.0, `github.com/dustin/go-humanize` v1.1.0 and `github.com/remyoudompheng/bigfft` v0.0.0-20230129092748-24d4a6f8daec. In `go.mod` but no package built on linux/amd64: `github.com/mattn/go-isatty` v0.0.24 and `github.com/ncruces/go-strftime` v1.1.0. The license files read BSD-3-Clause for every `modernc.org` module, uuid and bigfft, and MIT for go-humanize, go-isatty and go-strftime; `modernc.org/memory` also carries attribution files, and the driver's third-party notice names musl libc, go-netdb and nixpkgs (MIT) transpiled into `modernc.org/libc`, and SQLite (public domain) and sqlite-vec v0.1.9 (MIT) transpiled into the driver. The embedded SQLite reports `3.54.1`. `go.sum` lines only, nothing built: `modernc.org/cc/v4` v4.30.6-0.20261101114202-1b9d1a076f6b, `modernc.org/ccgo/v4` v4.38.1, `modernc.org/fileutil` v1.4.0, `modernc.org/gc/v2` v2.6.5, `modernc.org/gc/v3` v3.2.0, `modernc.org/goabi0` v0.2.0, `modernc.org/opt` v0.2.0, `modernc.org/sortutil` v1.2.1, `modernc.org/strutil` v1.2.1, `modernc.org/token` v1.1.0 (BSD-3-Clause), `github.com/google/pprof` v0.0.0-20261016150608-1facf8f91b50 (Apache-2.0), `github.com/hashicorp/golang-lru/v2` v2.0.7 (MPL-2.0), `golang.org/x/mod` v0.42.0, `golang.org/x/sync` v0.24.0 and `golang.org/x/tools` v0.52.0 (BSD-3-Clause), as their license files read.

### source-s67
**S67 — Litestream v0.5.20 release binary.** The release's [`checksums.txt`](https://github.com/benbjohnson/litestream/releases/download/v0.5.20/checksums.txt) and the [`litestream-0.5.20-linux-x86_64.tar.gz`](https://github.com/benbjohnson/litestream/releases/download/v0.5.20/litestream-0.5.20-linux-x86_64.tar.gz) archive, downloaded and hashed on 11 December 2026; the `litestream` executable extracted from it, its `litestream version` output and the build information `go version -m` reads from it. The archive's SHA-256 is `4e1688865b0b3e064de9ca3c6b4145389c4835b05c416e584f034b9c3bf424f6`, as `checksums.txt` lists it; the executable's is `0ca229bea9eded73f715375a2785041e4a5d588860a12c44dd5a0901bcfe5e8c`. It prints `0.5.20`, and its build information reads `vcs.revision=f0d0c5de5cb274932a64e719302478e2710988ba`, `vcs.modified=false`, `CGO_ENABLED=0` and go1.26.12, the commit [S56](#source-s56) names; it links `modernc.org/sqlite` v1.49.1, not the driver P4 names, because it is Litestream's own build. Identity only; not qualification evidence.

### source-s68
**S68 — govulncheck at the Q13 probe change.** `go run golang.org/x/vuln/cmd/govulncheck@v1.8.0 ./...` (and with `-show verbose`) with go1.27.1, `GOTOOLCHAIN=local` and `GOFLAGS=-mod=readonly`, against `https://vuln.go.dev`, on 11 December 2026, on this change's tree and on its base `71e8450`. The base reports 2 standard-library vulnerabilities its code calls (GO-2026-7038, GO-2026-6604). This change reports 16, all in the go1.27.1 standard library and fixed in go1.27.2 to go1.27.5: GO-2026-7052, -7051, -7049, -7038, -6859, -6809, -6617, -6613, -6612, -6611, -6610, -6608, -6607, -6605, -6604 and -6603, the added ones reached through the probe's `net/http`, `crypto/tls` and `encoding/json` use. Neither scan reports a vulnerability in any module this change adds or moves. The module-level findings are GO-2026-5932 (`golang.org/x/crypto` `openpgp`, not called) and GO-2026-6599 and GO-2026-6600 (`html/template`, not called).

### source-s69
**S69 — govulncheck at the go1.27.5 toolchain move.** `go run golang.org/x/vuln/cmd/govulncheck@v1.8.0 ./...` (and with `-show verbose`) with go1.27.5, `GOTOOLCHAIN=local` and `GOFLAGS=-mod=readonly`, against `https://vuln.go.dev` (index `db.json` modified 2026-12-10T21:46:02Z), on 11 December 2026, for [#399](https://github.com/blac9216/PriFly/issues/399), on this change's tree (base `562d453`). It scanned 8 root packages in 12 modules and the go1.27.5 standard library. Result, exit 0: "No vulnerabilities found." for symbols, "No other vulnerabilities found." for packages, and one module-level finding, GO-2026-5932 in `golang.org/x/crypto@v0.56.0`, "Fixed in: golang.org/x/crypto@v0.58.1-0.20261009181718-2f1f834330b2". The same scan over `go list ./...` without the probe package also reports no called vulnerability. The database's [module index](https://vuln.go.dev/index/modules.json), read the same day, lists 197 `stdlib` and 45 `toolchain` entries, each with a fixed version at or below go1.27.5.

### source-s70
**S70 — HerdR v0.9.5.** [herdr.dev/latest.json](https://herdr.dev/latest.json), the manifest `herdr update` and the install script read, and the [release asset](https://github.com/herdrdev/herdr/releases/download/v0.9.5/herdr-linux-x86_64) `herdr-linux-x86_64`, read and downloaded on 11 December 2026. The manifest names 0.9.5 the current stable release, protocol 22, with SHA-256 `14d9e8bc8b4a9e0118d77c32266f76d461f09b40342eb23752960bd89f59929d` for that asset, and the downloaded asset hashes to it. The executable prints `herdr 0.9.5`, and its headless server reports version 0.9.5, protocol 22. Its [stable documentation index](https://herdr.dev/llms.txt) and full text, read the same day, give the socket path resolution (`HERDR_SOCKET_PATH`) and the `[session] resume_agents_on_restore` setting `scripts/qualification/early/launcher/` uses. Re-read on 13 December 2026 at 15:36 UTC, the manifest still named 0.9.5, protocol 22. License not read: `UNKNOWN`. Identity only; not qualification evidence.

### source-s71
**S71 — Codex CLI 0.177.4.** The npm registry's `@openai/codex` record, read 13 December 2026 at 15:36 UTC: dist-tag `latest` is 0.177.4 (published 12 December 2026 at 22:05 UTC), `dist.integrity` `sha512-lfogbYX9uDPAxBbIsVx1RbkYqwmi3Ir8EtY5O/yc3C2/lw0wFT91gNxh52Pv3jAymVjG67t5xByWEms3IX7rpw==`, license field Apache-2.0. The earlier pin, 0.177.0, was `latest` when first read on 11 December before 05:58 UTC; 0.177.1 took the tag at 05:58:30 UTC that day. Installed from the lockfile `scripts/qualification/early/launcher/npm/codex-cli/package-lock.json`, which carries the integrity of it and of its platform packages; `codex --version` prints `codex-cli 0.177.4`, and `codex --help` documents `--model`, `--sandbox`, `--ask-for-approval`, `--no-daemon` and the positional first prompt the launcher passes. Identity only; not qualification evidence.

### source-s72
**S72 — Claude Code 2.1.346.** The npm registry's `@anthropic-ai/claude-code` record, read 13 December 2026 at 15:36 UTC: dist-tags `latest` 2.1.346 (published 11 December 2026 at 18:45 UTC), `next` 2.1.346 and `stable` 2.1.332; `dist.integrity` of 2.1.346 `sha512-V43QT4ASZlnSE5Jo0gUkg/JDWcjUS2OhQNuNp5d2ULYUj+NuvWg5LRCc4jizUSTnt63Pci6E+4aZOMDSX5whVA==`; license field "SEE LICENSE IN README.md". The earlier pin, 2.1.341, was `latest` on 11 December. Installed from the lockfile `scripts/qualification/early/launcher/npm/claude-code/package-lock.json`; `claude --version` prints `2.1.346 (Claude Code)`, and `claude --help` documents `--model`, `--effort` (low, medium, high, xhigh, max), `--permission-mode` (including `dontAsk`), `--allowedTools` and the positional first prompt. Identity only; not qualification evidence.

### source-s73
**S73 — The Q12 attempt image's base.** `node:22-bookworm-slim` pulled from Docker Hub on 11 December 2026, index digest `sha256:bb1bfa8eeb0ecbb463fc52f1b689d147b73f53cc57ab6cf0d22eb27504e27070`, Node.js v22.24.0. Pinned by that digest in `scripts/qualification/early/launcher/env.sh`. Identity only; no vulnerability scan of the image was run.

### source-s74
**S74 — Cloudflare R2 temporary credentials.** [Temporary credentials](https://developers.cloudflare.com/r2/api/s3/temporary-credentials/), [Authenticate against R2 with temporary credentials](https://developers.cloudflare.com/r2/examples/authenticate-r2-temp-credentials/) and [Authentication](https://developers.cloudflare.com/r2/api/tokens/), read on 24 December 2026 for [#429](https://github.com/blac9216/PriFly/issues/429); the first was also read on 11 December. The Authentication page says the Object Read & Write and Object Read only permissions "are only supported by the S3-compatible API, not the Cloudflare REST API", and that the S3 secret access key is "the SHA-256 hex digest of the API token `value`". The Temporary credentials page gives two ways to make a set: the REST Temporary Credentials API, and "signing a JWT with your parent API token's secret access key". For the second: sign with HS256; the temporary secret access key is the SHA-256 hex digest of the signed JWT; the session token is `base64("jwt/" + <signed-jwt>)`; "the parent access key ID is reused as the temporary access key ID". The claims (`bucket`, `scope`, `paths`, `sub` the account ID, `iss` the parent access key ID, `aud` the endpoint's host, `iat`, `exp`) are the example page's `createTempCredentials`. "A temporary credential cannot exceed the permissions of its parent token", and "the session token is sent with every request via the `X-Amz-Security-Token` header". No page names a parent token type that local signing refuses, and none says that it accepts an Object Read & Write parent in so many words; whether R2 accepts the sets signed here is `UNKNOWN` until a live run's first R2 request. A set is scoped with `prefixPaths` ("keys starting with any listed prefix"). The page does not say how a prefix restriction treats `ListObjectsV2` under that prefix, so whether the probe's listing is allowed by the prefix-scoped key is a live check (#387's verification list), `UNKNOWN` until then. Read again on 28 December 2026: the scope `object-read-only` is described as "Read and list objects in the bucket"; the page still does not say how a prefix limits a listing. `check-stored.yml` is the first use of that scope, so whether R2 lets such a key list its own prefix is `UNKNOWN` until that job runs. Read for `scripts/live/r2-mint.sh` and the probe gateway's `Q13_S3_SESSION_TOKEN`.

### source-s75
**S75 — CI runner image reported by the `go` job at `6494fe9`.** The `Set up job` log of the `go` job of [go-checks run 48759902834](https://github.com/blac9216/PriFly/actions/runs/48759902834/job/149896825009), for commit `6494fe9e55f4c61ed040057fb9e8d74f45a9d851` on `main`, and the image's [software list at tag `ubuntu26/20261129.15`](https://github.com/actions/runner-images/blob/ubuntu26/20261129.15/images/ubuntu/Ubuntu2604-Readme.md), which the log names as "Included Software". Read 11 December 2026, for [#405](https://github.com/blac9216/PriFly/issues/405). The log reads "Image: ubuntu-26.04" and "Version: 20261129.15.1". The software list reads "Docker Client 29.4.2", "Docker Server 29.4.2" and "jq 1.8.1", and its apt package table lists `sudo` `1.9.17p2-1ubuntu3.2`, `acl` `2.3.2-2`, `openssh-client` `1:10.2p1-2ubuntu3.8` and `jq` `1.8.1-4ubuntu2`. The list names no package or source for the Docker Engine and CLI. No license, Ubuntu security publication or CVE record was read for any of these. Identity only; the older tool rows still cite [S60](#source-s60), the image observed at `8a021e9`.

### source-s76
**S76 — age v1.3.2, the CLI `scripts/live/age-install.sh` installs.** The release archive `age-v1.3.2-linux-amd64.tar.gz`, whose SHA-256 is `cbe24006683f8eb669266162894b9a522a1af52f2665fbc63a4bb032ed26ac10` ([release asset](https://github.com/FiloSottile/age/releases/download/v1.3.2/age-v1.3.2-linux-amd64.tar.gz)), downloaded on 11 December 2026 for [#410](https://github.com/blac9216/PriFly/issues/410), hashed with `sha256sum`, and installed the same day by running `age-install.sh`, which checked it against that digest before extracting; the [license classification for `filippo.io/age@v1.3.2`](https://pkg.go.dev/filippo.io/age@v1.3.2?tab=licenses), read the same day, BSD-3-Clause. The archive holds `age/age`, `age/age-keygen`, `age/age-inspect`, `age/age-plugin-batchpass`, `age/age-plugin-pq`, `age/age-plugin-tag`, `age/age-plugin-tagpq` and `age/LICENSE`; `age-install.sh` extracts only `age/age` and `age/age-keygen`. `age/LICENSE` is the `filippo.io/age` v1.3.2 module zip's `LICENSE` from the [module proxy](https://proxy.golang.org/filippo.io/age/@v/v1.3.2.zip), byte for byte in its first 29 lines, followed by the Go Authors' BSD-3-Clause license text. `age --version` and `age-keygen --version` print `v1.3.2`. The build information `go version -m` reads from both executables is go1.27.0, `CGO_ENABLED=0`, `-trimpath=true`, `vcs.revision=b74dce4cdbe35b5e5f66c06d9612b72f89028758` (the upstream commit [S64](#source-s64)'s proxy record names for the `filippo.io/age` v1.3.2 module) and `vcs.modified=false`. `age`'s dependencies are `filippo.io/edwards25519` v1.2.0, `filippo.io/hpke` v0.4.0, `filippo.io/nistec` v0.0.4, `golang.org/x/crypto` v0.55.0, `golang.org/x/sys` v0.47.0 and `golang.org/x/term` v0.45.0; `age-keygen`'s are hpke, `x/crypto`, `x/sys` and `x/term` at the same versions. This is not the build `go.mod` resolves: `go.mod` selects `golang.org/x/crypto` v0.56.0 ([S64](#source-s64)), and this repository's toolchain is go1.27.5 ([S53](#source-s53)). `go run golang.org/x/vuln/cmd/govulncheck@v1.8.0 -mode binary` on each executable, the same day, against `https://vuln.go.dev` (database modified 2026-12-10T21:46:02Z), exits 0 for both and reports no vulnerability whose symbols are in either binary. For `age` it reports three vulnerabilities in imported packages whose symbols it does not find: GO-2026-6809 (`crypto/x509`, fixed in go1.27.3) and GO-2026-6354 and GO-2026-6355 (`golang.org/x/crypto/ssh` below v0.56.0, the pair [S64](#source-s64) names), and 20 in required modules; for `age-keygen`, none in imported packages and 23 in required modules. v1.2.1, which this entry named from #405 until #410, was read the same day: archive SHA-256 `7df45a6cc87d4da11cc03a539a7470c15b1041ab2b396af088fe9990f7c79d50`, built with go1.23.4 from `482cf6fc9babd3ab06f6606762aac10447222201`, and 7 vulnerabilities whose symbols are in `age`.

### source-s77
**S77 — The Q12 attempt images' npm installs, measured outside the image.** `npm ci --no-audit --no-fund --ignore-scripts` from each lockfile in `scripts/qualification/early/launcher/npm/`, then Claude Code's `install.cjs` (its `postinstall`) run by hand, with npm 10.9.9 and Node.js v22.23.5 on an Ubuntu glibc x86_64 host, on 11 December 2026 for [#405](https://github.com/blac9216/PriFly/issues/405), and again on 13 December 2026 for [#388](https://github.com/blac9216/PriFly/issues/388) at the versions below. This is not the attempt image's own Node.js ([S73](#source-s73)). Codex CLI: the lockfile installs `@openai/codex` 0.177.4 and, at `node_modules/@openai/codex-linux-x64`, the registry package `@openai/codex` at version `0.177.4-linux-x64` (`resolved` `https://registry.npmjs.org/@openai/codex/-/codex-0.177.4-linux-x64.tgz`, integrity `sha512-DRvCCqRt4krDATyxcEYVHHniCshGkSlDOAyZXp0APe1y9F3ZFlDnNKZSnGVtQVUPhjR/h5t4GeT8jCp/kUnfFw==`). `bin/codex.js` maps the target `x86_64-unknown-linux-musl` to that alias, and the alias holds `vendor/x86_64-unknown-linux-musl/bin/codex`; `codex --version` prints `codex-cli 0.177.4`. Claude Code: the lockfile installs `@anthropic-ai/claude-code` 2.1.346, `@anthropic-ai/claude-code-linux-x64` 2.1.346 (integrity `sha512-Q6rFxBhRL4snF1iEsAVkDXGYQbSEDjgkbDmmtCBhFHYt1N3v0k7AB0R6MZFbqkUBvRclX5RD9lDNfYMqrPrM8w==`) and `@anthropic-ai/claude-code-linux-x64-musl` 2.1.346, since the lockfile gives both an `os` and a `cpu` but no `libc`. On glibc, `install.cjs` hard-linked `claude-code-linux-x64/claude` as `bin/claude.exe` (one inode), which prints `2.1.346 (Claude Code)`; the musl package is installed and unused. The lockfiles' `license` fields read `Apache-2.0` for every Codex package and `SEE LICENSE IN LICENSE.md` for the Claude Code platform packages. No vulnerability scan was run.

### source-s78
**S78 — `actions/upload-artifact` v7.0.2.** The tag [`v7.0.2`](https://github.com/actions/upload-artifact/releases/tag/v7.0.2), which `git ls-remote` resolves to commit `cf430e030ddbb5b0abf93d22962f4752f3646cd9`, the commit `live-probe.yml` pins; the [`LICENSE`](https://github.com/actions/upload-artifact/blob/cf430e030ddbb5b0abf93d22962f4752f3646cd9/LICENSE) file at that commit, the MIT License text; its `package.json` (`version` 7.0.2) and `package-lock.json`, which installs `@actions/artifact` 6.3.1; and the [OSV](https://osv.dev/) query for `actions/upload-artifact` in the `GitHub Actions` ecosystem, which carries the GitHub Advisory Database's reviewed advisories. Read 11 December 2026, for [#412](https://github.com/blac9216/PriFly/issues/412). The OSV query returned no entries. The GitHub license API, the repository's own security-advisory page and the [GitHub Advisory Database](https://github.com/advisories) search were not readable from the machine that made this change (this session's GitHub API access reaches only this repository, and both pages answered HTTP 403), so the license is read from the file, not the API's classification, and anything those two advisory sources hold that OSV does not is `UNKNOWN`. For `@actions/artifact`, the toolkit package this Action bundles, OSV names GHSA-6q32-hq47-5qq3 (CVE-2024-42471), affecting versions from 2.0.0, fixed in 2.1.2; whether the committed `dist/` bundle was built from the lockfile's 6.3.1 was not checked.

### source-s79
**S79 — `actions/download-artifact` v8.0.2.** The tag [`v8.0.2`](https://github.com/actions/download-artifact/releases/tag/v8.0.2), which `git ls-remote` resolves to commit `9000827ccba6bdab643e8b6fd33ac0654aef8333`, the commit `live-probe.yml` pins; the [`LICENSE`](https://github.com/actions/download-artifact/blob/9000827ccba6bdab643e8b6fd33ac0654aef8333/LICENSE) file at that commit, the MIT License text, byte-identical to [S78](#source-s78)'s; its `package.json` (`version` 8.0.2) and `package-lock.json`, which installs `@actions/artifact` 6.3.1; and the [OSV](https://osv.dev/) query for `actions/download-artifact` in the `GitHub Actions` ecosystem. Read 11 December 2026, for [#412](https://github.com/blac9216/PriFly/issues/412). The query returned one entry, GHSA-cxww-7g56-2vh6 (an arbitrary file write through path-traversal names in a downloaded artifact; the record cites GHSA-6q32-hq47-5qq3, CVE-2024-42471, the `@actions/artifact` advisory), whose record cites the repository's own advisory page, affecting versions from 4.0.0, fixed in 4.1.3; v8.0.2 is outside that range, and the same query with version 8.0.2 returned no entries. The same three sources as [S78](#source-s78) were not readable, with the same consequence, and the same `@actions/artifact` note applies.

### source-s80
**S80 — `github.com/santhosh-tekuri/jsonschema/v6` v6.0.3 and the modules it brings.** `go get github.com/santhosh-tekuri/jsonschema/v6@v6.0.3` and `go mod tidy` with go1.27.5 and the default `GOPROXY` and `GOSUMDB`, which check every new `go.sum` line against the [checksum database](https://sum.golang.org/) before writing it; `go list -deps -test ./...` and `go list -deps ./cmd/... ./scripts/...` for which packages are built and by what; `go mod graph`; for each of jsonschema v6.0.3, `golang.org/x/text` v0.41.0 and `github.com/dlclark/regexp2` v1.11.0, the [module proxy](https://proxy.golang.org/) `.info` record, the checksum-database lookup record and the license file in the downloaded module; and the [vulnerability database index](https://vuln.go.dev/index/modules.json). Read 13 December 2026 for [#414](https://github.com/blac9216/PriFly/issues/414). The proxy records name upstream commits `b0fc661f4939578bc429f408c18202573dbafcc4` (jsonschema, tag `v6.0.3`, time 2026-06-28), `acdba6655fd45cdb5ab73c9d6a8981333bd65a39` (`x/text`, the commit [S64](#source-s64) names) and `05e6ac2ab64bbfb3b0ece82156906edbe794b140` (regexp2). Each checksum record equals the module's two `go.sum` lines. The license files read Apache-2.0 for jsonschema and MIT for regexp2, and `x/text`'s `LICENSE` is byte-identical to go1.27.5's. jsonschema requires `x/text` v0.14.0; v0.41.0 is selected because `golang.org/x/crypto` already requires it. Built: jsonschema and `x/text`'s `message`, `language`, `feature/plural` and `message/catalog` packages with their internal packages, by `internal/store` and its tests only; no command or script package imported `internal/store` when this was read. Since [#415](https://github.com/blac9216/PriFly/issues/415) the Q13 probe (`scripts/qualification/early/probe`) imports it, and so builds the same packages. Since [#478](https://github.com/blac9216/PriFly/issues/478) the tests of `internal/bundle` import jsonschema. regexp2 has `go.sum` lines only: jsonschema requires it, but no package of it is built. The index has no entry for jsonschema or regexp2; every `x/text` entry is fixed at or below v0.41.0, the latest (GO-2026-6629) at v0.41.0.

### source-s81
**S81 — When Codex CLI 0.177.4 refreshes a ChatGPT sign-in.** [`login/src/auth/manager.rs`](https://github.com/openai/codex/blob/50c90d2e9294930c2a5ee77eb106498f1e2a096e/codex-rs/login/src/auth/manager.rs) and [`login/src/token_data.rs`](https://github.com/openai/codex/blob/50c90d2e9294930c2a5ee77eb106498f1e2a096e/codex-rs/login/src/token_data.rs) at tag `rust-v0.177.4`, which `git ls-remote` resolves to commit `50c90d2e9294930c2a5ee77eb106498f1e2a096e`. Read 24 December 2026, for [#433](https://github.com/blac9216/PriFly/issues/433). `proactive_refresh_reason` reads the access token's `exp`: if it can be read, a refresh is due when `exp` is at most 5 minutes away (`CHATGPT_ACCESS_TOKEN_REFRESH_WINDOW_MINUTES`), and the age of `last_refresh` is not looked at; only if it cannot be read is a refresh due when `last_refresh` is more than 8 days old (`TOKEN_REFRESH_INTERVAL`). `parse_jwt_expiration` takes the token's first three dot-separated parts, each non-empty, decodes the second as unpadded base64url JSON, and reads `exp` as a 64-bit integer; it does not check the signature. `UnauthorizedRecovery` can also refresh after a request is rejected as unauthorized, whatever `exp` says. Read from source, not observed in a run.

### source-s82
**S82 — `github.com/superfly/ltx` v0.5.3 and `github.com/pierrec/lz4/v4` v4.1.23.** `go get github.com/superfly/ltx@v0.5.3` and `go mod tidy` with go1.27.5 and the default `GOPROXY` and `GOSUMDB`, which check every new `go.sum` line against the [checksum database](https://sum.golang.org/) before writing it; for each module, the [module proxy](https://proxy.golang.org/) `.info` record, the checksum-database lookup record, the license file in the downloaded module, the [vulnerability database index](https://vuln.go.dev/index/modules.json) and the [OSV](https://osv.dev/) query for the version; and `go run golang.org/x/vuln/cmd/govulncheck@v1.8.0 -show verbose ./...` against `https://vuln.go.dev` (index `db.json` modified 2026-12-16T21:59:06Z). Read 26 December 2026 for [#452](https://github.com/blac9216/PriFly/issues/452). The proxy records name upstream commits `f299ac5b951cdb69ed7a99e957b4ed66cba32560` (ltx, 2026-09-10) and `cd9d7a4f66405a92f4881933816b828b0f7d5fe2` (lz4, 2025-05-10). Each checksum record equals the module's two `go.sum` lines. The license files read Apache-2.0 for ltx and BSD-3-Clause for lz4. ltx requires lz4 v4.1.23, and `go version -m` shows the Litestream 0.5.20 executable ([S67](#source-s67)) built with the same two versions and hashes. Neither module has a database entry or an OSV entry, and the scan, exit 0, reports no vulnerability in a called symbol or an imported package, and one in a required module, GO-2026-5932 in `golang.org/x/crypto`, as [S69](#source-s69) does. **Retraction:** lz4's author has retracted v4.1.23 through v4.1.29 ([lz4 v4.2.0 `go.mod`](https://github.com/pierrec/lz4/blob/v4.2.0/go.mod)), because "Reader.WriteTo silently drops data after a partial Read" ([pull request 251](https://github.com/pierrec/lz4/pull/251)); `io.Copy` uses that method. govulncheck does not report retractions. By its source, ltx v0.5.3 never calls it outside its tests: its decoder calls `lz4.UncompressBlock`, or for an older page format reads through `io.ReadFull` or `io.ReadAll`, which call `Read`, and it checks the file's checksum over the decompressed pages. Litestream 0.5.20 itself wraps an lz4 reader in one place, `internal/internal.go`, used only to restore v0.3 backups, which PriFly never has.

### source-s83
**S83 — Cloudflare R2 error codes.** [Error codes](https://developers.cloudflare.com/r2/api/error-codes/), read 27 December 2026. For 500 `InternalError` it says "Retry the request"; for 503 `ServiceUnavailable`, "Retry with exponential backoff"; for 429 `TooManyRequests` it names a limit of one write a second to one key and gives no retry advice. It does not say whether a write answered with one of these may have been applied, so the repeat rule assumes that it may.

### source-s84
**S84 — The base images of the stack's `herdr` service.** `golang:1.27.5-bookworm`, index digest `sha256:d545147393d9f53226bb60624f0f53a6173493c9d3eb456ec800e15b9152036e`, which builds `prifly-herdr`, and `debian:bookworm-slim`, index digest `sha256:8fc23199a66929a35c183c2592c022cd5a99f07fd512fc0e1b9cee4b7329fe2c`, which it runs on. Both pulled from Docker Hub on 28 December 2026 and pinned by digest in `deploy/runtime/herdr.Dockerfile`. Identity only; no vulnerability scan of either was run.

### source-s85
**S85 — Docker Compose and Buildx on the CI runner.** The runner image's [software list at tag `ubuntu26/20261214.36`](https://github.com/actions/runner-images/blob/ubuntu26/20261214.36/images/ubuntu/Ubuntu2604-Readme.md), for the image version `20261214.36.1` that the `go-suite` job reported at `3fb9bf8`, read 28 December 2026. It names "Docker Compose 5.1.3" and "Docker-Buildx 0.39.1", and the same Docker Client and Server versions as [S75](#source-s75). It names no package or source for them. No license, security publication or CVE record was read. Identity only.

### source-s86
**S86 — The image of the stack's `worker-engine` service.** `docker:29.10.2-dind`, index digest `sha256:2e5afaf0dca61bfd7da2939d4d446772b9fdcd2f9da0d18a4613d4a454dfb30c`, pulled from Docker Hub on 30 December 2026 and pinned by digest in `deploy/worker-engine/compose.yaml`. Its `dockerd` says "Docker version 29.10.2, build d47b472", and its `runc` 1.5.3. Identity only; no vulnerability scan was run.

### Current dependency inventory

| Component | Exact identity | Pinned by | License | Vulnerability disposition |
|---|---|---|---|---|
| Go toolchain and standard library — CI (`go-checks.yml`) and local Go suite | `go1.27.5`; `go1.27.5.linux-amd64.tar.gz` from go.dev, SHA-256 `174b28eaedab04ef98bf14ee72d24122d14f66fcde618c76028b61d9f88fff91` ([S53](#source-s53)), checked locally with `sha256sum -c` on the read date. This row restates the digest as the identity it dispositions; the pin is `GO_ARCHIVE_SHA256` in `go-checks.yml`, and if the two differ the workflow is what runs, this row is stale and `scripts/docs/check-go-digest.sh` fails the documentation suite. Other platform archives' digests: `UNKNOWN`, not recorded. | Version: `go` directive in `go.mod`; `GOTOOLCHAIN=local`. Archive: `GO_ARCHIVE` and `GO_ARCHIVE_SHA256` on the `go-suite` job's install step; the other four long jobs of `go-checks.yml` install from the same two values through `scripts/live/go-toolchain.sh`, which checks the digest too. **Verified in CI**: that step checks the download with `sha256sum -c` before extracting it, and fails on a digest mismatch or on a `GO_ARCHIVE` that does not match `go.mod` ([S59](#source-s59)). The [testing.md](../process/testing.md) recipe reads both values from the workflow and checks its download the same way. | BSD-3-Clause ([S53](#source-s53)); BoringCrypto note below | No known vulnerability found at go1.27.5 ([S69](#source-s69)); see below |
| `filippo.io/age` (bootstrap decryption; built) | `v1.3.2`, `h1:r6RSZLFSMm6rzKepZ7ZAYkKCu14f3/Me8c7uKYh7C8c=` ([S64](#source-s64)) | Direct `require` in `go.mod`; `go.sum`; `GOFLAGS=-mod=readonly`; CI `go mod verify` | BSD-3-Clause ([S64](#source-s64)) | No known vulnerability: govulncheck reports none (below); its one database entry was fixed in v1.2.1 |
| `filippo.io/hpke` (required by age; built) | `v0.4.0`, `h1:p575VVQ6ted4pL+it6M00V/f2qTZITO0zgmdKCkd5+A=` ([S64](#source-s64)) | Indirect `require` in `go.mod`; `go.sum`; as above | BSD-3-Clause ([S64](#source-s64)) | No known vulnerability: no database entry |
| `golang.org/x/crypto` (required by age; built) | `v0.56.0`, `h1:GUh5Ii4J5jtcseSMiRqr1jXCNHoxjeV9Fmekc2oLy6Y=` ([S64](#source-s64)). age requires v0.55.0; v0.56.0 is selected because it fixes GO-2026-6354 and GO-2026-6355 | Indirect `require` in `go.mod`; `go.sum`; as above | BSD-3-Clause ([S64](#source-s64)) | GO-2026-5932 (`openpgp`) is in the module but not called: no `openpgp` package is in the build. Accepted until a module change re-runs the scan (rule 3). The database named no fix when this row was written ([S64](#source-s64)); at [S69](#source-s69) it names `v0.58.1-0.20261009181718-2f1f834330b2`, which this module does not select |
| `golang.org/x/sys` (required by x/crypto and the SQLite driver; built; `unix` in `internal/launcher` and in tests) | `v0.49.0`, `h1:XbzkgYJHdqh/8m2Uu0W/dQv8nktxx4BFHp1M0gROTXA=` ([S66](#source-s66)); v0.47.0 ([S64](#source-s64)) until the driver's requirement lifted it | Direct `require` in `go.mod`; `go.sum`; as above | BSD-3-Clause ([S64](#source-s64), [S66](#source-s66)) | No known vulnerability: both database entries are fixed at or below v0.44.0, and the scan at this change reports none ([S68](#source-s68)) |
| `modernc.org/sqlite` (SQLite driver; built by the Q13 probe, `scripts/qualification/early/probe`, and by `internal/store` and its tests, never by a product binary) | `v1.64.0`, `h1:xCoLcRc2g33gLkmaRrcsJLitr4TRMQGGb3H4HYs3mbM=`; embeds SQLite `3.54.1` ([S55](#source-s55), [S66](#source-s66)) | Direct `require` in `go.mod`; `go.sum`; as above; `probe.sh` builds with `CGO_ENABLED=0` and refuses sources other than the `go.mod`, `go.sum`, probe and `internal/store` files whose digest it carries | BSD-3-Clause; SQLite public domain; sqlite-vec MIT ([S66](#source-s66)) | No known vulnerability: no database entry ([S68](#source-s68)). Candidate, not qualified (below) |
| `modernc.org/libc`, `modernc.org/mathutil`, `modernc.org/memory`, `github.com/google/uuid`, `github.com/dustin/go-humanize`, `github.com/remyoudompheng/bigfft` (required by the driver; built by the Q13 probe and `internal/store`) | `v1.80.1` `h1:ejn7HtTV3GknNKbklqWQ1nvUrfX8mTxs1D+xp/JQwy4=`; `v1.7.1` `h1:GCZVGXdaN8gTqB1Mf/usp1Y/hSqgI2vAGGP4jZMCxOU=`; `v1.12.1` `h1:nFMiWrpStgZczNl6XI9GnIk/rWhYIyHGUaR04pGbp9g=`; `v1.6.0` `h1:NIvaJDMOsjHA8n1jAhLSgzrAzy1Hgr+hNrb57e+94F0=`; `v1.1.0` `h1:dbKTrvD0klcbBV/h4AWJdMuZogJACoMlvWIWZ5b2xWg=`; `v0.0.0-20230129092748-24d4a6f8daec` `h1:W09IVJc94icq4NjY3clb7Lk8O1qJ8BdBEF8z0ibU0rE=` ([S66](#source-s66)) | Indirect `require` in `go.mod`; `go.sum`; as above | BSD-3-Clause, except go-humanize MIT; libc carries musl, go-netdb and nixpkgs (MIT) ([S66](#source-s66)) | No known vulnerability: no database entry ([S68](#source-s68)) |
| `github.com/mattn/go-isatty`, `github.com/ncruces/go-strftime` (in `go.mod` for the driver; no package built on linux/amd64) | `v0.0.24` `h1:tGZZoVgT/KiqK1c8ocVLeDS8BSWMRd47J3Lbz7vsReI=`; `v1.1.0` `h1:vtPmPWMkb539RGV9WpWT9EwJGvrOCKvMNI4obWL47Hk=` ([S66](#source-s66)) | Indirect `require` in `go.mod`; `go.sum` | MIT ([S66](#source-s66)) | Not in the scanned packages |
| `golang.org/x/term`, `c2sp.org/CCTV/age` (`go.sum` lines only; not built) | `v0.45.0`, `h1:NwWyBmoJCbfTHpxrWoZ9C6/VxOf7ic219I8xZZFdrf0=`; `v0.0.0-20260829155415-4448f2097b2d`, `h1:Blprhc2SbChNZtWcU+BLTM4YdoqYAS9V7cJgOwJKyAs=` ([S64](#source-s64)). Checksums only: no package of either is built or tested by this module | `go.sum` | BSD-3-Clause; `UNKNOWN` for CCTV ([S64](#source-s64)) | Not in the scanned packages; the database index has no entry for either |
| The driver's build and test modules (`go.sum` lines only; not built): ten `modernc.org` modules (`cc/v4`, `ccgo/v4`, `fileutil`, `gc/v2`, `gc/v3`, `goabi0`, `opt`, `sortutil`, `strutil`, `token`), `github.com/google/pprof`, `github.com/hashicorp/golang-lru/v2`, `golang.org/x/mod`, `golang.org/x/sync`, `golang.org/x/tools` | The versions and `go.sum` lines [S66](#source-s66) lists; `golang.org/x/tools` is now v0.52.0, with a `go.sum` line. Checksums only: no package of any is built or tested by this module | `go.sum` | BSD-3-Clause, except pprof Apache-2.0 and golang-lru MPL-2.0 ([S66](#source-s66)) | Not in the scanned packages |
| `github.com/santhosh-tekuri/jsonschema/v6` (record JSON Schema validation; built by `internal/store` and its tests, through `internal/store` by the Q13 probe, and by the tests of `internal/bundle`, never by a product binary) | `v6.0.3`, `h1:1EYB5IzjZawrrnELUi78f9fPu57HuXjmddZPjrls/28=` ([S80](#source-s80)). The owner chose it on 13 December 2026 over an in-repository subset validator (ADR-0032) | Direct `require` in `go.mod`; `go.sum`; `GOFLAGS=-mod=readonly`; CI `go mod verify` | Apache-2.0 ([S80](#source-s80)) | No known vulnerability: no database entry, and the scan reports none ([S80](#source-s80), below) |
| `golang.org/x/text` (required by jsonschema and x/crypto; built by `internal/store`, through it by the Q13 probe, and by the tests of `internal/bundle`) | `v0.41.0`, `h1:vz/seA0lnX87Othu2f/0L24RcgrXD9/YFTSuGjj3rH8=` ([S80](#source-s80)). In the requirement-graph row below, with no `go.sum` line, until jsonschema's packages built it | Indirect `require` in `go.mod`; `go.sum`; as above | BSD-3-Clause ([S64](#source-s64), [S80](#source-s80)) | No known vulnerability: every database entry is fixed at or below v0.41.0, and the scan reports none ([S80](#source-s80)) |
| `github.com/superfly/ltx` (reads Litestream's replica files; built by the Q13 probe, never by a product binary) and `github.com/pierrec/lz4/v4` (required by ltx; built with it) | `v0.5.3`, `h1:fl2YH4xlLcOaS+On4yzex9V05ZGeOmcm3iFcLALqkQY=`; `v4.1.23`, `h1:oJE7T90aYBGtFNrI8+KbETnPymobAhzRrR8Mu8n1yfU=` ([S82](#source-s82)) | Direct and indirect `require` in `go.mod`; `go.sum`; `GOFLAGS=-mod=readonly`; CI `go mod verify` | Apache-2.0; BSD-3-Clause ([S82](#source-s82)) | No known vulnerability: no database entry for either, and the scan reports none ([S82](#source-s82)). lz4 v4.1.23 is retracted by its author for a fault in a method ltx does not call ([S82](#source-s82)); it stays because ltx v0.5.3 and the pinned Litestream use it. The probe may not import lz4 itself (`TestProbeDoesNotImportLZ4`). Look again when ltx or Litestream changes version (rule 3) |
| `github.com/dlclark/regexp2` (required by jsonschema; `go.sum` lines only; not built) | `v1.11.0`, `h1:G/nrcoOa7ZXlpoa/91N3X7mM3r8eIlMBBJZvsz/mxKI=` ([S80](#source-s80)). Checksums only: no package of it is built or tested by this module | `go.sum` | MIT ([S80](#source-s80)) | Not in the scanned packages; the database index has no entry |
| `filippo.io/edwards25519`, `filippo.io/nistec`, `github.com/rogpeppe/go-internal`, `golang.org/x/net` (requirement graph only; no `go.sum` line; not built) | `v1.2.0`, `v0.0.4`, `v1.16.0`, `v0.57.0` as `go list -m all` selects them (`golang.org/x/tools`, listed here at v0.49.0 until the SQLite driver, is now in the row above); `go mod graph` shows age requiring the first three and `x/tools`, and `golang.org/x/crypto` requiring `x/net` ([S64](#source-s64)); `x/text`, listed here until [S80](#source-s80), has its own row above. No module hash is recorded: none has a `go.sum` line, and no package of any is in `go list -deps -test ./...` | Version selection by the `go.mod` requirement graph only; nothing checks their content | BSD-3-Clause ([S64](#source-s64)) | Not scanned: govulncheck reports modules of built packages only. Every database entry for edwards25519, nistec and `x/net` is fixed at or below the selected version; go-internal and `x/tools` have no entry ([S64](#source-s64)) |
| `actions/cache` (CI module cache only; not in the build output) | Commit `55cc8345863c7cc4c66a329aec7e433d2d1c52a9` (tag `v6.1.0`, [S65](#source-s65)) on the five `uses:` lines of `go-checks.yml` | Those `uses:` lines; the key is the `go.sum` digest, and `go mod verify` checks restored modules | MIT ([S65](#source-s65)) | No known vulnerability found: no advisory at the read date ([S65](#source-s65)). Point-in-time; re-read on any pin change (rule 3) |
| Litestream (separate replication daemon; run by the Q13 probe and its local proof, and by the product's `internal/replica`; not built here) | `litestream` executable SHA-256 `0ca229bea9eded73f715375a2785041e4a5d588860a12c44dd5a0901bcfe5e8c`, from release archive `litestream-0.5.20-linux-x86_64.tar.gz` SHA-256 `4e1688865b0b3e064de9ca3c6b4145389c4835b05c416e584f034b9c3bf424f6`, built from `f0d0c5de5cb274932a64e719302478e2710988ba` with `CGO_ENABLED=0` ([S67](#source-s67)) | The probe refuses an executable with another digest or version (`litestreamSHA256` in `probe/main.go`); the product compares the digest before each start (`Pinned` in `internal/replica/litestream.go`), and a test there compares `Pinned` with this row; `scripts/live/litestream-install.sh` holds the one pin of the archive digest and checks it before extracting, for `test-probe.sh` and the probe host | Apache-2.0 ([S56](#source-s56)) | `UNKNOWN`: govulncheck scans this module's packages, not a separate binary, and no scan of the executable was run. Candidate, not qualified (below) |
| `actions/checkout` (CI only; not in the build output) | Commit `3d3c42e5aac5ba805825da76410c181273ba90b1` (tag `v7.0.1`, [S63](#source-s63)) on the `uses:` lines of `.github/workflows/`; both CI jobs log downloading that SHA ([S60](#source-s60)) | Those `uses:` lines | MIT ([S57](#source-s57)) | No known vulnerability found: no advisory in the GitHub Advisory Database or the repository at the read date ([S63](#source-s63)). govulncheck does not scan Actions. Point-in-time; re-read on any pin change (rule 3) |
| `actions/upload-artifact` (`live-probe.yml` only: the derive record and the two encrypted results bundles; not in the build output) | Commit `cf430e030ddbb5b0abf93d22962f4752f3646cd9` (tag `v7.0.2`, [S78](#source-s78)) on the three `uses:` lines of `live-probe.yml` | Those `uses:` lines | MIT, the `LICENSE` file at that commit ([S78](#source-s78)) | No known vulnerability found: OSV has no entry for this Action at the read date; the GitHub Advisory Database and the repository's own advisories were not read (`UNKNOWN`, [S78](#source-s78)). govulncheck does not scan Actions. Point-in-time; re-read on any pin change (rule 3) |
| `actions/download-artifact` (`live-probe.yml` only: the derive record, fetched by the Q12 job `rehearse`; not in the build output) | Commit `9000827ccba6bdab643e8b6fd33ac0654aef8333` (tag `v8.0.2`, [S79](#source-s79)) on the one `uses:` line of `live-probe.yml` | That `uses:` line | MIT, the `LICENSE` file at that commit ([S79](#source-s79)) | No known vulnerability found at v8.0.2: OSV's one entry for this Action, GHSA-cxww-7g56-2vh6, affects versions from 4.0.0, fixed in 4.1.3; the GitHub Advisory Database and the repository's own advisories were not read (`UNKNOWN`, [S79](#source-s79)). govulncheck does not scan Actions. Point-in-time; re-read on any pin change (rule 3) |

BoringCrypto note: pkg.go.dev classifies `src/crypto/internal/boring/LICENSE` in go1.27.5 as
BSD-3-Clause, ISC, OpenSSL. That file says "When building with GOEXPERIMENT=boringcrypto, the
following applies." No committed build or workflow sets `GOEXPERIMENT`.

Outside this inventory: host and CI tools that are not in the module's build closure. The
bootstrap checks (the documentation suite, the sanitize scan and the jobs of `go-checks.yml`) run them. The
next table records the identity, license and vulnerability disposition of those it has a row for
([#165](https://github.com/blac9216/PriFly/issues/165)), and the note under it names the others.
They are not the release subject:
V13's "no mutable tools/containers" condition for the release build is owned by U04
([#105](https://github.com/blac9216/PriFly/issues/105)), where CI emits the tool manifest and
SBOM from the exact candidate. Nothing here claims V13 is met. The govulncheck tool is identified
below.

| Tool | Exact identity (observed) | Mutable? | License | Vulnerability disposition |
|---|---|---|---|---|
| `ubuntu-latest` runner image (`docs-checks.yml`, `go-checks.yml`, `main-checks.yml`) | Image `ubuntu-24.04`, version `20260907.300.1`, in both jobs' logs at `8a021e9` ([S60](#source-s60)) | Yes. The label is not pinned and a later run may report another version. The version is the one observed, not a pin. | MIT for the `actions/runner-images` definitions ([S60](#source-s60)); the tools it supplies carry their own licenses (rows below) | Not scanned by this repository. Residual risk accepted for bootstrap checks: the jobs have `contents: read` (the small job of `main-checks.yml` may also read pull requests and the results of runs), keep no checkout credentials, reference no repository secrets and publish no artifact, and everything the jobs of `go-checks.yml` download is checked before use: the Go archive by `sha256sum -c` against `GO_ARCHIVE_SHA256`; the Go modules, restored by `actions/cache` or downloaded by the `go` command, against `go.sum` (`go mod verify`, `GOFLAGS=-mod=readonly`); the age and Litestream release archives against the SHA-256 pinned in `scripts/live/age-install.sh` and `scripts/live/litestream-install.sh` (run by `test-probe.sh` and `tests/litestream/test-real.sh`), before extraction; HerdR's release asset against `HERDR_SHA256` in the launcher's `env.sh`, checked by `host.sh` and `tests/herdr/test-real.sh`; HerdR's copy in the `herdr` service's image, by `prifly-herdr` before it runs it; the attempt base image, pulled by its digest (`ATTEMPT_BASE` in `env.sh`); that service's two base images, by theirs (`deploy/runtime/herdr.Dockerfile`); and the Codex CLI and Claude Code packages, installed by `npm ci` inside that image against the integrity their lockfiles record. `docs-checks.yml` downloads nothing beyond its checkout. **Owner of V13's no-mutable-tools condition for the release build: U04 ([#105](https://github.com/blac9216/PriFly/issues/105)).** V13 is not claimed met. |
| Bash (every `run` step; the documentation scripts) | `Bash 5.2.21(1)-release` in the image's software list; steps log `/usr/bin/bash -e {0}` ([S60](#source-s60)). Ubuntu `bash` 5.2.21-2ubuntu4 is the only `noble` publication ([S61](#source-s61)) | Yes, with the image | GPL-3.0-or-later ([S61](#source-s61)) | No Ubuntu security update exists for `bash` in `noble` at the read date ([S61](#source-s61)); not a CVE scan. Residual risk accepted with the image row; release build: [#105](https://github.com/blac9216/PriFly/issues/105) |
| Python 3 (`check-links.sh`, readiness tests) | `Python 3.12.3` in the image's software list ([S60](#source-s60)). The Ubuntu package revision is `UNKNOWN`: the list does not give it; owner for the release build [#105](https://github.com/blac9216/PriFly/issues/105) | Yes, with the image | PSF-2.0 ([S61](#source-s61)) | Not established. `python3.12` 3.12.3-1ubuntu0.17 was published to `noble` Security on 10 September 2026, after the image version's date, and whether the image carries it is not observed ([S61](#source-s61)). Residual risk accepted for bootstrap checks: the scripts read only repository files; release build: [#105](https://github.com/blac9216/PriFly/issues/105) |
| `curl` (Go install steps of the five long jobs of `go-checks.yml`) | Ubuntu `curl` 8.5.0-2ubuntu10.13 in the image's package table ([S60](#source-s60)) | Yes, with the image | curl ([S61](#source-s61)) | Same version as the latest `noble` Security publication at the read date ([S61](#source-s61)); not a CVE scan. What it downloads in the jobs of `go-checks.yml` is checked against a pinned SHA-256 before use (runner image row). Residual risk accepted with the image row |
| `sha256sum` (Go install steps of the five long jobs of `go-checks.yml`) | Ubuntu `coreutils` 9.4-3ubuntu6.3 in the image's package table ([S60](#source-s60)) | Yes, with the image | GPL-3.0-or-later ([S61](#source-s61)) | Same version as the latest `noble` Security publication at the read date ([S61](#source-s61)); not a CVE scan. Residual risk accepted with the image row |
| `tar` (Go install steps of the five long jobs of `go-checks.yml`) | Ubuntu `tar` 1.35+dfsg-3ubuntu0.4 in the image's package table ([S60](#source-s60)) | Yes, with the image | GPL-3.0-or-later ([S61](#source-s61)) | Same version as the latest `noble` Security publication at the read date ([S61](#source-s61)); not a CVE scan. It extracts only the digest-checked archive. Residual risk accepted with the image row |
| `awk` (`go-suite` job install step) | `UNKNOWN`: neither the image's software list nor its toolset names an `awk` package ([S60](#source-s60)). Ubuntu `noble` publishes two candidates, `mawk` 1.3.4.20240123-1build1 (Release pocket only) and `gawk` 1:5.2.1-2ubuntu0.1 (Security pocket) ([S61](#source-s61)); which one, if either, is the image's `awk` is not observed. Owner for the release build: [#105](https://github.com/blac9216/PriFly/issues/105) | Yes, with the image | `UNKNOWN` with the identity; `mawk` 1.3.4.20240123-1build1 is GPL-2.0-only and `gawk` 1:5.2.1-2ubuntu0.1 is GPL-3.0-or-later ([S61](#source-s61)) | Not established. Residual risk accepted for bootstrap checks: `awk` only reads the `go` directive for a comparison that fails the step on a mismatch |
| Docker Engine and CLI (`docker` job: `test-launcher.sh` through `host.sh`, the runner's engine and Worker Docker, a second `dockerd` started through `sudo`; and `tests/launcher/test-real.sh`, `tests/workspaces/test-real.sh`, `tests/workerdocker/test-real.sh` and `tests/herdr/test-real.sh`, the runner's engine) | Docker Client 29.4.2 and Docker Server 29.4.2 in the software list of image `ubuntu-26.04` version `20261129.15.1`, which the `go` job at `6494fe9` reported ([S75](#source-s75)). The package and its origin are `UNKNOWN`: the list does not name them | Yes, with the image | `UNKNOWN`: not read | Not established. Residual risk accepted for bootstrap checks: the engines run only images the job builds from the digest-pinned base, stand-ins built on them, with dummy credentials, three images that each hold only a program built from this repository, the Workers' engine (row below), and, with no credential and no network, the `herdr` service's image, which holds such a program and HerdR's pinned release asset on a digest-pinned Debian base; the runner's engine also builds that image, in a digest-pinned Go image; release build: [#105](https://github.com/blac9216/PriFly/issues/105) |
| Docker Compose and Buildx (`docker` job: `tests/herdr/test-real.sh` and `tests/launcher/test-real.sh`, to build and run the `herdr` and `launcher` services; `tests/workerdocker/test-real.sh`, to run `worker-engine`) | Docker Compose 5.1.3 and Docker-Buildx 0.39.1 in the software list of image `ubuntu-26.04` version `20261214.36.1` ([S85](#source-s85)). The packages and their origin are `UNKNOWN`: the list does not name them | Yes, with the image | `UNKNOWN`: not read | Not established. Residual risk accepted for bootstrap checks, as for the engine they drive (row above); release build: [#105](https://github.com/blac9216/PriFly/issues/105) |
| `sudo` (`go-suite` job: the user-namespace `sysctl` step; `docker` job: `host.sh`'s root-owned steps, `sudo -n`) | Ubuntu `sudo` 1.9.17p2-1ubuntu3.2 in the image's package table ([S75](#source-s75)) | Yes, with the image | `UNKNOWN`: not read | Not established; no Ubuntu publication was read. Residual risk accepted with the image row: the job already has passwordless `sudo` on a disposable VM |
| age CLI (`go-suite` job: the `test-live.sh` bundle cases; also `live-probe.yml`'s results bundle) | `age` and `age-keygen`, the only members extracted from release archive `age-v1.3.2-linux-amd64.tar.gz`, SHA-256 `cbe24006683f8eb669266162894b9a522a1af52f2665fbc63a4bb032ed26ac10`; both print `v1.3.2` and were built with go1.27.0 and `golang.org/x/crypto` v0.55.0 from `b74dce4cdbe35b5e5f66c06d9612b72f89028758`, which is not the build `go.mod` resolves ([S76](#source-s76)) | No: `scripts/live/age-install.sh` holds the one pin and checks the archive with `sha256sum -c` before extracting it; `test-live.sh` runs that check against a stand-in archive. It is downloaded from GitHub on every run | BSD-3-Clause ([S76](#source-s76)) | govulncheck in binary mode finds no known vulnerability whose symbols are in `age` or `age-keygen`. It reports three in packages `age` imports whose symbols it does not find: GO-2026-6809 in the go1.27.0 standard library and GO-2026-6354 and GO-2026-6355 in `golang.org/x/crypto` v0.55.0 ([S76](#source-s76)). This is the measured result for both uses: the bootstrap checks, which encrypt and decrypt fixtures the proof makes, and `live-probe.yml`'s results bundle, which installs the same pin |
| HerdR (`docker` job: `test-launcher.sh` through `host.sh`, and `tests/herdr/test-real.sh`) | 0.9.5, protocol 22; release asset `herdr-linux-x86_64`, SHA-256 `14d9e8bc8b4a9e0118d77c32266f76d461f09b40342eb23752960bd89f59929d` ([S70](#source-s70)) | No: `host.sh` and `test-real.sh` refuse an executable whose SHA-256 is not `HERDR_SHA256` in the launcher's `env.sh`. It is downloaded by each from GitHub on every run. The image of the stack's `herdr` service holds it too, and `prifly-herdr` checks the same SHA-256 before each start | `UNKNOWN` ([S70](#source-s70)) | `UNKNOWN`: no scan was run. Candidate, not qualified (below) |
| The attempt base image (`docker` job: both attempt images and the writer image, through `host.sh`) | `node:22-bookworm-slim`, index digest `sha256:bb1bfa8eeb0ecbb463fc52f1b689d147b73f53cc57ab6cf0d22eb27504e27070`, Node.js v22.24.0 ([S73](#source-s73)) | No: `ATTEMPT_BASE` in `env.sh` names it by digest, and the job sets no `PRIFLY_ATTEMPT_BASE`. It is pulled from Docker Hub | `UNKNOWN`: not read | `UNKNOWN`: no scan of the image was run ([S73](#source-s73)) |
| The `herdr` service's base images (`docker` job: `tests/herdr/test-real.sh` and `tests/launcher/test-real.sh`; and the stack) | `golang:1.27.5-bookworm`, index digest `sha256:d545147393d9f53226bb60624f0f53a6173493c9d3eb456ec800e15b9152036e`, to build; `debian:bookworm-slim`, index digest `sha256:8fc23199a66929a35c183c2592c022cd5a99f07fd512fc0e1b9cee4b7329fe2c`, to run ([S84](#source-s84)) | No: `deploy/runtime/herdr.Dockerfile` names both by digest. They are pulled from Docker Hub. The build in the first also downloads `golang.org/x/sys` (above) from the Go module proxy, checked against `go.sum` | `UNKNOWN`: not read | `UNKNOWN`: no scan of either was run ([S84](#source-s84)) |
| The Workers' images (`docker` job: `tests/worker/test-real.sh`; and the release) | `golang:1.27.5-bookworm` as in the row above, to build and to run; `node:22-bookworm-slim` as two rows above, for Node.js and `npm ci`; `python:3.13-slim-bookworm`, index digest `sha256:e7eb637a371cde6969075753238611dfda78dc9eeea4b5790708ebf4f1addee7`; `golang.org/x/tools/gopls` v0.25.0; `serena-agent` 2.1.0 with 72 Python packages, and `proxy_tools` 0.1.0; both harnesses (rows below) | No: `deploy/worker/Dockerfile` names the images by digest, `serena.txt` each package by the SHA-256 of its file, and the harnesses come from the lockfiles above. The Go module proxy's checksum database checks `gopls`. Fetched from Docker Hub, the Go module proxy, PyPI and the npm registry | `UNKNOWN`: not read. Owner for the release build: [#816](https://github.com/blac9216/PriFly/issues/816) | `UNKNOWN`: no scan was run. Owner for the release build: [#816](https://github.com/blac9216/PriFly/issues/816) |
| The Workers' engine (`docker` job: `tests/workerdocker/test-real.sh`; and the stack) | `docker:29.10.2-dind`, index digest `sha256:2e5afaf0dca61bfd7da2939d4d446772b9fdcd2f9da0d18a4613d4a454dfb30c`, which holds Docker Engine 29.10.2 ([S86](#source-s86)) | No: `deploy/worker-engine/compose.yaml` names it by digest. It is pulled from Docker Hub | `UNKNOWN`: not read | `UNKNOWN`: no scan of the image was run ([S86](#source-s86)). It runs with the machine's rights (`privileged`), without a network |
| Codex CLI (`docker` job: the Codex attempt image) | `@openai/codex@0.177.4` ([S71](#source-s71)), whose executable is in `@openai/codex@0.177.4-linux-x64`, which the Codex lockfile installs under the npm alias `@openai/codex-linux-x64` ([S77](#source-s77)) | No: `npm ci` checks each package against the integrity in `scripts/qualification/early/launcher/npm/codex-cli/package-lock.json`. Fetched from the npm registry | Apache-2.0, the registry's and the lockfile's license field ([S71](#source-s71), [S77](#source-s77)) | `UNKNOWN`: no scan was run; `npm ci` runs with `--no-audit`. Candidate, not qualified (below) |
| Claude Code (`docker` job: the Claude Code attempt image) | `@anthropic-ai/claude-code@2.1.346` ([S72](#source-s72)), whose executable is in `@anthropic-ai/claude-code-linux-x64@2.1.346`; the lockfile also installs `@anthropic-ai/claude-code-linux-x64-musl@2.1.346`, unused on glibc ([S77](#source-s77)) | No: `npm ci` checks each package against the integrity in `scripts/qualification/early/launcher/npm/claude-code/package-lock.json`. Fetched from the npm registry | `UNKNOWN`: the license fields read "SEE LICENSE IN README.md" for the main package and "SEE LICENSE IN LICENSE.md" for the platform packages, and no license text was read ([S72](#source-s72), [S77](#source-s77)) | `UNKNOWN`: no scan was run; `npm ci` runs with `--no-audit`. Candidate, not qualified (below) |
| `gitleaks` (local sanitize scan; `go-suite` job: the tests of `internal/gittransport`) | `8.30.1` as printed by `gitleaks version` on the machine that produced this change's evidence; upstream tag `v8.30.1` is commit `83d9cd684c87d95d656c1458ef04895a7f1cbd8e` ([S62](#source-s62)). The installed binary's digest and origin are not recorded | Yes for the local scan: each contributor's machine supplies its own binary. No for the `go-suite` job: `scripts/live/gitleaks-install.sh` holds the one pin and checks the archive with `sha256sum -c` before extracting it | MIT ([S62](#source-s62)) | No advisory for `github.com/zricethezav/gitleaks/v8` in the GitHub Advisory Database or the repository at the read date ([S62](#source-s62)). The Go dependencies and toolchain compiled into a binary are not scanned. Residual risk accepted: a read-only scan, not in the release build |

Other standard tools that the documentation scripts and the scripts the `go-checks.yml` jobs run can call, and
the `git` the checkout runs (`git version 2.55.0` in both logs), come from the same image, get no
row, and share the runner image row's disposition. They include `grep` and `sed`, and `jq`,
`timeout`, `ssh` and `ssh-keygen`, `setsid`, `setfacl` and `unshare`, found by `grep -w` over the
scripts of the former single `go` job, before [#494](https://github.com/blac9216/PriFly/issues/494) split it; that search is not a proof that the list is complete.
[S75](#source-s75) records the image's `jq`, `acl` (`setfacl`) and `openssh-client` versions. The
`curl`, `sha256sum` and `tar` rows name the Go install steps; those jobs' scripts call them too,
and those calls share the same disposition.

CI toolchain: since [#170](https://github.com/blac9216/PriFly/issues/170), CI installs the
go.dev archive the Go toolchain row names and checks its pinned digest before extracting it,
instead of resolving a Go version through `actions/setup-go`. V13's "no mutable tools/containers" no longer has an open gap for that archive. What remains: the
archive is downloaded from go.dev on every run, so a go.dev outage fails the five jobs that install it, and with them `go`; the check
runs with tools from the mutable runner image above; and no digest is pinned for any platform
other than linux/amd64.

### Vulnerability disposition

`go run golang.org/x/vuln/cmd/govulncheck@v1.8.0 -show verbose ./...` from the repository root
with go1.27.1, `GOTOOLCHAIN=local` and `GOFLAGS=-mod=readonly`, at the #203 change, scanned 6 root
packages in 5 modules (`github.com/blac9216/PriFly`, `filippo.io/age@v1.3.2`,
`filippo.io/hpke@v0.4.0`, `golang.org/x/crypto@v0.56.0`, `golang.org/x/sys@v0.47.0`) and the
go1.27.1 standard library against `https://vuln.go.dev` (database updated 2026-09-15 18:39:25
UTC). Result, exit 0: "No vulnerabilities found." for symbols and packages, and one module-level
finding, GO-2026-5932 in `golang.org/x/crypto@v0.56.0` with "Fixed in: N/A", which "your code
doesn't appear to call". With `golang.org/x/crypto@v0.55.0`, the version age requires, the same
scan also reported GO-2026-6354 and GO-2026-6355 ([S64](#source-s64)). Tool
identity: `golang.org/x/vuln` v1.8.0, module hash `h1:clG4qBU6zH5VKjti8n5j8BBuYzoSha392xXMkXS351U=`,
`go.mod` hash `h1:Fzm4XK3Hbl1ZvZ7JpNTEWb7CJWOZ7m2LX0GLu4Fsrwo=`, matching its checksum-database
record; BSD-3-Clause ([S54](#source-s54)).

Source-mode govulncheck does not report vulnerabilities in the `go` command itself. In the same
database index, no `stdlib` or `toolchain` entry lacks a fixed version or names a fixed version
later than go1.27.1 ([S54](#source-s54)). Disposition: GO-2026-5932 is accepted as not reachable,
because no `golang.org/x/crypto/openpgp` package is in the build; no other known vulnerability is
outstanding or accepted for that subject. The result is point-in-time and does not carry
over to a changed `go.mod`, toolchain or database.

**At the Q13 probe change (11 December 2026, [S68](#source-s68)).** The SQLite driver and its
closure, and `golang.org/x/sys` v0.49.0, carry no database entry the scan reports. The scan does
report 16 go1.27.1 standard-library vulnerabilities as called, against 2 at the base: the probe is
the repository's first code to use `net/http` as client and server, `crypto/tls` and
`encoding/json` on remote data. All 16 are fixed in go1.27.5 or earlier. They were not accepted:
moving the toolchain was its own change under rule 3 (`go.mod`, `GO_ARCHIVE` and its digest,
and the toolchain row together), recommended before the first live Q13 run, which is where the
probe talks to a remote endpoint, and [#399](https://github.com/blac9216/PriFly/issues/399) made
it (next paragraph). Against the local stand-in the probe's server listens on 127.0.0.1 only and
its client reaches only the stand-in.

**At the toolchain move to go1.27.5 (11 December 2026, [S69](#source-s69)).** The same scan with go1.27.5 reports no called vulnerability
and none in an imported package, against the 16 at go1.27.1, and a scan of every package but the
probe reports none either. The one module-level finding left is GO-2026-5932 in
`golang.org/x/crypto@v0.56.0`, still not called and accepted as above. GO-2026-6599 and
GO-2026-6600 (`html/template`) are no longer reported. In the database index at that scan, no
`stdlib` or `toolchain` entry lacks a fixed version or names a fixed version later than go1.27.5.
The result is point-in-time, like the ones above.

**At the record schemas change (13 December 2026, [S80](#source-s80)).** This is the disposition
for the current subject. The same scan with go1.27.5, against the database modified
2026-12-11T21:51:05Z, scanned 9 root packages in 14 modules, now including
`github.com/santhosh-tekuri/jsonschema/v6@v6.0.3` and `golang.org/x/text@v0.41.0`. Result, exit 0:
"No vulnerabilities found." for symbols, "No other vulnerabilities found." for packages, and one
module-level finding, GO-2026-5932 in `golang.org/x/crypto@v0.56.0`, still not called and accepted
as above.

### Candidate dependencies — not qualified

| Candidate | Version named by the profile | License | Status |
|---|---|---|---|
| `modernc.org/sqlite` (SQLite driver through `database/sql`) | v1.64.0 — P4: "`modernc.org/sqlite` candidate v1.64.0 (observed package documentation)" | BSD-3-Clause ([S55](#source-s55)) | candidate — not qualified. In `go.mod` since the Q13 probe (#229), which is part of its admission path; also built by `internal/store` and its tests since PR #417, which no product binary imports. |
| Litestream (separate replication daemon) | v0.5.20 — P4: "Litestream 0.5.20 daemon"; source commit `f0d0c5de5cb274932a64e719302478e2710988ba`, the commit the lightweight tag names ([S56](#source-s56)) | Apache-2.0 ([S56](#source-s56)) | candidate — not qualified. Run by the Q13 probe and by `internal/replica` from the pinned release executable ([S67](#source-s67)); not built here. |
| HerdR (the Q12 attempts' panes, behind a private controller socket) | 0.9.5 — P2: "HerdR 0.9.5 protocol 22 candidate" ([S70](#source-s70)) | `UNKNOWN` ([S70](#source-s70)) | candidate — not qualified. Run by the Q12 launcher and its local proof from the pinned release asset; not built here. |
| Codex CLI | 0.177.4 — P3: "Codex CLI 0.177.4 and Claude Code 2.1.346 candidate interactive modes" ([S71](#source-s71)) | Apache-2.0 ([S71](#source-s71)) | candidate — not qualified. Installed in the Q12 attempt image from its lockfile; not built here. |
| Claude Code | 2.1.346 — P3, as above ([S72](#source-s72)) | `UNKNOWN`; license field "SEE LICENSE IN README.md" ([S72](#source-s72)) | candidate — not qualified. Installed in the Q12 attempt image from its lockfile; not built here. |

The SQLite driver and Litestream versions come from
[profile](https://github.com/blac9216/PriFly/issues/38#issuecomment-5701521177) P4 as moved by
[owner decision H](https://github.com/blac9216/PriFly/issues/38#issuecomment-7605127065) (#386); the
[D3 contracts](https://github.com/blac9216/PriFly/issues/38#issuecomment-5701520946) C3 Litestream
version is the one P4 replaced. The HerdR, Codex CLI and Claude Code versions are the ones
[deployment-parameters.md](deployment-parameters.md) gives P2 and P3, and Q12
([#120](https://github.com/blac9216/PriFly/issues/120), with its launcher in
[#221](https://github.com/blac9216/PriFly/issues/221)) qualifies them; Q12 is one of the two live
gates [validation.md](../process/validation.md) names. Nothing here admits any candidate. For the
SQLite driver and Litestream, P4 fixes the path to admission: "Pin transitive SQLite/Go module
versions and hashes after compatibility build" and "V03/V10/V12 are admission evidence". Their
qualification is owned by Q02 ([#110](https://github.com/blac9216/PriFly/issues/110), V03/V10/V12)
and Q13 ([#121](https://github.com/blac9216/PriFly/issues/121), V03/V12). Q02 is a planned
qualification item, not one of the live gates [validation.md](../process/validation.md) names.
Its live run is governed by its own issue body: "Live-run/admission predicates (separate from PR
authoring): Q01:authorized-full-environment", with its verified expectation `pending-live`. Q13 is
the other live gate it names. Release SBOM and license/vulnerability dispositions
belong to U04 ([#105](https://github.com/blac9216/PriFly/issues/105)).

For the driver, the module closure with versions, hashes and licenses, and the embedded SQLite
version, are in the inventory above ([S66](#source-s66)); for Litestream, the release archive and
executable digests ([S67](#source-s67)). `UNKNOWN` still: a vulnerability disposition of the
Litestream executable, and the open standard-library findings below. The database index lists no entry under either module path
(`modernc.org/sqlite`, `github.com/benbjohnson/litestream`) at the read date, which is not a
disposition of either closure.

### Dependency update policy

This policy restates the governing rules; it adds no threshold.

1. **Exact pins only.** V13 requires "no mutable tools/containers"; C3 puts "Qualified exact
   versions and binary hashes" in the release profile with "no mutable `latest` images"; the
   "Evidence inventory and limits" section of the D3 profile record, outside the P4 row
   ([profile comment](https://github.com/blac9216/PriFly/issues/38#issuecomment-5701521177)), says
   "Rolling pages must not replace pinned release manifests automatically". `GOTOOLCHAIN=local`
   and `GOFLAGS=-mod=readonly` keep a build from switching toolchains or rewriting
   `go.mod`/`go.sum`. The CI toolchain archive is pinned by digest (the Go toolchain row above,
   [#170](https://github.com/blac9216/PriFly/issues/170)). The `ubuntu-latest` runner image and the
   tools it supplies are not pinned; the CI and host tool table above records the identity each
   run observed and its residual-risk disposition, and U04
   ([#105](https://github.com/blac9216/PriFly/issues/105)) owns this rule for the release build.
2. **No silent in-attempt update.** V13: "required maintenance gets a new manifest and smoke
   qualification rather than silent in-attempt update". The DP4
   [operating contract](https://github.com/blac9216/PriFly/issues/38#issuecomment-5702104540):
   "Later profile changes require new manifests, impact review and relevant requalification;
   maintain SBOM/license/vulnerability dispositions (A06/U04/U07)".
3. **One reviewed change per dependency change.** Adding, removing or re-versioning a module, the
   toolchain or an Action pin updates the pin, this inventory, the license row and a fresh
   govulncheck disposition for the new subject in the same pull request, with the requalification
   its governing profile names. P4: "Changes to driver/replica/PRAGMAs/SDK require requalification".
   `go.mod`/`go.sum` edits serialize ([maintenance.md](../process/maintenance.md)).
4. **Admitting a candidate is not an update.** Adding `modernc.org/sqlite` or Litestream follows the
   P4 admission path above, not this list alone.
5. **Not chosen here.** D3 and DP4 set no update cadence, vulnerability severity threshold or
   license allow-list for this subject; each is `UNKNOWN` until an owner or planning decision sets
   it. DP4 assigns "root-cause/related-instance search, remediation verification and
   recurrence-prevention evidence" for security maintenance to I05/U07.
