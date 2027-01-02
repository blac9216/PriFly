# Canonical record contracts

Kind: reference

## Common identity and reference rules

Every canonical record identifies its kind/schema version, stable scoped ID, provenance and exact
subject. Mutable state carries a monotonic revision used for optimistic concurrency; immutable
content carries an exact version/digest and is never overwritten to express later validity.
References name kind and ID plus revision/version/digest where a decision depends on exact content.
Unqualified “latest” references cannot serve as acceptance or release evidence.

Factory stamps authenticated actor, Worker Attempt, Route, causation and canonical sequence from
admitted capabilities and observations. Producer payloads cannot supply authority or fabricate
provider IDs. Timestamps describe observations; Ledger sequence orders authoritative history.
External artifact references include content identity, size/kind, location, access conditions,
required/optional status and retention/root treatment; a mutable URL alone is insufficient.

Structural validation checks types, required fields, closed enums and declared extension points.
Domain validation separately checks authority, exact references, state transitions, scope,
dependency cycles, evidence credibility and durability, freshness and cross-record consistency.
Both must pass. Unsupported semantic versions/fields fail admission; historical immutable
records retain their original interpretation through schema/migration evolution.

Executable schema locations, ID encodings and SQL/Go layouts remain [RP-18](deployment-parameters.md#fixed-direction-versus-unselected-parameters).
[ADR-0032](../adr/0032-implement-migrations-without-a-library.md) proposes the first selections, for the records the Q13 probe touches.
They cannot postpone the semantic contracts here. Real producers/consumers require executable
schemas and positive/adverse fixtures before admission.

### Canonical record families

Records are organized by meaning, not assumed database tables. Mutable objects have revision-controlled lifecycle projections. Immutable objects retain exact content identity and may acquire separate support/validity state.

| Group | Principal records and important relationships |
|---|---|
| Identity and hierarchy | Factory, Project, Repository, Initiative, Epic, Lane, actor/capability, delegation. GitHub milestone identity belongs to the Initiative provider mapping. |
| Planning | Planning Record/phase, requirements brief, Phase Release, Design Outline/assignment/contribution, Review Package/manifest, Package Annotation/disposition, Goal, Requirement, Constraint, Question, Research Claim, Option, Decision, Design, Risk, Planning Concern, trace edge, Design/Delivery Baseline, Change Request. |
| Quality | Standards Source, Rubric Profile, Criterion, profile binding, criterion evaluation, Rubric Evaluation, project-conformance result. |
| Delivery | Work Proposal, Work Item, Implementation Envelope, Execution Envelope, Worker Job/Attempt, Implementation Workspace, workspace lease/resource inventory, Candidate, Verification Evidence, PR Draft, execution Estimate, versioned role/job prompt bindings. |
| Review | Review Round/Result, Attack Profile/probe outcome, Finding, Correction Submission/finding response, incomplete review with what it lacks, Review Conversation Entry, immutable Acceptance Certificate and current usability projection. |
| Triage | Finding assessment, disposition history, hold/reconsideration condition, batch membership, planning/work links, surviving obligations. |
| Validation | Validation Target/revision, Validation Run, scenario observation, per-target result, blocking finding links. |
| Publication | Provider Projection Profile/version, desired projection/object mapping and sync state, Provider Obligation/Observation, PR/review/comment projections, merge receipt, Release Manifest, release state, Closeout Record. |
| Recovery | Published Frontier, coordination record, Recovery Root Manifest, support/retirement projection, secret/key references, migration ledger. |
| Learning | Metric Observation, experiment assignment/result, Observation, Lesson Candidate, reviewed Lesson, Recommendation, adopted policy version. |

A Finding and a Work Item are never the same object merely because GitHub presents both through issues. A target name alone is not a Validation Target revision. A runtime pane is not a Worker Attempt. These identities must remain traceable through projections.

## Minimum semantic field groups

| Record family | Required meaning and invariants |
|---|---|
| Planning graph | Exact Planning Record/phase, owner need and scope, typed Goal/Requirement/Constraint/Question/Claim/Option/Decision/Risk nodes, typed upstream/downstream edges, provenance and applicability. Material unknowns and decisions have responsible paths; baseline membership is exact. |
| Baseline | Immutable manifest of approved planning records/artifacts, source package and Phase Release, policy/profile versions, thresholds, scope/constraints, evidence and predecessor/change relationships. Design and Delivery Baselines are distinct. |
| Work Item | Goal, observable Required Outcomes, Constraints, Verification, kind, baseline trace, dependencies, the Work Item it was cut from, the Validation Targets it contributes to, predicted size with its basis, the expectation the first attempt recorded, why accepted work came back to review, predicted footprint/Lane, Implementation Envelope, cumulative Execution Envelope and current state/revision. Blockers are separate links/reasons. |
| Execution Envelope | Owning scope, authorized attempt/time/usage/storage bounds, reserves, consumed and committed costs across descendants/corrections/reviews, exhaustion behavior and extension authority. No reset on a fresh attempt. |
| Worker Job/Attempt | Logical job and exact attempt identities, the Work Item or, for an attempt that has none, the exact revision of the record it works on, role/job contract versions, inputs/outputs, Route/manifest, grants/scope, workspace/lease, lifecycle and terminal result, usage/evidence, whether its first code came after its Work Item's size statement or before it (missing: not judged yet), predecessor and cancellation/supersession. Runtime completion alone is not semantic success. |
| Attempt report | What a Worker reported before its attempt ended, immutable: the attempt, the exact message by digest and size, and its type. A size statement also gives the attempt's own Work Item, the expected net lines and files, and what was read. A blocker gives neither: its attempt names the item. |
| Workspace/lease | Work Item/PR/repository identity, worktree/configuration, retained services/resources and ownership, current exclusive writer lease, stopped/revoked writer evidence and cleanup/quarantine status. Review views have exact isolated subject identity. |
| Candidate/evidence | Exact artifact kind/content or repository commit, Work Item/producer/baselines, relevant base/environment/configuration, actual/skipped checks, outcome/limitations and durable evidence references. Candidate is not future-work intent. |
| Quality definition/evaluation | Versioned source identity/access/locator, rubric and criterion descriptors, separate policy binding, exact evaluated artifact/phase, applicability/result/reason/evidence, evaluator/independence, unresolved interpretations and provenance. |
| Finding/triage | Exact subject, producing role/attempt, violated concern/criterion, reproducible failing scenario and evidence, severity/reason, one of three proposed dispositions, effective treatment/history, blocker scope, duplicate survivor, hold/reconsideration or batch/planning/work links and closure authority. |
| Validation Target/Run | Exact target revision/intended behavior/version set, scenarios and target blockers; separate run inputs, environment, reservations, actual observations, per-target conclusions and incomplete/unknown reasons. Old observations do not validate changed targets. |
| Acceptance Certificate | Exact accepted candidate and policy/baseline/evaluation/review/evidence bindings; separate mutable usability projection. Required evidence must be published and protected. See [Acceptance contract](acceptance-contract.md). |
| Attention/Owner Action/delegation | Durable attention subject/urgency/next action and deferral; source and author; the question layout parts, held and next-held work, first-raised time and rewording history when the owner is asked for something; the cleared condition for a progress alarm; immutable consequential action package with exact confirmation; scoped grants, limits, expiry/version and protected surfaces. These are not interchangeable authority objects. |
| Route/capacity | Immutable harness/model/effort/account/tool and capability version, admitted controls, contextual fitness evidence and capacity pools; observed quota provenance/freshness/uncertainty, reservations and cumulative usage. Unknown quota is not zero. |
| Integration Hold | Repository/target, reason and why an exact revision is insufficient, setter and authority, dependants, recorded and effective times, observable end condition, maximum duration, lift/overdue history. |
| Recurring job | Purpose, owner component or outside service, schedule, observation method, consecutive failure/missed-run count and limit, last success, and what is at risk. |
| Provider obligation/observation | Exact operation profile, desired mutation/preconditions, correlation/conflict scope, generation/authority, possible-send state and publication evidence, admitted observations, terminal receipt or unresolved reason. Projection mapping does not replace this safety record. |
| Publication/recovery | Published application frontier with exact replica restore position, coordination object version/generation and predecessor; Recovery Root Manifest dependency closure and separate support/retirement state. Upload alone is not authoritative publication. |
| Release/closeout | Exact repository version set, eligible target/evidence references, provider publication receipts/partial outcomes, scope and surviving obligations, authorized scope/risk dispositions and explicit fulfillment verdict. |
| Metrics/experiments/learning | Attributable observations and denominators, precommitted assignment/treatment and eligibility, all assigned outcomes including rescue/failure/delayed validation, limitations; reviewed lesson/recommendation and separate adopted policy version. No automatic self-modification. |

### Packages, estimates and review history

The new records use versioned JSON with JSON Schemas, closed semantic fields/enums, exact references, and Factory cross-record validation. The field groups below specify required meaning; implementation supplies executable schemas and fixtures before admitting a producer/consumer. These are not instructions to parse Markdown headings or provider comments as primary data.

| Record | Required field groups and relationships |
|---|---|
| Phase Release | Owner Action/confirmation, package ID/revision/digest, Planning Record revision, authorized phase/scope, budget, limitations, baseline dependencies, validity/supersession. |
| Review Package | Package kind, exact inputs and baseline commits, manifest of artifact paths/digests/kinds, rendered/source/diff references, required reviews, annotations/dispositions, unresolved questions, proposed next release, change size limit, the Estimate Correction applied or the reason for none, effort forecast, the author's parts of the owner's question. |
| Design Assignment | Outline revision, concern and output ownership, inputs/shared contracts, dependencies, required outputs, allowed scope and envelope, synthesis destination. |
| Estimate | Defined Work Item/batch revision, predicted footprint input, Route/comparables/sample size, time/token ranges and units, method, assumptions, exclusions, confidence/limitations, overhead separation, re-estimate predecessor. |
| Prediction Result | Work Item and first release, predicted size, its basis with proof and any later correction of it, kind of predictor, actual net lines/files/code PRs, attempts by kind, active time and supportable tokens, pieces included, final or at-least, exclusion reason, source when imported. |
| Estimate Correction | Project, basis and predictor kind, method version, results used in order, results without a ratio or left out with reasons, whether the list is complete, middle/high/total size ratios, the Project's attempts and active time for each code PR, sample size, limitations. |
| PR Draft | Candidate and Work Item references, template version, title, motivation/summary, outcome coverage, test/evidence/limitation fields, validation expectations, documentation and related-record links. |
| Review Result | Round and attempt, exact candidate, governing baselines/profiles, quality/conformance results, accepted/new evidence, verdict, Finding IDs, probe outcomes, prior-finding dispositions, limitations. |
| Correction Submission | Producing attempt, prior Review Result/round, Work Item, before/after candidates, per-Finding response and claimed treatment, commit/location/evidence references, unresolved/disputed points, updated PR Draft. |
| Review Conversation Entry | Stable entry ID, kind, Work Item, review round where applicable, exact subject/transition, semantic author, canonical sequence/causation, payload reference, renderer version, intended destinations. |
| Provider Projection Profile | Provider/capability version, project/repository scope, per-representation enablement/mapping, field ownership, relationships, conversation destinations, required versus optional publication, synchronization/retirement policy. |
| Projection Mapping | Canonical subject and representation slot, profile version, repository/provider identity, desired and observed revisions, operation/correlation IDs, synchronized content digest, lag/drift/unknown state. |

[`internal/bundle/schemas/bundle.1.json`](../../internal/bundle/schemas/bundle.1.json) is the JSON Schema of the files in an external planning bundle, with one definition for each artifact kind, named as the bundle's manifest names it. A test prints it from the tables `prifly bundle inspect` checks, with what those tables leave to code written by hand in the test. Tests fail when the file differs from what is printed, or when it and the command disagree on an edited example file, except on what a schema cannot say and on a package that carries no question. A hand-written rule that differs only on a value no edit tries would still pass. It describes bundle files, not the records Factory stores, whose schemas are in `internal/store/schemas/`. Passing it is not admission: `bundle inspect` also checks what a schema cannot say, such as whether a referenced file is in the bundle, and admission is Factory's.

Two fields of these files carry the [change size limit](../explanation/delivery-planning.md#the-change-size-limit), and both are optional in the format. A Work Item can state its `predicted_size`: a range of net lines and one of files, where a range end below zero is written as 0; its `basis`, which is the code that was read, at its commit, the planned Work Items that will create it, or both; and, when it is to exceed the limit, an `exception` giving the reason. A Review Package can state the limit itself, as `change_size_limit`: the most net lines and files. `bundle inspect` requires both once a Review Package proposes `EXECUTION`: see [Predicted sizes](bundle-inspection.md#predicted-sizes).

Three more optional fields keep what [learning from earlier predictions](../explanation/delivery-planning.md#learning-from-earlier-predictions) needs and nothing else holds. In the basis, `rests_on` names which of the three it is, `TRIAL`, `READ` or `ASSUMED`, and `draft` identifies a draft that was written and counted: the SHA-256 of its saved file, the commit it was written on, the lines it adds and removes and its files, and what it `lacks`, when it is not a complete change with its tests. For an item that covers a part of a larger draft, the digest is the whole draft's and the counts are that part's. A draft stands beside the code or the planned items, not in their place. Code that was read in a saved draft names that draft's SHA-256 as its `draft`. A Work Item that was cut from another names it in `divided_from`, whether or not the bundle holds it. `bundle inspect` checks only the form of these: it doesn't check that a basis is proved, or that `divided_from` names an earlier item.

A Work Item's collision keys are saved as the name of its Lane: the repository and all of the keys, sorted, in the same command as the record. Work Items with exactly the same keys share a Lane. Two different Lanes do not say that two Work Items are independent. Whoever decides that compares their keys one by one. A Work Item without keys has a Lane of its own, whose name has the Work Item's ID in the keys' place, and that ID is not a key.

An `EstimateCorrection/v1` file holds what [learning from earlier predictions](../explanation/delivery-planning.md#learning-from-earlier-predictions) works from: every earlier result, used or left out with its reason, with its source, its basis, the lines predicted, and the lines, files, pull requests, attempts and active minutes it took; and for each basis the number of results used and the middle, high and total ratio in hundredths. Files, pull requests, attempts and minutes that are not known are left out, never written as 0. A prediction below zero is written as 0, as in a `predicted_size`, and its `source` states the real figure: no prediction below 50 lines gets a ratio. `size` is `AT_LEAST` for an unfinished item that has already passed its prediction. `bundle inspect` works the ratios out again and refuses one that the results do not give. Whether the list is whole and its sources say what it states is for the review to judge, and `limitations` says what is not known.

A Review Package names the `correction` its predictions are held to. One with no results, or too few, is still named, and says so. A Work Item that is too big and builds on code that planned items still have to write can be marked `to_divide`: the planned items it `waits_for`, and how many `pull_requests` its pieces are expected to take. The package then states a `split_rule`: how such items are cut, and what covers the pieces. A package that names a correction also states its `forecast`: each Work Item's corrected net lines, what they come to in pull requests, attempts and active minutes, with an upper figure for each, what the items' envelopes hold, and how many items are still to be divided and their share of the pull requests. Attempts or active minutes are left out when no result says how many a pull request takes. Without attempts, the forecast can be left out too. Once a package proposes `EXECUTION`, `bundle inspect` requires the correction, holds the sizes to it, and checks the marks and the forecast: see [Predicted sizes](bundle-inspection.md#predicted-sizes).

A Review Package can carry the `question` its author puts to the owner, in the [question layout](product-requirements.md#87-how-problems-and-questions-reach-the-owner): `needed`; `background`; `what_happened`, as `facts` with references to `evidence`; `why_it_matters`; `options`, each with its `consequence`, its `cost` and how to `undo` it; and one `recommendation` of an `option`, with its `reason`. The cost covers money, capacity and time, and an unknown one is written as unknown. `confirms` names the one option that confirming the package chooses. Without it, the question does not say which option that is, or that there is none. The format leaves the question optional, and `bundle inspect` requires it when the package proposes a phase release. It also refuses a repeated option, and a recommended or confirming option that is not offered. What waits on the answer and the timing are Factory's to fill in, so a package that states them is refused. Whether the words are clear, the evidence supports them and `confirms` names the right option is for the review to judge.

An import saves such a bundle's records in one command, with every file's exact bytes in the database, at most 8 MiB for one bundle. Each Work Item is saved as `PROPOSED`. An import starts nothing, and a saved release grants nothing by itself. What was checked and has no record yet, such as an estimate, is named in the answer and kept as bytes. These rules hold for every later plan of the project:

- A file with the same ID and revision has the same bytes. Of a Planning Record, Delivery Baseline, Work Item, Execution Envelope or Validation Target, an older revision than the saved one is refused.
- What says the same keeps its revision and its state. A Work Item that is no longer `PROPOSED` can't be changed by an import. It stays under the Delivery Baseline that it was released under, and one that is still `PROPOSED` goes to the plan's.
- A plan that leaves out a saved Work Item changes nothing of it, and the answer doesn't say so.
- A dependency can't be taken back yet, and one whose condition can never be met is refused. The conditions are `PR integrated` and, for a Work Item with a Validation Target, `target validated`; `; ` joins several.
- A record of another project is never touched. A Delivery Baseline's file, a Work Item, an Execution Envelope and a Validation Target stay with the Planning Record of the plan that brought them, and another one's plan is refused.
- One key stands for one statement. A Phase Release is of exactly the Planning Record revision that the bundle's graph is of.

A refused plan saves only the refusal, with the reason `INVALID_CONTENT`. It is final for its command, so a corrected plan needs a new one.

A valid schema is necessary but insufficient. Factory also validates that a correction addresses the named reviewed candidate, findings belong to the appropriate scope, a verdict has complete mandatory evaluations/probes, and the owner's release still matches its package. Conversation sequence comes from the canonical Ledger, not provider timestamps or comment order. Actual provider IDs are populated only from admitted observations; a Worker cannot invent them in its output.

## Initial execution-profile representations

The initial representation uses exact versioned JSON artifact bytes plus relational identity/revision/state indexes with uniqueness/foreign-key constraints. Typed opaque random 128-bit IDs, monotonic record revisions and SHA-256 byte digests are separate identities. A planning bundle records exact baseline/package kind/scope, requirement/design/risk artifacts, reviewed Work Item graph, selected criteria/probes, estimates/envelopes, validation/projection relationships, external reviewer provenance and actual owner releases. Imported external evaluations cannot invent Factory Attempt IDs.

An attempt binding ([`attempt_binding.1.json`](../../internal/store/schemas/attempt_binding.1.json)) keeps what one Worker Attempt's secret is bound to: the attempt, run, generation, role, job, subject, manifests, expiry, allowed message kinds and the secret's digest, never the secret. The subject names a record's kind, ID, revision and digest, and one that has a table must be stored exactly so. Revision 2 adds the one accepted final result: its command, and the digest and size of the message's exact bytes. Accepting a result changes neither the attempt's state nor its terminal result.

A provider obligation ([`provider_obligation.1.json`](../../internal/store/schemas/provider_obligation.1.json)) saves one change at a provider before it may be sent. Its revisions are the steps of the [possible-send boundary](provider-operation-profiles.md#possible-send-boundary), and each keeps everything that the ones before it said. Its `conflict` scope is held by one obligation at a time, from `PREPARED` until `SUCCEEDED` or `FAILED`. From `PREPARED` it can go to `FAILED` only as one that was never armed. The payload is saved as it is sent, so it holds no secret.

A Validation Run ([`validation_run.1.json`](../../internal/store/schemas/validation_run.1.json)) names the exact target revisions, their integrated code, one configuration and its contract, and its revisions are its steps. `QUEUED` is the first. `RUNNING` adds the Worker Attempt, `COMPLETED` one result for each target, and `INTERRUPTED`, which may also follow `QUEUED`, why. Nothing follows the last two, and a step changes nothing that an earlier one said. A result is `PASSED`, `FAILED` or `BLOCKED`. `BLOCKED` and `INTERRUPTED` say nothing about the product.

A release's manifest, `prifly.release/v1` ([`manifest.go`](../../internal/release/manifest.go)), is no record of the database. It names the commit, the last database change that its controller knows, the tools that built it, each image by its manifest's and its configuration's digest, each file, and the archive with its parts in their order. Every part is stored below `releases/sha256/` under its own SHA-256. The manifest's SHA-256 is the release's identity, and `release` in the bootstrap repository's `bootstrap.json` holds it. It has one spelling, and any other bytes are refused. `prifly-release make` writes it, with the archive and the files, into a new folder.

An attempt launch ([`attempt_launch.1.json`](../../internal/store/schemas/attempt_launch.1.json)) saves how one Worker Attempt is launched. Its revisions are the steps, and each keeps everything that the ones before it said. The claim is revision 1, saved with the binding, and names the attempt's Linux user, which no other attempt gets until it is released.

| Step | May follow | Adds |
|---|---|---|
| `CLAIMED` | nothing | the generation and the user |
| `CREATE_ARMED` | `CLAIMED` | the container's name, labels and settings' digest, and what outlasts it and belongs to the user |
| `CREATE_OBSERVED` | `CREATE_ARMED` | its exact ID |
| `START_ARMED` | `CREATE_OBSERVED` | |
| `LAUNCH_UNKNOWN` | `START_ARMED` | why |
| `SEEN_RUNNING` | `START_ARMED`, `LAUNCH_UNKNOWN` | the engine's start time, and the pane if that is known |
| `PANE_KNOWN` | `SEEN_RUNNING` without a pane | the pane |
| `PANE_LOST` | `SEEN_RUNNING`, `PANE_KNOWN` | why |
| `ENDED` | `START_ARMED` and every step after it | the start time if it wasn't saved, and how the container exited or, only once it was seen running, that it is gone |
| `RETIRED` | every step but `CREATE_ARMED` | |
| `RELEASED` | `RETIRED` | |

`RETIRED` says that the attempt's container is proved removed, and is saved with the attempt's `TERMINATED`. It can't follow `CREATE_ARMED`, because that create can still finish: there the attempt is `TERMINATED` alone, and its launch goes on once a container was found. `RELEASED` frees the Linux user, and is refused while the launch names something that lasts.

A Worker's container ([`worker_container.1.json`](../../internal/store/schemas/worker_container.1.json)) is one that a Worker Attempt has on the Workers' own engine. Its revisions are its steps, and an armed one is published before the engine is asked. It names the attempt, the engine's own ID, the name that the Worker gave it, and the digest of the settings that the engine was asked for.

| Step | May follow | Adds |
|---|---|---|
| `CREATE_ARMED` | nothing | |
| `CREATE_OBSERVED` | `CREATE_ARMED` | its exact ID |
| `START_ARMED` | `CREATE_OBSERVED`, `START_ARMED` | |
| `RETIRED` | every other step | |

`RETIRED` says that the container is proved gone from that engine. An attempt that may use Docker has `docker` in what its launch keeps.

Launch binding includes generation, attempt/run, immutable prompt/command digest, server/pane incarnation and container/process inventory. Provider obligations include stable operation/payload/profile/identity, authorization source, send state, reconciliation and conflict reservation. A publication verification receipt records exact lineage/TXID, first and last application sequence, each member's sequence, command ID and result digest, the verified image's SHA-256, whether verification was incremental or the full check that starts a lineage, and tool/config and invariant evidence. An audit record names the audited TXID, both digests and the outcome. The coordination record carries the current receipt; the next publication stores the receipt it replaces, without a recursive DB write. Executable schemas validate structure; Go checks semantic cross-record/authority invariants before any admission.

The coordination record ([`coordination_record.2.json`](../../internal/publication/schemas/coordination_record.2.json)) is one object in the storage. It names the published position of one Factory, the generation that published it, the update that wrote it and the one it replaced, and the receipt that proves exactly that position. After a takeover it has no receipt of its own until the first publication. Until then it names the predecessor's position, and keeps the predecessor's whole receipt. The database can't hold the proof of its own last commit, so the next commit stores the receipt in `publication_receipt`. Its `claim` names the adapter that took the standby storage grant. A claim changes nothing else, and is no publication. A takeover is one update of the record, too. It names the next generation as `INITIALIZING`, with a lineage of its own, and adds itself to `takeovers`: the generations that were claimed since the last publication, each with its grant and the adapter that uses it. Its first publication holds no command. It saves a grant for each entry of `takeovers`, and the first ordinary and standby grants, which name every prefix that an earlier grant or takeover had. With it the generation is `ACTIVE`, and the list is empty again.

A recovery root ([`recovery_root.1.json`](../../internal/store/schemas/recovery_root.1.json)) names one published position from which the database can be built again: the lineage, the remote position, the application sequence, the image's SHA-256 and its Recovery Root Manifest, a required artifact. It has one revision. Without a record that retires it, it is supported. The manifest is a JSON file of its own below `roots/` in the storage, named by its SHA-256, because on an empty machine the database that records the root is what is missing. It repeats the position, and lists every Git commit and every stored artifact that the records up to there need, and the keys by identity and generation, never by value.

A storage grant ([`storage_grant.1.json`](../../internal/store/schemas/storage_grant.1.json)) is saved before it is used. Revision 2 only retires it, by its own final sum or by an inventory of what is stored. Until then it counts in full against the storage limit. An inventory counts in place of every grant that was retired before it. Storage grants identify generation, adapter incarnation, prefix/operation set, how long after its opening it may be used, and byte/object/request maxima; unresolved grants, opened or not, remain fully reserved. If the next ordinary grant would pass 32 GiB, the renewal issues a control grant instead, up to 40 GiB. Only command types that say they are control work (`Control` in `internal/publication`) go on then: cancelling, ending and saving what is seen of an attempt, a provider change's steps, and all commands about an Attention item. Everything else is refused with the limit as its reason, before anything of it is saved, and may be sent again. A standby grant names no adapter incarnation until one claims it, once, in the coordination record. A renewal issues the next standby grant when the last one was claimed and both fit, so the newest open one is the only one that can be unclaimed. Local pre-send debit loss is conservatively charged, not treated as unused budget.
