# Architecture 03: the engine and its local store

Draft 0.8, 2026-11-22. Uses `.physa/glossary.md` terms only. Builds on 01, 02, 07 and 08; §16 records the step 5 round and §17 what step 5D built. Items marked (Q) are open questions for the owner.

> **Reset, 2026-11-23** (vision §5, decision `core-and-line`): bets are now **pursuits**, which need only a signal (claim, direction, window, resolver) and take an optional appetite; pitches and shaping are gone. Where this design says bet, pitch or shaping, it records what was built or settled before the reset.

The engine is where Rhiza failed: "no orchestrator" was its goal six times and never happened, the owner wrote watch, stall and cleanup scripts around it, and its orchestration became a 55,000-line package with about 85% of all fixes. This design starts from those failures.

## 1. Constraints

- **Dumb but durable** (the owner, about Rhiza). The engine enforces and records. It never judges.
- **Work keeps moving without a person or an orchestrating agent**, and that claim is counted, not hoped (`count-interventions`).
- **One owner for run state**: one store, one writer, one state machine per kind of thing.
- **Reading never replays history** (`no-replay`).
- **Run records never enter the map** (`no-run-records`). They expire.
- **Agents run on the customer's side** with their own keys (`agents-customer-side`).
- **Portable**: Linux and macOS, no systemd or other service manager required.
- **Nothing uncommitted on main**: every run works on its own branch (the owner, about Rhiza).
- **The core imports nothing above it**; views and harnesses use the same public interface.

## 2. Rhiza's failures, and what answers each

| Rhiza failure | Answer here |
|---|---|
| `watch.sh` scraping panes for usage-limit and permission prompts | Adapters report a session blocked on a prompt as a structured event (§7.3) |
| `runwatch.sh` finding a child idle for 64 hours | Stall detection in the engine (§7.2) |
| `closer.sh` sending `/exit` 127 times | The engine ends sessions itself when the role says done (§7.1) |
| Machine rules pasted into every brief after the out-of-memory crash | Machine limits enforced by the engine on every session it starts (§7.4) |
| tmp sweeps, leftover folders, 15 GB of dead worktree indexes | Each run owns one directory the engine removes at its end (§6) |
| `maxRuns` sized by eye | Slots computed from the machine, adjustable (§7.4) |
| A 51-event journal plus about 10 loose JSON files plus three lock copies | One SQLite store, one writer, state tables (§4) |
| `clean_streak: 0`, measured only at the end | Interventions counted from the first run (§8) |
| A 9-hour stall because a fixer never said done | Done needs a record, and stalls go to Needs you (§7.1, §7.2) |

## 3. Processes

- **One engine per machine** (Q1). It serves every repo registered on that machine, and is the only process that writes engine state.
- **The CLI talks to it** over a local socket. If the engine is not running, the CLI starts it. It stays up while any work is pending (runs, asks, intents, timers) and exits after 30 minutes with nothing pending (§16).
- **Foreground mode** for CI and one-off use: `physa run start --foreground` runs the engine in the current process for a single piece of work and exits.
- **Views** (the CLI, the Rex plugin, the single-user phone web) read and act only through the engine's API. The engine serves the phone web itself.
- **Watching a live session** is part of the API, not of any one view (§7.5): the CLI, the Rex plugin and the phone web can all follow a session as it works.
- **Harnesses and agents** are child processes the engine starts. They talk back through the same API.

```
 CLI   Rex plugin   phone web            agents (customer's own)
   \       |        /                         ▲   │ done, records,
    \      |       /   one API                 │   │ asks
     ▼     ▼      ▼                            │   ▼
   ┌──────────────────────────────┐  spawns  ┌───────────┐
   │ engine (one per machine)     │─────────▶│ harness    │
   │  one writer · intents · timers│◀─────────│ sessions  │
   └──────────────┬───────────────┘          └───────────┘
                  │ one transaction per change
                  ▼
   .git/physa/physa.db   (one per repo)       ~/.config/physa/  (machine)
```

## 4. The store

### 4.1 Where

- **One SQLite database per repo** at `.git/physa/physa.db` (Q2). It lives in git's common directory, so every worktree of the repo shares it, and it never enters the working tree or a commit.
- **The driver is `modernc.org/sqlite`**, pure Go with no cgo, so the core ships as a single binary (decided by Claude as arbiter, 2026-11-20).
- **Machine settings** (registered repos, slots, limits, adapters and their keys' locations) live in `~/.config/physa/`.

### 4.2 Shape

- **State tables are the truth** (Q3): the current state of every idea, pitch, bet, change, run and session, read directly.
- **Every state change appends an event in the same transaction.** Events are an audit trail and the input to strength. They are never replayed to answer a read.
- **Retention**: agent output and logs expire after 30 days; events after 90 days; the aggregates strength needs are kept, small.
- **Schema changes** are numbered migrations applied by the engine at start. The numbers run 1, 2, 3 with none shared and none missing, and the store refuses to open otherwise, because a second file with a number already applied would be skipped silently.

### 4.3 What it holds

| Kind | Holds | Never |
|---|---|---|
| Work | ideas, spikes, pitches, bets, changes, their appetites | in the map |
| Runs | runs, and what a harness reports on them: outcomes, asks, calls and findings (built, §23); sessions, rounds and notes are still to come | in the map |
| People | asks (§9), sign-offs, answers, interventions | in the map |
| Measures | slice records, facts read from version control and the forge (07), signal and flag results, rollbacks | in the map |
| Derived | strength per idea and capability | stored as truth; recomputed from measures |

## 5. How the engine changes state

### 5.1 One writer, one loop

Every change to state, whatever its source (a CLI command, a session's record, a finished process, a timer, a forge update), becomes a command handled one at a time in a single transaction. No two code paths write the same table.

The engine is the only writer of work and run state: ideas, pitches, bets, plans, runs, sessions, asks, intents and their events. The map commands keep writing their own records (slice records, learning's and init's state) directly, in short transactions, so `physa map` never needs the engine running (§16).

### 5.2 Side effects are durable intents (Q4)

Anything that touches the outside world (start a session, push a branch, open a PR, merge, turn a flag off) is first written as an **intent** in the same transaction as the state change that requires it. Workers carry intents out and record the result. After a crash or a restart, unfinished intents are retried. Every intent is safe to repeat.

This is what "durable" means: the engine can be killed at any moment and picks up exactly where it was, with nothing to fix by hand.

### 5.3 Inputs

| Input | How it arrives |
|---|---|
| People | CLI, Rex plugin, phone web, through the API |
| Sessions | API calls from the harness and agents (records, asks, done), and the process ending |
| Time | timers held in the store: stall checks, retries |
| The forge | polled through the forge adapter (GitHub first, through `gh`) with backoff in the open-source core (Q5); webhooks in the hosted layer |

## 6. Workspaces

- **Every run works in its own worktree and branch** (Q6) under `.git/physa/work/<run>/`, never in the person's checkout and never on main.
- **Read-only checkouts** for roles that must not see or touch the author's work in progress (verifiers, checks) are made by the engine at a given commit, in the same run directory.
- **Each run's directory holds everything it creates**: worktrees, temporary files, agent scratch. The engine points the agent's temporary directory at it.
- **At the run's end the directory is removed**, after its outcome is recorded. No sweepers.

## 7. Supervision

### 7.1 Sessions end on purpose

- A session ends when its role says done, and **done needs a record**: the engine refuses it until the role's required record exists (the harness declares which, as in the harness spec).
- After done, the engine ends the process itself. Nobody sends `/exit`.
- A process that exits without saying done is recorded as **lost**, and the run goes to its harness's route for that case.

A note, with no design: because session ids are assigned at launch (04 §10), the engine can resume a session (`--resume`) after a crash, a usage limit or an answered ask, or fork it (`--fork-session`) for a fix round. The owner: "this will also give us resumable sessions." Resuming needs the machine that has the log. The engine designs it in step 5.

### 7.2 Stalls

- A session that makes no progress (no output, no record, no tool activity reported by its adapter) for a set time is **stalled**. Default: 15 minutes (Q8). (2026-12-20: §27 builds a default of 30 minutes, set by plan revision 5 of `engine-runs-work`, for the owner to check.)
- A stalled session goes to **Needs you** by default. A team can make the engine restart it once first, by policy.
- Stalls are counted per harness role, so a role that stalls often shows up in the numbers.

### 7.3 Prompts an agent is stuck on

- Sessions run headless by default (Q7), so agents don't sit on interactive dialogs.
- When an agent still waits on something (a usage limit, a permission it lacks), its adapter reports it as a structured event: **blocked**, with what it waits for.
- A usage limit becomes a **hold**: the engine pauses starting new sessions until the limit resets, and shows it.
- Anything else blocked goes to Needs you.

### 7.4 Machine limits

- **Slots**: how many sessions run at once on the machine. The default comes from its cores and memory; people can change it (Q9).
- **Per-session limits**: memory, processes and a command time budget, applied by the engine to every session it starts, using what the operating system offers portably (process groups, resource limits). Nothing is pasted into a brief.
- **Holds**: when the machine is under pressure (load, memory, disk), the engine waits to start new sessions, and the hold is recorded and visible.
- **Disk**: each run's directory is the only place its files go, and it is removed at the end.

### 7.5 Watching a live session

- Headless does not mean invisible. The engine keeps each running session's output as a stream (kept with the run, expiring with its logs) and offers it through the API.
- Any view can follow it: `physa watch <run>` in a terminal, a Rex pane through the Rex plugin, or the phone web.
- Watching is read-only. Typing into a session by hand is an intervention (§8) and goes through the API so it is counted.

## 8. Counting "needed a person"

An **intervention** is anything a person does to keep work moving that the engine did not ask for (Q10):

- restarting, resuming or abandoning a run or session by hand;
- committing by hand on a run's branch (a commit without an agent's trailers);
- changing a run's state, limits or brief while it runs;
- answering something the engine did not route to them;
- typing into a running session.

What the engine asks for (sign-offs, bets, asks routed to Needs you) are not interventions: they are the design.

Every run records its interventions. The engine reports runs finished with none, and the current streak, from the first run.

## 8a. Rework

Rework is what a change spends after its first build to fix findings. Recording it lets a team tune its harness and spend fewer tokens after builds (R1–R5).

- **Every commit and every token is credited to the session that produced it**, and each session to a role the harness declares as build, check or fix (R1). This holds for any harness: the engine starts every session in its own worktree and sees the commit before and after it, so it does not depend on agents' trailers.
- **Harnesses can report findings through the API** in one shape: the check, severity, the change, what is wrong, and later which fix addressed it or that a critic dropped it (R2). Optional: a harness that reports none still gets everything in the first point.
- **Per change, the engine records rework** (R3): review rounds, fix tokens against build tokens, findings per check, findings dropped. A check whose findings are often dropped is noise; one whose findings always lead to a fix earns its tokens.
- **Findings that recur become proposed rules** (R4). When the same kind of finding recurs on a capability, the learning step proposes a rule on the next `physa/learn` PR, so builders get it in their slice instead of paying for it in review.
- **Agents only** (R5). Physa never tracks how people review.

## 9. Asks

An **ask** is what an agent needs from a person during a run: an answer, a choice, a permission. It is not a map **question**: an ask is short-lived and stays with its run.

Agents ask through the engine:

- The ask is stored with the run and routed by the team's autonomy policy: to the person's Needs you, or to an arbiter role the harness provides.
- The answer goes back to the session that asked, recorded with who answered: the person, or the arbiter on their behalf ("Claude as arbiter, on behalf of dphaener"). Learning credits each answer to whoever gave it.
- An answer becomes a **decision** in the map only if it passes the decision test (hard to reverse, surprising without context, a real trade-off), recorded with how it was reached. Everything else stays with the run and expires. (Rhiza turned 322 automatic answers into decisions.)

## 10. Appetites and circuit breakers

- A bet's appetite is tokens (Q12), counted from when the bet is accepted and building starts (Q14). Time plays no part (Q16). A spike has its own very small appetite, set when it starts (Q18).
- Adapters report each session's tokens; the engine adds them to the bet after every session record and checks the appetite in the same transaction.
- At 80% the person who made the bet is told through Needs you. At 100% the circuit breaker stops the bet's runs, records why, and the bet goes back to shaping. It never extends itself.

## 10a. Progress of a bet

What the engine records so views can show a bet's progress without hills (Q17):

- **The plan is recorded and replanning is counted.** When building starts, the conductor names the changes it plans for the bet. The engine stores the plan and every revision with its reason. A plan that keeps changing is the new uphill: it shows what shaping missed.
- **Progress is facts, never a percentage.** Per bet: changes landed, in a run, waiting on a person; tokens spent against the appetite; asks open. Never folded into one number.
- **A bet is done when its planned changes have landed.** When the team's process asks for it to be shown working, that is a sign-off the engine asks for, and the bet is not done until it is given.
- **Spend is recorded per change**, so a view can show where the appetite went and a change eating a large share of it stands out while it happens.

## 11. Lifecycles

Ideas have no named states (`strength-not-mode`). Everything else the engine runs has a small state machine, each owned by one part of the engine:

| Thing | States |
|---|---|
| Bet | active → done, or stopped by its circuit breaker |
| Change | open → landed → exposed (its release widening, with earned release on) → established, or reverted |
| Run (for a spike or a change) | queued → running → waiting on a person → ended (outcome) |
| Session | running → done, exited, lost, or stalled |

## 12. The API

- One local API, typed once in Go, for local clients: a WebSocket on a Unix socket under `~/.config/physa/`, the shape Rex's own API has (§16): methods called by name with JSON in and out, a JSON schema per method, a versioned subprotocol (`physa.v1`), and `physa api list|describe|call` for debugging. Streaming (following a live session, Needs you) uses the same connection.
- The phone web is server-rendered by the engine and calls the same Go operations directly; only its live parts stream to the browser. The hosted layer never connects to the engine: the engine pushes records out to it, opt-in (06 §10).
- The CLI, the Rex plugin, the phone web and harness sessions all use it. The hosted layer receives what it needs from it by push.
- Programs outside Physa's module, such as the Rex plugin and harnesses, reach it through one public Go package, `client` (§22): the dial, calls by name, the engine's own messages, and the input and output types of the methods. The engine types its methods with the same types, so there is one definition.
- Its operations are budgeted like everything else: Rhiza had 214; the target here is a few dozen.

## 13. Size

The engine is the part of Physa most likely to grow by accretion. Its packages get size budgets from day one, and the supervision rules above replace the seven cleanup packages and the nine-file watchdog Rhiza grew.

## 14. Settled with the owner (2026-11-19)

- **Q1** One engine per machine, the only writer, started by the CLI on demand, with a foreground mode for CI.
- **Q2** One store per repo at `.git/physa/physa.db`, shared by all its worktrees; machine settings in `~/.config/physa/`.
- **Q3** State tables are the truth; events are appended in the same transaction, never replayed, and expire.
- **Q4** Side effects are durable intents, retried after a crash and safe to repeat.
- **Q5** GitHub polled through `gh` in the open-source core; webhooks only in the hosted layer.
- **Q6** Every run in its own hidden worktree under `.git/physa/work/`, removed at its end.
- **Q7** Headless sessions by default. Watching a live session is offered by the engine's API to every view, not only the Rex plugin (the owner: "I'm not certain it HAS to be a Rex plugin to be able to watch live sessions").
- **Q8** Stalls after 15 minutes without progress go to Needs you; teams can allow one automatic restart. (2026-12-20: §27 builds a default of 30 minutes, set by plan revision 5, and no restart.)
- **Q9** Slots defaulted from the machine's cores and memory, and adjustable.
- **Q10** An intervention is what a person does to keep work moving that the engine did not ask for.
- **Q11** **Ask** is its own term, distinct from a map question (added to the glossary).
- **Q12** Appetite is tokens, warned at 80%, stopped at 100%. The owner first chose time, then: "Time doesn't really matter as much. Agents are fast." and "we should call it tokens. Call it what it is."

- **Q13** Scope is the breadth of a pitch (the owner: "Scope is the breadth of the feature"), set during shaping. There is no countable piece between a bet and its changes; a pitch too broad for one bet becomes more than one idea. Spikes (optional) are runs during shaping whose working or partial code feeds the pitch. Hill is removed from the glossary.
- **Q14** A bet's appetite counts from when it is accepted and building starts.
- **Q15** Init's token limit is an appetite, consistent with Q12.
- **Q18** A spike has its own appetite, very small, set when it starts.
- **Q17** What the engine records for a bet's progress, as in §10a: the plan and its revisions, facts never a percentage, a bet done when its planned changes land (or at a sign-off when the team asks for one), spend per change. How it is shown is for the views design.
- **R1–R5** Rework recorded as in §8a; Role, Finding and Rework added to the glossary.
- **Q16** Time plays no part in appetite (the owner: "time doesn't matter at all anymore"). Stalls and unanswered asks are supervision and Needs you, not appetite.

## 15. Open questions


## 16. Settled with the owner (2026-11-21): the step 5 round

- **Ideas, pitches and bets live in the local store only, for now.** One clone holds them; mirroring to `refs/notes/physa` waits for team digests (07 §7) and the hosted layer. Chosen because it is the simplest place, and enough while Physa is built from one machine.
- **A person is named by their forge login** (GitHub: `dphaener`), read once and kept in `~/.config/physa/`, with a setting to change it. With no forge, the part of git's email before the `@`. The map, the engine and learning all use this name; an arbiter's answer is "Claude as arbiter, on behalf of dphaener". The name is kept in `~/.config/physa/person` (under `$XDG_CONFIG_HOME` when set) as one line, and editing that file is the setting; a name taken from git's email is not kept, and a settings command can replace the file later.
- **Writers are split by table** (§5.1): the engine writes work and run state; the map commands write their own records.
- **The engine exits when idle**: up while work is pending, gone after 30 minutes with none; the next command that needs it starts it again.
- **Pitches are written in `$EDITOR` or from a file**: `physa idea shape <slug>` opens a markdown template of the seven parts (problem, appetite, solution, scope, signal, rabbit holes, no-gos); `--from <file>` or stdin is how agents write one. Physa checks the parts and stores it.
- **Ideas and bets are named by slugs**: "use the slugs. they're user friendly and filterable so a cli user doesn't need to type it up front, but they can."
- **The CLI is nice**: "i think the cli needs to be NICE. IE use charm libraries." On a terminal, Charm's libraries (Bubble Tea, Lip Gloss, Huh, Bubbles) style output, give a filterable picker when a slug is left out, and drive forms. In a pipe, in CI or for an agent: plain text or `--json`, and a missing slug is an error listing the choices. Map output (slice, `--entry`) is plain everywhere.
- **The local API is a WebSocket, like Rex's** (§12): "the rex api communicates over websockets i believe? check that. we should do the same." (Checked: Rex upgrades `GET /api/control` on its Unix socket to a WebSocket with subprotocol `rex.control.v1`.)
- **Step 5 is built as five PRs**, in order: D the engine process and its API; E state tables, events and durable intents; F ideas, pitches and bets from the CLI; G the plan, appetite and its circuit breaker; H evidence from version control and from CI where a team runs one.
- **Which change a commit belongs to is a `Change: <bet>/<change>` trailer, added by the prepare-commit-msg hook and never by the agent, as `Session:` is.** The hook asks the store, read-only, which planned change the session works on, and adds nothing when there is none. The engine learns a session's change when the session starts: `physa bet work <bet>/<change>` records it now, and the engine itself records it in step 6. Decided by dphaener, choosing an option (2026-11-22). The two options not chosen: the agent writing the trailer, which is a claim, like the dropped `Loaded:`; and waiting for step 6, since harnesses outside the engine would never get progress.

## 17. Built in step 5D

Build D, the engine process and its API, had to settle the points below. They are calls made by Claude as arbiter on behalf of dphaener during planning, for the owner to check. They were not settled with the owner.

- **Files.** The engine keeps three files in the config directory: the socket `engine.sock` (mode 0600), the lock `engine.lock` and the log `engine.log`. The directory is mode 0700. The lock is an flock held for the engine's life, with its pid inside as text for messages only. The engine takes the lock first. Holding it proves no engine is alive, so an old socket file is then removed. The kernel releases the lock when the engine is killed, so a lock is never stale. An OS pid shown on screen is not an internal identifier.
- **Short socket paths.** A socket path of 104 bytes or more is refused on every platform, with an error naming the path and the limit. It is the macOS limit, kept on Linux so both behave alike. There is no fallback directory.
- **The API.** `GET /api` on the socket upgrades to a WebSocket with the subprotocol `physa.v1`, which both sides require. A request is `{"id", "method", "params"}`. A reply carries the same `id` and either a `result` or an `error` with a code (`bad_request`, `unknown_method` or `internal`) and a message. The engine may send an `event` with a name and data and no id. The API revision is an integer, now 1. Its first methods are `api.list`, `api.describe`, `engine.status` and `engine.stop`.
- **Schemas.** Each method's schema is derived from its Go input and output types, from a small subset of JSON schema: json names, a `desc` tag, required unless `omitempty`, no unknown properties. Input is checked against the schema before it is decoded.
- **Starting.** A start runs the same binary as `physa engine run`, detached, with its output appended to `engine.log`, and waits up to 5 seconds for the engine to answer. `engine status` and every `api` command start the engine when none runs. `engine stop` never does: with none running it says `No engine running` and exits 0. `engine run` exits 3 when an engine already runs and 2 on any other failure.
- **Idle.** `--idle <duration>`, default 30 minutes, on `engine run` and `engine start`. The engine exits when no client has been connected and no call has come for that long.
- **`engine run` and `run start --foreground`.** `physa engine run` serves the engine in the foreground. `physa run start --foreground` (§7.5) stays planned and is a different thing: it runs one change of a pursuit. `run` is a group of subcommands (§23), so the flag goes on `start`.
- **Upgrades.** An older engine keeps serving after an upgrade until it exits idle or is stopped. There is no version check yet.
- **Platforms.** The engine runs on Linux and macOS only. On other platforms the rest of the binary still builds, and the engine commands refuse.
- **Libraries.** coder/websocket is the one WebSocket library. Lip Gloss was pinned at v2.0.6 while the go line stayed at Go 1.25. Build F raised the go line to 1.26.0, which Bubble Tea and Bubbles v2 need, and unpinned Lip Gloss (§19).
- **Budgets.** `tools/codecheck` holds a budget per package: 400 non-blank lines each for `internal/engine`, `internal/api`, `internal/apiclient` (300), `internal/apischema`, `internal/enginestart` and `internal/enginecli`, and 200 for `internal/output` and `internal/configdir`.

## 18. Built in step 5E

Build E, the engine's state, had to settle the points below. They are calls made by Claude as arbiter on behalf of dphaener during planning, for the owner to check. They were not settled with the owner.

- **Registered repos.** The engine reaches a repo's store through the repos file, `repos` in Physa's settings directory: one absolute repo root per line, the grandparent of a `.git/physa` store directory. Other shapes are refused for now. A call that names a repo gives its absolute path; the engine finds the store directory through version control, registers the repo if it is new and opens its store. A repo, its subdirectories and its worktrees share one open store. On start the engine opens every registered repo; a path that is no longer a repo is skipped with one log line and kept in the file. The engine listens before it opens them, so the CLI's 5 second start wait is never spent on stores. The file only grows in this build: nothing removes a repo.
- **Tables.** Migration 0008 adds `ideas` (slug, text, person), `pitches` (idea, appetite in tokens, problem, solution, scope, signal, rabbit holes, no-gos), `bets` (slug, idea, pitch, person, appetite and spent tokens, state `active`, `done` or `stopped`, stop reason, start and end), `plans` (one per bet), `plan_revisions` (numbered, with the changes as JSON, a reason and a person), `events`, `intents` and `timers`. A pitch's idea is not unique: a stopped bet goes back to shaping, and reshaping adds a pitch. Builds F and G may add columns.
- **One loop per store.** Each open store has one goroutine that applies commands one at a time. A command runs in one write transaction that takes the lock at BEGIN (`_txlock=immediate` in the store's connection string), so a second process cannot slip a write in between. `Submit` returns when the commit is done. A command that is taken is applied; one that is not taken is not. A first open that meets a busy store retries for up to 5 seconds.
- **Every write appends its event.** A command that changes a state table and appends no event is refused at commit. Events are never replayed to answer a read (`no-replay`); the state tables hold the current answer. `engine.events {repo, limit}` returns the newest first, 50 by default and 500 at most, and registers the repo. A repo-scoped call whose path is not an absolute repo path replies `bad_request`; a store that will not open replies `internal`. `engine.status` lists the open repos.
- **Intents.** A kind is registered by name with a `Do` and a `Repeat` text: the plain-words statement of what happens when the intent runs twice after a crash. One worker per repo carries out pending intents in id order, outside any transaction, and records each result through the loop with an event. A failure retries with backoff from 1 second, doubling up to 1 minute. After 10 attempts the intent is `failed`, with an `intent.failed` event, and no longer counts as pending. On start every pending intent is tried at once, whatever its backoff. An intent of a kind this binary does not register stays pending and uncounted, so a newer engine carries it out later.
- **`log.append`.** The first real kind appends `<intent id> <text>` to a file under `<store dir>/logs/`. Repeating it is safe: the worker skips an id already in the file.
- **Timers and retention.** A timer is a row in `timers`, fired by the loop as a command, with the fire and the reschedule in one transaction. Overdue timers fire after a start. The retention timer (`events.expire`, key `retention`) is ensured when a store opens and fires daily. It deletes events older than 90 days and appends one `events.expired` event with the count when it deleted any. A timer of a kind this binary does not register is left alone, out of the due scan, so a newer timer never holds an older engine up. A failed fire is pushed out with a backoff.
- **Idle.** The engine counts as busy while a client is connected, while a repo is opening, while any repo has a pending intent, or while a timer is due before now plus the idle window. The counts are kept in memory and never queried under the engine's lock. Under the default 30 minute window the daily retention timer keeps nothing up.
- **One writer.** `tools/codecheck` has the rule `engine-tables-writer`: a string literal that writes an engine table, in non-test Go outside `internal/state` and its subpackages, is a violation. It is a check on string literals, not a proof. Subpackages are allowed so build F can add its commands without reversing the rule.
- **The kill test.** `TestKillAnyMoment` in `internal/engine` re-runs the test binary as the engine, writes through it, kills it with SIGKILL at a random moment, restarts it and checks the store: no event lost or doubled, no intent stuck, no line written twice. `PHYSA_KILL_RUNS` sets the rounds (default 20) and `PHYSA_KILL_SEED` the seed, which is logged and named on failure. A kill counts as mid-flight only when the store shows it: a write cut off or an intent the restarted engine found pending. `TestKillCheckCatches` proves each check fails on a store broken on purpose.
- **Budgets.** `tools/codecheck` holds `internal/state` to 700 non-blank lines and `internal/repos` to 350.
- **Upgrades.** An older physa refuses a store this one has migrated to version 8. The files under `<store dir>/logs/` get no retention yet, and `log.append` reads its whole file for each intent. That is fine for now and is to revisit before run logs use it.

## 19. Built in step 5F

Build F, ideas, pitches and bets from the CLI, had to settle the points below. They are calls made by Claude as arbiter on behalf of dphaener during planning, for the owner to check. They were not settled with the owner.

- **Slugs.** A slug made from an idea's text is its first five words in lower-case ASCII letters and digits, joined by `-`, at most 40 characters; text with no such word gives `idea`. A made slug that is taken, or is the name of a subcommand (`add`, `list`, `show`, `shape`, `stop`, `plan`), takes `-2`, `-3` and so on, cut short so the whole stays within 40 characters. A slug chosen with `--slug` must match `^[a-z0-9]+(-[a-z0-9]+)*$`, be at most 40 characters, not be a subcommand's name and not be taken; otherwise it is refused, naming why. A bet's slug is its idea's slug, and a later bet on the same idea takes `-2`, `-3`.
- **The pitch.** A pitch is a markdown file: `# <idea text>`, then the seven `## ` parts in order (Problem, Appetite, Solution, Scope, Signal, Rabbit holes, No-gos), matched case-insensitively. HTML comments are guidance and are stripped; a line starting `## ` always starts a part. Every part must be non-empty and the appetite more than 0. An unknown or repeated heading is an error. Every problem is reported together, on one line, as `the pitch has problems: ...`. Shaping again stores a new pitch and keeps the earlier one, with a `pitch.shaped` event; the idea's pitch is its latest, and the template is filled with it.
- **Appetite syntax.** Tokens are a whole number with an optional `k` (thousand) or `m` (million) suffix: `200k`, `1.5m` or `50000`. Commas and underscores are separators and are dropped. A decimal needs a `k` or `m` suffix and at most three places after `k` or six after `m`. Written back, a multiple of 100,000 at or above a million reads as `m`, another multiple of a thousand as `k`, and anything else as a plain count.
- **Bets.** `physa bet <slug>` makes a bet. Its appetite is `--appetite` when given, else the latest pitch's; with neither, the command asks on a terminal and is bad usage off one. A bet on an idea with no pitch needs an appetite. A bet links the latest pitch when there is one. An idea with an active bet refuses another, and the engine says so: `the idea "x" already has the active bet "x"; stop it first`. Choices on a terminal: `bet` picks among ideas whose latest bet is not active, `bet show` among all bets and `bet stop` among active bets.
- **States.** A bet is `active` until it is stopped, then `stopped`, with its end time. `physa bet stop <slug>` takes `--reason`; with none the reason is `stopped by <person>`. Only an active bet stops, and stopping one twice is refused. `done` is in the table, but nothing sets it until build G, when the plan says a bet's changes have landed.
- **Stopping on a terminal.** `bet stop` asks first with a Huh confirm, unless `--yes` is given or Physa is not on a terminal. A "no", or an abort, leaves the bet active and prints `physa bet stop: not stopped`, exit 2.
- **Only people bet.** `physa bet` and `physa bet stop` refuse inside an agent session, before anything else is checked, with exit 2 and the message `physa bet: A person must make this bet: physa is running inside a Claude Code session.` (`physa bet stop` says `stop` in place of `make`). The marker is Claude Code's: `CLAUDECODE` or `CLAUDE_CODE_SESSION_ID` set and not empty, asked through `agentenv.Detect`, which lists the one agent today. `physa api call bet.start` and `physa api call bet.stop` refuse the same way before any engine is started, because the engine cannot see the client's environment. Ideas, `bet list` and `bet show`, and every API read, work for agents.
- **The person.** The CLI names the person with `person.ForRepo`: their setting in `~/.config/physa/person`, else their forge login, else the part of their git email before `@`. When none can be had, the reason goes to stderr and the command exits 2 before the engine is called. A person is resolved only where a change needs one (`idea add`, `idea shape`, `bet` and `bet stop`); `list` and `show` never ask the forge. Each changing call sends `person`, and the engine refuses an empty one.
- **The eight methods.** `idea.add`, `idea.list`, `idea.show`, `idea.shape`, `bet.start`, `bet.list`, `bet.show` and `bet.stop`, with JSON schemas derived from their types (§17). Each change is one command in one transaction with its event: `idea.added`, `pitch.shaped`, `bet.started` and `bet.stopped`. Events carry slugs, since a subject's internal id is not a name people use. A read runs as a read-only command through the same loop, so it sees one consistent view. A refusal from the store, a pitch that does not parse, a bad appetite and a repo the engine does not serve all reply `bad_request`.
- **Ideas.** `idea add "<text>"` takes its slug from the text unless `--slug` chooses it, and prints it. `idea list` lists the ideas newest first, each with who added it and its facts: `not shaped` or `shaped` (or `shaped N times`), then `bet <state>`, or `bet <slug> <state>` when the bet's slug differs from the idea's. `idea show` gives the text, who added it, the latest pitch and the bets.
- **A missing slug off a terminal.** It is bad usage, exit 2: the command names what is missing, lists the choices, newest first, and prints its help. With no ideas it says there are none yet.
- **The editor.** `idea shape <slug>` on a terminal, without `--from`, opens a temporary `physa-pitch-*.md` file with the template in `$VISUAL`, else `$EDITOR`, else `vi`. The variable is split on spaces and run without a shell, so `code --wait` works. A save that does not parse shows the problems and asks `Edit the pitch again?`. An editor that fails, a fault from the engine, or a "no" keeps the file, prints its path and exits 2; so does an abort of the question. Off a terminal, `--from <file>` (or `--from -` for stdin) is the only way in, and without it `idea shape` is bad usage before the slug is chosen or the repo is found.
- **One test for the terminal.** `output.Interactive(in, out, agent)` decides how every idea and bet command behaves: it is true only when stdin and stdout are both terminals, `CI` is empty and no agent session is detected. Styled output, pickers, confirms and inputs follow it. Otherwise a command prints plain text or `--json`. The rule is tested without a terminal, and `/dev/null` is not a terminal.
- **Pickers, confirms and inputs.** A missing slug on a terminal is chosen from a filterable list (a Bubbles list in a Bubble Tea model, filtered on slug, text and detail). Esc clears a filter first and aborts only when none is applied; Ctrl+C always aborts. A confirm and an input are Huh forms. A missing appetite is asked with an input that the appetite syntax checks. The picker's tests drive the model with teatest, never a real terminal.
- **Styles.** Titles are bold, slugs take the design's accent colour, and keys and facts are faint. There are no borders and no marks. The output package keeps its rule: styled only on a terminal, and never with `NO_COLOR` set.
- **Packages.** `internal/pitch` (the template, the parsing, the checks and the appetite syntax; no I/O), `internal/agentenv` (the agent markers), `internal/state/work` (the commands, reads, slugs and events, behind the engine's one writer), `internal/workapi` (the eight methods and their types), `internal/picker` (the list, confirm and input), `internal/ideacli` (the idea group and the helpers the bet group shares), `internal/betcli` (the bet group) and `internal/learnbet` (the bet signals, 08 §3). `cmd/physa` only wires them in. Non-blank lines at the end of this build: `internal/state/work` 573, `internal/workapi` 271, `internal/picker` 144, `internal/pitch` 185, `internal/agentenv` 26, `internal/ideacli` 745, `internal/betcli` 277, `internal/learnbet` 183. Packages already near their budgets got only wiring edits: `internal/state` 698 of 700, `internal/enginecli` 398 of 400, `internal/learn` 800 of 800, `cmd/physa` 789 of 800.
- **Go and the libraries.** The go line is `go 1.26.0`, which Bubble Tea v2 and current Charm releases need (§17). Lip Gloss is unpinned at v2.1.1. Bubble Tea v2.1.2, Bubbles v2.2.2 and Huh v2.0.3 are added, and teatest is at its pseudo-version, since no tagged v2 release exists.

## 20. Built in step 5G

Build G, a bet's plan, its progress and its appetite with the circuit breaker, had to settle the points below. They are calls made by Claude as arbiter on behalf of dphaener during planning, for the owner to check. They were not settled with the owner.

- **The plan.** `physa bet plan set [<bet>] [--reason <text>] [--from <file>|-]` stores the plan's JSON, read from `--from` or from stdin, as the bet's next revision (`plan.set`). A plan with problems is refused as a whole, and every problem is listed on one line as `the plan has problems: ...`. A plan with unknown fields, or with invalid JSON, is refused as not valid before anything else is checked. Each change names one capability, a slug in the map: a string with a comma, space or slash, or an array of two, names two capabilities and is refused. A change's `after` names only other changes in the plan and makes no cycle. Each acceptance list holds an entry starting `failure case:`, or `no failure case:` followed by the reason; both need text after the colon.
- **Revisions and replans.** The first revision's reason is optional. Every later one needs `--reason`, which says what shaping missed, or it is refused. Only an active bet takes a plan. Every revision is kept with its reason, its person and its time, and `physa bet plan show <bet> [--history]` lists them, oldest first. Replans are the revisions after the first, counted in `plan show` and `bet show`.
- **The tables.** Migration 0009 adds four: `changes` (per bet and change name: its capability, whether it is planned, `open` or `landed` with the landed commit and time, and its spent tokens; a change that a later revision drops keeps its row with `planned` 0, so its spend stays), `session_changes` (the change each session works on, one row per session), `spends` (tokens per bet, change and session, as the session's running total) and `needs_you` (the person it is for, its kind `appetite` or `breaker`, its bet, its text and when it is done). Only the engine writes them, and codecheck's `engine-tables-writer` rule names all four. `plan_revisions` keeps each revision's changes as JSON, the plan's history.
- **Working on a change.** `physa bet work <bet>/<change>` records, through the engine (`bet.work`), the change the current session works on, replacing the one it worked on before. The bet must be active and the change planned in its current revision. With no `CLAUDE_CODE_SESSION_ID` it exits 2. Agent sessions may call it. `physa bet work --current` prints `<bet>/<change>` for the session, read from the store read-only, or prints nothing. It always exits 0, starts no engine and migrates nothing; the commit hook is its caller. `work` is reserved as a slug, with the names of the other subcommands.
- **Progress and landing.** `physa bet show` (and `bet.show`) reads the default branch's commits since the bet was made, through the version-control interface, and matches their `Change:` trailers. Each planned change found there is recorded once as landed (`change.landed`). When every planned change has landed, an active bet is set `done` (`bet.done`). Both writes repeat safely. A version-control error is logged, and the progress shown is what the store holds. Progress is facts: changes landed, changes in work (`change.in_work`), asks open (none yet), tokens spent of the appetite, replans, and spend per change, largest first. There is no percentage.
- **Spend and the circuit breaker.** `bet.spend` takes a session's running total on a bet and, optionally, on one of its changes (an empty change is the bet itself). Only the increase over what the store holds for that session is added, so a repeated or lower total changes nothing. The increase, the appetite check and any Needs you item are one transaction. At 80% of the appetite the bet's person gets one `appetite` item, with `appetite.warned`. At the appetite the circuit breaker stops the bet with the reason `circuit breaker: spent N of M tokens`, gives its person a `breaker` item, and writes `bet.stopped`; the bet goes back to shaping. A bet has no steward, so the items go to the bet's person; dphaener settled that wording on 2026-11-22. Tokens read "N of M", never a percentage. Spend on a bet that is not active is recorded and raises nothing. Nothing raises an appetite: only a person making a new bet sets one.
- **Methods and events.** The methods are `plan.set`, `plan.show`, `bet.work` and `bet.spend`; `bet.show` also lands changes and reports progress. The events are `plan.revised`, `change.in_work`, `change.landed`, `spend.reported`, `appetite.warned`, `bet.stopped` and `bet.done`. The API revision stays 1.
- **The hook.** `prepare-commit-msg` adds `Change: <bet>/<change>` after `Session:`, and only when the store names a change for the session. It adds nothing when `physa` is not on PATH or the store names none, never starts the engine, and never fails a commit. `physa map hooks` replaces the earlier Physa hook (the one that stamped `Session:` alone, found by its SHA-256) in place; any other hook file is still refused. A repo that ran `physa map hooks` before this build is upgraded, not refused.
- **Packages.** `internal/plan` (the plan's checks, with no I/O), `internal/progress` (which planned changes have landed, read through version control), `internal/state/plan` (the commands and reads behind the engine's one writer), `store.OpenReadOnly` (the store for `--current`), the four methods in `internal/workapi`, the `bet plan` and `bet work` commands in `internal/betcli`, and two flags in `internal/ideacli`. Non-blank lines at the end of this build: `internal/plan` 209, `internal/progress` 69, `internal/state/plan` 620, `internal/state/work` 573 (its reserved words only), `internal/state` 698 of 700 (unchanged), `internal/workapi` 520, `internal/betcli` 608, `internal/ideacli` 748 of 800 (the two flags), `internal/sessionhook` 155 and `internal/store` 715.

## 21. Built in step 5H

Build H, evidence from version control and CI, had to settle the points below. They are calls made by Claude as arbiter on behalf of dphaener during planning, for the owner to check. They were not settled with the owner.

- **Tables.** Migration 0010 adds `evidence`, one row per fact: kind, commit, PR, capability, bet, change (the plan change's name), idea, time, source (`vcs` or `forge`), lead time in seconds (lead time only), the reverting commit (`reverted` only) and the time it was recorded. It is unique on (kind, commit, PR), and a fact is written with INSERT OR IGNORE, so each is recorded once. It has no weight or strength column. `evidence_polls` holds one row: the version-control watermark (the default branch's head and its time), the forge's watermark (the newest merged-at seen), and the forge's failure count and next try. The store is at version 10, and an older physa refuses it.
- **Kinds.** `landed` is a change on the default branch. `reverted` is the reverted change, with `by_commit` the revert; the revert also has its own `landed`, and a revert whose target the repo lacks gives no `reverted`. `lead_time` runs from the PR's opened time to its merge. `ci_passed`, `ci_failed` and `ci_passed_after_failing` are the CI results. Capability, bet and change come from the `Capability:` and `Change:` trailers, and idea from the bet. A forge fact's commit is its PR's merge commit, empty when the forge names none; the PR number keeps it unique.
- **The poll.** The timer `evidence.poll` (key `poll`) writes one `evidence.poll` intent while none is pending. The intent's Do reads version control and the forge with no transaction open. Its `Record` hook stores the facts and moves both watermarks in the transaction that marks the intent done, so a kill before that loses nothing and doubles nothing (the kill test, §18). When new facts are stored, `evidence.recorded` is appended in the same transaction with the counts. The watermarks and the forge's backoff move only from the values the poll started at, so a poll recorded twice moves nothing twice.
- **Version-control reads.** A first look reads the default branch's changes from the last year. After that it reads `<watermark>..<default>`. When the watermark is no longer an ancestor of the default branch, the look restarts a day before the watermark's time.
- **Forge reads.** The forge is asked for merged PRs since its watermark, at most 500, and only when its backoff has run out. A first look reaches back a year. A look that reports more than 500 PRs is not followed: the watermark moves to the newest one seen, so older PRs in that window are never read. A busy first look may miss PRs; for the owner to check.
- **Fetching.** The engine never fetches. Facts appear once the clone has the changes.
- **CI.** Each merged PR's first 100 commits are read with their check rollup. The last commit with a SUCCESS, FAILURE or ERROR result decides, so a trailing commit with no result does not hide an earlier one, and a pass after an earlier failure or error is `ci_passed_after_failing`. A rerun on one commit is invisible, since only the rollup's state is read. A PR with more than 100 commits is read at 100.
- **Cadence and idle.** The poll timer is due at once when the store opens, then every 5 minutes while any bet is active, else daily. `bet.start` makes it due now. A timer that fires while a poll is pending writes no second one, but still sets its next time. Only the 5-minute timer falls inside the 30-minute idle window, so an active bet keeps the engine up and the daily timers do not. The idle rule is unchanged.
- **Forge backoff and deadlines.** A forge failure never fails the poll; the version-control facts are still stored. The forge's next try is 5 minutes out, doubling per failure to at most 6 hours, and a success clears it. Every gh call has a 30-second deadline in the default runner. A timed-out call is a plain error, not a forge class.
- **Retention.** The timer `evidence.expire` (key `retention`) runs daily. It deletes facts observed more than a year ago, and done poll intents finished more than 7 days ago. Failed poll intents stay, since they say what went wrong. When it deletes anything it appends `evidence.expired` with both counts.
- **Reads.** `evidence.list` takes `repo`, `capability`, `bet` and `limit`, and returns facts newest first: 50 by default, at most 500, with commits as their first eight characters. It reads what the engine stored and starts no poll. `bet.show` adds `Evidence`, at most 50 facts, newest first; when reading them fails, the failure is logged, no evidence is shown, and the rest of the bet is still shown. `physa evidence [--capability <slug>] [--bet <slug>] [--limit N] [--json]` is top-level, because evidence spans capabilities and bets, so it belongs to neither the `bet` group nor `map`.
- **Production.** `workapi.StateOptions` registers the poll and retention kinds, with GitHub as the forge, and `enginecli` passes it to the engine.
- **Packages.** `internal/evidence` holds the facts, read through the `Repo` and `Merged` interfaces, with no store. `internal/state/evidence` holds the poll, its `Record`, the retention and the reads, registered through `state.Options`. `internal/evidencecli` is the top-level command, and `internal/workapi/evidence.go` the method and `bet.show`'s Evidence. The state seams are `IntentKind.Record`, `TimerKind.Key` with `Delay`, and `Tx.StoreDir`. Non-blank lines at the end of this build: `internal/evidence` 226, `internal/state/evidence` 365, `internal/evidencecli` 161, `internal/state` 700 of 700, `internal/engine` 397 of 400, `internal/enginecli` 398 of 400, `internal/repos` 336 of 350, `internal/workapi` 611, `internal/forge` 142, `internal/forge/github` 524, `internal/store` 715 and `cmd/physa` 791 of 800.

## 22. The public client (2026-11-25)

The Rex plugin lives in its own repo, `dphaener/physa-rex`, under MIT, so it cannot import a package under `internal/`. Settled with the owner, choosing an option: Physa exports a public package, `github.com/dphaener/physa/client`, and every plugin uses it. The option not chosen: each plugin writes its own client from `physa api describe`, which keeps Physa unchanged but leaves two definitions of every method to keep in step.

- **What moved.** `internal/apiclient` became `client` with its tests. The methods' input and output types moved from `internal/workapi/types.go` into `client/types.go`, and `workapi` now types its methods with them. The wire's names (`physa.v1`, `/api`, the error codes and `Error`) are defined in `client`, and `internal/api` refers to them, so the server and every client share them. `client.Socket` names the machine's engine socket.
- **What it imports.** The standard library, the WebSocket library, `internal/configdir` and `internal/plan`, never the store, the forge or version control, so a plugin built on it stays small.
- **Its side.** `client` is on the engine's side in `tools/codecheck`, with a budget of 500 non-blank lines.
- **The run types moved to `client/run`** (the owner, 2026-12-02, choosing an option: "go with option 1, 300 lines"). `run.show`'s types would have taken `client` past its 500 lines, so the run methods' input and output types moved to the subpackage `client/run`, with a budget of its own of 300. They dropped the `Run` from their names (`run.CreateIn`, `run.Out`, `run.ReportOut` and the rest), and their fields and JSON did not change. `client`'s entry in `engineSide` already covers it, and `publicapi` checks `client` and every package under it.
- **`idea.add` names the person when left out** (the owner, 2026-11-25, accepting a proposal). The engine names them as the CLI does, with the person's setting, else their forge login, else their git email, so a view or harness never resolves a person itself. A given person still wins, and when no name can be had the call replies `bad_request`.

## 23. Built: run records

The store now holds runs and what a harness reports on them (16). Calls made while building it are for the owner to check.

- **The tables.** Migration 0023 adds five: `runs`, `run_outcomes`, `run_asks`, `run_calls` and `run_findings`. Only the engine writes them, through `internal/state/run`, and they never enter the map.
- **The methods.** `run.create`, `run.result`, `run.state`, `run.outcome`, `run.ask`, `run.call` and `run.finding`. Each is one command in one transaction with its event. An eighth, `run.show`, is a read: it writes nothing and adds no event.
- **States and the end.** A harness reports `working`, `blocked`, `done` or `error`. `done` and `blocked` are reports and never end a run. A result ends it, because a result names its PR and a run ends at an open PR (16 §1), and so does `error`, which can carry a reason. Anything asking whether a run is over reads its end time, never its state.
- **After the end.** A later result replaces the commit and keeps the end time, unless the run ended in error: then it is refused and stores nothing, because a retry is a new run. Other reports are still stored. Every later state is refused, a late `error` included.
- **The plan revision.** `run.create` records the revision of the pursuit's current plan, read in the same transaction, so an outcome's item number keeps its meaning after a replan.
- **Stale.** An outcome is stale when its commit is not the run's latest result's. It is worked out on read, never stored, so a later result makes earlier outcomes read as stale. An outcome needs a vouched-by and is refused without one. A finding is stored as the harness's word.
- **`run.show`.** It replies with the run, the acceptance items of the change taken from the plan revision the run recorded (so an item's number means what it meant when the run began), every outcome, ask, call and finding oldest first, and what the record lacks: whether the result is lacking, and the numbers of the items with no outcome. Each item shows its outcome, or "missing". Calls made while building it, for the owner to check: before a run has a result, an item shows the newest outcome reported for it; once the run has a result, the newest reported for that result's commit, so an item with outcomes only for other commits shows "missing". A run that ended in error still lists the result as lacking, and the run's own fields show it ended in error. The reply's types are in `client/run`, read through `internal/state/run`, converted in `internal/workapi`.
- **The `physa run` commands.** `internal/runcli` holds `physa run state`, `ask`, `call`, `finding` and `outcome`, with which a harness reports, and `physa run show <run>`, which prints `run.show`'s reply as text or with `--json`. A report goes on the run `--run` names, else the one PHYSA_RUN names; with neither, the command exits non-zero naming both, before any engine is connected to or started. The engine decides what a run takes, and the command shows its refusal. A harness reports from inside an agent's session, so these commands are never refused there. A call made while building it, for the owner to check: the ask command takes `<text>`, not a question, since the glossary lists "question" among the words an ask avoids; the wire's field `question` is unchanged.
- **Not built.** Starting a run is built (§24), so is the gate on structure (§25), so is the loop (§26), and so is Needs you as a feature, with an ask from a run reaching a person (§27).

## 24. Built: starting a run (2026-12-03)

The engine now starts one run of a planned change, watches it and ends it (16 §5). Calls made while building it are for the owner to check, and they are marked as such below. Two of them would have gone to the owner, had the build been able to ask: a run whose engine stopped ends as error, and a person retries with a new run (A3); and who stopped a run is named `stopped by <person>` or `stopped by <agent> session, on behalf of <person>`, and agents may start and stop runs (A10).

- **The spec file.** A run's spec file is `<store dir>/runs/<run>/spec.md`, readable by its owner alone (0600) in a directory (0700). It is markdown with one heading per part: the pursuit and change, what the change does, its acceptance items numbered, its must not, its capability and the map's slice for that capability. It is made from the plan revision the run recorded, never the current one, and the harness is told its path in `PHYSA_SPEC`.
- **The start intent and its mark.** `run.start` writes the run, a `run.start` intent and a `run.watch` timer in one transaction. The intent's carrying out registers the run with the engine's supervisor, makes the mark `<run dir>/started` with O_EXCL, writes the spec file and starts the process, then returns at once, so the repo's one intent worker is never held for a run's life. Carried out again after the mark exists, it starts no second process, and its record ends the run as error. A carrying out never fails as an intent: a start that cannot be made ends the run as error with the true reason.
- **The pty.** The bound start command runs as `/bin/sh -c` in the repo's root, in a pty the engine owns (`internal/engine/pty`: Linux and macOS, standard library only, a stub elsewhere), as the leader of its own session and process group, 120 by 40. Its environment is the engine's own, without the nine agent-session variables, with `TERM` set to `xterm-256color` and `PHYSA_RUN`, `PHYSA_CHANGE` and `PHYSA_SPEC` added. `{change}` in a bound command is `<pursuit>/<change>` and `{run}` the run's number; a safe value goes in as written and any other single-quoted.
- **7501, read and answered.** One goroutine per run drains the terminal. `internal/engine/osc` reads OSC 7501 reports from it however the bytes are split. A report of `working`, `blocked` or `done` with no `id` key is acted on; other states, reports with an `id` and unknown keys are ignored. A state equal to the last one written is not written twice, and every `done` asks for the result. (2026-12-20: such a repeat still counts as progress, as terminal output, §27.) The engine answers only the two queries an agent's program sends: the 7501 query `ESC ] 7501 ; ?`, answered `ESC ] 7501 ; ? ESC \`, and the primary device attributes query `ESC [ c` or `ESC [ 0 c`, answered `ESC [ ? 62 ; 22 c`.
- **The result, and what valid means.** The result command is run at each `done` and once more when the process exits. The exit one is asked after the terminal's output has ended and every queued report has been applied in order. The result is valid when the command exits 0 and prints one JSON object whose branch, commit and pr the store accepts, which are the checks `run.result` makes. While the process runs, an invalid result is kept nowhere and not logged. After the process has exited, an invalid result ends the run as error with the reason and the end of the command's stderr. The command has a 2 minute deadline, and a run's result is never asked twice at once.
- **After a valid result.** The run has ended at its PR. The supervisor runs the bound stop command with the same environment, deadline 30 seconds and its failure ignored, then ends the process group: SIGHUP and SIGTERM, SIGKILL after a grace of 5 seconds, then closes the terminal. The run directory is then removed.
- **The state `stopped`.** `physa run stop <run>` ends a run that has not ended with the state `stopped`, an end time and the end reason of who stopped it. Only the engine sets it: `run.state` refuses it, naming the four states it takes. After it, `run.result` and every state are refused, with a message saying the run was stopped and that a retry is a new run; reports are still stored. A run that has ended cannot be stopped, and the refusal says how it ended. A stop cuts a result command in flight, runs the stop command (a run that was still starting has none, since no process of it ever worked), ends the process and then records the stop, so a stop and a result never interleave.
- **The methods and commands.** `run.start` takes `repo`, `pursuit` and `change`, loads the repo's harness binding and replies with the run, as `run.create` does. It refuses a repo with no harness binding (level 0), and a binding with problems, as bad_request with the reason. `run.stop` takes `repo`, `run` and an optional `by`; with none given the engine names the person as the CLI does, and with no person to name it replies bad_request. These are the ninth and tenth run methods. `physa run start <pursuit> <change>` prints `Started run N on <pursuit>/<change>.` and `physa run stop <run>` prints `Stopped run N: <end reason>.`, both with `--json`. `physa run stop` waits up to 60 seconds for its reply, since the engine may rightly take a stop command's 30 seconds and the grace before it answers; every other call keeps 5. The commands are open to agents.
- **The watch timer.** `run.watch`, per run, is re-armed every 5 seconds while the run has not ended, which keeps the engine up. It ends as error a run whose mark exists but which no supervisor of this engine holds (the engine stopped while it ran): "the engine stopped while the run's process was running". It tells the supervisor to end the process of a run that ended another way, a harness's own `run.result` included. A start intent that is still pending keeps an unmarked run alive; once none is pending, such a run ends as error.
- **Packages and their non-blank lines** at the end of this build, non-test Go: `internal/engine/pty` 330 (new), `internal/engine/osc` 136 (new), `internal/engine/runs` 794 of 800 (new; the supervisor, the intent and timer kinds, the spec file), `internal/engine/bound` 204 (new; running a bound command, filling it and its environment), `internal/state/run` 776 of 800 (from 573), `internal/workapi` 725 (from 584; the constructor `workapi.Engine` shares one supervisor between the methods and the state options), `internal/runcli` 526 (from 421), `internal/ideacli` 597 (from 591), `internal/enginecli` 392 of 400 (from 390) and `client/run` 154 of 300 (from 142). No migration in that build: the store stayed at version 23 (§25 takes it to 24). `internal/engine`, `internal/state`, `client`, `tools/codecheck` and `cmd/physa`'s non-test files are unchanged.
- **Tested by hand (2026-12-03, Claude Code 2.1.334).** Interactive claude, started by `physa run start` in the engine's pty, reported `working` and then `blocked` through 7501 two seconds apart, waiting on a permission ask, and the command it asked about did not run. `physa run stop` ended it in under a second, and a second stop was refused. 16 §5 records the result.

Calls made while building it, for the owner to check (the plan's choices A1 to A10, then what was chosen as the tasks were built):

- **A1.** One supervisor per engine, in `internal/engine/runs`, writing through `internal/state/run` on the repo's state, which the engine's getter gives it.
- **A2.** A repeated start intent finds the mark and starts no second process.
- **A3 (would have gone to the owner).** A run whose engine stopped ends as error, and a person retries with a new run. The run's process is not found again.
- **A4.** The timer kind is `run.watch`, per run, every 5 seconds.
- **A5.** `{change}` and `{run}` as above; commands run under `/bin/sh -c` in the repo's root.
- **A6.** The environment as above. `CLAUDE_EFFORT` and `CLAUDE_CODE_EXECPATH` are not session-scoped and pass through to the harness.
- **A7.** The spec file's place, format and source as above.
- **A8.** What of 7501 is acted on, as above.
- **A9.** The result command's 2 minute deadline, and an invalid result while the process runs left unrecorded.
- **A10 (would have gone to the owner).** The wording of who stopped a run, and that agents may start and stop runs.
- **Who a stop names.** `physa run stop` names the person from the person file or git's email, not from a forge login, because `cmd/physa` could not change to pass the forge.
- **Refusal wordings.** The text of each refusal (an empty start command, a missing binding, a stop with nobody to name, a run that has ended) is the build's, and the owner may reword it.
- **An empty start command.** It is refused before anything is written, so a run that can never start is never recorded.
- **Where 03's older text and this build differ (A15).** 03 §6 puts every run in its own worktree under `.git/physa/work/<run>/`, while 16 §4 and the harnesses rule `roles-at-level-three` leave worktrees to the harness below level 3, so the bound commands run in the repo's root and the engine's run directory is `<store dir>/runs/<run>/`. 03 §7.1 records a process that exits without a result as lost, while plan revision 4 asks for the result at exit and ends the run as error only when that result is invalid.
- **The glossary and "spec file".** The glossary lists "spec" among the words Brief avoids, and the plan and 16 §2 call the run's file the spec file, with `PHYSA_SPEC`. The code and docs use "spec file" for that one file. Either the glossary entry or 16's wording may want a look.
- **The map's older text.** The decision `run-worktrees` says every run works in its own hidden worktree, and the engine rule `run-one-change` knows no `stopped`. The map was not touched by this change.

Limits, known and left as they are:

- darwin's pty code is built and vetted but was not run. On macOS the terminal's master stays blocking, so a process that left the run's process group and still holds the terminal can keep a run's loop, and the engine's close, waiting for it.
- A child that leaves the process group survives the run's end. So can a process that ignores SIGHUP when the engine is killed, since the mark records no pid: the next engine ends that run as error while its process may still work in the checkout.
- An idle window under 5 seconds is not covered by the watch timer.
- The store still refuses nothing: `run.start` and `run.create` make a second run of the same change, or a second live run in one repo, when asked. The loop never asks for one (§26: a change with an unended run or an open PR is held, and slots bound the live runs), but a person or an agent calling `physa run start` by hand still can, and such runs share the checkout.
- `physa run start` from a linked worktree runs the harness in the main checkout, the repo's root, with its `.physa/harness.toml`.
- A lost run's directory is not removed, and done `run.start` intents are kept, one row per run.
- After a valid result the watch timer is gone while the stop line may still run, so an engine with a very short idle time can exit during it.
- A harness that records its own result through the API has its process ended by the watch timer, with no stop line.
- The engine's side of the pty keeps the terminal's default echo, so a harness that turns `echoctl` off and leaves echo on would see the 7501 answer echoed back as a query.
- The supervisor ends its processes after the engine has released the machine's lock, so a new engine may start while they end. The mark makes that safe.
- When a write to the run fails for a reason that is no refusal while the same engine keeps running, its own watch timer ends the run within 5 seconds with "the engine stopped while the run's process was running", which misnames the cause.
- A start that failed after its mark was made leaves the run directory behind, as a lost run's does; the run ends as error with the true reason.

## 25. Built: the gate on structure (2026-12-03)

The engine now decides whether a run's change is ready, from structure alone, stores the verdict on the run, shows it, and reports it to the forge (16 §7). Calls made while building it are for the owner to check, and the limits are listed last.

- **What it decides, and when.** Whenever a result or an outcome is recorded, the same transaction writes a `run.gate` intent. Its carrying out reads version control for the result's commit and branch, outside any transaction, and only what the repository already holds: it never fetches and never asks the forge. Its record, in the transaction that marks the intent done, decides from the store's own latest state. If the run has since ended in error or been stopped, it clears any stored verdict. If the facts were read for a commit or branch that is no longer the run's latest result's, it stores nothing, since the later result wrote its own intent. Otherwise it stores the verdict, appends a `run.verdict` event, and, when the run has a result, writes a `run.status` intent. The verdict comes after the reply of `run.result` or `run.outcome`, a moment later, not inside it.
- **The reasons, in their fixed order.** The verdict is `ready`, or `held` with every reason. `no-result`: the run has no result, and no facts are checked. `not-on-branch`: the result's commit is not in this repository, or the branch resolves nowhere (the text names both refs tried), or the commit is not on the branch. `no-trailer`: the commit has no `Change:` trailer, or its values do not include `<pursuit>/<change>` exactly (the text says what it carries). Then, per acceptance item in the plan's order, at most one of `missing` (no outcome for it, or no result for an outcome to be for), `stale` (outcomes exist but none for the latest result's commit; the text names the commit of the newest) and `no-voucher` (outcomes for the latest result's commit exist but none names who vouched). An outcome satisfies its item when its commit is the latest result's and it names who vouched, whatever its verdict: passed, failed and judged all count, since judging the code is the harness's business (16 §4). Older outcomes are history and hold nothing. An outcome reported before the result counts when the result arrives with the same commit, and not otherwise. A change with no acceptance items lacks nothing. The acceptance items are those of the plan revision the run recorded (§23). Outcomes cannot be stored without a voucher, so `no-voucher` is only reachable in the pure function's tests.
- **Which refs.** The branch is the result's PR branch. The commit is on it when it is the tip of, or an ancestor of the tip of, `refs/heads/<branch>` or `refs/remotes/origin/<branch>`, whichever resolve. A commit pushed but never fetched shows as not on the branch until the checkout has it.
- **The trailer rule and its limit.** Version control's trailer read returns the newest non-merge commit reachable that carries the key, so the gate accepts the trailer only when that is the result's commit itself. A merge commit therefore never passes: it is held for having no `Change:` trailer.
- **Stored on the run.** Migration 0024, the only one, adds four nullable columns to `runs`: `verdict` (`ready` or `held`), `verdict_commit`, `verdict_reasons` (a JSON list, never null) and `verdict_at`. The store is at version 24. Only `internal/state/gate` reads and writes them.
- **What a reader sees.** `run.show` and `physa run show` carry the verdict: `ready` or `held` with the reasons' kinds, item numbers and texts, and its commit. A run that ended in error or was stopped shows `none` with no reasons. A run with no result shows `held` with `no-result`. A run whose latest result has no stored verdict yet, or an older one, shows `held` with one reason `undecided`, "not decided yet for the latest result". `physa run show` prints the texts and `--json` prints the reply. The existing `lacks` field is as it was. A reader never calls version control.
- **The commit status `physa/record`.** The `run.status` intent sets the status `physa/record` on the result's commit through the forge's optional status method (`success` when ready, with "The record is complete."; `pending` when held, with the first reason's text, cut to 140 characters, GitHub's limit). A failing forge fails the intent and its backoff retries it, never touching the stored verdict. With no forge, a forge without the method, or a run with no result, nothing is sent and that is no error. When it writes a status, the record first ends the older pending `run.status` intents of the same store and commit, each with its own `intent.done` event, so a retry still waiting cannot overwrite a newer status. The gate marks those rows itself, since `internal/state` (700 of 700) has no room for a call that ends an intent.
- **The hold bites only when a team asks for it.** The status is a report to the forge. A change is held on the forge only when a team requires the status `physa/record` in its branch protection. Physa never merges, closes or moves a PR out of draft, and never runs a team's checks or tests: the gate reads structure and nothing else.
- **Packages and their non-blank lines** at the end of this build, non-test Go: `internal/state/gate` 585 (new; the verdict, the facts, the two intents and the reader), `internal/state/run` 800 of 800 (from 777), `internal/forge` 230 (from 204), `internal/forge/github` 773 (from 736), `internal/workapi` 739 (from 725), `internal/runcli` 537 (from 526), `client/run` 170 of 300 (from 154). `internal/state/run` is at its budget, so its next change must cut scope first. `internal/engine/runs` and `internal/state` are unchanged in non-test Go.
- **Not built.** Nothing this section once listed: the loop, with its polling of the forge for merged PRs, is built (§26), and so is Needs you as a feature (§27).

Limits, known and left as they are:

- The stored verdict is keyed by commit, not branch. A second result with the same commit and another branch shows, and leaves on the forge, the first branch's verdict until its own intent is carried out, normally milliseconds.
- A run that is stopped or ends in error keeps its stored verdict columns until a later intent clears them, though the reader shows `none` at once. No status is on the forge for such a run, since it has no result.
- An intent that fails ten times fails for good. A status lost that way is sent again only with the next result or outcome on the run.
- Done `run.gate` and `run.status` intents are never deleted: two small rows per result or outcome.

## 26. Built: the loop (2026-12-03)

The engine now moves an opted-in pursuit from change to change: it starts a run for each change whose after changes have landed, looks at version control and the forge, records what landed or was abandoned, and starts the next (16 §1). People keep the merge: the loop never merges, closes, edits or moves a PR out of draft, and it only reads the forge. Calls made while building it are for the owner to check, and the limits are listed last. Five of them would have gone to the owner, had the build been able to ask: A3, A4, A5, A7 and A8 below.

- **What the loop does, and when.** A timer `drive.tick`, one per driven pursuit (its key is the pursuit's slug), fires every minute while the pursuit is driven and active. Its fire does no I/O: it writes one `drive.look` intent unless one is already pending for that pursuit, and sets itself again. The intent's carrying out, the look, runs with no transaction open and only reads: version control for what has landed (`progress.Landed`, from `Change:` trailers on the default branch), the forge for the state of each run's PR when the forge's next time has come, the harness binding, and the slots. Its record, in the transaction that marks the intent done, lands changes (the existing plan landing, so a pursuit whose every change has landed is done), stores the PR states the forge gave, records abandoned changes, moves the forge's backoff, then decides with a pure function (`internal/state/drive/decide`) which changes to start and starts each through the same command `run.start` uses. The decision and the run rows are one transaction on the store's one loop, so two looks cannot both start a change. A repeated look reads again and decides again from the store's latest state. The tick writes its time into the look's payload, and the look reads no other clock. A change is started when its after changes have landed, it has no unended run, no open PR from an earlier run, and nothing below holds it, in plan order and within the free slots.
- **Opting in.** `physa pursuit drive <slug>` turns the loop on for one active pursuit that has a plan, through the method `pursuit.drive`. It records who and when in the pursuit (`driven_by`, `driven_at`) with the event `pursuit.driven`, sets the tick, and prints each change with its state: `ready`, `running`, `landed` or `held: <reason>`. When the loop is already on it changes nothing and says who turned it on. It refuses a repo with no harness binding, a pursuit with no plan and one that is not active. A pursuit nobody opted in is never driven. In an agent's session the command is not refused (A4): who turned it on is recorded as `<agent> session, on behalf of <person>`, as `physa run stop` does. `physa pursuit show` prints `driven by <who> since <time>`.
- **What holds a change.** Each reason is a text the status shows. `after <change> has not landed`. `has an unended run`. `has an open PR from an earlier run: <url>`. `its PR merged and is not on the default branch here yet: <url>`. `abandoned: its PR was closed without merging and a person has not answered`. `its last run ended without a PR and a person has not said to run it again`. `no free slot`. A change held by a rule uses no slot. A PR whose state the forge never gave counts as open (A11), and so does one whose value is not an `https://` URL, which the loop never asks the forge about (A19).
- **Slots.** The default is `max(1, min(cores/2, memory in GiB/4))`, memory read from `/proc/meminfo` on Linux and cores alone elsewhere. A `slots` file in the settings directory, one positive whole number on its first non-blank line, overrides it and is read at each look; anything else in it is ignored. Live runs are this store's unended runs plus the runs the supervisor holds for other stores, so one machine's limit holds across repos (`internal/engine/slots`, and `Live` on the supervisor).
- **The forge.** The loop asks `gh pr view <url> --json state` (the forge's optional `PRState` method) for each run's PR of a change that has not landed, and stores `open`, `merged` or `closed` (closed without merging) with when it was seen, in `runs.pr_state` and `runs.pr_seen_at`, with the event `run.pr`. After a failure, or a rate limit, the forge waits 1 minute, doubling to 1 hour, or until the later time a rate limit names (rounded up to the second); a look that finds nothing to ask moves no backoff, and a state already seen is never lost to a failed ask. With no forge, or a forge without the method, nothing is asked, every PR counts as open, and a change with a PR is held until it lands.
- **Landing, and that the engine never fetches.** A change lands when version control here shows its `Change:` trailer on the default branch, with or without a forge, through the same plan landing as before. The engine never fetches (A7): in a repo with a remote the default branch is the remote's as last fetched, so a change merged on the forge lands, and the changes after it start, only once the checkout has the commit. Until then the change is stored as merged and held with the reason above.
- **Abandoned changes.** A run whose PR the forge says was closed without merging makes its change abandoned: one Needs you item of the kind `abandoned` for the pursuit's person (naming the change, the PR and the command to answer) and the event `change.abandoned`. The loop starts no new run of that change until a person answers with `physa pursuit drive <slug> --again <change>` (method `pursuit.again`, A5). It ends the open item with who answered, stamps the change so only a run after it counts as new, and appends `change.again`. Only a person may: an agent's session is refused, and `workapi.PersonOnly` lists it. It also releases a change held for ending without a PR (A3). It is refused for a change that is not waiting on a person.
- **Restarts.** Everything the loop needs is in the store. After a restart the pursuit's tick is set again, and the loop starts no second run of a change while its first run is unended or its PR is open. A run the stopped engine held is ended as error by the watch timer (§24), and the change is then held for having ended without a PR until a person says `--again`.
- **Keeping the engine up.** While a driven pursuit is active its tick is due within a minute, so the engine does not exit idle. The look deletes the tick when it finds the pursuit no longer driven and active, and right after its own landing set the pursuit done; a pursuit stopped between looks ends it at the tick's next fire.
- **The store.** Migration 0025 adds columns and no table: on `pursuits` `driven_by`, `driven_at`, `drive_forge_failures` and `drive_forge_next_at`; on `runs` `pr_state` and `pr_seen_at`; on `changes` `again_at` and `again_run`; and it rebuilds `needs_you` with the kind `abandoned` and the columns `change_id`, `run_id` and `done_by`. The store is at version 25. Only `internal/state/drive` writes the new columns, `runs`' included (0024 already made one such exception). Done looks are deleted after a day by the next look's record; failed ones are kept.
- **The methods, events and intents.** Methods `pursuit.drive` and `pursuit.again`, in `internal/workapi/driveapi`. Timer `drive.tick`, intent `drive.look`. Events `pursuit.driven`, `run.pr`, `change.abandoned` and `change.again`, and each look's own `intent.done`.
- **Packages and their non-blank lines** at the end of this build, non-test Go: `internal/state/drive` 718 of 800 (new), `internal/state/drive/look` 183 (new; the look's carrying out), `internal/state/drive/decide` 90 (new; the pure choice), `internal/workapi/driveapi` 97 (new), `internal/engine/slots` 57 (new), `internal/engine/runs/spec` 69 (new; the spec file's code, moved out of `internal/engine/runs` to make room), `internal/engine/runs` 746 (from 794; the supervisor's `Live`), `internal/workapi` 792 of 800 (from 739), `internal/pursuitcli` 798 of 800 (from 721), `internal/forge` 249 (from 230), `internal/forge/github` 799 of 800 (from 773), `client` 455 of 500 (from 424) and `internal/enginecli` 392 of 400 (unchanged). `internal/state/run`, `internal/state`, `internal/engine`, `internal/vcs/git`, `tools/codecheck` and `cmd/physa`'s non-test files are unchanged. `internal/pursuitcli`, `internal/workapi` and `internal/forge/github` have almost no room left, so their next change must cut scope or use a subpackage first.

Calls made while building it, for the owner to check (the plan's choices A1 to A20, then what was chosen as the tasks were built; A21 and A22 are the plan reviews' two later fixes):

- **A1.** The look's record decides and starts runs through a submitter that runs on its own open transaction, so the decision and the run rows are one transaction and `internal/state/run` does not change.
- **A2.** The loop's state is columns in migration 0025, and no new table.
- **A3 (would have gone to the owner).** A change whose last run ended without a PR (error, or stopped by a person) is held until a person says to run it again. The plan's words would start a new run at once, which restarts a run a person just stopped and can start runs without end. Since §27 (2026-12-20), a run that ended in error adds one Needs you item of the kind `error`, naming `--again`; a run a person stopped still adds none, and its hold shows only in `physa pursuit drive`'s output.
- **A4 (would have gone to the owner).** `physa pursuit drive` is not refused in an agent's session, so an agent's session may turn the loop on. Who did is recorded as `<agent> session, on behalf of <person>`.
- **A5 (would have gone to the owner).** The answer to an abandoned change is `physa pursuit drive <slug> --again <change>`, a person's alone, and nothing answers on a person's behalf.
- **A6.** The slots' default and file, and how live runs are counted, as above.
- **A7 (would have gone to the owner).** A change merged on the forge but not yet in the checkout is stored as merged, held, and lands when version control here has the trailer. The engine does not fetch.
- **A8 (would have gone to the owner).** The map's engine rule `landed-from-forge` reads "A change has landed only when the forge says its PR merged". The engine lands a change from version control's `Change:` trailer, with or without a forge (03 §20), so the rule's wording and the code differ. The map was not edited: the rule or the code wants the owner's look.
- **A9.** The tick is every minute per driven pursuit; each look reads version control and asks the forge when its time has come.
- **A10.** No way to stop driving is built; `physa pursuit stop` ends it. `--off` is proposed.
- **A11.** A PR whose state was never seen counts as open.
- **A12.** The engine tests are in `internal/runcli/drive_test.go`, and the state-level tests in `internal/state/drive`.
- **A13.** Tests were written with each change, the pure choice's first, with a fake clock for the state and polling with a deadline for the engine.
- **A14.** No prerequisite was missing.
- **A15.** The tick writes its time into the look's payload, and the look's carrying out reads no other clock, so a fake clock can test the backoff.
- **A16.** Each change's files were named exactly, so the code moved to `internal/engine/runs/spec` could be made.
- **A17.** The work was built in waves of one change each, one after another, so none compiled against a package another was editing.
- **A18.** Each look's record deletes the pursuit's done looks finished more than a day before; failed ones are kept.
- **A19.** The loop asks the forge only about a PR whose value starts with `https://`; the look refuses a payload with any other, so a harness-supplied value never reaches `gh` as an argument.
- **A20.** The pure choice lives in its own package, `internal/state/drive/decide`, and the look's carrying out in `internal/state/drive/look`, to keep each package within its budget.
- **A21.** A look with no PR to ask moves no backoff, since the loop asks only about PRs of changes that have not landed.
- **A22.** The engine carries its settings directory to the loop, so the slots file is read from the directory the engine runs in.
- **Reading the forge's state.** The state is mapped from `gh`'s output lower-cased, and only `open`, `merged` and `closed` are accepted; anything else is an error quoting what `gh` printed.
- **A state from the forge is stored only if the run still names that URL.** A later result may have replaced the PR while the look was reading, and the earlier PR's state must not be written onto the new one.
- **"Already driven" is checked before "not active".** A driven pursuit that has since become done or stopped answers that the loop is on and writes nothing.
- **`--again` needs a planned change.** It refuses a change that is not in the plan, and does not need the pursuit to be active: on a done pursuit it is refused as not waiting, and on a stopped one it ends the item and starts nothing.
- **Status calls a change `running`** whenever it has an unended run, even one started by hand whose after changes have not landed: the run is the fact.
- **Only the first non-blank line of the slots file counts.** If it is not a positive whole number the file is ignored, even when a later line holds one.
- **The forge's time is stored to the whole second**, rounded up, so the forge is never asked early.
- **Who the loop's Needs you item names.** The pursuit's person.
- **The look's bind error** is stored as the API's error text, so it reads `bad_request: the repo has no harness binding: ...`.

Limits, known and left as they are:

- Slots counted across repos can be passed when two repos decide at once (A6). A run counts for other repos only once the supervisor holds it, a moment after its look is recorded, so each repo deciding in that moment can start up to its own free count. The extra runs stay until they end. Way out: wait for them, or stop one with `physa run stop`; a later change may count started runs in one place.
- There is no way to stop driving (A10) short of `physa pursuit stop`. Way out: `physa pursuit drive <slug> --off`, proposed.
- A change whose last run ended without a PR is held (A3). Since §27, a run that ended in error adds one Needs you item; one a person stopped adds none, and its hold shows only in `physa pursuit drive`'s output. The hold follows every engine restart, because the watch timer ends a run the stopped engine held as error. Way out: `--again <change>`.
- The engine never fetches (A7). A merged change lands, and the changes after it start, only once someone fetches. A merge that drops the `Change:` trailer, such as a squash that rewrites the message, never lands: the change stays held as merged and `--again` does not release it. Way out: a commit on the default branch carrying the trailer, or `physa pursuit stop`. Fetching before a look is the owner's call.
- A run that never ends, made by hand with `run.create`, holds a slot for good. Way out: `physa run stop <run>`.
- A later result that replaces a run's PR keeps the state seen for the earlier PR. A PR closed and later reopened is not asked about again. Way out for both: none built; a person answers with `--again` or stops the pursuit.
- An engine whose `--idle` is shorter than the tick can exit between ticks. Way out: an idle time longer than a minute, which is the default's case.
- Each look appends one `intent.done` event, 1,440 a day per driven pursuit, kept 90 days. Way out: the events' retention, or a slower tick in a later change.
- A PR the forge can never read, or whose value is not an `https://` URL, stays unseen and holds its change until it lands or the pursuit is stopped; `--again` does not release it.
- A binding that breaks after opting in stops new runs and shows only in the look's result and the engine's log; `physa pursuit drive` still shows the change as `ready`. Way out: mend the binding (`physa harness check`).
- A failed look that fails ten times fails for good, as any intent does, and its pursuit is looked at again by the next tick, which writes a new look since none is pending. Failed looks are kept as evidence.
- Parallel runs of one repo share its checkout below level 3 (16 §3). Slots bound how many, not whether they collide. Way out: a harness that works in its own worktree, or a slots file of 1.
- A pursuit stopped while it has an open abandoned Needs you item keeps that item open, since the loop stores nothing for a pursuit that is not active. A person can still end it with `--again`.
- Within one look a change whose start the store refuses still counts against that look's free slots, so one fewer change may start in that look; the next look starts it. No refusal is reachable today with a loaded binding and a planned change.
- `internal/pursuitcli` has 2 lines of budget left, `internal/workapi` 8 and `internal/forge/github` 1.
- In a store opened by an engine from `workapi.Methods`, with no supervisor, `pursuit.drive` replies internal: the loop needs the supervisor.

## 27. Built: Needs you (2026-12-20)

Asks from a run, stalled runs and runs ended in error now land in Needs you, a person answers an ask from their own terminal, and the run gets the answer as a file (16 §1, §7). This builds the change `needs-you` of the pursuit `engine-runs-work`, plan revision 5. Calls made while building it are for the owner to check, and the limits are listed last.

- **An ask blocks its run.** `run.ask` on a run that has not ended stores the ask, adds one Needs you item of the kind `ask` for the pursuit's person (naming the run, the change and the ask's text) and sets the run's state to `blocked`, in one transaction. While the run has an open ask its state stays `blocked`: a later report of `working`, `blocked` or `done` is stored as the event `run.state`, saying what was reported and what was kept, and changes no state; `error` still ends the run. The state the harness last reported is kept in `runs.reported_state`, and when the run's last open ask is answered its state becomes that one, `working` when none was reported. A state reported again while an ask is open, a second or more later, appends `run.progress` instead of `run.state`: the store refuses a transaction that changes a row and appends no event (§5), and stamping progress changes a row. An ask on a run that has ended is stored on its record as §23 says, with no item and no block, and the reply has no `waits`, so `physa run ask` prints `The run has ended, so nobody is asked.`; on a run that has not ended the reply carries `"waits": true` and the command prints the ask's number and where the answer will go.
- **The answer.** `physa run answer <ask> <text>` (method `run.answer`, the eleventh run method) stores a person's answer on the ask with who gave it and when (`run_asks.answer`, `answered_by`, `answered_at`), ends the ask's item naming them, appends `run.answered` and writes a `run.answer` intent, in one transaction. The ask's number is the one `physa run ask` and `physa needs-you` print. It is a person's alone: `workapi.PersonOnly` lists it, the CLI refuses it inside an agent's session and inside a run (`PHYSA_RUN` set) before any engine is reached, and `physa api call` refuses it inside a run too. An empty answer, an unknown ask, an ask already answered (naming who and when) and an ask of a run that has ended (naming how it ended) are refused, and nothing is stored. Nothing in Physa makes up, defaults or times out an answer. `physa run show` prints each ask with `unanswered` or `answered by <who> at <when>: <answer>`.
- **The answer's file.** The intent `run.answer` writes `<store dir>/runs/<run>/answer-<ask>.json`, one file per ask, named by the ask's number, in the run's directory, the one its spec file is in, so a harness finds it in the directory `PHYSA_SPEC` is in. The file is one JSON object, indented by two spaces and ending in a newline, its time RFC 3339 in UTC:

  ```json
  {
    "run": 4,
    "ask": 7,
    "question": "Should quiet also hide warnings?",
    "answer": "Yes, hide warnings too.",
    "answered_by": "ann",
    "answered_at": "2026-12-20T10:30:00Z"
  }
  ```

  `question` holds the ask's text, as the wire field of `run.ask` does. The file is written whole or not at all: to a temporary file `.answer-*.tmp` in the same directory, set to mode 0600, then renamed to its name. Its Repeat text: "The same answer is written to the same name by a rename, so a repeat leaves the same file." The intent's payload carries everything the file needs, so carrying it out reads no store. It never makes the run's directory: when the directory is gone (the run ended and its directory was removed), the intent is done with the result `no run directory`, since nobody is left to read the answer.
- **The bound commands are not run here.** The bound asks command is never run to deliver an answer, and neither is the bound outcome command: in 16 §2 both are report commands, the harness telling Physa, and running them is the next change, `run-reports`. Nothing was added to the contract of 16 §2.
- **Calls.** A call is not an item of its own. The read lists each call of a run that has not ended, from the run's record, as the kind `call`, labelled `the harness of run N, on behalf of <person>`. Nothing marks it accepted, and nobody is waited on for it. A call leaves the list when its run ends, and stays on the run's record.
- **Stalls.** `[run] stall` in `.physa/harness.toml` sets how long a run may make no progress, as a Go duration such as `"30m"`; with none the default is 30 minutes (`binding.DefaultStall`). `physa harness check` reads it, names a zero, negative or unreadable one as a problem with its line, and at level 1 or more prints `Stalled after 30m0s without progress (the default).` or the time set; `--json` is unchanged. The stall time is read from the binding at the run's start and rides on `run.start`'s payload and its watch timer's (`stall`, in nanoseconds, left out for the default). Progress is any report on the run (a state, a repeated one included, an ask, a call, a finding, an outcome or its first result) and any output on its terminal, as §7.2 defines it; an answer is a person's act and is not the run's progress. Each time is kept where it is made: the run's start in `runs.started_at`; each report stamps `runs.progress_at`, to the whole second, in the report's own transaction; the last terminal output is kept only in the supervisor's memory, read by the state's clock after each read of the terminal that returned bytes. The watch timer `run.watch` (every 5 seconds, §24) now checks each run its supervisor holds: on its transaction it compares the latest of the three with now, with no store write per terminal read and no slow work in its fire. A run with no progress for the stall time gets one item of the kind `stall` for the pursuit's person, with the event `run.stalled`, its text naming how long and `physa run stop N`. Progress after the item was raised ends it with nobody named and the event `run.unstalled`; a second quiet time adds a second item. A run that has ended never stalls.
- **Runs ended in error.** A run that ends in error by any path gets exactly one item of the kind `error`, in the transaction that ends it: a harness's `error`, an invalid result after its process exited, a start that could not be made, a run whose engine stopped while it ran, and a start never carried out. Its text names the run, the change, the end reason, and how to run it again: `physa pursuit drive <pursuit> --again <change>` when the pursuit is driven, else `physa run start <pursuit> <change>`. A run a person stopped (`stopped`) and a run with a result get none, and neither does a run whose change had already landed or left the plan when it ended: those end a change's error items, so an item added afterwards could never be ended. Its error stays on its record.
- **What ends each item.** The end of a run ends its open `ask` and `stall` items with nobody named, in the same transaction; its asks stay unanswered on its record. An `ask` item also ends at its answer, naming the person. A `stall` item also ends at the run's next progress. An `error` item ends when a later run of the same change is started or created (nobody named), when a person says `physa pursuit drive <pursuit> --again <change>` (naming them; `--again` now ends the change's open error items with its abandoned ones), or when the change lands or leaves the plan (nobody named). An `abandoned` item ends as §26 says. Appetite and circuit breaker items are ended by nothing built so far.
- **The read.** `needs_you.list` takes `repo` and replies `items`, never null: every open item of this repo's store, of every kind, and the calls of runs that have not ended, newest first. Each item has `kind`, `person` (who it waits on), `pursuit`, and where they apply `change`, `run`, `ask`, `text`, `made_by` (a call's) and `how_to` (`physa run answer <ask> <text>` for an ask, `physa run stop <run>` for a stall), and `at`. It writes nothing and adds no event. `physa needs-you [--json]`, a top-level command open to agents, prints one block per item, titled by its kind, or `Nothing needs you.`
- **`asks_open`.** `pursuit.show`'s progress fact `asks_open`, always 0 until now, counts the pursuit's open `ask` items, so an answered ask and an ask of an ended run are not counted.
- **The store.** Migration 0026 rebuilds `needs_you` with the kinds `ask`, `stall` and `error` beside `appetite`, `breaker` and `abandoned`, and the column `ask_id`, keeping every row and its id; adds `answer`, `answered_by` and `answered_at` to `run_asks`, and `progress_at` and `reported_state` to `runs`. No table is added. The store is at version 26. Only `internal/state/needsyou` writes the new kinds and columns.
- **Where the writes go.** `internal/state/needsyou` wraps each command of `internal/state/run` on one transaction, adding the items, the block, the progress stamp and the ends, as `internal/state/drive` composes `run.Start` (§26 A1). Every caller that writes a run (`internal/workapi`, `internal/engine/runs`, `internal/state/drive`) calls the wrapper, never `internal/state/run`'s writes directly. This reads differently from §24, whose supervisor writes through `internal/state/run` (A1) and whose watch timer only keeps the engine up and ends lost runs: the supervisor now writes through `internal/state/needsyou`, and the timer also checks for a stall. `internal/state/run` changed only to make room (the run's spec read moved to `internal/engine/runs/spec` as `spec.Of`) and to carry the stall time, the answer on an ask's record, and the exported `Ending`.
- **The methods, events and intent.** Methods `run.answer` and `needs_you.list`, in `internal/workapi/needsapi`. Events `run.answered`, `run.progress`, `run.stalled` and `run.unstalled`. Intent `run.answer`. No new timer: `run.watch` does the stall check.
- **Packages and their non-blank lines** at the end of this build, non-test Go, as `tools/codecheck` counts them: `internal/state/needsyou` 633 (new; the items, the answer and the stall check), `internal/state/needsyou/answerfile` 109 (new; the answer's file and its intent), `internal/state/needsyou/list` 106 (new; the read), `internal/workapi/needsapi` 73 (new), `internal/workapi/runout` 70 (new; the run methods' wire conversions, moved out of `internal/workapi` to make room), `internal/runcli/needscli` 125 (new; `physa needs-you`), `internal/state/run` 791 of 800 (from 800), `internal/engine/runs` 791 of 800 (from 746), `internal/engine/runs/spec` 98 (from 69), `internal/state/drive` 727 (from 718), `internal/state/drive/look` 184 (from 183), `internal/state/plan` 667 (from 647), `internal/workapi` 767 (from 792), `internal/runcli` 630 (from 537), `internal/binding` 375 (from 339), `internal/harnesscli` 90 (from 78), `internal/enginecli` 397 of 400 (from 392), `client` 476 of 500 (from 455) and `client/run` 190 of 300 (from 170). `internal/state` (700 of 700), `internal/engine` (400 of 400), `internal/store` (624; the migration is SQL), `internal/pursuitcli` (798 of 800), `tools/codecheck` and `cmd/physa` (795; one line changed) are unchanged in size. `internal/engine/runs` has 9 lines left, `internal/state/run` 9 and `internal/enginecli` 3.

Calls made while building it, for the owner to check (the plan's choices A1 to A29, then what was chosen as the tasks were built). Eight would have gone to the owner, had the build been able to ask: A2, A6, A7, A8, A10, A11, A16 and A20. Acceptance 7 asks for two of them to be put plainly, and they are:

- **The default stall time is 30 minutes, against the 15 of §7.2, Q8 and the engine decision `stalls-need-you`.** Plan revision 5 set 30. §7.2 and Q8 keep their 15 as written, with a note pointing here; the map was not edited.
- **Terminal output counts as progress, which is a judgment.** §7.2 names output among the signs of progress, and plan revision 5 says "no output on its terminal and no report of any kind". A harness that only writes to its terminal, a spinner included, therefore never stalls.

The rest, the one that changes what a person sees first:

- **A8 (would have gone to the owner).** A call shows in Needs you only while its run has not ended, so a run that ends at its PR takes its calls off the list at the moment a person is most likely to look, and they are then only on the run's record (`physa run show`). Each is labelled "made by the harness of run N, on behalf of <person>", no Needs you row is written for it, and nothing says it was accepted: the smallest rule, and the store keeps no maker beyond "the harness".
- **A1.** `internal/state/needsyou` wraps `internal/state/run`'s commands on one transaction, since `internal/state/run` was at 800 of 800.
- **A2 (would have gone to the owner).** While a run has an open ask its state stays `blocked`, whatever the harness reports, `error` aside; the last answer returns it to the state the harness last reported, `working` when none.
- **A3.** The supervisor still skips a 7501 state equal to the last one it sent; `reported_state` makes that safe.
- **A4.** An ask on an ended run is stored with no item and no block, and the reply says it waits for nobody.
- **A5.** `physa run answer <ask> <text>`, method `run.answer`, a person's alone, with the refusals above.
- **A6 (would have gone to the owner).** The answer's file: its place, name, JSON shape, mode, the rename, and that the intent never makes the directory, as above.
- **A7 (would have gone to the owner).** A run made by `run.create` has no run directory and no watch timer: its ask blocks it and lands in Needs you, its answer is stored and shown by `physa run show`, but no file is written and it never stalls. The plan's "an answer always goes back to the run as a file" does not hold for such a run. `physa run stop` is its way out.
- **A9.** How the stall time travels and where each time of progress is kept, as above: no store write per terminal read, no slow work in the timer's fire.
- **A10 (would have gone to the owner).** A run blocked on an ask also stalls when it makes no progress for the stall time, so it can hold an ask item and a stall item at once; an answer is not the run's progress.
- **A11 (would have gone to the owner).** What ends an error item: a later run of the change, `--again`, or the change landing or leaving the plan. Every error item can be ended, since a person can always start a run of a planned change.
- **A12.** A run's end ends its open ask and stall items with nobody named.
- **A13.** The read is `needs_you.list` and `physa needs-you`, over this repo's store only.
- **A14.** One migration, 0026, and no new table.
- **A15.** `physa harness check` reads `[run] stall` as above, with a new problem kind `BadDuration`.
- **A16 (would have gone to the owner).** A harness-reported `blocked` with no ask adds no item. §7.3 and 16 §1 send a blocked run to Needs you; this change does so only through an ask or a stall.
- **A17.** Tests were written with each task: state-level tests with a fake clock, supervisor tests that fire the watch timer by hand, engine tests in `internal/runcli` with a real engine in a scratch directory.
- **A18.** No prerequisite was missing; the store was at version 25.
- **A19, A22.** Tasks that edit packages another compiles against ran one after another, one per wave.
- **A20 (would have gone to the owner).** `physa run answer` is refused when `PHYSA_RUN` is set, as well as in an agent's session, because the engine takes the agent-session markers out of a run's environment and a harness's own process would otherwise be recorded as the person.
- **A21.** Appetite and circuit breaker items are listed as they are, though nothing built ends them.
- **A23 to A29.** The plan reviews' fixes: `internal/workapi`'s run conversions moved to `internal/workapi/runout` to make room, the read in its own package, the state work split in three, the person's commands tested through injected environments rather than run by hand, an ask open exactly when its item is, `physa api call` refusing person-only methods inside a run, and the word check reading added lines only.
- **The stall key's problem text.** `line N: run.stall: "0s" is not a time above zero: write it like "30m"`, or `is not a time` for one that cannot be read; `DefaultStall` lives in `internal/binding` and the engine reads the same value.
- **`run.progress` (would have gone to the owner, had the plan seen it).** The plan asked that a state repeated while an ask is open add no event and still stamp progress; the store's rule that a changed row needs an event makes both impossible, so progress won and such a repeat appends `run.progress` (never `run.state`). Within one second, with no stderr tail, it writes nothing. Whether a kept repeat should cost an event, or the store's rule should change, is the owner's.
- **An ask with no item.** Only an ask whose item was open restores the run's state when answered, so an ask stored before 0026, which has no item and never blocked, changes no state when answered; it can still be answered, and its file written.
- **Refusal order and wording.** Empty answer, nobody named, unknown ask, already answered, run ended; an ask answered on a run that has since ended says it was answered. Every text is the build's, and the owner may reword it.
- **The error item.** Added only when the run has no error item at all, open or ended, so never twice; "driven" is read at the run's end.
- **The stall item.** It ends only when progress is strictly after the second it was raised; a starting run the supervisor holds is checked too, and a run whose start is only pending is not.
- **The last terminal output** is an atomic value on the held run, set before the reports of that read are queued, so the timer's fire never takes a lock the terminal's reader holds.
- **The wire.** `run.answer` replies `{run, ask, answer, answered_by, answered_at, state}`, with no path of the file; an item on the wire has ten fields and no item id; `waits` appears only on an ask that waits.
- **`run.ask`'s description** now reads "Records an ask: the harness asks a person, and the run waits for the answer."
- **The commands.** `physa run answer` checks its arguments before the agent's session, so its usage errors read the same everywhere; it sends the person as `Who` names them, with no "on behalf of". `physa run show` shows no ask number (a report's id is never shown there); `physa run ask` and `physa needs-you` do. `runcli.Commands` returns the run group and `physa needs-you`, so `cmd/physa` changed one line.

Limits, known and left as they are, each with its way out:

- A run made by `run.create` has no answer file and never stalls (A7). Way out: `physa run show` shows the answer; `physa run stop` ends it.
- A harness-reported `blocked` with no ask adds no item until the run stalls (A16). Way out: the harness reports an ask; a later change may add an item for it.
- A run blocked on an ask also stalls (A10), so a person may see an ask item and a stall item for one run. Way out: answer the ask; the next report ends the stall item.
- A call leaves the list when its run ends (A8), and nobody checks or sends it back here. Way out: `physa run show <run>` lists every call; sending a call back is not built.
- Sending a call back, notifications, an autonomy policy, an arbiter and restarting a stalled run (§7.2, §9) are not built. Way out: later changes.
- The read covers one repo's store (A13). Way out: `physa needs-you` in each repo; a read across the repos the engine knows is a later change.
- A harness that redraws its terminal while idle, a spinner for one, never stalls, since terminal output is progress. Way out: `physa run stop`, or a harness that stops drawing when idle; the owner may rule that output is not progress.
- A run that ends at its PR with an open ask keeps the stored state `blocked`; its end time says it is over, and its ask item ends with it.
- Stopping or restarting the engine ends every live run in error (§24 A3), so each leaves an error item. Way out: `--again` or a later run ends it.
- An error item of a pursuit that is not driven has no dismissal: only a later run of the change, its landing or a replan that drops it ends it. Way out: `physa run start <pursuit> <change>`, which the item names.
- Appetite and circuit breaker items are ended by nothing built so far, so the read lists them for good (A21). Way out: the change that ends them.
- `physa run answer` is refused inside a run and an agent's session, but a direct call of the method `run.answer` over the engine's socket is not, since the engine cannot tell who calls (A20). Way out: none in the engine; a person's identity on the API is a later change.
- Acceptance 4's stall is tested with the stall time on the start's payload, and the binding's key in its own tests: no single test goes from the file to the item. Way out: an engine test that binds `[run] stall` and waits on a faked clock.
- The supervisor skips a repeated 7501 state, so for a run in the engine's terminal such a repeat counts as progress only as terminal output: the two are one mechanism there. A harness that repeats a state through `physa run state` stamps progress itself, and appends `run.progress` while an ask is open.
- `physa pursuit show` prints `asks open     none yet` when the count is 0, wording left as it was, since `internal/pursuitcli` has 2 lines of room.
- A run a harness left `blocked` before migration 0026 has no `reported_state`; if it asks and is answered, it becomes `working`. Way out: the harness reports its state again.
- The last terminal output time is lost with the engine. It costs nothing, since a run whose engine stopped ends in error at the next engine's first firing.
- A kept state repeated while an ask is open costs one `run.progress` event per second it moves the stamp. Way out: the owner's call above.
- The map's engine decision `stalls-need-you` says 15 minutes and a restart a team may allow, and the engine rule `run-one-change` says a blocked run goes to Needs you and waits, while a run blocked with no ask lands there only when it stalls (A16), and a run ended in error is the one that gets an item. The map was not edited and wants the owner's look.
