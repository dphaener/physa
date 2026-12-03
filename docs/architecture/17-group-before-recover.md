# Architecture 17: group before recover

Draft 0.1, 2026-12-02, by Myxo at the owner's ask ("yes, draft the grouping-step doc"); not settled, with questions for the owner in §8. Uses `.physa/glossary.md` terms only. Amends architecture 15: a new phase between place and recover (15 §3), and consolidation's capability merge (15 §3 step 6.1) moves into it.

## 1. Why

Code-first init fixed coverage: on a large private repo (the owner's field report, 2026-12-01, at 910301b) every phase after gather finished, all 608 capabilities recovered, and 6,380 PRs were placed with 2 left nowhere. But the map came out too fine to review:

- 596 capabilities after consolidation, which merged 12. The run before code-first init had 56.
- 241 capabilities with 3 PRs or fewer, 75 with none, 132 with 3 source files or fewer.
- 176 capabilities with most of their sources in the web app, 95 of them citing no backend code, so a feature's screens and its backend came out as two capabilities with overlapping promises.
- Of the 8 merges consolidation refused, 4 would have put `rules.md` over 150 lines and 1 had two rules with the same heading. The merge came after recovery, so the size limit (12 §6, answer 6) stopped merges of what was one promise.
- About $761 in all, $450 of it recovery, most of which went to capabilities that should have been one before they were recovered.

The report: "I don't think a team can review 596 capabilities, and an agent picking one by its promise has a hard time telling neighbours apart." The public runs point the same way: 550 capabilities on Rails, 1,118 on Discourse (run 2), 274 on Mastodon with the built init.

Walk names capabilities one area at a time, and areas come from files, so it can't see that a promise in one area is the other half of one in another. Consolidation sees across areas but runs after recovery, when each capability is already paid for and merging means fitting two written `rules.md` into one. Grouping has to happen between the two: after walk and place, when a capability is still a promise and a footprint, and before any recovery is paid for.

## 2. The phase

```
gather ─▶ areas ─▶ walk ─▶ place ─▶ group ─▶ place again ─▶ recover ─▶ consolidate ─▶ check ─▶ review
                                     1 session   no session
```

1. **Code finds the evidence** (no session), for every pair of capabilities:
   - **Shared PRs and changes:** placements that name both (place takes up to three capabilities for a PR whose files spread).
   - **Numbered names:** `x` and `x-2`, from walk's renames.
   - **Thin capabilities:** no PR or change placed, or 3 source files or fewer.
   - **Web and backend pairs:** a capability whose sources are all in one framework's files paired with one in another, when their promises' names or shared PRs match.
2. **One session judges.** It is prompt-only, with no tools, and is given the product's promise, every capability (its name, promise, area, source and test file counts, and PR count) and the evidence. It returns groups, each a list of capabilities that are one promise, with the group's promise chosen from the members' or written from them, and a reason for each group. A capability in no group stays as it is.
3. **Code checks and applies.** Every name in a group must be a capability, and no capability may be in two groups. A group of one is ignored. A wrong group is refused by name and the rest apply. The group's footprint is the union of its members' footprints. Its name is a member's name, chosen by the session.
4. **Place runs again** on the grouped footprints. It needs no session, and took 7 seconds on the large repo.

Recovery then runs once per group. A group's `rules.md` is written once from all its sources, so the 150-line limit applies to what it writes, not to two finished files being joined.

**Why one session, not one per area.** The joins that matter most cross areas. On Mastodon (built init, 274 capabilities), 367 of 1,866 placed PRs touch two or three capabilities, and 347 of the 420 pairs they make cross an area. A list of 600 capabilities is about 30,000 tokens at about 47 a capability (measured on Mastodon), and 1,118 is about 55,000, so one session holds it. A map too big for one session is split by parent, the same way areas split their listing (15 §3 step 2), with the cross-parent evidence repeated in each part.

**Why a session, not code.** Merging by shared PRs alone is too weak. On Mastodon, merging every pair that shares 2 or more PRs, making up 30% or more of the smaller one's, takes 274 capabilities to 249 and PRs in one capability from 1,556 to 1,574. The thin capabilities have few or no PRs, so PRs can't join them. Whether two promises are one is the walk's own question (15 §4), asked over the whole list.

## 3. What tells the session how far to go

No count, as 15 §4 has it. The session gets 15 §4's definition and tests, and two that come from it:

- **"A change that needs two capabilities usually means they are one"** (the glossary's Capability entry). Shared PRs are that test measured.
- **Too small:** a capability a change or two would exhaust is part of a neighbour, as 02's "no pull toward a count" already says for `rules.md`. A capability with no PR, few files and a promise a user wouldn't name on its own is the case it's for.

And the one it must not break: **a capability can be large.** A group is never split to stay under a size, since recovery handles size (02, shares).

## 4. Consolidation after this

Consolidation's capability merge (15 §3 step 6.1) moves here. It was there for `x` and `x-2` and for areas holding one promise twice, and both are evidence now. Consolidation keeps exact duplicates, the per-area near-duplicate merge and the lift. That is less code in init: one merge, and it happens before anything is written.

The merge rules of 12 §3 still hold for a person merging capabilities after init. This phase merges footprints, not maps, so it needs none of them.

## 5. Init's record

The grouping is one row of a new `init_group` table: the evidence, the session's groups, what was refused and the grouped footprints, cleared by a new gather, new areas or a new walk, as place is. The walk's row keeps the walk's names, and place's second run replaces its row, keyed to the grouped names. 15 §5's rebuild without recovering becomes areas, walk, place and group. Group is one session, so a rebuild costs one more session.

## 6. What it reports

15 §9's measures, plus capabilities before and after grouping, groups made, and what was refused. PRs in one capability is reported after grouping, since that is the map that gets written.

## 7. Before it is built

A prototype in the lab, on records that are already stored, before a plan:

1. Mastodon (built init, 274 capabilities, stored walk and place) and Discourse run 2 (1,118): run the evidence and the one session. Measure capabilities before and after, PRs in one capability, and how many web-only capabilities end up in a group with backend code.
2. Recover a seeded sample of 20 groups and the 20 capability sets they replace, and have a blind judge compare the two maps' entries, as the Rails judge did (15 §2).
3. The owner runs the same prototype on the large private repo, if he wants, and sends a scrubbed report as before.

The prototype costs a few dollars on Mastodon, and the sample recovery about $20. If it doesn't bring the map near something a team can review, this design goes back to draft before any plan.

## 8. For the owner

1. **The phase** of §2: one session that groups between place and recover, with place run again, and consolidation's capability merge moving into it (§4). Recommended.
2. **No count** (§3), with "too small" as the only size test the session gets. The alternative is a range the session aims for, which 15 §4 ruled out for the walk. Recommended: no count, and see what the prototype gives.
3. **Web and backend.** Should the session join a feature's screens to the backend capability they serve by default? The field report suggests yes. A team that ships its web app as its own product would want them apart. Recommended: join by default, since the definition's "true however the code is arranged" already says the user's promise doesn't follow the layer.
4. **The prototype first** (§7), and this design back to draft if it fails. Recommended.

Not in this design, and going separately: gather counting a stop as complete when its PRs reach within a day of the window's start, gather's wait covering a full reset of the primary limit, and initstats reading code-first init's phases (all from the same field report).
