-- What Needs you keeps once asks, stalls and errors land in it (03 section 27).
-- Only internal/state/needsyou writes the new kinds of needs_you, the answer
-- columns of run_asks and the two new columns of runs, as 0024 and 0025 say of
-- theirs; 0023 says only internal/state/run writes runs, and this is one more
-- exception beside 0024's and 0025's. No new table.

-- A Needs you item can now be an ask from a run, a run that stalled or a run
-- that ended in error. ask_id names the ask an 'ask' item is about; change_id
-- and run_id (from 0025) name the change and the run. SQLite cannot widen a
-- CHECK in place, so the table is rebuilt as 0025 did: no table references
-- needs_you, so the rebuild is safe in the migration's transaction, and every
-- row keeps its id and all ten of its columns.
CREATE TABLE needs_you_new (
    id         INTEGER PRIMARY KEY,
    person     TEXT NOT NULL,
    kind       TEXT NOT NULL CHECK (kind IN ('appetite', 'breaker', 'abandoned', 'ask', 'stall', 'error')),
    pursuit_id INTEGER REFERENCES pursuits(id),
    text       TEXT NOT NULL,
    created_at TEXT NOT NULL,
    done_at    TEXT,
    change_id  INTEGER REFERENCES changes(id),
    run_id     INTEGER REFERENCES runs(id),
    done_by    TEXT,
    ask_id     INTEGER REFERENCES run_asks(id)
) STRICT;
INSERT INTO needs_you_new (id, person, kind, pursuit_id, text, created_at, done_at, change_id, run_id, done_by)
    SELECT id, person, kind, pursuit_id, text, created_at, done_at, change_id, run_id, done_by FROM needs_you;
DROP TABLE needs_you;
ALTER TABLE needs_you_new RENAME TO needs_you;
CREATE INDEX needs_you_person ON needs_you(person, done_at);
-- Finds the open items of one run, by kind.
CREATE INDEX needs_you_run ON needs_you(run_id, kind, done_at);

-- A person's answer to an ask: the text, who gave it and when. All three are
-- NULL until a person answers.
ALTER TABLE run_asks ADD COLUMN answer TEXT;
ALTER TABLE run_asks ADD COLUMN answered_by TEXT;
ALTER TABLE run_asks ADD COLUMN answered_at TEXT;

-- progress_at is the time of the run's last report, NULL until one is made;
-- a run with no progress for long enough is stalled. reported_state is the
-- state the harness last reported: the run's state returns to it when its last
-- open ask is answered. NULL until a state is reported.
ALTER TABLE runs ADD COLUMN progress_at TEXT;
ALTER TABLE runs ADD COLUMN reported_state TEXT CHECK (reported_state IN ('working', 'blocked', 'done'));
