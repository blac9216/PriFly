-- What a reviewed plan is: its packages, releases and design baselines. record_revision is made again with the new kinds, as 20261229210000000000 does.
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
    WHEN 'plr' THEN 'planning_record' WHEN 'pol' THEN 'policy'
    WHEN 'pkg' THEN 'review_package' WHEN 'phr' THEN 'phase_release' WHEN 'dsb' THEN 'design_baseline'
    END AND substr(record_id, length(record_id) - 32, 1) = '_'),
  content TEXT NOT NULL,
  application_sequence INTEGER NOT NULL REFERENCES application_transaction (sequence) DEFERRABLE INITIALLY DEFERRED,
  PRIMARY KEY (record_id, revision),
  UNIQUE (record_id, revision, application_sequence),
  FOREIGN KEY (content, kind) REFERENCES record_content (digest, kind) DEFERRABLE INITIALLY DEFERRED,
  CHECK (revision = 1 OR kind NOT IN ('delivery_baseline', 'review_result', 'verification_evidence', 'ledger_event', 'attempt_report', 'phase_release', 'design_baseline'))
) STRICT, WITHOUT ROWID;
INSERT INTO record_revision SELECT * FROM kept;
DROP TABLE kept;
CREATE INDEX record_revision_by_sequence ON record_revision (application_sequence);

CREATE TABLE review_package (
  id TEXT PRIMARY KEY CHECK (substr(id, 1, 4) = 'pkg_'),
  revision INTEGER NOT NULL,
  project_id TEXT NOT NULL REFERENCES project (id) DEFERRABLE INITIALLY DEFERRED,
  FOREIGN KEY (id, revision) REFERENCES record_revision (record_id, revision) DEFERRABLE INITIALLY DEFERRED
) STRICT;

CREATE TABLE phase_release (
  id TEXT PRIMARY KEY CHECK (substr(id, 1, 4) = 'phr_'),
  revision INTEGER NOT NULL,
  project_id TEXT NOT NULL REFERENCES project (id) DEFERRABLE INITIALLY DEFERRED,
  FOREIGN KEY (id, revision) REFERENCES record_revision (record_id, revision) DEFERRABLE INITIALLY DEFERRED
) STRICT;

CREATE TABLE design_baseline (
  id TEXT PRIMARY KEY CHECK (substr(id, 1, 4) = 'dsb_'),
  revision INTEGER NOT NULL,
  project_id TEXT NOT NULL REFERENCES project (id) DEFERRABLE INITIALLY DEFERRED,
  FOREIGN KEY (id, revision) REFERENCES record_revision (record_id, revision) DEFERRABLE INITIALLY DEFERRED
) STRICT;
