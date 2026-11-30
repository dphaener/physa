-- The areas a walk has finished whole, one row per area, kept while the walk
-- is not yet complete. A new gather, new areas or a finished walk clear them.
CREATE TABLE init_walk_area (
    area TEXT PRIMARY KEY,
    areas_at TEXT NOT NULL,
    at TEXT NOT NULL,
    model TEXT NOT NULL,
    input INTEGER NOT NULL,
    cached_input INTEGER NOT NULL,
    output INTEGER NOT NULL,
    body TEXT NOT NULL
) STRICT;
