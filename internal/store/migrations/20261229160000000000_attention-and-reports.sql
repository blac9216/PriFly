-- Two more record kinds. record_revision names every kind, and SQLite can't change a CHECK, so
-- it is rebuilt with the same rows.
CREATE TEMP TABLE kept AS SELECT * FROM record_revision;
DROP TABLE record_revision;
CREATE TABLE record_revision (
  record_id TEXT CHECK (substr(record_id, -32) NOT GLOB '*[^0-9a-f]*'),
  revision INTEGER CHECK (revision >= 1),
  kind TEXT NOT NULL CHECK (kind IS CASE substr(record_id, 1, length(record_id) - 33)
    WHEN 'prj' THEN 'project' WHEN 'repo' THEN 'repository' WHEN 'dbl' THEN 'delivery_baseline'
    WHEN 'req' THEN 'requirement' WHEN 'wi' THEN 'work_item' WHEN 'dep' THEN 'work_item_dependency'
    WHEN 'blk' THEN 'work_item_blocker' WHEN 'att' THEN 'worker_attempt' WHEN 'fnd' THEN 'finding'
    WHEN 'rvr' THEN 'review_result' WHEN 'vt' THEN 'validation_target' WHEN 'ann' THEN 'package_annotation'
    WHEN 'evd' THEN 'verification_evidence' WHEN 'cmd' THEN 'command_result' WHEN 'evt' THEN 'ledger_event'
    WHEN 'atb' THEN 'attempt_binding' WHEN 'lch' THEN 'attempt_launch'
    WHEN 'atn' THEN 'attention_item' WHEN 'rpt' THEN 'attempt_report'
    END AND substr(record_id, length(record_id) - 32, 1) = '_'),
  content TEXT NOT NULL,
  application_sequence INTEGER NOT NULL REFERENCES application_transaction (sequence) DEFERRABLE INITIALLY DEFERRED,
  PRIMARY KEY (record_id, revision),
  UNIQUE (record_id, revision, application_sequence),
  FOREIGN KEY (content, kind) REFERENCES record_content (digest, kind) DEFERRABLE INITIALLY DEFERRED,
  CHECK (revision = 1 OR kind NOT IN ('delivery_baseline', 'review_result', 'verification_evidence', 'ledger_event', 'attempt_report'))
) STRICT, WITHOUT ROWID;
INSERT INTO record_revision SELECT * FROM kept;
DROP TABLE kept;
CREATE INDEX record_revision_by_sequence ON record_revision (application_sequence);

-- Attention Item (PRD 8.4 and 8.7). Its question is in the record's bytes. The Owner Action
-- has no foreign key, because no such record exists yet.
CREATE TABLE attention_item (
  id TEXT PRIMARY KEY CHECK (substr(id, 1, 4) = 'atn_'),
  revision INTEGER NOT NULL,
  source TEXT NOT NULL CHECK (source IN ('WORKER_RESULT', 'FACTORY_CHECK', 'OWNER_GATE', 'OBSERVATION')),
  urgency TEXT NOT NULL CHECK (urgency IN ('BLOCKING', 'ACTION_REQUIRED', 'REVIEW_WHEN_CONVENIENT', 'INFORMATIONAL')),
  condition TEXT NOT NULL CHECK (condition <> ''),
  first_raised_at TEXT NOT NULL CHECK (first_raised_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9]*Z'),
  state TEXT NOT NULL CHECK (state IN ('OPEN', 'CLOSED')),
  owner_action_id TEXT CHECK (substr(owner_action_id, 1, 4) = 'oac_' AND length(owner_action_id) = 36 AND substr(owner_action_id, 5) NOT GLOB '*[^0-9a-f]*'),
  owner_action_digest TEXT CHECK (length(owner_action_digest) = 64 AND owner_action_digest NOT GLOB '*[^0-9a-f]*'),
  CHECK ((owner_action_id IS NULL) = (owner_action_digest IS NULL)),
  FOREIGN KEY (id, revision) REFERENCES record_revision (record_id, revision) DEFERRABLE INITIALLY DEFERRED
) STRICT;
CREATE INDEX attention_item_by_state ON attention_item (state, condition);

-- Immutable attempt report; artifact_blob has its message. The writer checks a statement's item.
CREATE TABLE attempt_report (
  id TEXT PRIMARY KEY CHECK (substr(id, 1, 4) = 'rpt_'),
  revision INTEGER NOT NULL,
  report_type TEXT NOT NULL CHECK (report_type IN ('SIZE_STATEMENT', 'BLOCKER')),
  worker_attempt_id TEXT NOT NULL REFERENCES worker_attempt (id) DEFERRABLE INITIALLY DEFERRED,
  work_item_id TEXT REFERENCES work_item (id) DEFERRABLE INITIALLY DEFERRED,
  message_digest TEXT NOT NULL,
  message_size INTEGER NOT NULL,
  CHECK ((report_type = 'SIZE_STATEMENT') = (work_item_id IS NOT NULL)),
  FOREIGN KEY (message_digest, message_size) REFERENCES artifact_blob (digest, size) DEFERRABLE INITIALLY DEFERRED,
  FOREIGN KEY (id, revision) REFERENCES record_revision (record_id, revision) DEFERRABLE INITIALLY DEFERRED
) STRICT;
CREATE INDEX attempt_report_by_attempt ON attempt_report (worker_attempt_id);
CREATE INDEX attempt_report_by_item ON attempt_report (work_item_id);
