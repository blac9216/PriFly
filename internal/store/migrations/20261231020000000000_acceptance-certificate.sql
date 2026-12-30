-- What became of a review: a certificate for one candidate, or what the review lacks. record_revision is made again with the new kinds, as 20261231010000000000 does.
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
    WHEN 'cst' THEN 'constraint' WHEN 'vpl' THEN 'verification_plan' WHEN 'ien' THEN 'implementation_envelope' WHEN 'xen' THEN 'execution_envelope'
    WHEN 'pob' THEN 'provider_obligation' WHEN 'vrn' THEN 'validation_run' WHEN 'wct' THEN 'worker_container' WHEN 'cnd' THEN 'candidate'
    WHEN 'crt' THEN 'acceptance_certificate' WHEN 'irv' THEN 'incomplete_review'
    END AND substr(record_id, length(record_id) - 32, 1) = '_'),
  content TEXT NOT NULL,
  application_sequence INTEGER NOT NULL REFERENCES application_transaction (sequence) DEFERRABLE INITIALLY DEFERRED,
  PRIMARY KEY (record_id, revision),
  UNIQUE (record_id, revision, application_sequence),
  FOREIGN KEY (content, kind) REFERENCES record_content (digest, kind) DEFERRABLE INITIALLY DEFERRED,
  CHECK (revision = 1 OR kind NOT IN ('delivery_baseline', 'review_result', 'verification_evidence', 'ledger_event', 'attempt_report', 'phase_release', 'design_baseline', 'candidate', 'acceptance_certificate', 'incomplete_review'))
) STRICT, WITHOUT ROWID;
INSERT INTO record_revision SELECT * FROM kept;
DROP TABLE kept;
CREATE INDEX record_revision_by_sequence ON record_revision (application_sequence);

CREATE TABLE acceptance_certificate (
  id TEXT PRIMARY KEY CHECK (substr(id, 1, 4) = 'crt_'),
  revision INTEGER NOT NULL,
  work_item_id TEXT NOT NULL REFERENCES work_item (id) DEFERRABLE INITIALLY DEFERRED,
  candidate_id TEXT NOT NULL REFERENCES candidate (id) DEFERRABLE INITIALLY DEFERRED,
  review_result_id TEXT NOT NULL UNIQUE REFERENCES review_result (id) DEFERRABLE INITIALLY DEFERRED,
  FOREIGN KEY (id, revision) REFERENCES record_revision (record_id, revision) DEFERRABLE INITIALLY DEFERRED
) STRICT;
CREATE INDEX acceptance_certificate_by_item ON acceptance_certificate (work_item_id);

CREATE TABLE incomplete_review (
  id TEXT PRIMARY KEY CHECK (substr(id, 1, 4) = 'irv_'),
  revision INTEGER NOT NULL,
  work_item_id TEXT NOT NULL REFERENCES work_item (id) DEFERRABLE INITIALLY DEFERRED,
  worker_attempt_id TEXT NOT NULL UNIQUE REFERENCES worker_attempt (id) DEFERRABLE INITIALLY DEFERRED,
  FOREIGN KEY (id, revision) REFERENCES record_revision (record_id, revision) DEFERRABLE INITIALLY DEFERRED
) STRICT;
