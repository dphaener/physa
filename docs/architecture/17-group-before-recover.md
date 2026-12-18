# Architecture 17: group before recover, review through areas

Draft 0.3, 2026-12-18, settled (§8); by Myxo, redrafted after the prototype (§7) at the owner's word: "reviewability through parents, go ahead and redraft". Draft 0.2 was settled on 2026-12-17 (§9) and said this design goes back to draft if the prototype failed; it did, against the bar that draft assumed. Uses `.physa/glossary.md` terms only, and proposes one new one (§4). Amends architecture 15: a new phase between place and recover (15 §3), consolidation's capability merge (15 §3 step 6.1) moving into it, and areas kept in the map instead of dropped after init (15 §3 step 2).

## 1. Why

Code-first init fixed coverage: on a large private repo (the owner's field report, 2026-12-01, at 910301b) every phase after gather finished, all 608 capabilities recovered, and 6,380 PRs were placed with 2 left nowhere. But the map came out too fine to review:

- 596 capabilities after consolidation, which merged 12. The run before code-first init had 56.
- 241 capabilities with 3 PRs or fewer, 75 with none, 132 with 3 source files or fewer.
- 176 capabilities with most of their sources in the web app, 95 of them citing no backend code, so a feature's screens and its backend came out as two capabilities with overlapping promises.
- About $761 in all, $450 of it recovery, much of it on capabilities that should have been one before they were recovered.

The report: "I don't think a team can review 596 capabilities, and an agent picking one by its promise has a hard time telling neighbours apart." The public runs point the same way: 550 capabilities on Rails, 1,118 on Discourse (run 2), 274 on Mastodon with the built init.

Draft 0.2 read that as a map with too many capabilities, and proposed one session that groups the ones that are one promise before recovery pays for each. The prototype (§7) shows the grouping is cheap and mostly right, but that it doesn't bring the count near something a team reads as a flat list: Discourse lands between 906 and 985 capabilities however it is run, because the session judges most thin capabilities to be real small promises (a single workflow node, a single setting, a plugin's own pages). Forcing them together would make the map say something the code doesn't.

So this draft keeps the grouping for what it does well, and solves the review the other way: a team reviews the map through its areas. Discourse's 116 areas, each with a promise and about eight capabilities under it, is a map a team can read top down; 906 capabilities in one list is not.

## 2. Grouping

```
gather ─▶ areas ─▶ walk ─▶ place ─▶ group ─▶ place again ─▶ recover ─▶ consolidate ─▶ check ─▶ review
                                    1 session    no session                                    by area
                                    per part
```

As draft 0.2 had it, with what the prototype taught:

1. **Code finds the evidence** (no session), for every pair of capabilities:
   - **Shared PRs and changes:** placements that name both.
   - **Numbered names:** `x` and `x-2`, from walk's renames.
   - **Thin capabilities:** no PR or change placed, or 3 source files or fewer.
   - **Web and backend pairs:** a capability whose sources are all one layer's files paired with one in another, when they share PRs, or their names match on a word used by few capabilities. Matching on any shared word found 128 pairs on Mastodon, mostly noise; leaving out words in more than 8 names left 38. Layer is told by file language where a path can't tell it, as in Discourse's plugins.
2. **Sessions judge, one per part.** A part is whole areas, in the areas' order, up to about 300 capabilities. Mastodon is one part; Discourse is four. Each session is prompt-only, with no tools, and is given the product's promise, its part's capabilities (name, promise, area, source and test file counts, PR count), any capability from another part that its evidence names, and the evidence. It returns groups, each a list of capabilities that are one promise, with the group's promise chosen from the members' or written from them, and a reason for each. A capability in no group stays as it is.
3. **Code checks and applies.** Every name in a group must be a capability, and no capability may be in two groups of one session. A group of one is ignored. A wrong group is refused by name and the rest apply. Where two parts put one capability in different groups, both groups are refused for that capability and it stays alone, reported; parts' groups are never joined through a shared member, since that chained 21 editor capabilities into one on Discourse. The group's footprint is the union of its members'. Its name is a member's, chosen by the session.
4. **Place runs again** on the grouped footprints, with no session.

A group's area is the area most of its members' source files are in. Recovery then runs once per group, and a group's `rules.md` is written once from all its sources, so the 150-line limit applies to what it writes, not to two finished files being joined.

**Why parts.** One session over all of Discourse's 1,118 fit (142,000 tokens in, more than draft 0.2's estimate of 55,000) but grouped only 219 capabilities; four parts of Mastodon's size grouped 333. A long list is worked through less thoroughly, and the joins it missed had plain evidence: 67% to 100% shared PRs, or a one-file capability whose promise its neighbour already states.

**Why a session, not code.** Merging by shared PRs alone is too weak. On Mastodon, merging every pair that shares 2 or more PRs, making up 30% or more of the smaller one's, takes 274 capabilities to 249, and the thin capabilities have few or no PRs to join them by. Whether two promises are one is the walk's own question (15 §4), asked across areas.

## 3. What tells the session how far to go

No count, as 15 §4 has it. The session gets 15 §4's definition and tests, and two that come from it:

- **"A change that needs two capabilities usually means they are one"** (the glossary's Capability entry). Shared PRs are that test measured.
- **Too small:** a capability a change or two would exhaust is part of a neighbour. A capability with no PR, few files and a promise a user wouldn't name on its own is the case it's for.

And the one it must not break: **a capability can be large.** A group is never split to stay under a size, since recovery handles size (02, shares). The session's line on evidence: it is a hint, not a rule; group only what is one promise.

This draft doesn't strengthen "too small" to force a count. A thin capability that is a real promise stays, and its area is where a reviewer meets it.

## 4. Areas in the map

Areas are init's grouping of promises by promise and across layers (15 §3 step 2). Today they are scaffolding that "drops off after we're done initializing" (the owner, in 15). This draft keeps them: an area becomes the level a team and an agent read the map through, above capabilities.

- **What an area is.** A named part of the product with a one-line promise, holding the capabilities that serve it. Every capability is in exactly one area. Proposed glossary entry, **Area**: "A part of the product a user would recognise, with a one-line promise, holding the capabilities that serve it. It is where a person starts reading the map and an agent starts choosing. Areas organise the map; they make no promise a capability doesn't."
- **Where it lives.** One line in each capability's `index.md` front matter, `area: <slug>`, and one file of areas, `.physa/product/areas.md`, each with its slug, name and promise. Capability folders stay flat: the folder name is the capability's slug and `Capability:` trailers are unchanged (09 §2). The map index lists capabilities under their areas.
- **Where it comes from.** Init writes the areas the areas phase named, after grouping (§2), each area's promise from the areas session. An area left with no capability after grouping is dropped. A split area's parts stay one area.
- **How it changes.** By hand, like a promise: moving a capability is editing one line; renaming or merging areas is editing `areas.md` and the lines that name them. `physa check map` refuses a capability with no area or an area no file names. Learning places a new capability in the area most of its files are in, and says so in its proposal.

**Reading the map.** `physa map review` (12 §2) lists its candidates under their areas and takes `--area` to show one. Init's PR body gives its *Where to look* overview by area: each area's promise, its capability count and its candidates. In the hosted layer, a team signs off area by area (12 §5). For an agent, the index by area is the first step of choosing: pick the area, then the capability, which is where the field report's "hard time telling neighbours apart" was.

## 5. Consolidation after this

Consolidation's capability merge (15 §3 step 6.1) moves into grouping. It was there for `x` and `x-2` and for areas holding one promise twice, and both are evidence now. Consolidation keeps exact duplicates, the per-area near-duplicate merge and the lift, and its per-area step reads the areas now kept.

The merge rules of 12 §3 still hold for a person merging capabilities after init. Grouping merges footprints, not maps, so it needs none of them. `physa map merge` takes the kept capability's area.

## 6. Init's record and report

Grouping is one row of a new `init_group` table: the evidence, each part's groups, what was refused and the grouped footprints, cleared by a new gather, new areas or a new walk, as place is. The walk's row keeps the walk's names, and place's second run replaces its row, keyed to the grouped names. 15 §5's rebuild without recovering becomes areas, walk, place and group.

The report adds 15 §9's measures before and after grouping, groups made and refused, and capabilities per area (the smallest and largest areas are where a reviewer looks first).

## 7. The prototype

Step 1 of draft 0.2's §7, run 2026-12-18 on stored records (myxo-lab `grouping/`):

| | Mastodon | Discourse run 2 |
|---|---|---|
| Capabilities | 274 ─▶ 204 | 1,118 ─▶ 985 (one session), 906 (four parts), 940 (one session, then a second pass) |
| With no PR or change | 50 ─▶ 20 | 332 ─▶ 235 (four parts) |
| 3 source files or fewer | 81 ─▶ 27 | 433 ─▶ 268 (four parts) |
| Web-only | 51 ─▶ 28 | 215 ─▶ 144 (four parts) |
| Placed PRs in one capability | 1,499 ─▶ 1,514 of 1,866 | 1,655 ─▶ 1,681 of 2,281 (one session) |
| Cost | $0.58 | $1.67, $2.63, +$1.29 |

No group was refused. The groups judged wrong on reading: on Mastodon, `remote-reports` put with federation plumbing while reporting became its own group, and `scrolling-lists` with `list-pagination` on a match of the word "list"; on Discourse, seven workflow nodes as one `item-sorting`, and post and topic deletion as one. Most of what stays web-only is a UI kit (buttons, icons, menus, focus), which the walk cut by layer against 15 §4's tests; grouping can't fix that, and it is the walk's to fix. PRs in one capability hardly move, since the capabilities grouped bring few PRs.

Draft 0.2's baseline of 1,556 PRs in one capability on Mastodon couldn't be reproduced: placements give 1,499, which matches its own "367 of 1,866 touch two or three capabilities". The figures above are against 1,499.

**Before a plan:** step 2 as draft 0.2 had it, now testing whether groups are better than their members: recover a seeded sample of 20 groups and the 20 capability sets they replace, and have a blind judge compare the two maps' entries (15 §2), about $20. And areas tested by reading: Discourse run 2's 116 areas with their capabilities under them, rendered as `physa map review` would, for the owner to say whether a team could review it.

## 8. Settled with the owner (2026-12-18)

The owner approved this draft as written, all five as recommended: "Approved".

1. **Keep areas in the map** (§4), reversing 15's "area drops off after we're done initializing". Recommended: it is the level the owner chose to review through, and init already makes it.
2. **The term.** Recommended: **Area**, the word init already uses, with the glossary entry in §4. A different word if "area" reads as code layout to a team.
3. **Flat folders with an `area:` line** (§4), not a folder per area. Recommended: slugs, `Capability:` trailers and 09's layout stay as they are, and moving a capability is one line.
4. **Grouping in parts, conflicts refused not joined** (§2). Recommended: it follows from the prototype.
5. **Step 2 and the read of Discourse's areas** (§7) before a plan. Recommended.

## 9. Settled with the owner (2026-12-17), for draft 0.2

All four as recommended: "all four as recommended".

1. **The phase**: one session that groups between place and recover, with place run again, and consolidation's capability merge moving into it. Kept, in parts (§2).
2. **No count**, with "too small" as the only size test the session gets. Kept: the prototype showed it holds as a judgment and doesn't give a reviewable count, which areas now carry.
3. **Web and backend** are joined by default: a feature's screens go with the backend capability they serve. Kept.
4. **The prototype first**, and this design back to draft if it fails. Done: §7.

Not in this design, and going separately: gather counting a stop as complete when its PRs reach within a day of the window's start, gather's wait covering a full reset of the primary limit, and initstats reading code-first init's phases (all from the same field report).
