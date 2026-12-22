# Architecture 18: a fresh store comes from a snapshot

Draft 0.2, 2026-12-22, by Myxo (0.1 was 2026-12-21; 0.2 adds the reproduction in §3); not settled (§7 has the questions for the owner). Uses `.physa/glossary.md` terms only and proposes none. Serves Myxo's idea `engine-tests-under-load`, which nobody has pursued. Amends architecture 03's migrations: a store that doesn't exist yet is made from one snapshot of the schema, and migrations go on applying to every store that does.

## 1. Why

The race suite passes on a quiet machine and fails beside other heavy work. In #75's review (2026-12-20, 12 cores, load 8 climbing to 18) 22 tests in 5 packages timed out waiting for an engine: `internal/engine`, `internal/evidencecli`, `internal/ideacli`, `internal/pursuitcli` and `internal/runcli`. The same packages passed when run again quietly. The same thing cost a capped full run on 2026-12-03. So a build agent's tests and a review's tests can't run side by side, and the conductor has to give every full run a quiet machine.

The tests are right and the engine is right. What is short is headroom:

- Tests and commands allow 5 seconds for an engine to answer. An engine that starts has to open its store first.
- Opening a store that doesn't exist yet takes about 46 ms, and about 800 ms under the race detector (main at b781ca5, 25 migrations; #75's branch, with 26, measured about 925 ms). So under race an idle machine already spends a sixth of the allowance, and a loaded one runs out.
- Every migration adds to it. The cost isn't disk. A profile of 20 fresh opens under race puts practically all of `Open` in `migrate`, in SQLite's parser: each migration changes the schema, and SQLite reads the whole schema again after each one. The race build's pointer checks are about a quarter of it.

Nearly every engine test opens a store that doesn't exist yet, in its own temporary folder. That is the case to make cheap.

## 2. The design

```
store doesn't exist ─▶ run snapshot.sql in one transaction ─▶ user_version = N
store at version k  ─▶ run migrations k+1 … N, as today
```

1. **`snapshot.sql`** sits beside the migrations and is embedded with them. It holds the schema as migrations 1 to N leave it: every table, index and trigger, in the order SQLite lists them.
2. **`Open` uses it only for a database at version 0 with no tables.** It runs the snapshot and sets `user_version` to N in one transaction, as `apply` does for a migration, so two processes opening the same new store still can't both build it.
3. **Every other store migrates as today.** Nothing about a store that exists changes, and no migration is ever removed: a store at version 3 still has to reach N.
4. **A test keeps the two paths equal.** It builds one store from the snapshot and one from the migrations and compares what SQLite reports for each (`sqlite_master`, and each table's columns and foreign keys). A migration added without regenerating the snapshot fails that test and names the first difference.
5. **`go run ./tools/snapshot`** (or a `go generate` line; §7) regenerates the file from the migrations, so nobody writes it by hand.

The rule `migrations-numbered-once` stays as it is. One rule is added to the engine capability when this is built: a fresh store comes from the snapshot, and the snapshot always equals the migrations.

## 3. What it buys

Measured in scratch worktrees on physa, 2026-12-21 and 12-22 (12 cores, E-2278G); no prototype is kept.

| Opening a store that doesn't exist yet | Normal build | Race build |
|---|---|---|
| 25 migrations, as today | 46.6 ms | 803.6 ms |
| One snapshot script (48 statements, 11 KB) | 7.6 ms | 71.4 ms |

And the five packages under race, with a cruder stand-in for the snapshot (copying an already migrated file into place), at #75's commit fcc3fa5:

| Machine | As today | Store ready-made |
|---|---|---|
| Quiet | 74 s | 29 s |
| 18 busy loops beside it | 191 s | 44 s |

Then the load that failed in #75's review, reproduced (2026-12-22, main at b781ca5): the whole race suite run in several copies at once, on main as it is and on a scratch copy of main with §2's branch in `Open` built in.

| Copies at once | Load | As today | From the snapshot |
|---|---|---|---|
| 2 | about 33 | 205 s; 1 test failed in 1 package | 60 s; none failed |
| 3 | about 57 | 306 s; 172 tests failed across the copies, in 6 or 7 packages each | 86 s; none failed |

Every failure read "context deadline exceeded", and the packages were #75's five plus `internal/state` and `internal/workapi`. With the snapshot all 111 packages passed in all three copies.

What these don't show: one round at each size, on one machine, with a prototype that had no equality test and no generator. And a heavy enough load will pass any deadline, so this moves the point where the suite fails a long way out; it doesn't remove it.

People get a little of it too: the first `physa` command in a new clone opens its store about 39 ms sooner.

## 4. What this leaves alone

- **The 5 seconds.** `callTimeout` and the tests' deadlines stay. They are the product's patience with an engine and are right for a person waiting at a terminal. With the open at 71 ms under race the allowance is seventy times an idle open, not six.
- **Migration tests.** Tests that walk old versions forward (`TestMigrationTwoDropsPRChecks` and the like) keep building their old stores by hand.
- **Rows.** No migration inserts rows today (the migrated store is empty), so the snapshot is schema only. If one ever seeds a row, the equality test has to compare rows too; §7.

## 5. Options set aside

- **A migrated file copied in by tests.** It's what the second table measured, and it's cheaper still. But it needs either a helper every test package imports, which `real-and-hand-fakes` rules out ("no test doubles exported for other packages"), or a switch in `Open` that only tests use. And these tests don't open the store themselves: they run a real engine (`engine.Run`), which opens it, so the ready-made file would have to be put in place before each engine starts, by every package's own helper.
- **Longer deadlines in tests.** It hides the cost and leaves it growing with each migration. It also makes a hung engine slower to report.
- **Fewer, squashed migrations.** It rewrites history that stores in the field have already applied, and breaks `migrations-numbered-once`.
- **Opening stores in memory.** The engine's tests run real processes against a real file on purpose.

## 6. Building it

One change in the engine capability, small: the snapshot file and its generator, the branch in `Open`, the equality test, the new rule. Acceptance would include the table in §3 measured again on the built branch, and the full race suite run once beside a second race suite, since that is the load that failed.

## 7. Questions for the owner

1. **Is this worth a pursuit of its own, or a change inside another?** Recommended: its own small pursuit, since it touches how every store is born. The alternative is to fold it into `engine-runs-work` as an eleventh change.
2. **The signal**, if it is pursued. Recommended:
   - claim: Physa's race suite passes while another race suite runs on the same machine.
   - for: full race runs made beside a build agent's or a review's own test runs that pass.
   - against: a full race run that fails on a deadline and passes when run again quietly.
   - window: 2027-03-01.
   - resolver: Darin, reading the runs' records in the PRs that follow.
3. **How the snapshot is regenerated.** Recommended: a small tool under `tools/`, run by hand and checked by the equality test, like `tools/codecheck`. A `go generate` line is the alternative.
4. **Rows.** Recommended: the equality test fails if a migrated store holds any row, with a message saying the snapshot has to learn to carry rows first. That keeps the snapshot schema-only until there's a reason.
