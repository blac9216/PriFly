-- The one Factory this database belongs to (D4 "Source copy"). store.Create writes the row in
-- the transaction that creates the layout. It is an identity, not a record, and it grants no
-- authority to create a Factory. The generation is not kept here.
CREATE TABLE factory_identity (
  singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
  id TEXT NOT NULL CHECK (substr(id, 1, 4) = 'fac_' AND length(id) = 36 AND substr(id, 5) NOT GLOB '*[^0-9a-f]*')
) STRICT;
