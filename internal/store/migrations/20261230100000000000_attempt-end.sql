-- Two more steps of a launch: its container is proved removed, and its Linux user is free again.
-- SQLite can't change a CHECK, so the table is rebuilt with the same rows.
CREATE TEMP TABLE kept AS SELECT * FROM attempt_launch;
DROP TABLE attempt_launch;
CREATE TABLE attempt_launch (
  id TEXT PRIMARY KEY CHECK (substr(id, 1, 4) = 'lch_'),
  revision INTEGER NOT NULL CHECK ((revision = 1) = (step = 'CLAIMED')),
  worker_attempt_id TEXT NOT NULL UNIQUE REFERENCES worker_attempt (id) DEFERRABLE INITIALLY DEFERRED,
  step TEXT NOT NULL CHECK (step IN ('CLAIMED', 'CREATE_ARMED', 'CREATE_OBSERVED', 'START_ARMED', 'LAUNCH_UNKNOWN', 'SEEN_RUNNING', 'PANE_KNOWN', 'PANE_LOST', 'ENDED', 'RETIRED', 'RELEASED')),
  user INTEGER NOT NULL CHECK (user >= 1),
  container TEXT UNIQUE CHECK (step IN ('RETIRED', 'RELEASED') OR (container IS NULL) = (step IN ('CLAIMED', 'CREATE_ARMED'))),
  FOREIGN KEY (id, revision) REFERENCES record_revision (record_id, revision) DEFERRABLE INITIALLY DEFERRED
) STRICT;
INSERT INTO attempt_launch SELECT * FROM kept;
DROP TABLE kept;
-- An attempt holds its Linux user from its claim on, until that is released.
CREATE UNIQUE INDEX attempt_launch_user ON attempt_launch (user) WHERE step <> 'RELEASED';
