# ADR-0032: Implement migrations without a library and store records as JSON bytes behind relational indexes

Status: Proposed
Date: 2026-12-13

## Context

[ADR-0020](0020-use-timestamped-forward-only-migrations.md) fixes the migration policy: 20-digit UTC timestamp IDs, an applied ledger that must be an ordered prefix of the lineage, forward-only files that become immutable on `main`, a ledger row with ID, checksum, application time, Factory version and baseline/epoch, and fail-closed refusal of a recorded ID with different contents. Its last paragraph defers the Go migration library, source-tree directory, transaction wrapper and schema fingerprint to an implementation ADR. This is that ADR.

[P18/RP-18](../reference/deployment-parameters.md) fixes the record direction: versioned JSON artifact bytes plus relational identity/state indexes, random typed IDs, monotonic revisions and SHA-256. It leaves the executable schema layout, ID encoding and SQL layout to implementation, and RP-17–18 makes material package choices the owner's.

The first migration is D01's first slice, moved ahead of the live Q13 PASS so that the Q13 probe runs on the layout D01 builds from rather than on a probe-local schema. It covers the records the probe touches: Project, Repository, Delivery Baseline, Requirement, Work Item with its dependency and blocker links, Worker Attempt, Finding, Review Result, Validation Target, Package Annotation, Verification Evidence, command result, Ledger event, the application sequence and the migration ledger.

## Decision Drivers

- ADR-0020's rules must be what the code enforces, not what a library's own versioning happens to allow.
- No module dependency without the owner's approval, and none that adds no enforcement the code needs.
- Every rule the layout states must be checkable by a test that fails when the rule is removed.
- Record meaning stays in versioned JSON bytes with exact content identity (P18); tables hold identity, revision, exact references and closed state domains only.
- Disposable and test databases only: the Factory migration runner, quiescence, `ACTIVE` and the startup schema assertion stay with D01.

## Considered Options

**Migration library.** (1) A general Go migration library such as golang-migrate or goose. Their ledgers hold version numbers with a dirty flag or an applied timestamp, not a content checksum, Factory version or baseline, so ADR-0020 §6's ledger and its refusal of changed contents would be a wrapper either way, and the library's own ordering rules would sit beside ADR-0020's. (2) No library: a small applier in `internal/store` over `database/sql` and the SQLite driver already pinned for Q13 (`modernc.org/sqlite` v1.64.0).

**JSON Schema validation.** (1) `github.com/santhosh-tekuri/jsonschema/v6`, a maintained draft 2020-12 implementation. (2) An in-repository validator for a closed keyword subset that refuses any other keyword, as `scripts/qualification/early/preflight.sh` does in Python. (3) Validation in a non-Go tool in CI only, which would leave the Go producers and consumers that P18 admits without a validator of their own.

**Record storage.** (1) One wide table per family with every field group as a column. (2) JSON bytes addressed by digest, with every revision kept, and per-family tables holding identity, the current revision, exact references and the state enums `state-machines.md` defines.

## Decision

Apply migrations with PriFly's own applier over the SQLite driver already pinned, and store each record as JSON bytes behind per-family relational indexes.

1. **No migration library.** `internal/store` applies migrations itself. `ApplyDisposable` serves disposable and test databases only (ADR-0020 §7).
2. **Directory and IDs.** Migrations are the files of `internal/store/migrations/`, embedded with `go:embed`. A file name is `YYYYMMDDHHMMSSffffff_<kebab-slug>.sql`; the migration ID is the name without `.sql`, and its 20-digit prefix must be a valid UTC time and unique in the lineage. Any other file in the directory, including a link, refuses the whole lineage.
3. **Ledger.** The first migration creates the ledger table, `schema_migration`, so the applier holds no DDL. A database with no ledger must hold no schema objects. The recorded rows, read in ID order, must be the lineage's first rows with identical checksums (lowercase hex SHA-256 of the file bytes) under the baseline `empty`, the value until the first pre-v1 consolidation (ADR-0020 §8). Anything else applies nothing and fails closed. Each row records the application time in UTC and the Factory version the caller passes.
4. **Transaction wrapper.** On one connection with `PRAGMA foreign_keys = ON`: `BEGIN IMMEDIATE`, a savepoint with a random name, the migration's text, `RELEASE` of that savepoint, its ledger row, then `pragma_foreign_key_check`, which must be empty, then `COMMIT`. A failure rolls the migration back. A `COMMIT`, `END` or `ROLLBACK` in the migration's text ends the transaction and takes the savepoint with it, even if the text then opens another, so the `RELEASE` fails and the migration is refused: after a `ROLLBACK` its statements before that point are undone; after a `COMMIT` or `END` they stay committed with no ledger row, and the database must be thrown away.
5. **Schema fingerprint.** The lowercase hex SHA-256 of every `sqlite_schema` row whose name does not begin `sqlite_`, ordered by type and name, hashing each of type, name, table name and CREATE text as a NULL flag, an 8-byte big-endian length and the bytes. It covers the exact CREATE text, so a whitespace change in a migration changes it. A test pins the fingerprint of a database created fresh from the lineage.
6. **Record layout.** A record's JSON bytes are stored once in `record_content`, keyed by the hex SHA-256 of the bytes with their kind and schema version. `record_revision` keeps every revision of every record and the application sequence that wrote it. The kinds Delivery Baseline, Review Result, Verification Evidence and Ledger event are immutable, so they have only revision 1. Each family table holds the record's ID and current revision, as a foreign key into `record_revision`, plus its exact references and the closed state domains from `state-machines.md`. Every table is `STRICT`. Foreign keys are deferred to commit, because a command's result, its transaction and its records reference each other. The application sequence is `application_transaction`, one row per committed authoritative transaction, each caused by exactly one command. A Ledger event's ordered position is its (application sequence, event index).
7. **Typed IDs.** `<prefix>_<32 lowercase hex>`, the hex being 128 random bits. `record_revision` checks the shape and ties each prefix to one kind: `prj` Project, `repo` Repository, `dbl` Delivery Baseline, `req` Requirement, `wi` Work Item, `dep` Work Item dependency, `blk` Work Item blocker, `att` Worker Attempt, `fnd` Finding, `rvr` Review Result, `vt` Validation Target, `ann` Package Annotation, `evd` Verification Evidence, `cmd` command result, `evt` Ledger event. A Worker Job is referenced by a `job_` ID and has no table yet.
8. **JSON Schemas.** Each family's record bytes get a draft 2020-12 JSON Schema with positive, adverse, round-trip and unknown-version fixtures, validated with `github.com/santhosh-tekuri/jsonschema/v6` v6.0.3. The owner approved this dependency on 2026-12-13, choosing it over an in-repository subset validator; the pull request adding this ADR records the approval. The schemas land after the migration, in their own changes.
9. **CI.** `go test` runs the ID, uniqueness, ordered-prefix, fresh-creation and refusal checks. `scripts/ci/check-migrations-immutable.sh` fails if a migration on `main` is edited, removed or renamed. Late lower-ID regeneration, release-to-release upgrades and consolidation equivalence (ADR-0020 §12) stay with D01.

## Consequences

The applier is small enough to review line by line, and every ADR-0020 rule it enforces has a test that fails when the rule is removed. It is not the Factory migration runner, and nothing stops a caller pointing it at a canonical database: its name and package documentation are the only guard until D01's runner lands.

Domain meaning lives in the JSON bytes, so the tables cannot check a record's field groups, its digest against its bytes, or a reference into another record's bytes. Those are Go's structural and domain validation, and are not in this migration. The tables also do not refuse an UPDATE or DELETE of immutable content (record_content bytes, record_revision rows, Ledger events, or the rows of the immutable families), or a Delivery Baseline gaining a member after the transaction that created it. They do not require revisions to be contiguous or a family's current revision to only increase. They do not require an application transaction to write a Ledger event, or an event's causation to be its transaction's command. Go's write path owns all of these. A subject reference that may name any kind (a Ledger event's or a Finding's subject, a dependency's prerequisite, a baseline member) is a foreign key into `record_revision`, so it names an exact revision but not a kind.

Changing a landed migration is refused in CI, and a changed checksum is refused at application, so a layout correction after merge is a new migration, or a pre-v1 consolidation under ADR-0020 §8–9.

Refs: [ADR-0020](0020-use-timestamped-forward-only-migrations.md), [P18/RP-18](../reference/deployment-parameters.md), [record contracts](../reference/schemas.md), [state domains](../reference/state-machines.md), [#414](https://github.com/blac9216/PriFly/issues/414), [#65](https://github.com/blac9216/PriFly/issues/65).
