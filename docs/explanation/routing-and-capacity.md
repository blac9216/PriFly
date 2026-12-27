# Scheduling, routing and capacity

Kind: explanation

## Scheduling, routing, capacity, and bounded autonomy

### Deterministic scheduling with semantic inputs

Factory schedules from published records. It does not ask a central LLM to decide every next action. Semantic assessments—such as a finding's relevance or an estimate's uncertainty—are supplied by bounded Workers and recorded. Scheduling consumes those accepted facts and a versioned policy.

Admission checks include the current phase release and its exact scope/budget, dependency readiness, valid baseline, required authority, live workspace ownership, review/validation backlog, available eligible Routes, provider conflicts, host resource pressure, and the cumulative execution envelope. Scheduling a job is itself an authoritative action.

### Route and Capacity Pool

A **Route** is an immutable versioned execution configuration: harness, model identity, effort/reasoning setting, account/auth mode, capability profile, relevant tools, runtime mode, and associated **Capacity Pool**. A Capacity Pool represents a shared constraint such as a subscription allowance, a metered API budget, a local GPU, or a harness concurrency limit.

Role is independent of Route. Reviewer can run on any qualified Route. A route matrix expresses preferences, quality eligibility, risk restrictions, approved alternatives, and experiment eligibility by role/task/language. Example entries describe “normal implementation Route” or “higher-capability arbitration Route,” not eternal claims that a particular commercial model is always best.

### Selection order

Factory first removes Routes that cannot meet required capabilities, compatibility, or quality. It then applies independence/diversity requirements, capacity availability, explicit reservations, and the configured preference/cost policy. High-impact review may prefer diversity, but an inferior route is not selected solely to use a different vendor.

Every decision records the eligible set, exclusions, selected Route, policy version, and reason. A low-cost model is not a saving if its corrections and later defects cost more than the stronger route.

### Figure 14 — Admission and Route selection

```mermaid
flowchart TD
    Ready["Published candidate job"] --> Phase{"Phase release permits this job and scope?"}
    Phase -->|no| Waiting["Record specific waiting reason"]
    Phase -->|yes| Dependencies{"Dependencies, gates, and authority satisfied?"}
    Dependencies -->|no| Waiting
    Dependencies -->|yes| Workspace{"Workspace and conflict scopes available?"}
    Workspace -->|no| Waiting
    Workspace -->|yes| Eligible["Filter Routes by capability, compatibility, and quality"]
    Eligible --> Diversity["Apply review independence and diversity policy"]
    Diversity --> Capacity{"Capacity and host headroom available?"}
    Capacity -->|no| Waiting
    Capacity -->|yes| Budget{"Cumulative envelope permits attempt?"}
    Budget -->|no| Attention["Request authorized budget decision"]
    Budget -->|yes| Route["Choose Route and record policy and reason"]
    Route --> Dispatch["Publish attempt admission and launch through HerdR"]
```

### Concurrency and precedence

PriFly maximizes useful concurrency rather than targeting a fixed number of agents. CPU, memory, disk, local-model compute, Worker Docker load, edit collisions, integration traffic, reviewer backlog, and dependency critical paths constrain admission. Factory reserves operational headroom for recovery, publication, notifications, and stopping work.

Validation-confirmed product defects receive an explicit priority contribution because they represent demonstrated broken behavior and may block required targets or releases. This does not falsify severity or put a cosmetic validation finding above an unrelated critical security defect. Triage establishes severity/impact relationships; deterministic scheduling applies the policy to them. The exact weight/ranking configuration is a review parameter, not a numeric formula invented in a prompt.

### Subscription resets and unknown capacity

Capacity records distinguish observed provider data, user-configured reset schedules, estimates, and unknown values. Hourly/rolling and weekly resets can inform concurrency when reliable. Factory does not assume a provider exposes a precise balance. It records the source, observation time, timezone/reset interpretation, and confidence of a capacity estimate.

Near pressure, opportunistic experiments and speculative work are reduced before critical review/arbitration capacity. Routing to a metered fallback occurs only if the owner has authorized that account and spending policy. Exhausted subscriptions are not evaded by inventing identities or violating provider restrictions.

### Execution envelopes and failures

An **Execution Envelope** bounds cumulative work at the Work Item or planning/analysis scope: attempts, review rounds, elapsed execution, measurable usage, premium-route allocation, disk growth, and severe failures as configured. Current-correction Implementer, Rebaser, Reviewer, and rescue attempts do not reset that scope's consumption.

Operational failure—crash, expired credential, outage, quota exhaustion—uses a compatible approved alternative or waits for operator action. Semantic failure—wrong implementation, repeatedly inadequate tests, misunderstood requirement—uses correction, a higher contextual capability tier, fresh reimplementation, or Arbiter analysis. The system does not rely on the model admitting it cannot do the job.

An exhausted envelope creates a durable Attention Item with consumed effort, failed approaches, remaining options, and a recommendation. Unrelated safe work can continue.

| ID | Requirement |
|---|---|
| PF-SCH-01 | No attempt starts without published admission, valid scope, and an accountable Route. |
| PF-SCH-02 | No two modifying attempts own the same Implementation Workspace concurrently. |
| PF-SCH-03 | Priority consumes recorded semantic assessments; it is not secretly recomputed by an orchestrator model. |
| PF-SCH-04 | Unknown quota remains explicit, and capacity-source freshness is visible. |
| PF-SCH-05 | Repeated retries and corrections consume the same cumulative scope budget. |
| PF-SCH-06 | Every blocked admission has an inspectable reason and a condition that would unblock it. |
| PF-SCH-07 | Maintenance/security updates are not held indefinitely for better performance on an obsolete harness. |

### Progress alarms

Nothing in a set of individually correct states shows that the whole has stopped. Factory therefore checks its own published records on a schedule and raises an Attention Item for each of these conditions:

| Condition | Meaning |
|---|---|
| No progress in a Project | Released, unfinished work exists, and for longer than the idle limit no Work Item, review, Validation Target, or integration has advanced. |
| No progress on an item | One item has stayed in an active state beyond the bound for that state. |
| A failing recurring job | A registered job has failed, or not run when due, more times in a row than its limit. |

Heartbeats, retries, and repeated failures are activity, not progress. The reason for a stop does not suppress the first condition: waiting for the owner, for subscription capacity, or for an Integration Hold still counts, and the item names which of them applies. It is not raised for a scope that the owner paused, or while a Validation Run or qualification is still inside its own recorded maximum duration.

A **recurring job** is any repeated background task that PriFly depends on, including cleanup, audits, backups, reconciliation, and jobs that run at an outside service. Each is registered with its schedule, its limit, how its outcome is observed, and what is at risk when it fails. An outcome that cannot be observed counts as a missed run.

Each condition has one open item, which is updated rather than repeated and closes when Factory observes that the condition has ended. An alarm changes no workflow state and grants no authority. [Deployment parameters](../reference/deployment-parameters.md) holds the limits.

These checks run inside Factory, so they cannot report that Factory itself has stopped, and notices go only to registered clients. How the owner is reached in those cases is an open parameter in [Deployment parameters](../reference/deployment-parameters.md).

| ID | Requirement |
|---|---|
| PF-SCH-08 | A Project with released, unfinished work that makes no progress within the idle limit raises an Attention Item that names the cause, whatever the cause is, except for the paused scopes and running tests named above. |
| PF-SCH-09 | Every recurring job PriFly depends on is registered and observed; consecutive failures or missed runs beyond its limit raise an Attention Item. |

### Initial subscription-only execution profile

Initial Routes use ordinary interactive Codex and Claude Code through qualified HerdR/launcher manifests. Each pins model, effort, account reference, auth mode, tool/prompt/schema versions and actual capacity observations. Paid API fallback is not eligible. Exhaustion waits or uses an explicitly authorized subscription Route; unknown quota/reset/token/billing observations remain separate and unknown. Pilot usage is accounted for as well. Auth refresh concurrency and overage settings are qualification requirements, not assumptions from installed binaries.

Two Worker slots are the initial qualification floor/configuration, with publication/cancellation/repair headroom reserved separately. Waiting review/correction/validation takes priority over new implementation when capacity frees. All descendants, retries and rescues consume the owning cumulative envelope; no role change resets it. Concrete bounds are selected in [deployment parameters](../reference/deployment-parameters.md).
