# Experiment: the simplest earned release

2026-11-28, on the branch `exp/earned-release`. The owner's challenge, for Myxo and Plato: "implement the simplest possible earned release you can. keep it pragmatic. cli only. no ui." Myxo built it; Plato, who never touches code, reviewed the rule's logic before it was trusted. It follows the earned-release capability's decisions: one flag per idea keyed by its slug, `physa release serve` on one SQLite file next to production, and evaluation through OpenFeature's OFREP, so an app needs no Physa SDK.

## Try it

```
examples/earned-release/run.sh
```

It builds physa and a small checkout app that evaluates through the OpenFeature Go SDK's OFREP provider, unchanged, then runs three scenes against a real server:

1. **A healthy new checkout** climbs from dark to 50% on its evidence alone, and a person takes it to everyone.
2. **One that fails loudly** for a third of people is rolled back from internal by the error guardrail, and stays dark while the team keeps using the app.
3. **One that fails silently** (no errors, but no one finishes) is rolled back from 5% by the completions guardrail.

By hand:

```
export PHYSA_RELEASE_TOKEN=…            # the admin API's token, on the server and wherever the CLI runs
physa release serve --db release.db     # next to production
physa release add new-checkout --auto   # lands dark
physa release status [new-checkout]
physa release widen new-checkout        # refuses, saying why, unless earned
physa release off new-checkout --why "support calls"
```

An app evaluates `POST /ofrep/v1/evaluate/flags/<idea>` with `{"context": {"targetingKey": "<person>", "internal": true|false}}`, and reports `POST /v1/events` with `{"flag", "value" (what the flag gave the person), "kind": "error"|"success", "context"}`.

## The rule

The ladder is dark, internal, 5%, 25%, 50%, everyone. A person's bucket is a hash of the idea and the person, so someone who sees an idea keeps seeing it as it widens.

**Who is compared with whom.** From 5% to 50%, people with the idea on against people with it off over the same time at that rung, internal people left out of both sides, since they're always on. At internal, the team with it on against the same team while it was dark. At everyone no one has it off, so the comparison is the 50% rung's off group, and the output says so.

**Two guardrails that fail in opposite directions.** Errors must not rise, and completed work must not fall. A trip needs at least 20 exposures on each side, and for errors at least 3 errors. It also needs the idea's rate past the baseline's plus the margin (two points by default) by 2.33 standard errors. That is a two-proportion test on adjusted rates, one-sided at 99% rather than 95%, because the server looks again after every report. A trip turns the idea dark at once, records why, and starts its counts afresh, and the server never widens a fallen idea by itself.

**Earning a rung** takes, on each side, the rung's bar in distinct people (100, or 5 for the internal rung) and at least 100 exposures, so the guardrails have had a fair chance first. It also takes the rung's least time (an hour by default), errors within the margin, and completions no more than the margin short. Silence isn't evidence: a baseline with no completions earns nothing. The dark rung is earned by its baseline alone.

**People.** `--auto` lets the server widen by itself, up to 50%. Reaching everyone always takes a person's `widen`, which refuses unless the evidence has earned it, and which is also how a fallen idea climbs again. Every move is kept with who made it and why: a person, an agent for a person, the evidence, or the guardrail.

What "earned" means is printed with every status: no excess errors and no fewer completions across that many people. Quieter failures, such as wrong answers that still complete, go unseen.

## What building it found

The tests found three flaws in the first draft. Each is a reason the rule is the shape it is.

- **One error tripped a good idea.** At 20 exposures a single error reads as five points. A floor of 3 errors and a test that weighs the sample fixed it.
- **A rung earned on 5 exposures,** before the guardrail could have judged anything. Earning now waits for 100 exposures on each side.
- **Completions lag exposures.** Against a baseline that has settled, a fresh rung always looks short, and a healthy idea was rolled back from internal for it. So the completions trip needs a baseline from the same time, from 5% to 50%. At internal a shortfall still earns nothing, so a quiet failure stays with the team.

## Plato's review, paraphrased

He found seven ways the first draft broke and named the gaps that could wait. The build took in these:
- **Dark is earned by its baseline.**
- **Counts start afresh at each rung.**
- **Same-time off groups at the percentage rungs.**
- **The internal rung is judged against itself.**
- **Internal people are left out of the percentage rungs.**
- **A floor on errors before a trip.**
- **A positive signal (completions),** so silence can't pass.
- **The bar is in distinct people.**
- **Widens can't race,** because a move must name the rung it leaves.
- **After a rollback,** a person re-arms the idea and its counts start fresh.
- **A minimum time on each rung.**

His test came first: see it refuse and roll back before trusting it. The three scenes and the tests do that. One call he left for the owner, below.

## Known gaps

- **No recent window.** The rollback check reads the whole rung since it began. A rung that has run for days can hide a fresh failure behind its history.
- **Evidence isn't tied to a version of the code.** A deploy behind an earned flag spends the old version's evidence.
- **At everyone there's no off group.** That rung is judged against history, and only for errors.
- **Late errors go uncounted.** An error counts only when the app reports it with the flag's value. A failure that surfaces later, somewhere else, is missed.
- **Repeated looks still add up.** The 99% threshold lowers the chance of a false trip on each look but doesn't bound it over a rung's life. A sequential test would.
- **Every person needs a stable `targetingKey`.**
- **Physa's own records aren't linked yet.** A flag's key isn't checked against the map's ideas, and a rollback doesn't yet become evidence in the engine.
- **Events take no token.** The admin API does, but evaluation and events are open, so the server belongs on a private network.
- **Stakes aren't worked out.** A team sets each flag's bar and margin by hand.

## For the owner

- **May the server widen all the way to everyone with no person involved?** It stops at 50% now, so the last rung always takes a person. Plato recommended stopping one rung short and leaving the call to you.
- **Should rollbacks be events,** each becoming evidence against the idea's strength? That's the obvious next link.
- **Is the internal rung's default bar of 5 people right** for a small team?
