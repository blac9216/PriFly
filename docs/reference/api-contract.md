# Application API contract

Kind: reference

## Application API, canonical records, and deterministic presentation

### One semantic boundary, several clients

The **Application API** is Factory's interface for Commands, Queries, and Events. Pilot normally uses the CLI as its client. The owner can use the CLI directly, and Bridge can later consume the same semantics. A graphical approval button must not implement a separate authority rule from the CLI's owner-control operation.

A **Command** requests an authoritative mutation. A **Query** reads state without changing it. An **Event** records or announces a semantic fact. Events do not confer authority on the receiver, and reconnecting clients query current canonical state rather than assuming they received every notification.

Concrete HTTP paths, socket filenames, and Go type names are implementation decisions. The semantic envelopes, authority, idempotency, exact references, and error behavior are product contracts.

### Identity and admission

Commands identify the command ID, versioned operation type, authenticated actor, correlation/causation, target and expected revision where relevant, and typed payload. Actor identity comes from the actual capability, not from an arbitrary `actor` field submitted by a model.

Factory authenticates, validates structure, checks for an existing command identity, validates authority and current state, executes the domain operation, and publishes its authoritative transaction. Reusing an ID for different intent fails. Retrying the same admitted intent resolves to the same published result or its still-unresolved status.

Request equality concerns client intent and identity. Server-generated admission timestamps and ephemeral transport metadata cannot make an otherwise identical retry appear to be a new request. A caller whose permissions have been revoked does not regain data access merely by guessing an old command ID.

### Result finality and uncertainty

A terminal **Command Result** is either `RELEASED` or a provably final `REJECTED`. A **Command Status** can instead report that the outcome is unresolved. If remote publication succeeded but the response was lost, Factory must not manufacture a rejection just because it cannot immediately prove success.

| Condition | Client interpretation | Required behavior |
|---|---|---|
| Released result known | The semantic action took effect authoritatively. | Return result, changed object references, and published frontier. |
| Definitive rejection | The command cannot take effect under this admission/result. | Return structured reason and appropriate next action. |
| Outcome unresolved | The caller does not yet know whether authoritative publication occurred. | Resolve/retry with the same command identity; do not create a second intent. |
| Provisional progress | Work is locally pending or waiting on durability. | Keep separate from terminal success and canonical evidence. |

An idempotency conflict, stale revision, insufficient authority, unsupported schema, absent capacity, and provider ambiguity are different errors. Their retry guidance must be typed, not inferred from human message text. Once a terminal result is fixed, repeating it is not a way to obtain a different state-dependent decision; genuinely changed intent uses a new command after the necessary refresh.

### Figure 31 — Command outcome and same-ID resolution

```mermaid
sequenceDiagram
    participant Client as Pilot or CLI
    participant API as Factory API
    participant Domain as Domain and publication lane
    Client->>API: Command ID C, intent, expected revision
    API->>API: Authenticate and validate, inspect existing C
    API->>Domain: Apply admitted intent
    Domain->>Domain: Commit, make remote-durable, publish frontier
    alt Published result is observable
        Domain-->>API: Released result for C
        API-->>Client: RELEASED and exact references
    else Publication outcome cannot yet be established
        API-->>Client: OUTCOME_UNRESOLVED, resolve C
        Client->>API: Resolve or retry the same C
        API->>Domain: Inspect authoritative command history
        Domain-->>API: Original result or still unresolved
        API-->>Client: Same command disposition
    end
```

### Logical operation families

The following are semantic operations the product must expose, not a frozen list of HTTP endpoints. Some operations are Factory-internal; their existence does not make them available to a Worker capability.

| Family | Representative operations | Normal authority |
|---|---|---|
| Project/configuration | register Project/repository; select profile; inspect capabilities | Owner or scoped configuration authority |
| Planning | record Intake; prepare/confirm phase release; submit outline/contribution/package/annotation; propose Decision; publish baseline; open change | Pilot/owner input, scoped role output, exact-package owner-control, and Factory gates |
| Work | request pause/resume/cancel; inspect dependencies; release planned work | Owner/delegation and Factory scheduler |
| Worker | submit result/finding/blocker; request scope; inspect assigned context | Exact current Worker Attempt |
| Review/correction | record round/verdict/probes; admit correction submission and PR Draft; append conversation entry; record acceptance | Factory with exact-subject Reviewer/Implementer evidence |
| Triage | list findings; submit assessment; hold; group; release to planning; record disposition | Triage proposal and Factory/owner policy |
| Validation | request run; reserve targets; submit run result; recompute target status | Owner/Pilot request, Validator evidence, Factory policy |
| Release/closeout | request readiness; record decision; publish release; close scope | Factory and required owner authority |
| Attention | list; submit observation; defer attention; discuss; request rewording; prepare Owner Action; confirm exact package | Pilot for discussion/delegation; owner-control for consequential confirmation |
| Integration Hold | request; set; inspect; extend; lift | Owner; Factory sets under a released plan or run contract and lifts at the recorded end; Pilot may only request |
| Provider | prepare, arm, observe, reconcile obligation | Provider Broker and Factory internal authority |
| Runtime/recovery | inspect; drain; diagnose; recover; rotate access; activate generation | Runtime subsystem or restricted recovery operator |
| Measurement | query metrics; propose experiment; record assignment; recommend policy change | Factory measurement, bounded Auditor, required policy authority |

Queries must support progressively bounded reads: a summary should return references for detail, not serialize the whole Factory history. A `command.status` query/operation is necessary to resolve ambiguous responses. Exact naming/versioning is finalized in executable contracts before their producer and consumer are implemented.

### Rendering and template reliability

Canonical Worker output is structured JSON validated structurally and semantically. Factory renderers turn the same record into Markdown, CLI output, Pilot context, GitHub comments, and future GUI views. A model must not be asked to reproduce the authoritative template from memory.

For example, every review rendering draws from the same subject, profile, criterion results, findings, evidence, verdict, and next-action fields. The owner can change the Markdown renderer later without changing the historical meaning of review data. Human display labels can be improved without retroactively altering schema enums.

Large raw logs or binaries are external artifacts, not embedded in every JSON response. References identify their location, content identity, access conditions, and retention treatment. Prompt serialization is a projection and can be measured experimentally; no claim that XML or another format is universally cheapest is part of the product definition.

### Events, ordering, and schema evolution

Events carry a stable ID, type/version, subject, actor, causation, and ordered Ledger position. Delivery may be repeated, so clients deduplicate. History order comes from the published transaction sequence and event index, not wall-clock timestamps. Stream cursors are opaque and versioned as needed.

Canonical schemas are closed by default. Unknown semantic fields and unsupported enum values do not silently create new behavior. Historical immutable records remain interpretable under their original schema. API envelope, operation, Worker protocol, artifact, database, and execution-manifest versions are separately identified.

Executable JSON Schemas and tests must exist when a real producer/consumer for that family is implemented. Until then, these semantic definitions are requirements, not fabricated working endpoints.

| ID | Requirement |
|---|---|
| PF-API-01 | All authoritative mutations use typed, authenticated, idempotent Commands. |
| PF-API-02 | Unresolved publication is nonfinal and resolves using the same command identity. |
| PF-API-03 | Canonical Queries and released Events expose published state, not uncommitted or unpublished projections. |
| PF-API-04 | Worker capabilities cannot invoke owner-only, arbitrary-job, provider-mutation, or direct database operations. |
| PF-API-05 | Record identity, schema version, exact subject, and provenance remain explicit across interfaces. |
| PF-API-06 | Deterministic renderers own output structure; model prose does not become canonical merely because it looks like a template. |
| PF-API-07 | Schema/operation compatibility is explicit; unsupported combinations fail admission. |

## Starting `priflyd`

`priflyd <settings-file>` reads one JSON file. It holds no secret. A name that isn't in this table is an error, and so is a missing one, except `actors` and `factory`. The paths of the folder, the sockets and the key's file have to begin with `/`. The exit code is 2 if `priflyd` can't start.

| Name | Meaning |
|---|---|
| `dir` | The folder of the local state. Only one `priflyd` uses it at a time, and a second one ends at once. |
| `short` | A folder whose path has at most 87 bytes, for the socket of Litestream, the program that copies the database to the storage. |
| `owner_socket`, `work_socket` | The paths of the owner's door and of the local door. Anyone on the machine may connect, and each request's user is checked. |
| `owner_user`, `owner_actor` | The number of the owner's Linux user, and the actor that they are. |
| `actor` | The actor that PriFly itself is: `act_` and 32 digits of `0` to `9` and `a` to `f`. |
| `actors` | Who may use the local door: a user's number, and the actor that they are. |
| `factory` | The Factory whose machine this is. Leave it out if that isn't known yet. |
| `storage`, `bucket`, `region` | The storage's address, which has to begin with `https://` and name a host, and where in it the Factory is. |
| `litestream` | The file of the Litestream program, which must be the approved version. |
| `key_file` | The plain file with the storage's key: `{"id": "...", "secret": "..."}`, and a `token` if there is one. Only its owner may be able to read it. |

`priflyd` always starts not active. It reads the storage's record at intervals of 1 to 10 minutes, changes nothing, and `prifly status` says why it isn't active. After `prifly status` it reads again as soon as a minute is over since the last time.

If the storage has the record of this machine's generation, `priflyd` opens the local state, claims the standby storage grant, publishes what the last run left, and is active then. If that fails, it isn't tried again before the next start. `RECOVERY_HOLD` means that the local state is wrong or can't be proved, or that the grant's tries are used up, and that only a takeover helps. `NEEDS_REPAIR` means that something else on the machine is in the way, or that `priflyd` and the database are of different versions: then the local state may be sound, and a takeover isn't the way.

## The local door

`priflyd` listens on a Unix socket for the `prifly` command. Each connection carries one request and
one reply, both JSON. The operating system says which user asks, and the door knows as which actor
each user may ask, so a request carries no credential. A request is at most 12 MiB with 10,000 files.
The door releases and approves nothing: what the owner decides has another one.

`prifly bundle import [--command <id>] <socket> <bundle-dir>` sends a bundle and prints the answer. Without `--command` it makes a command ID, and shows it before it sends:

| Exit code | Meaning |
|---|---|
| 0 | Saved. The answer names the package, its producer if that is known, and what was checked and not saved. |
| 1 | Refused, with every finding, and nothing of the plan is saved. A request that the door itself can never take is refused too, and so is a command ID that was used for another bundle. |
| 2 | Usage error. |
| 3 | No outcome is known. The message shows the command that asks again, for a shell. |

The same command with the same bundle gives the first answer.

`prifly <family> list` and `show` read what is published, and nothing else: what is saved and not yet published is not in any answer. The families are `work`, `attempt`, `attention` and `validation`. Every answer names the published sequence and the generation. `--json` prints it whole.

- A list has the records of one kind, the newest first, 50 on a page, and with `--state` those in one state. Each has its state, what it is about, why it waits or ended, and what proves it. An Attention item also has its source, urgency, scope and age.
- `--after` goes on where a page ended. A place belongs to one list at one sequence and generation. Once anything newer is published, or if another state or family is asked for, the list has to start again, and the answer says so.
- `show` adds what has to do with the record: active blockers, prerequisites, attempts, unresolved Findings, evidence, and its own earlier revisions. It has the last 50 of each, and says how many there are. A Finding that blocks the record is among its blockers, and its claim is the reason. `attention show` prints the parts of the question with their authors, says which are missing, and gives the ID and digest of the action that can be confirmed.

An empty list is an answer, with exit code 0. A record that doesn't exist, or is of another kind, gives 1, and so does a list that has to start again. No answer, also because this user may ask nothing, gives 3.

## A project's settings file

The owner describes a project in one JSON object of at most 256 KiB. Every member is required, once, and no
other is allowed. A file with a fault is refused whole:

| Member | Meaning |
|---|---|
| `schema` | `ProjectSettings/v1` |
| `name` | The project's name: 1 to 100 characters of printable ASCII, with no blank at its ends |
| `system_boundary` | What belongs to the project, not blank |
| `owner` | The owner's actor ID, who has to be the one that asks |
| `repositories` | One `{"name": "owner/name", "target_branch": …}` at GitHub: the one that Factory's settings name, in any letters. The branch is a name that Git can have, of ASCII letters, digits, `.`, `_`, `-` and `/`, and begins with a letter or a digit |
| `policy` | The text of the baseline policy, not blank |
| `documentation` | Folders of the repository, such as `docs`, or `.` for all of it, each once |
| `routes` | The IDs of the Routes it may use, each once. Without one no worker can start. Whether one may be used is decided at each launch |
| `standards`, `validation_places` | Empty lists, until Factory can store such records |

All faults are named at once. A long wrong value is shown shortened. An answer has about 4,096 bytes at most: if
the faults don't fit, it says how many more there are. But if the file holds what looks like a secret, only that
is said, because another fault could repeat it. If it can't be checked for secrets, it is neither used nor called
wrong.

## Worker messages

A Worker sends each message with its attempt's secret. [`message.1.json`](../../schemas/worker/message.1.json) defines the message, which carries `schema_version` 1 and is at most 64 KiB. It repeats what the secret is bound to: attempt, run, Factory generation, role, job, exact subject, and the digests of the prompt, tool and output manifests. Each must equal the bound value. The secret's expiry and allowed kinds are Factory's alone, and a message naming them is refused.

| Kind | Meaning |
|---|---|
| `result` | The only kind that can end an attempt. `status` is `completed` or `incomplete`: the Worker's own claim, which decides nothing. |
| `progress` | Carries a `number` that must increase. Only the latest is kept. It is not saved, and a controller restart loses it. With a `size_statement` ([format](../../schemas/worker/size_statement.1.json)) it says how large the change will be, and is saved: see below. |
| `blocker` | Says what stops the Worker. It is saved, satisfies no gate and ends nothing: see below. |
| `context_request`, `contract_error` | Provisional, like `progress`: they satisfy no gate and end nothing. |

| Receipt | Meaning |
|---|---|
| `released` | The right attempt delivered the message. It is never evidence that the content is right. |
| `rejected` | With a reason. A message that fails authentication gets `refused`, and only the controller learns what was wrong. The others are `too_large`, `malformed`, `command_conflict`, `not_allowed`, `expired`, `not_running`, `already_ended`, `old_progress` and `too_many`. |
| `unresolved` | A result, a size statement or a blocker was accepted and its publication is not known yet. Send the same bytes again; never make a new command ID. |

A result's receipt also carries `published_sequence` and `generation`, its `command_id`, and the record it `changed` once released, or what to do `next` while unresolved. So does the receipt of a size statement or a blocker. The others are `provisional`, as their receipts say, and carry none of these.

**A size statement is answered as a result is**, except that it ends nothing: only `released` acknowledges it, also after a restart, and it names the attempt report that was saved. It is about the attempt's own Work Item, and an attempt can save 8. Only an attempt with the role `implementer` can state one; any other gets `not_allowed`. The item's next attempt needs none, until the owner releases a newer plan that proposes the item: then no attempt from before it counts. One over the [change size limit](../explanation/delivery-planning.md#the-change-size-limit) opens a blocker for the item, unless the plan names the item as an exception. The receipt doesn't say so: the Worker knows the limit and stops by itself.

**A blocker is saved and answered in the same way**, at most 8 in an attempt. It ends nothing, and a result can still follow. If the attempt ends without a result with the status `completed`, its Work Item gets one blocker, with everything that the attempt reported, in the Worker's own words and quoted. An attempt without a Work Item gets none. In both cases the owner has one open question about it, and so for a size over the limit. The question ends when the owner releases a newer plan that proposes the Work Item again, which clears its blocker, or that divides it, which doesn't: the pieces do its work. Without a Work Item, it ends when a later attempt on the same record, at that revision or a newer one, returns a completed result.

`prifly-worker` sends the messages over the attempt's own socket. The answer `not_known` is no receipt: PriFly can't say what became of the message, or remembers none with that ID. A result, a size statement or a blocker gets it as long as it is not saved, for example while the storage fails. A result is still judged by the moment it first arrived, which only a controller restart forgets; the others by the moment they can be saved. `prifly-worker` takes the same kind, content, number and status for the same message. It waits 45 seconds, unless told otherwise. After that the outcome is unknown to it, so whoever serves the socket (#75) has to answer `unresolved` sooner. What the sender does:

| Answer | Next |
|---|---|
| `unresolved`, `not_known`, or none | Run the same command again. It sends the same bytes under the same ID, however long this lasts. |
| `malformed`, `too_large` | Correct the message. The corrected one is a new message. |
| `old_progress` | Send it as a new message with a higher number, also a size statement that nobody saved. |
| `not_running` | Nothing now. The attempt is not known to run. |
| `too_many` | Send no more of this kind. After 1,000 messages that are not results, `progress` and `context_request` get this, and after 1,100 the others too. A ninth size statement or blocker gets it as well. A result is still taken. |
| `refused`, `not_allowed`, `expired`, `already_ended`, `command_conflict` | Stop. Sending it again changes nothing. |

Factory remembers accepted messages, not rejected ones. The command ID of a remembered message, with the same bytes, gets the answer already given, also after the attempt stopped or the secret expired, but never under another generation. That ID with other bytes is a `command_conflict`. Once a result is accepted, no new message is.

### The body of a result

[`result_body.1.json`](../../schemas/worker/result_body.1.json) defines the body, the same for every job, and [an example](../../schemas/worker/examples/result_body.1.json) shows it. `internal/results` reads it once the message is accepted. An accepted body is well formed and from the right job. It is never evidence that the work is right.

- **Promise.** The message's job, exact subject and output manifest digest must be the ones Factory asked for. The body doesn't repeat them.
- **Items.** Artifacts, evidence and proposed Findings have local IDs. No two items share one, and every reference from evidence to an artifact, or from a Finding to evidence, resolves. References inside `contents` are not checked here. A record ID for a new item is refused, and so are Factory's `provenance` and any member the schema doesn't name. A Worker's account of where evidence comes from is its `basis` and `source`.
- **Usage.** A count left out is UNKNOWN, never zero.
- **Numbers.** Every number is a whole one of at most 64 bits, and none is written `-0`, in `contents` too.
- **Contents.** `contents` is checked against the schema registered for the job, and a job with none is refused. Such a schema must be closed: it names every member it admits, so it also decides which names are refused there. It is written in JSON Schema draft 2020-12 and refers to no other file. Each value has one type, which can't be `number`, or fixed values, or a `$ref` to `#/$defs/<name>`, where the name has no `/` or `%`. Every object has `additionalProperties: false`, every array has `items`, and `patternProperties` and `prefixItems` are not used. The reader reports when it is only a test schema.

### What an Implementer hands in

[`implementer.1.json`](../../schemas/worker/implementer.1.json) defines the `contents` of an Implementer's result, and [an example](../../schemas/worker/examples/implementer.1.json) shows it. `internal/candidate` names everything that such a result lacks by itself, each thing once, so that one correction can cover it. All of it is the Implementer's own word: nothing here compares it with Git.

An Implementer that corrects hands in the same, with what [`correction.1.json`](../../schemas/worker/correction.1.json) adds ([example](../../schemas/worker/examples/correction.1.json)): the commit that it corrects, and one answer to each Finding that it was given, in the revision that was given. `FIXED` names a check that passed. `DISPUTED` and `OPEN` need none. `internal/correction` names everything that is missing. No answer settles a Finding: only a later review or its owner does.

### What a Reviewer hands in

[`reviewer.1.json`](../../schemas/worker/reviewer.1.json) defines the `contents` of a Reviewer's result, and [an example](../../schemas/worker/examples/reviewer.1.json) shows it. Quality, conformance and workflow are judged apart from each other. A PASS or a FAIL rests on what the Reviewer ran or read itself, or on stored evidence that it accepted. `internal/review` compares the result with what was given to review, and names everything that keeps it from being a complete review, each thing once, so that one correction can cover it. All of it is the Reviewer's own word.

### A Worker that can't go on

Each of the three reports has its own body, and `internal/results` reads each only as its own kind. A report is the Worker's own words. It ends nothing, dispatches nothing, and has no member that could say that a job succeeded. The rules on repeated members and numbers are those of a result.

| Report | What the body says |
|---|---|
| [`context_request`](../../schemas/worker/context_request.1.json) | The question, the sources already inspected, exactly what the answer must be about, and the deliverable that waits for it. |
| [`blocker`](../../schemas/worker/blocker.1.json) | What is blocked, the inputs or authority that are missing or conflict, what was tried, and what work stays valid. |
| [`contract_error`](../../schemas/worker/contract_error.1.json) | The part of the job context that is missing or invalid and, if it is invalid, what was found. It needs nothing else from that context. |

A source has a name and a revision, commit or digest, or `UNKNOWN` if the Worker was given none. [Examples](../../schemas/worker/examples/) show each.

## The owner's door

What only the owner decides goes through a Unix socket of its own, in the same way, and only the owner's own user may use it. A release is first asked for, then confirmed:

- `prifly release [--replace <release>] <socket> <package> <phase> <attempts> <worker-minutes>` checks the package again and saves the exact Owner Action. It shows the action whole, with what else it holds for, and the words to type. It can be confirmed for 15 minutes.
- `prifly release confirm <socket> <action>` does the same for the action that an open question asks for.
- `prifly release list <socket> <initiative>` lists the confirmed releases. What an import brought is history, and isn't among them.

Everything is worked out again at the confirmation: if it isn't what was shown any more, it is refused. The cap of an Initiative is the budget of its last confirmed execution release, and only a release that replaces another one changes it.

Factory raises the package's own question once the package is ready to confirm, with an action that holds for a week. Its budget is the last one that the owner gave this phase. Else it is the cap that the package states for its whole Initiative, or the sum of its own envelopes if it states none, or 8 attempts and 720 Worker minutes for a phase before execution. A package states the cap in its delivery baseline, with two thresholds that are both named `Initiative cap`, one with the unit `attempts` and one with the unit `Worker minutes`. Any other spelling, or one without the other, is no cap. If one of the two is stated twice with different numbers, the later number counts, and the question names both. The question says where its budget comes from, which of the two is missing, and what the package's own work comes to. The open question names one action, and only that one can be confirmed.

If it isn't known who made a package, an item says so, and nothing of the package can be confirmed but another budget for its own open release. That is asked for and confirmed without a question. A package that no longer passes its checks, can't be put together whole or offers nothing to confirm gets an item that says why, unless it is released already. A question is withdrawn when its package was released, has a newer revision, no longer passes its checks or has an unresolved Finding that blocks it. One about another budget for the package's open release stays in the last three cases. New words of the owner or Pilot stay only while the package file is the same one.

`prifly attention not-clear`, `reword`, `allow`, `observe` and `end` send the owner's commands of the next section, in the owner's name. `attention cancel` ends a command that waits for a file to be stored, as the status names it: it is saved as rejected with the reason `CANCELLED`, and every other command goes on. One that doesn't wait is not cancelled.

`prifly status <socket>` tells the owner which state PriFly is in, why, and what helps. It also shows what isn't published yet, what is held, which commands wait for a file, and what keeps attempts from starting. What it says is provisional, and may be old by the time it is read. The exit code is 0 only if a status is shown. It is 1 if the question is refused, as for a user who isn't the owner, 2 for wrong use, and 3 if there is no answer or none with a status that can be shown.

| State | Meaning |
|---|---|
| `ACTIVE` | It works. In every other state it answers only this question, at this door, and refuses everything else at both doors. |
| `STARTING` | Nothing is wrong. |
| `NO_SECRETS` | It has no key for the storage. |
| `UNREACHABLE` | The storage can't be asked. |
| `NO_FACTORY`, `OTHER_FACTORY` | The storage has no Factory, or another one. |
| `INITIALIZING` | A takeover began and hasn't ended. |
| `OTHER_MACHINE` | Another generation than this machine's is active. |
| `NEEDS_REPAIR` | Something else on this machine is in the way. |
| `RECOVERY_HOLD` | The local state isn't proved to be the published one. |

## Attention items

`internal/attention` records what the owner has to know or decide, as [`attention_item.1.json`](../../internal/store/schemas/attention_item.1.json). A problem counts as reported only once its command is answered `RELEASED`. A refused command saves nothing. Each type needs the earlier ones of all four published.

| Command | What it does | Who may send it |
|---|---|---|
| `attention.raise` | Opens the item of a condition, or updates the open one, which keeps its first-raised time. A question has at most one option that can be confirmed. | Factory, for its own checks, a Worker's result or an owner gate with no package, in the words of a fixed template; Factory's step that raises a package's own question, in the producer's; the owner or Pilot, for an observation, in their own. An observation offers nothing to confirm, and only its first sender may send it again. Its condition starts with `observed: `, and no other may |
| `attention.close` | Closes it, with a reason. The same condition later is a new item. `attention allow` closes the item of a held upload, which is then tried again. | Factory; for an observation, the owner or Pilot; for a held upload, the owner |
| `attention.not_clear` | Keeps the reply, its time and who sent it in the open item, until a rewording. | The owner or Pilot |
| `attention.reword` | Replaces or adds parts of the item's current revision. It changes no option, recommendation or Owner Action. Whether new words about a cost or a limit still mean the same can't be checked. | The owner or Pilot |

Every part names its author: the template with its version, the package's producer or the authenticated sender. A part that names nobody, or somebody else than the command's words come from, is refused. A Worker's words are quoted as facts. A part that nobody has written is missing, and is named as missing. When an item is raised again, parts that the owner or Pilot wrote stay, but what happened is always the latest from Factory's template, and their options and costs go if they no longer fit what is raised.

## Decisions about Findings

`internal/findings` records what was decided about a Finding. Every decision names the exact revision of each Finding that it is about, changes all of them or none, and saves why. A decision that can't follow is refused, and changes nothing. The Finding stays open, and holds up what it held up before.

| Command | What it does |
|---|---|
| `finding.hold` | Keeps a Finding that awaits triage for later, with the reason and what would end the hold. |
| `finding.reconsider` | Brings held Findings back to triage, with the reason. The Finding's earlier revisions keep the decision before. |

## Initial execution profile bindings

Bundle inspection/import stages an immutable proposal, checks complete references/evaluations/authority and never directly launches work. The owner transport authenticates local peer identity and binds confirmation to exact package/source/rendered digest, permitted phase, scope and envelope. Pilot/Worker transports cannot confirm those operations. Attempt results bind current generation, run, role/job, subject/revisions, prompt/tool/schema manifests and immutable evidence; replay, wrong head and late results fail.

All authoritative command responses identify published sequence/generation. Identical command ID and bytes reconcile to the original published result; same ID with different bytes conflicts. Unresolved publication/provider outcomes retain their original identity. Canonical queries use a published snapshot; provisional diagnostics are explicitly separate. Pagination binds query/snapshot. Unsupported schema, job, profile or protected operation fails admission. Recovery/upgrade have separate restricted pre-ACTIVE methods and never act as an alternate delivery engine.
