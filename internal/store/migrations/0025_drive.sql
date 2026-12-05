-- What the engine's loop keeps (03 section 26). A pursuit is driven when
-- driven_at is not NULL: driven_by says who turned the loop on, and
-- drive_forge_failures and drive_forge_next_at are the forge's backoff, the
-- count of failed or rate-limited asks in a row and the time the loop may ask
-- again. A run's pr_state is what the forge last said of its PR, open, merged
-- or closed (closed without merging), and pr_seen_at is when; both are NULL
-- until the forge has said. A change's again_at is when a person last said to
-- run it again, and again_run is the number of its newest run at that moment
-- (0 when it had none), so only a run after that answer counts as new. Only
-- internal/state/drive writes these columns, runs.pr_state and
-- runs.pr_seen_at included: 0023 says only internal/state/run writes runs,
-- and 0024 already made one exception.
ALTER TABLE pursuits ADD COLUMN driven_by TEXT;
ALTER TABLE pursuits ADD COLUMN driven_at TEXT;
ALTER TABLE pursuits ADD COLUMN drive_forge_failures INTEGER NOT NULL DEFAULT 0;
ALTER TABLE pursuits ADD COLUMN drive_forge_next_at TEXT;

ALTER TABLE runs ADD COLUMN pr_state TEXT CHECK (pr_state IN ('open', 'merged', 'closed'));
ALTER TABLE runs ADD COLUMN pr_seen_at TEXT;

ALTER TABLE changes ADD COLUMN again_at TEXT;
ALTER TABLE changes ADD COLUMN again_run INTEGER;

-- A Needs you item can now say a change was abandoned: its PR was closed
-- without merging. change_id and run_id name the change and the run it came
-- from, and done_by who answered. SQLite cannot widen a CHECK in place, so the
-- table is rebuilt; no table references needs_you, so the rebuild is safe in
-- the migration's transaction, and every row keeps its id.
CREATE TABLE needs_you_new (
    id         INTEGER PRIMARY KEY,
    person     TEXT NOT NULL,
    kind       TEXT NOT NULL CHECK (kind IN ('appetite', 'breaker', 'abandoned')),
    pursuit_id INTEGER REFERENCES pursuits(id),
    text       TEXT NOT NULL,
    created_at TEXT NOT NULL,
    done_at    TEXT,
    change_id  INTEGER REFERENCES changes(id),
    run_id     INTEGER REFERENCES runs(id),
    done_by    TEXT
) STRICT;
INSERT INTO needs_you_new (id, person, kind, pursuit_id, text, created_at, done_at)
    SELECT id, person, kind, pursuit_id, text, created_at, done_at FROM needs_you;
DROP TABLE needs_you;
ALTER TABLE needs_you_new RENAME TO needs_you;
CREATE INDEX needs_you_person ON needs_you(person, done_at);
