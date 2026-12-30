-- The proof of each publication, stored by the first commit after it. No commit can hold its own. body is the
-- receipt's JSON, as the coordination record had it.
CREATE TABLE publication_receipt (
  update_id TEXT PRIMARY KEY CHECK (update_id GLOB 'upd_*' AND length(update_id) = 36 AND substr(update_id, 5) NOT GLOB '*[^0-9a-f]*'),
  generation INTEGER NOT NULL CHECK (generation >= 1),
  published_sequence INTEGER NOT NULL CHECK (published_sequence >= 1),
  body TEXT NOT NULL CHECK (json_type(body) = 'object'),
  application_sequence INTEGER NOT NULL REFERENCES application_transaction (sequence) DEFERRABLE INITIALLY DEFERRED
) STRICT;
