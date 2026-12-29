-- Storage grants: what one adapter may send to the storage, and what counts against its limit.
-- record_revision is rebuilt with one more kind, as 20261229160000000000 explains.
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
    WHEN 'atn' THEN 'attention_item' WHEN 'rpt' THEN 'attempt_report' WHEN 'stg' THEN 'storage_grant'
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

-- A grant counts with all its bytes until it is retired. Then it counts with what it was charged, or
-- an inventory of the storage counts for it and for every grant that was retired before.
CREATE TABLE storage_grant (
  id TEXT PRIMARY KEY CHECK (substr(id, 1, 4) = 'stg_'),
  revision INTEGER NOT NULL CHECK (revision IN (1, 2) AND (revision = 2) = (retired_by IS NOT NULL)),
  bytes INTEGER NOT NULL CHECK (bytes >= 0),
  retired_by TEXT CHECK (retired_by IN ('FINAL_SUM', 'INVENTORY')),
  retired_bytes INTEGER CHECK (retired_bytes >= 0 AND (retired_by = 'INVENTORY' OR retired_bytes <= bytes)),
  CHECK ((retired_by IS NULL) = (retired_bytes IS NULL)),
  FOREIGN KEY (id, revision) REFERENCES record_revision (record_id, revision) DEFERRABLE INITIALLY DEFERRED
) STRICT;
