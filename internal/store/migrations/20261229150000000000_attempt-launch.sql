-- The launch of one Worker Attempt, whose revisions are its steps. record_revision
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
    WHEN 'atb' THEN 'attempt_binding' WHEN 'lch' THEN 'attempt_launch'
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

-- store.Write refuses a step out of order, and one that changes what an earlier step said.
CREATE TABLE attempt_launch (
  id TEXT PRIMARY KEY CHECK (substr(id, 1, 4) = 'lch_'),
  revision INTEGER NOT NULL CHECK ((revision = 1) = (step = 'CLAIMED')),
  worker_attempt_id TEXT NOT NULL UNIQUE REFERENCES worker_attempt (id) DEFERRABLE INITIALLY DEFERRED,
  step TEXT NOT NULL CHECK (step IN ('CLAIMED', 'CREATE_ARMED', 'CREATE_OBSERVED', 'START_ARMED', 'LAUNCH_UNKNOWN', 'SEEN_RUNNING', 'PANE_KNOWN', 'PANE_LOST', 'ENDED')),
  user INTEGER NOT NULL CHECK (user >= 1),
  container TEXT UNIQUE CHECK ((container IS NULL) = (step IN ('CLAIMED', 'CREATE_ARMED'))),
  FOREIGN KEY (id, revision) REFERENCES record_revision (record_id, revision) DEFERRABLE INITIALLY DEFERRED
) STRICT;
-- An attempt holds its Linux user from its claim on, also after it ended.
CREATE UNIQUE INDEX attempt_launch_user ON attempt_launch (user);
