# Init · Rules

## Contents

- [Uncertain knowledge becomes a question](#uncertain-knowledge-becomes-a-question)
- [The first map arrives as a PR](#the-first-map-arrives-as-a-pr)
- [Init is bounded only by the person's cap](#init-is-bounded-only-by-the-persons-cap)
- [Init adds only the map and a few marked lines](#init-adds-only-the-map-and-a-few-marked-lines)
- [Init refuses a mapped repo before spending](#init-refuses-a-mapped-repo-before-spending)
- [Installing a hook never disables the repo's own](#installing-a-hook-never-disables-the-repos-own)

## Entries

### Uncertain knowledge becomes a question
`question-not-guess` · from docs/architecture/02-init-and-learning.md
When sources suggest a rule but don't establish it, init writes a question, never a rule. There are no confidence scores in the map.
Because: one confident wrong rule costs more trust than ten honest questions.

### The first map arrives as a PR
`init-as-pr` · from docs/architecture/02-init-and-learning.md
Init commits to `physa/init` and opens a PR listing what it added, with sources, questions raised, entries dropped and tokens spent.
Because: the person reviews the map like any change before it is trusted.

### Init is bounded only by the person's cap
`init-appetite` · from docs/architecture/15-code-first-init.md
Init has no appetite and no estimate. A person may give a run a cap with `--cap`, in money, a share of their plan's usage or weighted tokens; none is the default and init never asks for one. A run the cap stops starts nothing more, keeps what finished and says how to continue. Init says before it starts what a token is worth and after it ends what it spent.
Because: the owner, 2026-11-23: "I think init is a special case. We should be up front about it but I don't think it should be bounded at all or we won't get good results." And on a legacy codebase: "I'm more in favor of a cap than an estimate."

### Init adds only the map and a few marked lines
`init-footprint` · from docs/architecture/02-init-and-learning.md
Init adds only the map and two or three marked lines in AGENTS.md.
Because: teams with existing agent docs must not find Physa rewriting them.

### Init refuses a mapped repo before spending
`refuse-mapped-repo` · 4b122b1
Init refuses a repo that already holds a map before it gathers or starts an agent, and points to learning instead. When no default branch can be found, it looks for a map in the working tree.
Because: a repo with a map grows through learning, and init must not spend the customer's tokens to find that out.

### Installing a hook never disables the repo's own
`keep-existing-hooks` · f45a6b6
Installing the Session hook never changes where the repo's hooks are run from, and never silently disables a hook the repo already keeps.
Because: moving the hooks location bypasses the hooks a team already runs, without anyone noticing.
