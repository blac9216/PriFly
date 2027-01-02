# Delivery planning and execution estimation

Kind: explanation

## Decomposition, estimation, and Delivery Readiness

### From a Design Baseline to executable work

After the owner approves the design and releases delivery planning, Factory gives Planner the exact Design Baseline, its unresolved nonblocking obligations, Project constraints, repository map, and selected planning/verification profiles. Planner organizes work around the earliest useful integrated behavior, then identifies safe parallelism. It must not produce an entire infrastructure layer before any product behavior can be demonstrated merely because that is easy to decompose.

A **Slice** delivers a coherent, independently evaluable increment. An **Enabler** is a justified technical prerequisite that cannot sensibly live in a consuming slice; it names the slices it enables. These are PriFly delivery-policy concepts, not attributed to ISO as formal quality criteria.

A Work Item must include a Goal, Required Outcomes, Constraints, and Verification. It also carries source baseline, parent scope, repositories, dependency edges, expected areas/files, authority envelope, selected quality profiles, an execution-effort estimate with its basis/limitations, and validation relationships.

### What a good Work Item looks like

**Goal:** allow a user to restore an Archive backup into an empty application instance.

**Required Outcome:** restoring a valid backup recreates every in-scope file with the same content hash and reports completion through the supported interface.

**Constraints:** preserve the approved key-handling design; do not introduce a new remote storage dependency; do not overwrite an existing target without the approved behavior.

**Verification:** exercise a populated backup and empty restore destination; compare the declared contents; assert the supported completion result; exercise invalid key and incomplete archive cases; retain the relevant observations.

“Write `restore.go`” is an implementation action, not a Required Outcome. “Run the test suite” is an evidence mechanism, not a definition of the behavior that must be true.

### Execution-effort estimates and predicted change scope

Estimator predicts the effort to execute a **defined Work Item**, not the content of its plan. Planner supplies the scope, acceptance/verification obligations, dependencies, proposed Route, and predicted files/areas touched, supported by Scout and Serena/Git evidence. Estimator consumes those predictors together with comparable historical executions and environment/setup costs.

Every executable Work Item has an estimate record: expected active execution time and range; token usage/range where supportable; method and historical comparables, bucket and sample size; relevant Route/harness context; included/excluded effort; assumptions, confidence/limitations, and main drivers. Unsupported token telemetry is unknown, not zero. With sparse history, an explicitly identified provisional/default estimate and its uncertainty replaces fabricated precision. Original estimates survive later re-estimation so actuals can be compared honestly. [Learning from earlier predictions](#learning-from-earlier-predictions) says how those comparisons correct later predictions.

Direct implementation effort is distinguished from separately predicted review/correction and setup overhead. A proposed batch may be estimated after Triage or Planner defines its membership and scope. Estimator returns the cost prediction; Planner/Triage decides whether to split, regroup, or change the proposal. Re-estimation consumes the newly defined scope rather than inventing it.

Estimator does not create requirements, select product scope, discover the file footprint as a substitute for planning, decompose work, choose priorities, form batches, or schedule delivery. An incomplete estimation input produces a named missing-input condition for Planner/Scout, not unauthorized planning by Estimator.

The **Implementation Envelope**, not a file prediction, grants edit permission. A wrong prediction within the already-authorized meaning and area is recorded for calibration; protected/out-of-scope changes use the normal scope/change path.

Initiative duration forecasts are derived from per-item estimates, dependency critical paths, approved concurrency, capacity, and explicit wait/overhead assumptions. Factory calculates the forecast under the selected model; Planner proposes sequence and the owner approves consequential schedule/scope choices. The forecast is not a sum of active effort presented as calendar duration. If milestone projection is enabled, the Initiative's approved schedule fields supply its GitHub milestone dates; a provider date does not create the underlying estimate.

GAO's estimating guidance supplies the basis/method/uncertainty discipline, not a universal formula for AI tokens per feature [S25](../reference/source-register.md#source-s25). PriFly learns that relationship from recorded executions.

### Lanes and dependencies

A dependency must name the condition that releases its dependent work. Typical conditions are “the prerequisite PR is integrated,” “the interface decision is baselined,” or “this Validation Target is validated.” It must not rely on an ambiguous generic `done` flag.

Factory judges three conditions, in exactly these words; several are joined by `; `, and all have to be met. A Work Item with any other words waits, and says so. `PR integrated`: the prerequisite Work Item is `INTEGRATED`. `profile qualified`: a live run qualified the profile that it brings; no record can say so yet, and an import refuses it. `target validated`: the named Validation Target, or every one that the prerequisite Work Item names, is `VALIDATED` or `NOT_REQUIRED`, and that Work Item is `INTEGRATED`.

Lanes group work for useful concurrency. Planned area/file overlap is a conservative scheduling hint. Actual edits, shared public contracts, schema changes, shared deployment environments, and validation targets can create conflicts even when filenames differ. Factory may serialize admission where safe independence is unproven.

### Gate 2 — Delivery Readiness

Factory performs structural checks for complete requirement/design coverage, no unexplained orphan work, valid dependencies, named enabler consumers, explicit verification, authorized scope, and selected quality profiles. They fail a package that has any Work Item without a supported size or over the change size limit in [The change size limit](#the-change-size-limit), before or after the correction in [Learning from earlier predictions](#learning-from-earlier-predictions). A fresh Reviewer then evaluates plan quality, baseline fidelity, sequencing, scope size, evidence plans, estimates, negative paths, and early integrated value.

A plan is not ready merely because every row has a title and a size. It is ready when an Implementer can know what to do, why, what it must not change, and how completion will be assessed, without making a hidden architecture decision.

### Figure 13 — Decomposition and plan review

```mermaid
sequenceDiagram
    actor Owner
    participant Factory
    participant Planner
    participant Scout
    participant Estimator
    participant Broker as Provider Broker
    participant Reviewer
    Owner->>Factory: Confirm design approval and delivery-planning release
    Factory->>Planner: Exact Design Baseline and authorized delivery scope
    Planner-->>Factory: Proposed hierarchy, Work Items, dependencies, missing context
    opt Predicted file or dependency facts needed
        Factory->>Scout: Inspect exact repository baseline with Git and Serena
        Scout-->>Factory: Source-backed footprint and coverage limits
    end
    Factory->>Estimator: Estimate execution effort for defined Work Items
    Estimator-->>Factory: Time and supportable token ranges with history and assumptions
    Factory->>Planner: Estimates and context for final planning decisions
    Planner-->>Factory: Delivery package and verification/validation coverage
    Factory->>Factory: Record PROPOSED work and compile projection profile
    Factory->>Broker: Create or update enabled proposed-plan objects
    Broker-->>Factory: Provider mappings and synchronization state
    Factory->>Reviewer: Evaluate exact delivery package
    Reviewer-->>Factory: Readiness evaluation and findings
    alt Readiness or owner corrections remain
        Factory->>Planner: Revise the package
    else Gate passes and owner releases exact package
        Owner->>Factory: Confirm execution release
        Factory->>Factory: Publish Delivery Baseline and eligibility
        Factory->>Broker: Project released states without using board state as authority
    end
```

The planning process has its own finite scope/time/usage envelope. A record with no implementation Work Items yet is not exempt from resource bounds. Repeated failure routes to Arbiter or owner attention rather than lowering the quality gate.

**PF-PLAN-01:** Every released Work Item is traceable to approved design meaning. **PF-PLAN-02:** Every Required Outcome has an appropriate verification method and expected evidence. **PF-PLAN-03:** Decomposition preserves product meaning while planning for early integrated behavior. **PF-PLAN-04:** Planning depth scales with uncertainty and impact; quality standards do not disappear for small work.

### Materialize the plan through the configured provider projection

Decomposition produces canonical structure **and an inspectable external plan where enabled**. Planner specifies Project/Initiative/Epic ownership, Work Item contracts, dependencies, classifications, validation relationships, and proposed sequence. Factory durably records that proposal, compiles the selected Provider Projection Profile, and asks Provider Broker to reconcile the desired objects and fields. Planner does not create provider objects or manipulate board state directly.

During the owner-released delivery-planning phase, proposed GitHub objects may be created so the owner can inspect the actual plan before execution. Factory first resolves existing canonical-to-provider mappings and intentional reuse, then creates missing objects in dependency order: enabled Initiative milestones and tracking objects; Epics and Work Item issues; parent/dependency relationships after endpoint IDs exist; labels/fields; and optional board/view memberships. Each create/update uses [Section 22](providers.md#provider-broker-projections-reconciliation-and-rate-limits)'s durable operation and ambiguity rules. A restart resumes from recorded mappings and obligations rather than refiling the plan.

GitHub milestones represent **Initiatives**, not Epics or a separate PriFly milestone object. One Initiative spanning repositories can have multiple repository-scoped milestone mappings. Epic and Work Item representations use the selected profile. Labels, boards, hierarchy links, estimates, and timeline fields are independently selectable; turning off a view does not remove canonical dependencies or completion conditions.

Proposed issues are visibly awaiting execution release and have canonical state `PROPOSED`. The delivery review package includes their links, estimates, dependency/validation coverage, and per-projection synchronization status. An enabled but lagging optional board is shown as pending; it is not misreported as complete and need not block authorization unless the selected inspection policy requires it. Operations required for a later PR/merge remain hard prerequisites at that stage.

After Delivery Readiness and owner execution release, Factory publishes the Delivery Baseline and evaluates which Work Items are `READY`. It projects those states outward. A provider issue's existence, milestone membership, label, or manually moved card never supplies execution authority. Revisions to an unreleased proposal remain within the planning phase; changes to released meaning use change control.

| ID | Requirement |
|---|---|
| PF-PLAN-05 | Each executable Work Item has a time estimate and supportable token estimate, including basis, history/sample size, assumptions, and explicit limitations. |
| PF-PLAN-06 | Estimator only predicts execution effort from defined scope; Planner/Triage retains scope, decomposition, grouping, and sequencing decisions. |
| PF-PLAN-07 | Decomposition records canonical hierarchy and compiles enabled milestones, issues, relationships, tags/fields, and board projections through Provider Broker. |
| PF-PLAN-08 | Proposed-plan objects may be published only within owner-authorized delivery planning and do not make Work Items execution-ready. |
| PF-PLAN-09 | The delivery package includes work contracts, estimates, dependencies, concurrency/forecast assumptions, validation coverage, review results, and provider synchronization status. |
| PF-PLAN-10 | Delivery Readiness plus owner confirmation of the same exact package is required to publish execution eligibility. |

### The change size limit

A change that is too large to review well is found cheaply in planning and expensively in review. Each delivery package therefore names a **change size limit** before decomposition: the most net lines and files that one Work Item's code PR may change, including its tests and fixtures. Net lines are lines added minus lines removed. A PR that changes only documentation is planned and reviewed by section instead. [Deployment parameters](../reference/deployment-parameters.md) holds the initial values.

Each Work Item records its predicted size and the basis for it. A supported basis names the existing code the prediction was read against, or states that the code does not exist yet and which planned item will create it. A prediction whose upper end is over the limit counts as over the limit. [Learning from earlier predictions](#learning-from-earlier-predictions) says what else can put an item over it, and when an item may be marked to be divided instead of cut.

A plan is reviewed before most of its code exists, so passing the gate is not enough. The first implementation attempt reads the current code and states the expected net lines and files in a progress message before it changes any. Factory saves that statement against the attempt and the item before acknowledging it, and the attempt changes no code until it has the acknowledgement. If the attempt ends without a saved statement, the next one starts the same way. If the expected size is over the limit, and the release does not name the item as an exception, it stops there with a blocker and an incomplete result, and the item returns to planning. Factory accepts no candidate from an item without that saved statement, or with a code checkpoint older than it. An Implementer who finds later that the limit will be exceeded also stops and reports it. These attempts count against the item's envelope like any other.

A split keeps every Required Outcome, Constraint, and verification of the original item, names which piece owns each one, and shares the original item's remaining Execution Envelope. The execution release may state this as a **split rule**. Pieces that meet a stated split rule and pass independent plan review are then within that release. Without a stated rule, a split needs a new release. A split that needs a larger envelope, or that adds, drops, or changes an outcome, always returns to the owner. A change that cannot be split safely may exceed the limit only when the released package names that item, its size, and the reason.

| ID | Requirement |
|---|---|
| PF-PLAN-11 | Delivery Readiness fails while any Work Item is over the change size limit or lacks a supported size, unless the released package names it as an exception or marks it to be divided ([Learning from earlier predictions](#learning-from-earlier-predictions)). |
| PF-PLAN-12 | The first implementation attempt records the expected size against current code before writing any, and an oversized item returns to planning. |
| PF-PLAN-13 | A split proceeds without a new owner release only under a split rule stated in the execution release, and only when it preserves every outcome and verification and shares the original envelope. |

### Learning from earlier predictions

A prediction that is wrong once is a mistake. A series that is wrong in one direction is information, and a plan that ignores it repeats the error for every remaining item. Factory therefore compares each prediction with what happened and corrects later ones by the difference. This is arithmetic on published records under a pinned method. No model does it, and it works the same whether an external planner or Estimator made the prediction.

**Prediction Result.** Factory keeps one for every Work Item that an execution release covered. It joins the size predicted in the item's first release with the net lines, files, code PRs, attempts and active time that the item really took, counted as [The change size limit](#the-change-size-limit) and its Execution Envelope count them.

- A result covers everything the prediction covered. When an item is split, the lines and effort of all its pieces, and of their pieces, belong to the original item's result. Each piece also has a result for its own prediction. Pieces are predicted later and often better, so without the original's result the miss would disappear from view.
- A prediction below the smallest size in [Deployment parameters](../reference/deployment-parameters.md) gets no ratio. That includes one at or below zero, for work that removes code. A few lines more or less would otherwise count as a large miss. Its result stays listed with both sizes, the item is judged by the author's upper end, and totals include it uncorrected. For the others, an actual size below zero counts as zero.
- Only lines are corrected. A result records files as well, but the limit on files is checked against the author's own upper figure, because file counts have come out close to their predictions. [Deployment parameters](../reference/deployment-parameters.md) says when this is looked at again.
- An unfinished item whose size is already known to pass its prediction, from merged changes or from its first attempt's saved statement, counts at once as at least that size. Small items finish first, so waiting for the large ones would make the misses look smaller than they are.
- An item leaves the calculation only when a published change altered its outcomes, when it was cancelled before its size was known, or when it is documentation only. It stays listed with that reason. Rules that plan review adds are part of the miss. Nobody removes a result because it looks unusual.
- A prediction made after the first release is recorded too, and does not replace the first. The first attempt's statement is compared with the actual size separately, and it is not corrected.

**What a prediction rests on.** Misses differ most by basis, so every predicted size names one of three before the outcome is known, with proof that someone else can check:

| Basis | When it applies | Proof |
|---|---|---|
| **Trial** | The complete change, with its tests, was written and counted. A piece cut from a complete draft of a larger item qualifies too. | The saved draft's digest, the commit it was written on, and its count. |
| **Read** | The prediction was read against all the code that the item builds on, or rests on a draft that lacks some part, such as its tests. | What was read and its commit, or the draft and what it lacks. |
| **Assumed** | Everything else: some code that the item builds on is not written yet or was not read, or the proof is missing. | None. |

The weakest one that applies counts. An item builds on code when it calls, changes, removes or tests it. Code that can be read counts as written, whether it is merged, on a named commit of an open PR, or in a saved draft. One needed part that a planned item still has to write makes the whole prediction assumed, however much other code was read, because nobody can measure beforehand how much that part matters. Waiting for another item only for its order, its documents or its approval does not count, and neither does writing something new that builds on no unwritten code. Factory checks that the proof is there, and plan review opens it and checks that it shows what is claimed. When a basis proves wrong after release, a recorded correction with its reason moves the result to the group where it belongs. Both names stay visible, and the item is judged again as later results are. A trial during planning needs its own authority and uses the planning envelope.

**The correction.** From the most recent results of one Project with the same basis and kind of predictor, Factory divides actual by predicted size for each and publishes an **Estimate Correction**: the middle ratio, a high ratio that most results stay under, and the ratio of all actual lines to all predicted lines. It lists every result used and left out, and the version of the method. [Deployment parameters](../reference/deployment-parameters.md) holds how many results are used, how few are enough, and which high ratio applies. Results are taken in the order of the last merged change or saved statement that each one counts, and by Work Item ID when those are equal. An at-least result therefore moves when it grows. With too few results no correction is computed, and the package says so and shows those predictions as provisional. When the predictions of a group are all alike although the items differ, the correction says that its ratios describe the group and not one item. Results from work done outside Factory may be imported with their source and are marked as imported. Nothing proves that an imported list is complete: the package says so, and plan review compares the list with the predictions of the released packages before it.

**What is corrected.** The author states an uncorrected prediction and does not add an allowance for earlier misses, because Factory adds it. Every delivery package shows both figures. The corrected size is the predicted middle times the middle ratio, and its upper end is the higher of the author's own upper end and the predicted middle times the high ratio. A Work Item is over the change size limit when the author's upper end is over it, as [The change size limit](#the-change-size-limit) says, or when its corrected middle is. A correction can only tighten that check: a ratio below one is treated as one there.

An item over the limit by either figure can be cut, be given a better basis that brings it under, or be named as an exception with its reason. An item that builds on code a planned item still has to write has one more way: the package marks it **to be divided**, because an early cut would be another guess. It makes no difference which of the two figures is over, so a planner gains nothing by stating a lower upper end. The marked item names the planned items it waits for, and the mark is refused when none of them still has code to write that it needs: then the code can be read, and the item can be cut. It also states how many code PRs its forecast expects and the envelope that covers them, and its release states a split rule. That release covers the envelope and the later pieces, not the item itself, which stays `PROPOSED`, and no attempt starts on it.

Once the items it waits for are integrated, a marked item is due for division. Factory then raises one Attention Item for that Delivery Baseline, from a fixed template. It lists the items that are due and the work that waits for them, and it is updated rather than repeated. Planning divides the item as [The change size limit](#the-change-size-limit) describes for any split, through the reviewed import while planning is external. The pieces replace it once they pass this check and independent plan review. If one of the items it waits for is cancelled, it is due at once.

**From size to effort.** Attempts follow the number of code PRs more than the lines in each, because every PR needs at least one implementation and one review. For each item Factory asks how many PRs of the limit's size it would need if it missed by each past ratio of its group in turn, takes the average, and multiplies it by the attempts and the active time that one PR has taken in the Project. For that figure every PR and every attempt counts once, under the item it ran for. The results of a divided item and its pieces are not added together. The total for a package is the sum. Its upper figure applies the high ratio to every item together, because the misses of one plan tend to share a cause and do not cancel out. Active time and tokens that were not measured are unknown, not zero.

The package shows this forecast beside the Execution Envelopes it asks for. When a forecast is higher than the envelope, the owner's question for the release says so, by how much, and what is proposed. The question also says how many items are still to be divided and what share of the forecast they are, because the owner approves those without seeing their pieces. The forecast never sets or raises an envelope.

**When later results change the picture.** Each new result updates the correction. A released package keeps the one it was reviewed with. When the current correction puts released items that have not started over the limit, or puts the remaining forecast over the remaining envelope, Factory raises one Attention Item for that Delivery Baseline. It names the items and the difference, and is updated rather than repeated. It changes no state: the items keep their release, and the owner may ask for a new plan or go on, with the first attempt's size check still in place.

An Estimate Correction measures predictions, not people, roles or Routes. It is not a quality score, and no Route, review or acceptance decision reads it. A new result changes the figures under an approved method; changing the method is a policy change.

| ID | Requirement |
|---|---|
| PF-PLAN-14 | Each released prediction is kept with its basis and the proof for it, and compared with the actual size and effort of everything it covered, including every piece of a later split and items already known to have passed it. |
| PF-PLAN-15 | A delivery package shows each prediction uncorrected and corrected by recorded results of the same basis under a pinned method. Delivery Readiness fails for an item that either figure puts over the change size limit, unless the package names it as an exception or, when it builds on code that a named planned item still has to write, marks it to be divided. A basis without its proof counts as assumed. |
| PF-PLAN-16 | A delivery package shows the effort forecast from corrected sizes and past effort for each code PR beside the envelope it requests, and the release question states any shortfall and how much of the forecast is still to be divided. A forecast never changes an envelope. |
| PF-PLAN-17 | When new results put released, unstarted work over the change size limit or its remaining envelope, one Attention Item per Delivery Baseline says so, without changing any released state. |
| PF-PLAN-18 | An item marked to be divided starts no attempt. It names the planned items whose code it waits for, and is raised to the owner, with the work that waits for it, once that is done. |

### Externally prepared delivery packages

For the initial execution profile, a reviewed external delivery bundle supplies the full Work Item contracts, outcome verification, dependency release conditions, estimates and separate overhead, footprints/envelopes, selected evaluation/probe versions, validation relationships and provider mappings. Factory validates the graph, evidence, applicability and exact owner releases before publishing eligibility. Existing GitHub planning objects may be reused as projections without becoming canonical authority. Common-triage follow-up and planning-change scope returns through this same reviewed import boundary; it does not give an Implementer planning authority. Correcting an external plan's predictions from recorded results is not native estimation: it is a calculation, and it applies from the first imported plan that has enough results. Native autonomous decomposition/estimation is unsupported until separately admitted. See [ADR-0029](../adr/0029-admit-external-reviewed-execution-packages.md).
