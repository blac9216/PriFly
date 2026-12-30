# Canonical persistence and published durability

Kind: explanation

## Canonical persistence, published durability, and retention

### SQLite and the semantic Ledger

SQLite holds canonical current state and the compact semantic **Ledger** explaining meaningful transitions. A current-state mutation and its Ledger Events are written in the same transaction. PriFly is not fully event-sourced: recovery need not replay every historical event to rebuild all current state.

Authoritative history includes owner intent and phase releases, package/annotation revisions, decisions, baselines, estimates, Findings/dispositions, review/correction conversation, accepted results, validation outcomes, projection profiles/mappings, provider obligations, execution accounting used for learning, release/closeout state, and governing policy/prompt versions. Ephemeral data includes heartbeats, live stdout tails, process liveness samples, and disposable indexes.

Git is for code history and recoverable candidate refs. The SQLite file and a stream of workflow JSON files are not committed into Git as PriFly's database strategy.

### Why local commit is not enough

The local host is disposable. Therefore an owner-visible authoritative success must survive destruction of that host. A local SQLite commit alone does not establish that property. Uploading database bytes alone also does not establish which state a successor is required to recover.

A **Published Frontier** identifies the remotely restorable state Factory has made authoritative. It includes a monotonic application sequence and the corresponding remote database position/lineage. One R2 coordination record publishes that frontier together with the active Factory generation.

### Figure 33 — Authoritative publication

```mermaid
sequenceDiagram
    participant Domain as Factory Domain
    participant SQLite
    participant Replica as Litestream durability adapter
    participant R2
    participant Client
    Domain->>SQLite: Commit transaction N, current state, and Ledger Events
    SQLite-->>Domain: Local commit complete
    Domain->>Replica: Synchronize through application transaction N
    Replica->>R2: Persist required replica data
    R2-->>Replica: Remote data durable at restorable position T
    Replica-->>Domain: Position T proven to contain N
    Domain->>R2: CAS publish generation, sequence N, and position T
    alt Publication succeeds or exact read-back proves success
        R2-->>Domain: Published frontier established
        Domain-->>Client: Authoritative result released
    else Publication is unresolved
        Domain-->>Client: Outcome unresolved, use same command ID
    end
```

The application sequence and Litestream's transaction identifiers are not assumed numerically equal. The adapter must prove their mapping and the exact restore behavior. Litestream documents blocking synchronization and transaction-position restore facilities, but those API features alone do not establish PriFly's complete recovery invariant [S34](../reference/source-register.md#source-s34), [S35](../reference/source-register.md#source-s35).

### Single publication lane and visibility

v1 serializes authoritative commit/synchronize/publish/release ordering for simplicity. It may batch logically compatible events only when the same acknowledgement semantics are preserved; [group publication](#group-publication) is the selected form. High-volume stdout and heartbeat data do not use this lane.

Canonical reads must not expose locally pending mutations as final state. The implementation may block a read behind publication or maintain a published read projection. Provisional diagnostic views are visibly separate and cannot satisfy gates or authorize provider sends.

If R2 is unavailable, Factory cannot claim new authoritative success. It can retain local-pending work and expose degraded diagnostics, but no downstream consequential action may depend on that unpublished state. Scheduling admission and resource pressure determine whether already-running workers may finish a bounded attempt while publication is blocked; no result becomes accepted merely because it is locally available.

### Coordination, generations, and explicit takeover

A **Factory Generation** is an ownership epoch, not a software version. The coordination record contains Factory identity, generation, lifecycle state, published application sequence, concrete restore position, and replica identity. Conditional updates compare the exact prior object version.

An explicit takeover races against old-generation publication using that same coordination object. If the old publication wins first, a stale takeover must reread and inherit the newer frontier. If takeover wins first, the old generation cannot publish further authoritative work through its outdated object version. This fences new authority; it does not cancel requests already armed and dispatched.

R2's consistency behavior is relevant, but the precise chosen conditional-write interface must be qualified rather than inferred from generic object-storage terminology [S36](../reference/source-register.md#source-s36).

### Figure 34 — Takeover and predecessor frontier

```mermaid
sequenceDiagram
    participant Old as Generation G
    participant R2 as Coordination record in R2
    participant New as Recovery generation G+1
    Old->>R2: Observe version V with frontier N
    New->>R2: Observe version V with frontier N
    alt Old publishes N+1 first
        Old->>R2: CAS V to frontier N+1
        New->>R2: Attempt takeover using stale V
        R2-->>New: CAS rejected, reread N+1
    else Takeover wins first
        New->>R2: CAS V to G+1 INITIALIZING with predecessor N
        Old->>R2: Attempt publication using stale V
        R2-->>Old: CAS rejected, no new authoritative release
    end
    New->>R2: Restore the selected published predecessor position
    Note over Old,New: Inherited SEND_ARMED obligations remain possibly sent
```

No automatic clock/TTL expiry launches a successor. Recovery does not treat “cannot read the bucket” as permission to create an empty Factory.

### Exact restore lifetime

A published remote position must remain exactly reconstructible for as long as the active coordination record or a supported recovery root depends on it. A single successful restore immediately after upload is insufficient.

Litestream's documented retained LTX boundaries and compaction/retention behavior affect which past states are reconstructible [S35](../reference/source-register.md#source-s35). The pinned adapter configuration must preserve the chosen frontier and reject a setting that cannot honor it. The implementation may use a compatible retention/checkpoint mechanism, but it may not quietly restore later unpublished state or an older state that loses acknowledged history.

This is a focused conformance obligation for the selected persistence implementation. The PRD does not assert that a stock default configuration automatically satisfies it.

### Large evidence and dependency closure

Required external artifacts are uploaded and their identity verified before the authoritative record that depends on them is accepted. **Acceptance Evidence Manifest** lists required evidence, optional diagnostics, and code recovery roots. **Recovery Root Manifest** lists the database checkpoint and external Git/evidence/key references needed to honor that supported checkpoint.

The database enforces the order. `store.Write` refuses a record that names a `REQUIRED` external artifact, unless this write or an earlier one brings the proof that it was read back. The table `artifact` keeps what was proved, one artifact for each place, and `artifact_pin` which record revision needs it. No write removes a row of either. An `OPTIONAL` artifact is neither proved nor pinned. The proof is the caller's word: the database cannot see whether the bytes were really read.

Manifests are immutable. A separate lifecycle records whether a root remains supported or is retired. Cleanup protects both current required pins and every supported recovery root. Root retirement is itself authoritative before the final dependency can be deleted. Uncertain reachability favors retaining data over destructive cleanup.

### Figure 35 — Evidence before acceptance, pins before cleanup

```mermaid
flowchart TD
    Evidence["Required evidence produced"] --> Upload["Upload durable artifact"]
    Upload --> Verify["Verify content identity and availability"]
    Verify --> Manifest["Create immutable Evidence Manifest"]
    Manifest --> Publish["Publish acceptance and required dependency pins"]
    Publish --> Root["Supported recovery roots retain dependency closure"]
    Root --> Cleanup{"Referenced by any active or supported root?"}
    Cleanup -->|yes or uncertain| Keep["Retain"]
    Cleanup -->|no, and retention permits| Delete["Eligible for controlled cleanup"]
```

### Cost and recovery trade-off

R2 is the selected off-host store. Its published pricing distinguishes storage/operations from egress, so “no egress charge” is not the same as “free backup” [S37](../reference/source-register.md#source-s37). PriFly records storage and request observations where available, bounds diagnostic retention, and avoids treating every log line as authoritative state.

Historical compact metrics and semantic outcomes have higher retention value than disposable terminal tails. Required acceptance/recovery evidence cannot be deleted merely to satisfy a cosmetic storage target. A budget-pressure condition should stop new expensive work or request attention before it violates retention guarantees.

| ID | Requirement |
|---|---|
| PF-DUR-01 | Current state and semantic Ledger Events change transactionally in SQLite. |
| PF-DUR-02 | Authoritative success requires remote durability and CAS publication of the recoverable frontier. |
| PF-DUR-03 | Unpublished state cannot satisfy canonical queries, gates, released events, or consequential dispatch. |
| PF-DUR-04 | Takeover inherits every acknowledged frontier and published possible-send obligation. |
| PF-DUR-05 | Exact restore positions remain reconstructible throughout their supported lifetime. |
| PF-DUR-06 | Required external evidence exists and is verified before dependent acceptance is published. |
| PF-DUR-07 | Active and supported historical roots prevent deletion of their last required dependency. |
| PF-DUR-08 | Historical learning metrics are authoritative; ephemeral runtime telemetry may be lost. |

### Initial remote-verified publication adapter

The initial candidate adapter uses a separate Litestream 0.5.20 daemon and a single SQLite authoritative write lane. The transaction records application sequence, mutation, Ledger and exact command result together. After blocking remote sync, Factory verifies the selected exact remote TXID from bytes read back from R2 and checks Factory identity, exact sequence, command results, schema and domain integrity before CAS publication. Application sequence is never assumed numerically equal to LTX TXID. The immutable verification receipt is referenced by coordination without inserting another transaction and recursively requiring another proof. Reads use a separate published snapshot, swapped only after publication, or explicitly wait/fail.

The initial retention profile keeps all required remote replica files and all evidence/Git/key dependencies: Litestream remote retention disabled, no provider expiry or supported-root deletion. Retention alone does not stop overwrite; every replica prefix is fresh and never reused, has one admitted writer, and rejects unsafe reset/reinitialization/second-writer paths. Storage pressure stops admission before consuming control/recovery reserves. Real CAS, exact restore after compaction/local loss, lineage collision prevention and fixed-load performance must qualify the profile. [ADR-0031](../adr/0031-verify-remote-state-before-publication.md) and [ADR-0033](../adr/0033-publish-in-groups-with-incremental-verification.md) record the efficiency trade-offs and alternatives.

#### Group publication

When the lane is free, Factory takes the commands that are ready, in arrival order and up to the group cap, and publishes them together. It never waits for more commands to arrive. A command is ready when it has passed its authority and revision checks against published state and its required external artifacts have then been uploaded and read-verified. A command that fails those checks uploads nothing.

Each member commits in its own SQLite transaction with its own application sequence, Ledger events, evidence and root pins, and result. Its authority and revisions are checked again at commit. One sync, one verification and one CAS then cover the group. The CAS advances the published sequence to the last member. Every result, event, gate transition and downstream effect waits for that CAS.

Earlier members of a group count for ordering, revisions and conflicts only, and a rejection that depends on one is as provisional as that member. A gate, permit, certificate, owner release or send authorization must already be *published* before another command relies on it. Each command type declares which predecessors it needs published; a type without a declaration always publishes alone.

Nothing outside the group enters the lane until the group resolves. The group is exactly what committed. If a commit fails or the process stops part-way, the committed members are verified and published together, and the others return to the queue under the same command ID. After a restart this needs proven continuity, a sole writer and both tickets of the [restart rule](#restart-tickets). Otherwise nothing local is promoted or acknowledged and recovery starts from the published position. A failed or unknown later step leaves every member unresolved until that step is resolved. Factory never acknowledges part of a group. One publication ticket covers the group; the preflight bound includes every member. Grant renewal, takeover and lifecycle changes, schema migration, and the upgrade cutoff always publish alone.

#### Repeating a storage request

A storage request can fail for a moment and succeed when it is sent again. Factory repeats its own requests; Litestream repeats those it sends, within what the storage transport lets it use. Factory repeats one only after a *temporary failure*: no answer, an answer cut short, or HTTP 408, 429 or 5xx ([R2 error codes](../reference/source-register.md#source-s83)). [P4](../reference/deployment-parameters.md) bounds the sends. Each send is charged in full before it goes out, one that does not fit what is reserved is not sent, and the time counts towards the publication limits.

A send that failed may still have been applied, so what follows depends on the request:

- **A read** is sent again.
- **Creating an object** (an artifact, or a new lineage's record) never overwrites. When Factory is told that the object exists, whoever sent it and whenever, it reads it back, and only exactly the intended bytes count as success. After the last failed send it looks once more.
- **The coordination update** is settled by reading the record, before each repeat and once after the last send. If the record holds this update, it succeeded. If the record is unchanged, the same bytes may be sent again on the same ETag. Only the very first send of an update can lose a race by being told that the record changed; after a restart an update counts as sent. If the record holds anything else, the outcome is *unknown*, not a failure: a successor may have built on this update. Factory then sends no more, reports no rejection, and resolves the command IDs from published history.

While storage requests fail, a command stays unacknowledged under its own ID; a storage failure never rejects it.

- **An upload that runs out of sends** holds back its own command only, and other ready commands go on. Factory checks the command again and starts a new round after a pause, inside the total that P4 allows for one artifact. After that it is held for the owner, by the artifact's digest. A restart forgets the total and the pause, but not a hold whose Attention is published.
- **A step in the publication lane that fails**, Litestream's sync included, leaves its group unresolved and every other command waiting. Factory takes up the failed step again after the same pauses, from a retry reserve that the ticket holds beside the group's own bound. A later round sends each write once, and the transport refuses Litestream any more. When the rounds or the reserve no longer cover another one, the explicit owner capacity action applies; for a file larger than the reserve that is at once. A full restore is tried again only while the ticket has room for a whole one.
- **A read that failed only temporarily** is taken up again and is not a reason to discard the verifier image. A missing file, a gap or bytes that fail a check are.
- **A final answer**, such as a refused credential, or other bytes under an artifact's name, is not repeated. An upload's command is held for the owner while others go on; in the lane the group stays unresolved. Other bytes under a name that published history uses are damage to required evidence and raise Attention.

#### Incremental remote verification

Factory keeps a **verifier image**: a database file, separate from the writer, that began as a stock restore of a published position and matched its recorded digest. For each publication, Factory:

1. confirms that the image's SHA-256 still equals the last recorded digest, so damage on local disk cannot enter a receipt;
2. reads from R2, by exact name, every new replica file between the image's position and the synchronized TXID;
3. checks each file's own checksums and that the files are contiguous, before applying any of its pages;
4. applies them, then checks SQLite integrity, foreign keys and domain rules, Factory identity, schema and lineage, the exact last sequence and every member's result; and
5. records the image's new SHA-256 in the verification receipt, which the coordination record carries, so the frontier and its proof become durable in one write.

The image proves only what was read from R2. The writer's local files never feed it. An unexpected digest, a missing file, a gap, a checksum failure or a failed check discards the image. Factory then restores the last *published* position, requires its recorded digest, and applies the new files again; until that succeeds, the publication stays unresolved. A stock restore of an unpublished position is never accepted, because no recorded digest can vouch for it. A restart rebuilds the image the same way. A new lineage has no digest yet: before Factory writes to it, a stock restore and a rebuild from an empty file must be byte-equal and hold the same rows in every Factory table as a source copy. That copy is a separate file the writer never opened: a restore that matched the predecessor's digest or, for the first lineage, a second database built independently from the same migrations and bootstrap manifest.

After the writer and Litestream both restart, the next level-0 file holds the whole local database, so its checksums would also vouch for local damage. Whenever a new file after the lineage's first holds every page, Factory keeps the previous image and compares every row of every Factory table. Only rows written by the group's own members may differ, including the replaced receipt and any audit result that their transactions store; after a restart this comparison runs before any new command commits. Any other difference is a mismatch. Local damage on a page that a later command rewrites is not caught; it remains a [recorded risk](risks-and-assumptions.md).

A new remote file that is permanently damaged or missing leaves the group unresolved and the lane blocked, shown in status, until explicit recovery from the published position.

The next publication's transaction stores the receipt it replaces and any finished audit result. A takeover record carries the predecessor's whole receipt until the successor publishes its own. A Recovery Root Manifest records the image SHA-256 of the position it protects.

#### Full-restore audit

A publication proves its own new files. That older files are still sound rests on the last audit, so a result can be released after an older file has been damaged and before an audit finds it. If the host is also lost in that window, the result may not be recoverable. This is the accepted trade-off of [ADR-0033](../adr/0033-publish-in-groups-with-incremental-verification.md).

A full stock restore of a published TXID therefore runs regularly outside the lane, and its SHA-256 must equal the recorded digest. Any stock restore of a published position is an audit, including the one after a restart. An audit covers that position and every earlier one in the lineage. An audit reads the files in the stock restore plan. It does not read level-0 files already merged into a compacted file. Litestream writes compacted files and snapshots after a publication, so audits continue while Factory is idle. [P4](../reference/deployment-parameters.md) sets when an audit is due and how long publication may continue without one.

An overdue audit stops new ordinary groups; one already in the lane finishes on its ticket. Audits continue, and so does grant renewal when an audit needs a live grant; the hold ends when an audit passes. A mismatch, checksum failure or missing file stops every publication, renewal included, until explicit recovery publishes from a proven state; a restart does not clear that hold. Repair reads use the control and recovery grant. During a hold, status and the CLI show it as a provisional local diagnostic, and the first ordinary publication afterwards records the Attention.

### Restart tickets

A restarted adapter cannot use its predecessor's grants or tickets, and it cannot wait for a renewal behind its own pending group. One *standby grant* is therefore always published in advance, by bootstrap or by the renewal that follows a claim: a control and recovery grant within the [P12b](../reference/deployment-parameters.md) maxima, reserved in full, which names no adapter and has no deadline until claimed. The new adapter claims it once, through a conditional write to the coordination record that moves no frontier and is not a publication. The claim carries the published receipt and its image digest unchanged. The startup read, the claim and its read-back are charged to that grant.

Before the seed restore it reserves two tickets. The first covers only the seed restore and the pending group. The second covers only the renewal, which publishes alone directly afterwards and issues the next ordinary and standby grants. Neither ticket serves another purpose, and exhausted ordinary allowance never permits drawing on this grant. Old grants stay charged in full until reconciled. If both tickets cannot be reserved, recovery starts from the published position; if recovery has no allowance either, the explicit owner capacity action applies.

### Bounded transport permits

A private, authenticated S3-compatible transport in the Factory durability boundary is the only holder of actual R2 credentials and signs forwarded requests. Litestream and Factory clients use its fixed allowed-operation profile; conditional headers, body/response identity and range/pagination semantics are preserved and qualified. It does not expose a general-purpose Worker tunnel. Every write reserves its complete known length before send against a finite published generation/incarnation/prefix grant; retries and ambiguity consume full reservations. Reads consume request permits. Unbounded/multipart behavior outside the admitted profile is rejected. Lost local debit continuity consumes the entire old grant; new incarnations cannot reuse it. Old possible senders retain their full maximum reservation until retirement and reconciliation are proved. A finite bootstrap grant is separately owner-bound. Grant exhaustion holds work; renewal is a published command through the reserved control grant, never a silent reset. This bounds replica amplification and idle/background writes without assuming a compression multiplier; the concrete equation and limits are in the selected deployment profile.

Before a publication's first local commit, reserve one complete bounded sync/verification/CAS publication ticket, sized to include a fallback full restore, and a second ticket exclusively for grant renewal. Already charged finite tickets survive a grant deadline; that deadline prevents new allocations. Preflight proves exact retained-object/restore-plan, database and permitted-new-write bounds fit, or refuses the commit. The bound counts what the command's records can change at most in the database file, and one copy of the whole database, which Litestream sends after a restart. That limits a command as the database grows: 300 ordinary records fit a ticket up to a database of about 147 MiB, 500 up to 118, 1,000 up to 85, and one record up to about 181, because the renewal's ticket has to fit as well. The files have lower limits of their own: 128 MiB for each, and one over 64 MiB has no later round. N can therefore complete independently of ordinary-grant exhaustion, and renewal executes while the lane is free before the next ordinary mutation. Exhaustion outside a qualified bound is a halt/recovery condition, never recursive renewal or early acknowledgement. The pinned daemon uses a qualified S3 part-size above the 128 MiB admitted object ceiling (candidate 256 MiB), with real traces proving only supported single-part operations.
