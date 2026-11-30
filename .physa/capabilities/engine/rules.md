# Engine · Rules

## Contents

- [The engine never judges](#the-engine-never-judges)
- [The engine owns gates, identity and records](#the-engine-owns-gates-identity-and-records)
- [A run is one change and ends at an open PR](#a-run-is-one-change-and-ends-at-an-open-pr)
- [People merge; the engine never does](#people-merge-the-engine-never-does)
- [The forge says when a change has landed](#the-forge-says-when-a-change-has-landed)
- [A change starts when the changes it comes after have landed](#a-change-starts-when-the-changes-it-comes-after-have-landed)
- [A change's commit names its change](#a-changes-commit-names-its-change)
- [Every acceptance item has an outcome for the exact commit](#every-acceptance-item-has-an-outcome-for-the-exact-commit)
- [Every outcome says who vouched for it](#every-outcome-says-who-vouched-for-it)
- [The engine supervises its own sessions](#the-engine-supervises-its-own-sessions)
- [Count "needed a person"](#count-needed-a-person)
- [Run records never enter the map](#run-records-never-enter-the-map)
- [Migrations are numbered once, with no gaps](#migrations-are-numbered-once-with-no-gaps)

## Entries

### The engine never judges
`engine-no-judgment` · from docs/vision.md
The engine moves work, enforces appetites, circuit breakers and gates, supervises runs and keeps the record. Judgment belongs to agents and people.
Because: "the daemon should be dumb but durable" (the owner, about Rhiza).

### The engine owns gates, identity and records
`engine-owns-gates` · from docs/architecture/16-engine-runs-work.md
The engine owns the gates on structure: a change is ready only when its record is complete (its commit carries its change, every acceptance item has an outcome for that commit), and every claim carries who made it. The engine never runs a team's code.
Because: the owner, "We're responsible for the structure not functionality of their code": Physa enforces what its own records depend on, and trust comes from the evidence that follows.

### A run is one change and ends at an open PR
`run-one-change` · from docs/architecture/16-engine-runs-work.md
The engine starts one run of the team's harness for one change. A run ends with a PR open, failed or blocked; a blocked run goes to Needs you and waits.
Because: a run is one change, as the glossary's Run says, and what comes after an open PR is people's (16 §1).

### People merge; the engine never does
`people-merge` · from docs/architecture/16-engine-runs-work.md
The engine never merges a PR. People review it and merge it.
Because: people keep the merge; the owner, "this changes with earned releases" (16 §1, §8).

### The forge says when a change has landed
`landed-from-forge` · from docs/architecture/16-engine-runs-work.md
A change has landed only when the forge says its PR merged. The engine learns it by polling the forge, with backoff, and stays up while any pursuit has work pending.
Because: people merge outside the engine, so the forge is the one place that knows (16 §1).

### A change starts when the changes it comes after have landed
`starts-after-landed` · from docs/architecture/16-engine-runs-work.md
The engine starts a change's run only when every change its plan puts it after has landed. Changes that don't wait on each other run side by side, within the machine's slots. When every change has landed, the pursuit is done.
Because: no person or orchestrating agent should have to start runs or move a pursuit to its next change (16 §1).

### A change's commit names its change
`commit-names-change` · from docs/architecture/16-engine-runs-work.md
A change is ready only when its commit exists and belongs to the change, shown by its `Change:` trailer. Without it the engine holds the change, out of draft or unmerged as the team's rules say.
Because: Physa enforces what its own records depend on, and a pursuit's progress depends on knowing which planned change a commit is (16 §4).

### Every acceptance item has an outcome for the exact commit
`outcome-per-item` · from docs/architecture/16-engine-runs-work.md
A change is ready only when each of its acceptance items has a reported outcome (passed, failed or judged) for its exact commit. An outcome for another commit is stale and doesn't count. An item written as prose is reported as judged, never as passed.
Because: reporting is what's strict; whether the code works is the harness's business (16 §4).

### Every outcome says who vouched for it
`outcome-voucher` · from docs/architecture/16-engine-runs-work.md
An outcome counts only when it names who vouched for it. The engine records that name with the outcome.
Because: every claim carries who made it, and trust comes afterwards, from the evidence Physa already measures (16 §4).

### The engine supervises its own sessions
`built-in-supervision` · from docs/research/rhiza-v1-lessons.md
Stall detection, resource limits and session cleanup belong to the engine.
Because: Rhiza needed watch, stall and cleanup scripts around it, and five resource incidents in 17 days.

### Count "needed a person"
`count-interventions` · from docs/research/rhiza-v1-lessons.md
Every time a person had to step in to keep work moving is counted, from the first run.
Because: "no orchestrator" was Rhiza's goal six times and was never measured until the end.

### Run records never enter the map
`no-run-records` · from docs/research/rhiza-v1-model-audit.md
Runs, sessions and their evidence live in the engine's store and expire.
Because: 76% of Rhiza's model was agent activity.

### Migrations are numbered once, with no gaps
`migrations-numbered-once` · from docs/architecture/03-engine-and-store.md
The store's schema changes are numbered migrations, applied in order when it opens. Their numbers run 1, 2, 3 with none shared and none missing; otherwise opening the store fails and names the files.
Because: a second file with a number already applied would be skipped without a word, leaving the schema behind the code.
