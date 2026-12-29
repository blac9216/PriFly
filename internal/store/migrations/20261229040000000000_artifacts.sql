-- Artifacts in external storage that were read back from there, byte for byte, before a record
-- needed them (D3 C3 step 1). One place holds one artifact for ever.
CREATE TABLE artifact (
  location TEXT PRIMARY KEY CHECK (location <> ''),
  digest TEXT NOT NULL CHECK (length(digest) = 64 AND digest NOT GLOB '*[^0-9a-f]*'),
  size INTEGER NOT NULL CHECK (size >= 0),
  application_sequence INTEGER NOT NULL REFERENCES application_transaction (sequence) DEFERRABLE INITIALLY DEFERRED
) STRICT;

-- Which record revision needs which artifact. store.Write never changes or deletes a row of either
-- table, and an artifact with a pin cannot be deleted.
CREATE TABLE artifact_pin (
  record_id TEXT,
  revision INTEGER,
  location TEXT REFERENCES artifact (location) DEFERRABLE INITIALLY DEFERRED,
  PRIMARY KEY (record_id, revision, location),
  FOREIGN KEY (record_id, revision) REFERENCES record_revision (record_id, revision) DEFERRABLE INITIALLY DEFERRED
) STRICT, WITHOUT ROWID;
CREATE INDEX artifact_pin_by_location ON artifact_pin (location);
