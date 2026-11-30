# Harnesses · Rules

## Contents

- [Physa reaches a harness only through the contract](#physa-reaches-a-harness-only-through-the-contract)
- [The contract is files, environment, JSON and exit codes](#the-contract-is-files-environment-json-and-exit-codes)
- [A file in the repo binds the contract to the team's commands](#a-file-in-the-repo-binds-the-contract-to-the-teams-commands)
- [A team takes the levels it wants](#a-team-takes-the-levels-it-wants)
- [Physa runs a harness's roles only at level 3](#physa-runs-a-harnesss-roles-only-at-level-3)
- [What a harness reports is the harness's word](#what-a-harness-reports-is-the-harnesss-word)
- [The core never imports a plugin](#the-core-never-imports-a-plugin)

## Entries

### Physa reaches a harness only through the contract
`contract-only` · from docs/architecture/16-engine-runs-work.md
Physa calls a harness's start, result and stop, and listens for what it reports: state, asks, calls, findings and an outcome per acceptance item. It never reaches inside a harness or changes its files. Whatever meets the contract is a harness: dharness, a shell script, a person with a checklist.
Because: the owner, "Let's think about this as an API with strict boundaries. How do we define what Physa's API is and what a harness must do to satisfy the API." (16 §2)

### The contract is files, environment, JSON and exit codes
`contract-plain-parts` · from docs/architecture/16-engine-runs-work.md
Start receives the run, the change and the path of the change's file in its environment. Result prints one JSON object naming the branch, the full commit and the PR, and exits 0 only when that JSON is valid; any other exit is an error, with its stderr kept on the run's record. Nothing in the contract needs a library, a language or a particular agent.
Because: any language and any agent can meet it (16 §2).

### A file in the repo binds the contract to the team's commands
`bound-by-file` · from docs/architecture/16-engine-runs-work.md
A TOML file in the team's repo names the team's own command for each thing Physa calls and each report it listens for. Binding a harness changes nothing in the harness.
Because: a team's working harness has to fit as it is; dharness is bound unchanged (16 §2).

### A team takes the levels it wants
`harness-levels` · from docs/architecture/16-engine-runs-work.md
Level 0 is work by hand, with `Change:` from the hook. Level 1 adds start, result and an outcome per acceptance item. Level 2 adds reports: asks, calls and findings. Level 3 gives Physa a role per kind to run. A team stops at any level, and each run records the level it ran at.
Because: there is no one path every harness must take, and a recorded level lets stakes later require a higher one (16 §3).

### Physa runs a harness's roles only at level 3
`roles-at-level-three` · from docs/architecture/16-engine-runs-work.md
Physa runs roles one by one (conduct, build, check, fix), with isolation between them, only for a team that chose level 3. Below it, worktrees, databases, branches, PR style and draft-or-not belong to the harness and the team, never to Physa.
Because: a harness that wants Physa to run its roles opts in; running roles is the deepest level, not the way in (16 §3, §4, §8).

### What a harness reports is the harness's word
`harness-word` · from docs/architecture/16-engine-runs-work.md
Physa records a finding as the word of the check that reported it, and an outcome with who vouched for it. It never checks again what a harness has already checked, and never runs a team's code or tests.
Because: the owner, "Why is physa bothering verifying what a harness has already verified? That's the harness's business." (16 §4)

### The core never imports a plugin
`no-plugin-imports` · from docs/vision.md
Harness and view plugins use the same public interface as the hosted layer.
Because: Rhiza's core imported its own TUI and web, and its web layer had to copy 33 types.
