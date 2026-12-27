# Pilot and owner interaction

Kind: explanation

## Pilot, CLI, startup, and owner attention

### The conversational boundary

Pilot has a small operating instruction set: how to elicit and record requirements, use the Factory CLI, explain returned records, and present phase releases and other pending owner actions. It does not carry the workflow suite in its own prompt. It does not directly investigate a codebase to answer a substantive engineering question; it requests a bounded Factory job and discusses the resulting evidence.

During Intake, Pilot asks about the problem, users, required behavior, constraints, priorities, exclusions, and success measures. It maintains a draft requirements brief, distinguishes owner statements from suggestions and assumptions, and invites corrections. It reads existing Factory records and already-published documents without launching project Workers. Recording an idea authorizes neither agent fan-out nor provider planning-object creation. A separately confirmed bounded investigation permits only that investigation.

Pilot may perform ordinary conversational interpretation. For example, it can understand that “pause the backup work” likely refers to a named Lane and resolve the reference through a query. It must persist material requests, clarifications, and decisions before relying on them to change later work. Exploratory phrases and examples remain identified as exploratory input unless the owner deliberately adopts them.

**Orientation Packet** means the bounded, Factory-generated entry briefing for a new Pilot: Factory health, active Projects, material recent changes, active and blocked work, pending questions, pending/failed Validation Targets, held triage, and links to deeper records. It is not a compressed copy of every previous conversation.

### Starting the application versus resuming work

Installing or starting the container stack is an operator action. Requesting that an already running Factory resume a Project is a workflow command. These must not be conflated. A small bootstrap/administration CLI remains available when the normal application is not `ACTIVE`.

The owner supplies a private bootstrap repository location and selected revision, repository-fetch access, and an independently held age decryption key through the trusted startup interface. The repository contains `bootstrap.json` and `secrets.json.age`; [Section 24](recovery.md#bootstrap-host-loss-recovery-and-operational-repair) defines validation, decryption, initialization, and recovery. The fetched manifest selects the configured release and container stack. A Pilot already running in HerdR may use the permitted bootstrap wrapper, but does not gain unrestricted host-container administration or recovery takeover authority as a side effect. Destructive recovery and ownership transfer use the separate owner/recovery surface.

On connection, Pilot discovers supported commands, registers its session, and requests orientation. Factory either returns released state or a truthful bootstrap/recovery status. It does not invent an empty Project when state cannot be read.

### Figure 7 — Startup and Pilot registration

```mermaid
sequenceDiagram
    actor Owner
    participant Admin as Bootstrap CLI
    participant Factory
    participant Runtime as HerdR adapter
    participant Pilot
    Owner->>Admin: Start configured container stack
    Admin->>Factory: Start in bootstrap or normal mode
    Factory->>Factory: Establish state and ownership, recover if explicitly authorized
    Factory->>Runtime: Reconcile managed sessions and workspace ownership
    Runtime-->>Factory: Inventory and unresolved runtime conditions
    Factory->>Factory: Publish ACTIVE only when required checks pass
    Owner->>Pilot: Connect to the project
    Pilot->>Factory: Register and request orientation
    Factory-->>Pilot: Released state, attention, triage, validation, links
    Pilot-->>Owner: Explain current work and decisions
```

A process restart on the same host still checks ownership and durable history. Another host cannot assume ownership because it has the same configuration file. Explicit takeover is described in [Recovery](recovery.md).

### Queries versus requests for additional work

“How's it going?” ordinarily requires a database query, not an AI job. Factory constructs a deterministic briefing from released records. When the owner asks “Why are those changes related?” and the answer is absent, Pilot requests bounded analysis. Pilot proposes the appropriate typed job kind for the owner-authorized question. Factory maps that kind to Scout for existing-project discovery, Researcher for external facts, Architect for design implications, or Auditor for retrospective analysis, subject to the phase and budget checks in [Worker authority routing](../reference/worker-roles.md).

A query is read-only. A request that starts analysis is a command and has an execution budget. Factory must not covertly launch expensive investigations for every routine status query.

### Figure 8 — Status with optional enrichment

```mermaid
sequenceDiagram
    actor Owner
    participant Pilot
    participant Factory
    participant State as Released state
    participant HerdR
    participant Scout
    Owner->>Pilot: How is the project going?
    Pilot->>Factory: Query status
    Factory->>State: Read one published snapshot
    State-->>Factory: Work, blockers, pending validation, triage, usage
    Factory-->>Pilot: Rendered briefing and source links
    Pilot-->>Owner: Present briefing
    opt Owner requests explanation requiring additional facts
        Pilot->>Factory: Request bounded project investigation
        Factory->>HerdR: Dispatch Scout with exact question
        HerdR->>Scout: Start job
        Scout-->>Factory: Structured findings and evidence through result channel
        Factory-->>Pilot: Released analysis result
        Pilot-->>Owner: Explain, distinguishing facts from interpretation
    end
```

### Attention and confirmation

An **Attention Item** records a need to inform or consult the owner. Its urgency is `BLOCKING`, `ACTION_REQUIRED`, `REVIEW_WHEN_CONVENIENT`, or `INFORMATIONAL`. Urgency does not itself confer approval authority. The item names its affected scope, why it exists, evidence, and state-dependent allowed actions. An item that asks the owner for something also carries the question layout in [How problems and questions reach the owner](#how-problems-and-questions-reach-the-owner).

Factory emits a small notification hint to registered clients. Pilot can wait for a natural conversation boundary to present nonurgent items. A critical item can be surfaced immediately, but silence never means approval or rejection. Factory retains whether an item was notified, presented, acknowledged, and resolved as separate facts. Lost notifications are recovered by querying the Attention Queue.

An **Owner Action** freezes the exact consequential operation, target revisions, scope, consequences, and package digest. Only an owner-control capability unavailable to normal Pilot and Worker credentials can confirm it. CLI confirmation and a future Bridge approval button use the same contract. Routine reversible commands and explicit standing delegations do not require this extra step.

### Figure 9 — Consequential choice

```mermaid
sequenceDiagram
    participant Factory
    participant Pilot
    actor Owner
    participant Control as Owner-control CLI or GUI
    Factory-->>Pilot: Attention Item with question layout and a frozen Owner Action for each option that needs one
    Pilot-->>Owner: Explain question, options, recommendation, consequences, and exact packages
    opt Owner wants another option or a clearer question
        Owner->>Pilot: Ask, or describe the change
        Pilot->>Factory: Request reworded question or new Owner Action
        Factory-->>Pilot: Revised question or frozen package with its own digest
        Pilot-->>Owner: Present what changed
    end
    Owner->>Control: Confirm the package of the chosen option
    Control->>Factory: Authenticated confirmation bound to digest and revisions
    alt Package remains current and authority is sufficient
        Factory->>Factory: Publish authorized decision and withdraw the other options
        Factory-->>Pilot: Decision recorded and affected work unblocked
    else Package changed or expired
        Factory-->>Control: Reject stale confirmation, present current package
    end
```

A material decision package must explain effects on behavior, architecture, data, security, verification, operations, cost/capacity, dependencies, and reversibility where those dimensions are relevant. “Choose A or B” without those consequences is inadequate planning input.

### Required interface behavior

| ID | Requirement |
|---|---|
| PF-INT-01 | Every substantive owner request has a durable command or planning-record reference before it influences execution. |
| PF-INT-02 | Replacing Pilot preserves queued attention, accepted choices, material discussion checkpoints, and their provenance. |
| PF-INT-03 | Pilot can query state, request research/design/planning, pause/resume/cancel authorized work, and explore decision evidence without doing that work itself. |
| PF-INT-04 | All clients consume the same allowed actions and versioned semantic contracts. |
| PF-INT-05 | Confirming a stale, expired, or changed consequential package fails without applying the intended mutation. |
| PF-INT-06 | A registered Pilot receives hints; absence of a Pilot neither loses an item nor blocks unrelated work. |
| PF-INT-07 | The owner can inspect what a command would change and which permission it requires. |
| PF-INT-08 | Intake records requirements and open questions without project Worker dispatch or automatic planning-object publication. |
| PF-INT-09 | Architecture, delivery planning, and execution each require the applicable exact-package owner release; engineering gates alone do not authorize the next phase. |
| PF-INT-10 | Material scope expansion or package replacement invalidates reliance on the old release for the changed subject and returns to the required owner decision. |
| PF-INT-11 | A separately authorized Intake investigation is limited to its stated question, budget, and outputs and does not release the broader project. |

### Daily HerdR session and pane experience

The default layout uses two named HerdR sessions within the same deployment: **owner** and **workers**. Session names can be installation-scoped to avoid collisions. HerdR's session/workspace/tab/pane concepts and explicit no-focus creation provide the underlying runtime primitives [S38](../reference/source-register.md#source-s38); the following arrangement is PriFly's operator contract, not a claim that HerdR already implements a PriFly dashboard.

| Session | Workspaces, tabs, and panes | Interaction |
|---|---|---|
| Owner | A control workspace with Pilot, Status, Attention, Packages, and read-only job-observation views; Project views link to exact records. | Everyday conversation, package review, status, and explicit owner actions. |
| Workers | Project workspaces; tabs associated with a Planning Record, Work Item, or Validation Run; panes labeled with role, job kind, and attempt. | Factory-managed execution with recorded server/session/workspace/tab/pane/agent identity. |

The proposed `prifly pilot` entry command attaches to or creates the owner-side Pilot location and registers that Pilot with Factory. It does not send input to the currently focused Worker pane. Replacing Pilot affects that conversational session only. Worker creation and notifications do not steal owner focus; detaching the owner client leaves authorized work running.

“Watch job” opens a PriFly-rendered view of HerdR's read-only observation stream. Typing, paste, and control keys in that view cannot reach the Worker. Writable control is a separate, explicitly authorized operation through Factory; normal inspection never uses takeover. Before intervention Factory binds the action to the exact attempt, manages automation and writer ownership, and records any effect on evidence or subsequent re-review. HerdR's separate observation/control streams are primitives for this interface, not a substitute for it [S38](../reference/source-register.md#source-s38).

Managed Worker automatic agent resume is disabled using the qualified session configuration; the documented setting is `[session] resume_agents_on_restore = false` [S05](../reference/source-register.md#source-s05). After restart, Factory reconciles persisted attempts and resources before it resumes or redispatches any work. Names and tabs are navigational aids; socket permissions, capability scopes, and lifecycle controls enforce access. A lost or moved pane is resolved through recorded runtime identity rather than whichever terminal is currently active. [Section 13](execution-runtime.md#herdr-workspaces-and-worker-runtime) defines cancellation and workspace handoff.

### How problems and questions reach the owner

**Finding problems.** Workers do not message the owner, and Pilot does not search terminals or transcripts for trouble. A problem reaches the owner because one of these sources recorded it:

| Source | What it reports | What Factory records |
|---|---|---|
| A Worker's result | A blocker, a Finding, or a disputed point. | The blocker or Finding. An Attention Item follows when only the owner can supply the authority or information, or when a limit is reached. |
| Factory's own checks | An exhausted envelope, no progress, a failing recurring job, an overdue hold, or an unresolved provider outcome. | An Attention Item from a fixed template for that condition. |
| An owner gate | A phase release, a planning change, or a disposition reserved to the owner. | An Attention Item with its Owner Action. |
| The owner or Pilot | Something noticed in conversation or across query results. | An attributed Attention Item submitted through a typed command. Investigation needs its usual authority. |

A problem that was only mentioned in conversation has not been reported. Pilot records it, or says that it did not. Pilot reads the Attention Queue at orientation and before each briefing, presents first what holds up the most, and presents items with one cause together.

**The question layout.** Every Attention Item that asks the owner for something has these parts, in this order:

| Part | Content | Written by |
|---|---|---|
| What I need from you | The one decision, action, or answer requested. | The author |
| Background | What the owner must know to follow the rest, assuming no memory of earlier work. | The author |
| What happened | The facts that led here, kept apart from interpretation. | The author, with references to evidence |
| Why it matters | The outcome at stake, what is waiting now, what will wait next, and what happens without an answer. | The author for the outcome; Factory for the waiting work, from the blocking chain |
| Your options | Each option with its consequences, and one recommendation with its reason. | The author |
| Cost, and can it be undone | Money, capacity, and time for each option, and how it is reversed. An unknown is stated as unknown. | The author; Factory for recorded limits |
| Timing | How long the question has waited, and when it starts to delay work if it does not already. | Factory |

The **author** depends on where the question starts. For a condition that Factory detects, the author is a fixed template. For a phase release or another reviewed package, it is the role that produced the package, and the question is part of what is reviewed. In every other case, including a Worker's blocker or Finding, it is Pilot: the Worker has ended, and Factory cannot write an explanation. Pilot drafts only from records it can cite, within its own request budget, and submits the draft through a typed command. Its words are recorded as Pilot's, and its recommendation as a suggestion. When the records do not support an option or a cost, Pilot says so, or requests a bounded investigation under its usual authority.

Until the draft exists, and whenever a part is missing, Factory shows the problem from a fixed template that says what is missing, so a problem is never hidden by an unwritten question. Once recorded, the parts are rendered as they are. Pilot may explain further and answer follow-up questions; a change to a recorded part is a new version with its author. An item that asks for nothing states what happened, why it matters, and that no answer is needed.

**Plain words.** The question must be understandable without opening another record. An identifier, code, or internal term appears only beside a plain description of the thing it names. Factory can check that parts are present; it cannot check that they are clear. When the owner says a question is not clear, that reply is recorded, the question is reworded by its author, or by Pilot when a Worker wrote it, and its age keeps counting. Rewording changes only the explanation. The package, its options, and its limits stay as reviewed, and a change to any of them is a new package.

**Asking early.** Factory raises a question as soon as the decision can be made, not when work stops. A decision that a plan already shows will be needed is raised no later than the owner lead time in [Deployment parameters](../reference/deployment-parameters.md) before the forecast end of the work that can proceed without it. When no forecast is supportable, it is raised at once. Later facts can revise or withdraw the question. When the exact package does not exist yet, an early question asks for a direction only. It says so, and says that one confirmation will follow when the package is ready.

While a question waits, Factory reminds the owner at the reminder interval. A reminder is a new notice of the same item, not another item.

**Asking once.** The authenticated confirmation is the only approval requested for a decision. Pilot does not ask for a yes in conversation and then again as a confirmation of the same package. Giving a direction early is not an approval, so the one confirmation after it is not a second ask. A preference expressed in conversation is still not a confirmation. One Owner Action may cover several named steps when each is listed with its scope and limits, and those steps are not asked about again while the package is unchanged. Each phase release, and each risk acceptance, no-action, or scope disposition reserved to the owner, keeps its own confirmation and is never combined with another. An action already covered by a delegation, a release, or an earlier confirmation proceeds without a question. When an outside service requires its own approval for the same step, the question says so in advance. The service may be configured so that the owner acts once, but never by removing a protection that the provider or an admitted profile requires. A changed package, exceeded limit, or expired confirmation is a new decision and is asked again.

| ID | Requirement |
|---|---|
| PF-INT-12 | A problem from any source becomes a durable, attributed record before it is treated as reported to the owner. |
| PF-INT-13 | Every item that asks the owner for something carries all parts of the question layout, each with a named author, in words that need no other record to understand. |
| PF-INT-14 | A question states what it holds up and how long it has waited, and is raised as soon as the decision can be made. A foreseeable question is raised no later than the owner lead time before it would delay work. |
| PF-INT-15 | The owner is asked for approval once for each decision, without combining confirmations that must stay separate or removing a required protection; asking again requires a changed package, an exceeded limit, an expired confirmation, or a request to reword. |
