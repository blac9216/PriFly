-- The full restores of a published position that matched its recorded digest. The first commit after one stores it.
-- held_since is when saving was held, if the audit was late: the hold ended with it. It may be later
-- than finished_at, if the clock was put back meanwhile: refusing that would refuse every commit that brings the audit.
CREATE TABLE publication_audit (
  finished_at TEXT PRIMARY KEY CHECK (finished_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9]*Z'),
  position INTEGER NOT NULL CHECK (position >= 1),
  image_digest TEXT NOT NULL CHECK (length(image_digest) = 64 AND image_digest NOT GLOB '*[^0-9a-f]*'),
  held_since TEXT CHECK (held_since GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9]*Z'),
  application_sequence INTEGER NOT NULL REFERENCES application_transaction (sequence) DEFERRABLE INITIALLY DEFERRED
) STRICT;
