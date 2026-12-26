# ADR-0033: Publish waiting commands in groups and verify remote state incrementally

Status: Proposed
Amends: 0031
Date: 2026-12-26

## Context

[ADR-0031](0031-verify-remote-state-before-publication.md) publishes one command at a time and restores the whole remote database before each acknowledgement. It says that missing thresholds reopens that choice.

The fixed-load qualification missed them. [Run 51833866355](https://github.com/blac9216/PriFly/issues/121#issuecomment-8076750807) published 450 of 450 commands correctly against real R2, but each of its three schedules had a p95 of 19 to 20 seconds against 10 and a slowest publication of about 36 seconds against 30. A publication took about 3.3 seconds, about 2 of them the restore, and eleven commands arrive together at the burst.

The restore also slows with age. Litestream 0.5.20 lists every retained file from the beginning of the prefix, and required files are never deleted, so each publication lengthens every later restore.

## Decision Drivers

No acknowledgement before exact remote proof and conditional publication; P13's limits unchanged; margin when R2 is slower than on the measured day; publication time that does not grow with retained history; the stock restore path stays the recovery path and stays proven; the smallest custom mechanism that meets the rest.

## Considered Options

1. Keep one full restore per command. Rejected by the measured miss.
2. Group waiting commands and keep a full restore per group. The least new mechanism. It needs no new library and keeps every publication's full restore. It meets the limits at the measured speed. In simulation, three qualification runs more likely than not include a miss once remote operations take about 1.5 times as long, against about 2.9 times for option 4. Its publication time grows with retained history.
3. Keep one command per publication and verify incrementally. A burst still queues eleven publications; it misses the p95 in local trials.
4. Group waiting commands and verify incrementally, with a full stock restore as a separate audit. This takes up ADR-0031's own option 1, which it set aside for its burden of proof.
5. Bound the restore by starting a new replica lineage periodically. It needs a new pause and handover mechanism and leaves the queueing miss.
6. Acknowledge before remote verification, or raise the limits. Excluded by ADR-0005, ADR-0031 and P13.

## Decision

Publish waiting commands as one group, verify only the new remote files at each publication, and audit the whole remote copy with a regular full stock restore (option 4). [Persistence and durability](../explanation/persistence-and-durability.md#initial-remote-verified-publication-adapter) owns the mechanism and [deployment parameters](../reference/deployment-parameters.md) the bounds.

- One publication may carry several waiting commands. Each keeps its own transaction, application sequence and result. Nothing is acknowledged until the whole group is verified remotely and published by one conditional update. No other authoritative write enters until the group resolves.
- A command's authority is checked, then its external artifacts upload and read back, before it joins the lane. Gates and permits must be published before another command relies on them, in the same group or not.
- Each publication reads its new replica files back from R2, checks them and applies them to a verifier image that began as an exact stock restore. The image must match the last recorded digest before use. Factory checks the result and records its new digest in the coordination record. In doubt, Factory rebuilds the image from the last published position, which must match its recorded digest. Nothing else may become the image, except at the checked start of a lineage. A file that resends the whole local database is accepted only if no row changed that the group did not write.
- A full stock restore runs regularly outside the lane and must equal the recorded digest. A mismatch, or an overdue audit, stops new publication; an overdue audit still allows the grant renewal it needs. Recovery compares its restore with the same digest.
- PriFly reads replica files with `github.com/superfly/ltx`, the library Litestream uses, rather than its own decoder. Its own decoder would be more independent but would be new code for a format Litestream may change.

ADR-0031's remote-disabled retention, fresh lineages, storage grants, publication tickets and separate published reads stand.

## Consequences

"Published" means less than under ADR-0031. A publication proves its own new files and relies on the last audit for the older ones. If an older file is damaged, publication continues until an audit finds it, and results released in that window may not be recoverable if the host is then lost. The window is bounded by the audit limits, which are longer when Factory is idle.

ADR-0031 asks for independent proof of an efficient mapping. The stock restore is that proof: a separate program that must produce the same bytes. Both use one format library, so a bug common to both would not show.

PriFly owns a small replica-file applier and a new dependency. A change to Litestream or to the library requalifies both.

Commands in one group share its fate. The group is exactly what committed, so a stop part-way neither releases a member early nor strands the others. After a restart, that group and the renewal behind it use two single-purpose tickets from a standby grant published before the stop. Without both, recovery starts from the published position. The slowest part of a publication no longer grows with history, but the audit and recovery restore still do, and their duration is a monitored risk. As under ADR-0031, local damage on a page that a later command rewrites is not detected.

Refs: [reopening evidence](https://github.com/blac9216/PriFly/issues/121#issuecomment-8076750807), [design history](https://github.com/blac9216/PriFly/issues/38), [conformance](../reference/conformance.md).
