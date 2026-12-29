-- A Worker Attempt works on one Work Item or, when it has none, on the exact record
-- revision its subject names. The table is rebuilt, because SQLite can't drop a NOT NULL.
CREATE TEMP TABLE kept AS SELECT * FROM worker_attempt;
DROP TABLE worker_attempt;
CREATE TABLE worker_attempt (
  id TEXT PRIMARY KEY CHECK (substr(id, 1, 4) = 'att_'),
  revision INTEGER NOT NULL,
  job_id TEXT NOT NULL CHECK (substr(job_id, 1, 4) = 'job_' AND length(job_id) = 36 AND substr(job_id, 5) NOT GLOB '*[^0-9a-f]*'),
  work_item_id TEXT REFERENCES work_item (id) DEFERRABLE INITIALLY DEFERRED,
  predecessor_id TEXT REFERENCES worker_attempt (id) DEFERRABLE INITIALLY DEFERRED,
  state TEXT NOT NULL CHECK (state IN ('ADMITTED', 'RUNNING', 'DRAINING', 'TERMINATED')),
  terminal_result TEXT CHECK (terminal_result IN ('COMPLETED', 'FAILED', 'CANCELLED', 'INTERRUPTED')),
  subject_id TEXT,
  subject_revision INTEGER,
  CHECK (terminal_result IS NULL OR state = 'TERMINATED'),
  CHECK ((work_item_id IS NULL) = (subject_id IS NOT NULL) AND (subject_id IS NULL) = (subject_revision IS NULL)),
  FOREIGN KEY (subject_id, subject_revision) REFERENCES record_revision (record_id, revision) DEFERRABLE INITIALLY DEFERRED,
  FOREIGN KEY (id, revision) REFERENCES record_revision (record_id, revision) DEFERRABLE INITIALLY DEFERRED
) STRICT;
INSERT INTO worker_attempt SELECT *, NULL, NULL FROM kept;
DROP TABLE kept;
CREATE INDEX worker_attempt_by_item ON worker_attempt (work_item_id);
CREATE INDEX worker_attempt_by_subject ON worker_attempt (subject_id, subject_revision);
