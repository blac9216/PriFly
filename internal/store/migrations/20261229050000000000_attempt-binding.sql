-- The binding of one Worker Attempt's secret, and its one accepted final result. record_revision
-- names every kind, and SQLite can't change a CHECK, so it is rebuilt with the same rows.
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
    WHEN 'atb' THEN 'attempt_binding'
    END AND substr(record_id, length(record_id) - 32, 1) = '_'),
  content TEXT NOT NULL,
  application_sequence INTEGER NOT NULL REFERENCES application_transaction (sequence) DEFERRABLE INITIALLY DEFERRED,
  PRIMARY KEY (record_id, revision),
  UNIQUE (record_id, revision, application_sequence),
  FOREIGN KEY (content, kind) REFERENCES record_content (digest, kind) DEFERRABLE INITIALLY DEFERRED,
  CHECK (revision = 1 OR kind NOT IN ('delivery_baseline', 'review_result', 'verification_evidence', 'ledger_event'))
) STRICT, WITHOUT ROWID;
INSERT INTO record_revision SELECT * FROM kept;
DROP TABLE kept;
CREATE INDEX record_revision_by_sequence ON record_revision (application_sequence);

-- Revision 1 is the binding, and revision 2 adds the result. The bound values are in the
-- record's bytes, and store.Write refuses a second revision that changes one.
CREATE TABLE attempt_binding (
  id TEXT PRIMARY KEY CHECK (substr(id, 1, 4) = 'atb_'),
  revision INTEGER NOT NULL CHECK (revision IN (1, 2)),
  worker_attempt_id TEXT NOT NULL UNIQUE REFERENCES worker_attempt (id) DEFERRABLE INITIALLY DEFERRED,
  result_command_id TEXT REFERENCES command_result (id) DEFERRABLE INITIALLY DEFERRED,
  result_digest TEXT,
  result_size INTEGER,
  CHECK ((revision = 2) = (result_command_id IS NOT NULL) AND (revision = 2) = (result_digest IS NOT NULL) AND (revision = 2) = (result_size IS NOT NULL)),
  FOREIGN KEY (result_digest, result_size) REFERENCES artifact_blob (digest, size) DEFERRABLE INITIALLY DEFERRED,
  FOREIGN KEY (id, revision) REFERENCES record_revision (record_id, revision) DEFERRABLE INITIALLY DEFERRED
) STRICT;
