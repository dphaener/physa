-- What the engine last decided about a run's change, kept on the run: verdict
-- is `ready` or `held`; verdict_commit is the commit it was decided for;
-- verdict_reasons is what holds the change, as a JSON list; verdict_at is when
-- it was decided. They are columns, not a table, because a run has one
-- verdict at a time. All four are NULL until a verdict is decided, and only
-- internal/state/gate writes them.
ALTER TABLE runs ADD COLUMN verdict TEXT;
ALTER TABLE runs ADD COLUMN verdict_commit TEXT;
ALTER TABLE runs ADD COLUMN verdict_reasons TEXT;
ALTER TABLE runs ADD COLUMN verdict_at TEXT;
