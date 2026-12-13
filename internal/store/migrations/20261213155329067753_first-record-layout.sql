-- The first migration: the P18 layout for the records the Q13 probe touches.
--
-- P18: versioned JSON record bytes plus relational identity/state indexes. Each record's
-- meaning lives in its JSON bytes (record_content), validated by its family's JSON Schema;
-- the tables here hold only identity, revision, exact references and the closed state
-- enums docs/reference/state-machines.md defines. Typed IDs are <prefix>_<32 lowercase hex>,
-- a random 128-bit value. record_revision checks that shape and ties each prefix to one
-- kind; a family table's ID reaches it through the (id, revision) foreign key, so the
-- family table checks only that the prefix is its own. Implementation
-- choices are recorded in docs/adr/0032-implement-migrations-without-a-library.md.
--
-- Every table is STRICT. A column outside the primary key is NOT NULL unless it is an
-- optional reference or a result not yet recorded. A primary key column is NOT NULL
-- because its table is STRICT, so it does not say so again.
--
-- Foreign keys are DEFERRABLE INITIALLY DEFERRED: a command's result, its transaction and
-- its records reference each other and are written in one transaction.

-- ADR-0020 §6 migration ledger. The applier writes one row per migration in the same
-- transaction as the migration itself.
CREATE TABLE schema_migration (
  id TEXT PRIMARY KEY CHECK (id GLOB '[0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]_*'),
  checksum TEXT NOT NULL CHECK (length(checksum) = 64 AND checksum NOT GLOB '*[^0-9a-f]*'),
  applied_at TEXT NOT NULL CHECK (applied_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9]*Z'),
  factory_version TEXT NOT NULL CHECK (factory_version <> ''),
  baseline TEXT NOT NULL CHECK (baseline <> '')
) STRICT;

-- Immutable, content-addressed JSON record bytes: digest is the SHA-256 of bytes.
CREATE TABLE record_content (
  digest TEXT PRIMARY KEY CHECK (length(digest) = 64 AND digest NOT GLOB '*[^0-9a-f]*'),
  kind TEXT NOT NULL,
  schema_version INTEGER NOT NULL CHECK (schema_version >= 1),
  bytes BLOB NOT NULL,
  UNIQUE (digest, kind)
) STRICT;

-- Every revision of every record, in the transaction that wrote it. Immutable kinds have
-- only revision 1, so a family row of an immutable kind, which points at its current
-- revision here, can only point at revision 1.
CREATE TABLE record_revision (
  record_id TEXT CHECK (substr(record_id, -32) NOT GLOB '*[^0-9a-f]*'),
  revision INTEGER CHECK (revision >= 1),
  kind TEXT NOT NULL CHECK (kind IS CASE substr(record_id, 1, length(record_id) - 33)
    WHEN 'prj' THEN 'project' WHEN 'repo' THEN 'repository' WHEN 'dbl' THEN 'delivery_baseline'
    WHEN 'req' THEN 'requirement' WHEN 'wi' THEN 'work_item' WHEN 'dep' THEN 'work_item_dependency'
    WHEN 'blk' THEN 'work_item_blocker' WHEN 'att' THEN 'worker_attempt' WHEN 'fnd' THEN 'finding'
    WHEN 'rvr' THEN 'review_result' WHEN 'vt' THEN 'validation_target' WHEN 'ann' THEN 'package_annotation'
    WHEN 'evd' THEN 'verification_evidence' WHEN 'cmd' THEN 'command_result' WHEN 'evt' THEN 'ledger_event'
    END AND substr(record_id, length(record_id) - 32, 1) = '_'),
  content TEXT NOT NULL,
  application_sequence INTEGER NOT NULL REFERENCES application_transaction (sequence) DEFERRABLE INITIALLY DEFERRED,
  PRIMARY KEY (record_id, revision),
  UNIQUE (record_id, revision, application_sequence),
  FOREIGN KEY (content, kind) REFERENCES record_content (digest, kind) DEFERRABLE INITIALLY DEFERRED,
  CHECK (revision = 1 OR kind NOT IN ('delivery_baseline', 'review_result', 'verification_evidence', 'ledger_event'))
) STRICT, WITHOUT ROWID;
CREATE INDEX record_revision_by_sequence ON record_revision (application_sequence);

-- Command disposition (state-machines.md): terminal RELEASED or REJECTED, otherwise
-- OUTCOME_UNRESOLVED. The command identity is its idempotency key (PF-API-01/02).
CREATE TABLE command_result (
  id TEXT PRIMARY KEY CHECK (substr(id, 1, 4) = 'cmd_'),
  revision INTEGER NOT NULL,
  command_type TEXT NOT NULL CHECK (command_type <> ''),
  command_type_version INTEGER NOT NULL CHECK (command_type_version >= 1),
  disposition TEXT NOT NULL CHECK (disposition IN ('OUTCOME_UNRESOLVED', 'RELEASED', 'REJECTED')),
  FOREIGN KEY (id, revision) REFERENCES record_revision (record_id, revision) DEFERRABLE INITIALLY DEFERRED
) STRICT;

-- The application sequence: one row per committed authoritative transaction, each caused by
-- exactly one command. The current application sequence is the greatest sequence.
CREATE TABLE application_transaction (
  sequence INTEGER PRIMARY KEY CHECK (sequence >= 1),
  command_id TEXT NOT NULL UNIQUE REFERENCES command_result (id) DEFERRABLE INITIALLY DEFERRED
) STRICT;

-- PRD §21.7 Ledger event: stable ID, type/version, subject, actor, causation, and ordered
-- position, which is (application_sequence, event_index), not a wall-clock time. The
-- sequence is the one the event's own revision row records, so the two cannot disagree.
CREATE TABLE ledger_event (
  id TEXT PRIMARY KEY CHECK (substr(id, 1, 4) = 'evt_'),
  revision INTEGER NOT NULL,
  application_sequence INTEGER NOT NULL,
  event_index INTEGER NOT NULL CHECK (event_index >= 0),
  event_type TEXT NOT NULL CHECK (event_type <> ''),
  event_type_version INTEGER NOT NULL CHECK (event_type_version >= 1),
  subject_id TEXT NOT NULL,
  subject_revision INTEGER NOT NULL,
  actor TEXT NOT NULL CHECK (actor <> ''),
  causation_id TEXT NOT NULL REFERENCES command_result (id) DEFERRABLE INITIALLY DEFERRED,
  UNIQUE (application_sequence, event_index),
  FOREIGN KEY (subject_id, subject_revision) REFERENCES record_revision (record_id, revision) DEFERRABLE INITIALLY DEFERRED,
  FOREIGN KEY (id, revision, application_sequence) REFERENCES record_revision (record_id, revision, application_sequence) DEFERRABLE INITIALLY DEFERRED
) STRICT;
CREATE INDEX ledger_event_by_subject ON ledger_event (subject_id, application_sequence, event_index);

CREATE TABLE project (
  id TEXT PRIMARY KEY CHECK (substr(id, 1, 4) = 'prj_'),
  revision INTEGER NOT NULL,
  FOREIGN KEY (id, revision) REFERENCES record_revision (record_id, revision) DEFERRABLE INITIALLY DEFERRED
) STRICT;

CREATE TABLE repository (
  id TEXT PRIMARY KEY CHECK (substr(id, 1, 5) = 'repo_'),
  revision INTEGER NOT NULL,
  project_id TEXT NOT NULL REFERENCES project (id) DEFERRABLE INITIALLY DEFERRED,
  FOREIGN KEY (id, revision) REFERENCES record_revision (record_id, revision) DEFERRABLE INITIALLY DEFERRED
) STRICT;
CREATE INDEX repository_by_project ON repository (project_id);

-- Immutable Delivery Baseline; membership names each member's exact revision.
CREATE TABLE delivery_baseline (
  id TEXT PRIMARY KEY CHECK (substr(id, 1, 4) = 'dbl_'),
  revision INTEGER NOT NULL,
  project_id TEXT NOT NULL REFERENCES project (id) DEFERRABLE INITIALLY DEFERRED,
  predecessor_id TEXT REFERENCES delivery_baseline (id) DEFERRABLE INITIALLY DEFERRED,
  FOREIGN KEY (id, revision) REFERENCES record_revision (record_id, revision) DEFERRABLE INITIALLY DEFERRED
) STRICT;

CREATE TABLE delivery_baseline_member (
  baseline_id TEXT REFERENCES delivery_baseline (id) DEFERRABLE INITIALLY DEFERRED,
  member_id TEXT,
  member_revision INTEGER NOT NULL,
  PRIMARY KEY (baseline_id, member_id),
  FOREIGN KEY (member_id, member_revision) REFERENCES record_revision (record_id, revision) DEFERRABLE INITIALLY DEFERRED
) STRICT, WITHOUT ROWID;

CREATE TABLE requirement (
  id TEXT PRIMARY KEY CHECK (substr(id, 1, 4) = 'req_'),
  revision INTEGER NOT NULL,
  project_id TEXT NOT NULL REFERENCES project (id) DEFERRABLE INITIALLY DEFERRED,
  FOREIGN KEY (id, revision) REFERENCES record_revision (record_id, revision) DEFERRABLE INITIALLY DEFERRED
) STRICT;

-- Work Item implementation state (state-machines.md). Blockers and dependencies are
-- separate link records, so a blocking reason never erases the state.
CREATE TABLE work_item (
  id TEXT PRIMARY KEY CHECK (substr(id, 1, 3) = 'wi_'),
  revision INTEGER NOT NULL,
  project_id TEXT NOT NULL REFERENCES project (id) DEFERRABLE INITIALLY DEFERRED,
  repository_id TEXT NOT NULL REFERENCES repository (id) DEFERRABLE INITIALLY DEFERRED,
  delivery_baseline_id TEXT NOT NULL REFERENCES delivery_baseline (id) DEFERRABLE INITIALLY DEFERRED,
  state TEXT NOT NULL CHECK (state IN ('PROPOSED', 'READY', 'IMPLEMENTING', 'IN_REVIEW', 'ACCEPTED', 'MERGE_PENDING', 'INTEGRATED', 'CANCELLED')),
  FOREIGN KEY (id, revision) REFERENCES record_revision (record_id, revision) DEFERRABLE INITIALLY DEFERRED
) STRICT;
CREATE INDEX work_item_by_state ON work_item (state, id);
CREATE INDEX work_item_by_project ON work_item (project_id, id);

-- Baseline trace: the exact Requirement revisions the Work Item's current revision traces to.
-- An earlier revision's trace is in that revision's bytes.
CREATE TABLE work_item_requirement (
  work_item_id TEXT REFERENCES work_item (id) DEFERRABLE INITIALLY DEFERRED,
  requirement_id TEXT,
  requirement_revision INTEGER NOT NULL,
  PRIMARY KEY (work_item_id, requirement_id),
  FOREIGN KEY (requirement_id, requirement_revision) REFERENCES record_revision (record_id, revision) DEFERRABLE INITIALLY DEFERRED
) STRICT, WITHOUT ROWID;

-- A dependency names the condition that releases its dependent (delivery-planning.md); the
-- condition is in the record's bytes, the prerequisite record here.
CREATE TABLE work_item_dependency (
  id TEXT PRIMARY KEY CHECK (substr(id, 1, 4) = 'dep_'),
  revision INTEGER NOT NULL,
  work_item_id TEXT NOT NULL REFERENCES work_item (id) DEFERRABLE INITIALLY DEFERRED,
  prerequisite_id TEXT NOT NULL,
  prerequisite_revision INTEGER NOT NULL,
  FOREIGN KEY (prerequisite_id, prerequisite_revision) REFERENCES record_revision (record_id, revision) DEFERRABLE INITIALLY DEFERRED,
  FOREIGN KEY (id, revision) REFERENCES record_revision (record_id, revision) DEFERRABLE INITIALLY DEFERRED
) STRICT;
CREATE INDEX work_item_dependency_by_item ON work_item_dependency (work_item_id);

CREATE TABLE work_item_blocker (
  id TEXT PRIMARY KEY CHECK (substr(id, 1, 4) = 'blk_'),
  revision INTEGER NOT NULL,
  work_item_id TEXT NOT NULL REFERENCES work_item (id) DEFERRABLE INITIALLY DEFERRED,
  state TEXT NOT NULL CHECK (state IN ('ACTIVE', 'CLEARED')),
  FOREIGN KEY (id, revision) REFERENCES record_revision (record_id, revision) DEFERRABLE INITIALLY DEFERRED
) STRICT;
CREATE INDEX work_item_blocker_by_item ON work_item_blocker (work_item_id, state);

-- Worker Attempt lifecycle and its separate terminal result (state-machines.md).
CREATE TABLE worker_attempt (
  id TEXT PRIMARY KEY CHECK (substr(id, 1, 4) = 'att_'),
  revision INTEGER NOT NULL,
  job_id TEXT NOT NULL CHECK (substr(job_id, 1, 4) = 'job_' AND length(job_id) = 36 AND substr(job_id, 5) NOT GLOB '*[^0-9a-f]*'),
  work_item_id TEXT NOT NULL REFERENCES work_item (id) DEFERRABLE INITIALLY DEFERRED,
  predecessor_id TEXT REFERENCES worker_attempt (id) DEFERRABLE INITIALLY DEFERRED,
  state TEXT NOT NULL CHECK (state IN ('ADMITTED', 'RUNNING', 'DRAINING', 'TERMINATED')),
  terminal_result TEXT CHECK (terminal_result IN ('COMPLETED', 'FAILED', 'CANCELLED', 'INTERRUPTED')),
  CHECK (terminal_result IS NULL OR state = 'TERMINATED'),
  FOREIGN KEY (id, revision) REFERENCES record_revision (record_id, revision) DEFERRABLE INITIALLY DEFERRED
) STRICT;
CREATE INDEX worker_attempt_by_item ON worker_attempt (work_item_id);

-- Immutable Review Result for one round of one Work Item's exact candidate.
CREATE TABLE review_result (
  id TEXT PRIMARY KEY CHECK (substr(id, 1, 4) = 'rvr_'),
  revision INTEGER NOT NULL,
  work_item_id TEXT NOT NULL REFERENCES work_item (id) DEFERRABLE INITIALLY DEFERRED,
  review_attempt_id TEXT NOT NULL REFERENCES worker_attempt (id) DEFERRABLE INITIALLY DEFERRED,
  round INTEGER NOT NULL CHECK (round >= 1),
  verdict TEXT NOT NULL CHECK (verdict IN ('APPROVED', 'CHANGES_REQUESTED')),
  FOREIGN KEY (id, revision) REFERENCES record_revision (record_id, revision) DEFERRABLE INITIALLY DEFERRED
) STRICT;
CREATE INDEX review_result_by_item ON review_result (work_item_id, round);

-- Finding proposal and backlog treatment are separate domains (state-machines.md). A Finding
-- comes from a producing attempt or, for a deterministic producer, a source Ledger event.
CREATE TABLE finding (
  id TEXT PRIMARY KEY CHECK (substr(id, 1, 4) = 'fnd_'),
  revision INTEGER NOT NULL,
  project_id TEXT NOT NULL REFERENCES project (id) DEFERRABLE INITIALLY DEFERRED,
  subject_id TEXT NOT NULL,
  subject_revision INTEGER NOT NULL,
  producing_attempt_id TEXT REFERENCES worker_attempt (id) DEFERRABLE INITIALLY DEFERRED,
  source_event_id TEXT REFERENCES ledger_event (id) DEFERRABLE INITIALLY DEFERRED,
  proposal TEXT NOT NULL CHECK (proposal IN ('CURRENT_CORRECTION', 'FOLLOW_UP', 'PLANNING_CHANGE')),
  treatment TEXT NOT NULL CHECK (treatment IN ('AWAITING_TRIAGE', 'HELD', 'GROUPED', 'RELEASED_TO_PLANNING', 'WORK_IN_PROGRESS', 'AWAITING_AUTHORITY', 'RESOLVED')),
  work_item_id TEXT REFERENCES work_item (id) DEFERRABLE INITIALLY DEFERRED,
  duplicate_of_id TEXT REFERENCES finding (id) DEFERRABLE INITIALLY DEFERRED,
  CHECK ((producing_attempt_id IS NULL) <> (source_event_id IS NULL)),
  FOREIGN KEY (subject_id, subject_revision) REFERENCES record_revision (record_id, revision) DEFERRABLE INITIALLY DEFERRED,
  FOREIGN KEY (id, revision) REFERENCES record_revision (record_id, revision) DEFERRABLE INITIALLY DEFERRED
) STRICT;
CREATE INDEX finding_by_treatment ON finding (treatment, work_item_id);
CREATE INDEX finding_by_item ON finding (work_item_id);

CREATE TABLE review_result_finding (
  review_result_id TEXT REFERENCES review_result (id) DEFERRABLE INITIALLY DEFERRED,
  finding_id TEXT REFERENCES finding (id) DEFERRABLE INITIALLY DEFERRED,
  PRIMARY KEY (review_result_id, finding_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX review_result_finding_by_finding ON review_result_finding (finding_id);

-- Validation Target state (state-machines.md); every revision is kept in record_revision.
CREATE TABLE validation_target (
  id TEXT PRIMARY KEY CHECK (substr(id, 1, 3) = 'vt_'),
  revision INTEGER NOT NULL,
  project_id TEXT NOT NULL REFERENCES project (id) DEFERRABLE INITIALLY DEFERRED,
  state TEXT NOT NULL CHECK (state IN ('NOT_REQUIRED', 'PENDING_VALIDATION', 'VALIDATION_FAILED', 'VALIDATED')),
  FOREIGN KEY (id, revision) REFERENCES record_revision (record_id, revision) DEFERRABLE INITIALLY DEFERRED
) STRICT;

-- Package Annotation revision; the Review Package it annotates is named by exact
-- ID/revision/digest in the record's bytes.
CREATE TABLE package_annotation (
  id TEXT PRIMARY KEY CHECK (substr(id, 1, 4) = 'ann_'),
  revision INTEGER NOT NULL,
  project_id TEXT NOT NULL REFERENCES project (id) DEFERRABLE INITIALLY DEFERRED,
  FOREIGN KEY (id, revision) REFERENCES record_revision (record_id, revision) DEFERRABLE INITIALLY DEFERRED
) STRICT;

-- Content-addressed artifact payloads held in the canonical database (P13's historical
-- payload padding and small evidence bodies); digest is the SHA-256 of bytes.
CREATE TABLE artifact_blob (
  digest TEXT PRIMARY KEY CHECK (length(digest) = 64 AND digest NOT GLOB '*[^0-9a-f]*'),
  size INTEGER NOT NULL CHECK (size = length(bytes)),
  bytes BLOB NOT NULL,
  UNIQUE (digest, size)
) STRICT;

-- Immutable Verification Evidence carrying one external artifact reference (schemas.md
-- "External artifact references"): its content identity and size are indexed here, and
-- inline_digest is set only when the bytes are held in artifact_blob, and then the blob's
-- size must be artifact_size.
CREATE TABLE verification_evidence (
  id TEXT PRIMARY KEY CHECK (substr(id, 1, 4) = 'evd_'),
  revision INTEGER NOT NULL,
  project_id TEXT NOT NULL REFERENCES project (id) DEFERRABLE INITIALLY DEFERRED,
  work_item_id TEXT REFERENCES work_item (id) DEFERRABLE INITIALLY DEFERRED,
  worker_attempt_id TEXT REFERENCES worker_attempt (id) DEFERRABLE INITIALLY DEFERRED,
  artifact_digest TEXT NOT NULL CHECK (length(artifact_digest) = 64 AND artifact_digest NOT GLOB '*[^0-9a-f]*'),
  artifact_size INTEGER NOT NULL CHECK (artifact_size >= 0),
  inline_digest TEXT,
  CHECK (inline_digest IS NULL OR inline_digest = artifact_digest),
  FOREIGN KEY (inline_digest, artifact_size) REFERENCES artifact_blob (digest, size) DEFERRABLE INITIALLY DEFERRED,
  FOREIGN KEY (id, revision) REFERENCES record_revision (record_id, revision) DEFERRABLE INITIALLY DEFERRED
) STRICT;
CREATE INDEX verification_evidence_by_item ON verification_evidence (work_item_id);
CREATE INDEX verification_evidence_by_attempt ON verification_evidence (worker_attempt_id);
