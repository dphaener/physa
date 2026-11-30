-- A run of the team's harness for one change, and what the harness reports
-- while it works: an outcome per acceptance item with its commit, who vouched
-- for it and its verdict, the asks it makes, the calls it takes and the
-- findings it states. These tables are written only by the engine
-- (internal/state/run, 03 section 5.1) and never enter the map. A run's state
-- carries no CHECK, because the command checks it and a later state can then
-- arrive without rebuilding the table. A run is over when ended_at is set,
-- whatever its state: a result or an error sets it. end_reason is an error's
-- reason, apart from stderr_tail. plan_revision is the n of the plan revision
-- the run was created from, which an outcome's item counts in. Whether an
-- outcome is stale is not stored: it is worked out on read, from the run's
-- latest result commit.
CREATE TABLE runs (
    id            INTEGER PRIMARY KEY,
    pursuit_id    INTEGER NOT NULL REFERENCES pursuits(id),
    change_id     INTEGER NOT NULL REFERENCES changes(id),
    plan_revision INTEGER NOT NULL CHECK (plan_revision > 0),
    level         INTEGER NOT NULL CHECK (level BETWEEN 0 AND 3),
    state         TEXT NOT NULL,
    branch        TEXT,
    commit_sha    TEXT,
    pr            TEXT,
    end_reason    TEXT,
    stderr_tail   TEXT,
    started_at    TEXT NOT NULL,
    ended_at      TEXT
) STRICT;
CREATE INDEX runs_change ON runs(change_id, ended_at);

CREATE TABLE run_outcomes (
    id         INTEGER PRIMARY KEY,
    run_id     INTEGER NOT NULL REFERENCES runs(id),
    item       INTEGER NOT NULL CHECK (item > 0),
    verdict    TEXT NOT NULL CHECK (verdict IN ('passed', 'failed', 'judged')),
    commit_sha TEXT NOT NULL,
    vouched_by TEXT NOT NULL CHECK (vouched_by <> ''),
    at         TEXT NOT NULL
) STRICT;
CREATE INDEX run_outcomes_run ON run_outcomes(run_id, item);

CREATE TABLE run_asks (
    id       INTEGER PRIMARY KEY,
    run_id   INTEGER NOT NULL REFERENCES runs(id),
    question TEXT NOT NULL,
    at       TEXT NOT NULL
) STRICT;
CREATE INDEX run_asks_run ON run_asks(run_id);

CREATE TABLE run_calls (
    id     INTEGER PRIMARY KEY,
    run_id INTEGER NOT NULL REFERENCES runs(id),
    choice TEXT NOT NULL,
    reason TEXT NOT NULL,
    at     TEXT NOT NULL
) STRICT;
CREATE INDEX run_calls_run ON run_calls(run_id);

CREATE TABLE run_findings (
    id         INTEGER PRIMARY KEY,
    run_id     INTEGER NOT NULL REFERENCES runs(id),
    check_name TEXT NOT NULL,
    level      TEXT NOT NULL,
    text       TEXT NOT NULL,
    said_by    TEXT NOT NULL CHECK (said_by = 'harness'),
    at         TEXT NOT NULL
) STRICT;
CREATE INDEX run_findings_run ON run_findings(run_id);
