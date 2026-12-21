package drive

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/dphaener/physa/internal/forge"
	"github.com/dphaener/physa/internal/state/drive/decide"
	"github.com/dphaener/physa/internal/state/drive/look"
	"github.com/dphaener/physa/internal/state/needsyou"
	stateplan "github.com/dphaener/physa/internal/state/plan"
	staterun "github.com/dphaener/physa/internal/state/run"
	"github.com/dphaener/physa/internal/state/work"
)

func pr(n int) string { return "https://forge.example/quiet/pull/" + string(rune('0'+n)) }

// wantRuns fails unless the pursuit's runs are exactly want (see env.runs).
func (e *env) wantRuns(when, slug string, want ...string) {
	e.t.Helper()
	if got := e.runs(slug); !slices.Equal(got, want) {
		e.t.Fatalf("%s: runs = %v, want %v", when, got, want)
	}
}

// wantStates fails unless the pursuit's Status lists its changes as want.
func (e *env) wantStates(when, slug string, want ...string) {
	e.t.Helper()
	if got := states(e.read(slug)); !slices.Equal(got, want) {
		e.t.Fatalf("%s: status = %v, want %v", when, got, want)
	}
}

// lastLook reads the result of the newest done look.
func (e *env) lastLook() look.Out {
	e.t.Helper()
	var out look.Out
	body := e.text(`SELECT result FROM intents WHERE kind = ? AND state = 'done' ORDER BY id DESC LIMIT 1`, LookKind)
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		e.t.Fatalf("the newest look's result %q: %v", body, err)
	}
	return out
}

// The three-change plan: a and b are independent and c comes after both. The
// loop starts a and b, and c only once both have landed; merging c sets the
// pursuit done and ends its tick.
func TestThreeChangesAreDrivenInPlanOrder(t *testing.T) {
	e := newEnv(t, newForge())
	e.pursuit("quiet", change("a"), change("b"), change("c", "a", "b"))

	// Opting in starts a and b, and not c.
	st := e.drive("quiet", "ana")
	if !st.Driven || st.Already {
		t.Fatalf("status = %+v, want driven", st)
	}
	e.wantRuns("after driving", "quiet", "a unended -", "b unended -")
	e.wantStates("after driving", "quiet", "a running", "b running", "c held: after a has not landed")
	e.wantEvents("after driving", map[string]int{"pursuit.driven": 1, "run.created": 2, "run.pr": 0, "change.landed": 0})
	if n := e.count(`SELECT count(*) FROM intents WHERE kind = 'run.start'`); n != 2 {
		t.Fatalf("%d start intents, want one per run", n)
	}
	if level := e.count(`SELECT min(level) FROM runs`); level != testBind.Level {
		t.Fatalf("the runs' level = %d, want the binding's %d", level, testBind.Level)
	}
	if next, ok := e.s.NextTimer(); !ok || next.After(e.c.Now().Add(time.Minute)) || !e.ticking("quiet") {
		t.Fatalf("NextTimer = %s, %v; want the tick due within a minute, which keeps the engine up", next, ok)
	}

	// More looks start no second run for a or b.
	e.tick()
	e.tick()
	e.wantRuns("while both run", "quiet", "a unended -", "b unended -")

	// Both end at their PRs, which the forge says are open: still no c.
	a, b := e.run("quiet", "a"), e.run("quiet", "b")
	e.ff.say(pr(1), forge.PROpen)
	e.ff.say(pr(2), forge.PROpen)
	e.result(a, pr(1))
	e.result(b, pr(2))
	e.tick()
	e.wantRuns("with both PRs open", "quiet", "a ended open", "b ended open")
	e.wantStates("with both PRs open", "quiet",
		"a held: "+decide.ReasonOpenPR+pr(1), "b held: "+decide.ReasonOpenPR+pr(2), "c held: after a has not landed")
	e.wantEvents("with both PRs open", map[string]int{"run.created": 2, "run.result": 2, "run.pr": 2})
	if seen := e.text(`SELECT pr_seen_at FROM runs WHERE id = ?`, a); seen != e.c.Now().Format(time.RFC3339) {
		t.Fatalf("pr_seen_at = %q, want the look's time in whole seconds", seen)
	}
	e.tick()
	e.wantEvents("an unchanged PR state", map[string]int{"run.pr": 2})

	// A person merges a: it lands, and c still waits on b.
	commitA := e.merge("quiet", "a")
	e.ff.say(pr(1), forge.PRMerged)
	e.tick()
	e.wantRuns("after a merged", "quiet", "a ended merged", "b ended open")
	e.wantStates("after a merged", "quiet", "a landed", "b held: "+decide.ReasonOpenPR+pr(2), "c held: after b has not landed")
	e.wantEvents("after a merged", map[string]int{"change.landed": 1, "run.pr": 3, "run.created": 2, "pursuit.done": 0})
	if got := e.text(`SELECT landed_commit FROM changes WHERE name = 'a'`); got != commitA {
		t.Fatalf("a's landed commit = %q, want %s", got, commitA)
	}

	// A person merges b: it lands and c starts, in the same look.
	e.merge("quiet", "b")
	e.ff.say(pr(2), forge.PRMerged)
	e.tick()
	e.wantRuns("after b merged", "quiet", "a ended merged", "b ended merged", "c unended -")
	e.wantStates("after b merged", "quiet", "a landed", "b landed", "c running")
	e.wantEvents("after b merged", map[string]int{"change.landed": 2, "run.pr": 4, "run.created": 3, "pursuit.done": 0})
	if state := e.text(`SELECT state FROM pursuits WHERE slug = 'quiet'`); state != "active" || !e.ticking("quiet") {
		t.Fatalf("the pursuit is %s, ticking %v; want active and ticking", state, e.ticking("quiet"))
	}

	// c ends at its PR and a person merges it: the pursuit is done, its tick
	// is gone, and nothing more is written however long the clock runs.
	e.result(e.run("quiet", "c"), pr(3))
	e.merge("quiet", "c")
	e.ff.say(pr(3), forge.PRMerged)
	e.tick()
	e.wantRuns("after c merged", "quiet", "a ended merged", "b ended merged", "c ended merged")
	e.wantStates("after c merged", "quiet", "a landed", "b landed", "c landed")
	e.wantEvents("after c merged", map[string]int{"pursuit.driven": 1, "run.created": 3, "run.result": 3, "run.pr": 5,
		"change.landed": 3, "pursuit.done": 1, "change.abandoned": 0, "change.again": 0})
	if state := e.text(`SELECT state FROM pursuits WHERE slug = 'quiet'`); state != "done" {
		t.Fatalf("the pursuit is %s, want done", state)
	}
	if n := e.count(`SELECT count(*) FROM changes WHERE state = 'landed' AND planned = 1`); n != 3 {
		t.Fatalf("%d changes landed, want 3", n)
	}
	if e.ticking("quiet") {
		t.Fatal("the tick timer outlived the pursuit")
	}
	if n := e.count(`SELECT count(*) FROM needs_you`); n != 0 {
		t.Fatalf("%d Needs you items, want none", n)
	}
	events, intents := e.count(`SELECT count(*) FROM events`), e.count(`SELECT count(*) FROM intents`)
	for range 5 {
		e.tick()
	}
	if got := e.count(`SELECT count(*) FROM events`); got != events || e.count(`SELECT count(*) FROM intents`) != intents {
		t.Fatalf("the loop wrote on after the pursuit was done: %d events, was %d", got, events)
	}
	if next, ok := e.s.NextTimer(); ok && !next.After(e.c.Now().Add(time.Hour)) {
		t.Fatalf("NextTimer = %s: a timer still keeps the engine up after the pursuit is done", next)
	}

	// The loop only read the forge (R10): every call was PRState.
	calls := e.ff.names()
	if len(calls) == 0 || slices.ContainsFunc(calls, func(name string) bool { return name != "PRState" }) {
		t.Fatalf("the forge's calls = %v, want only PRState", calls)
	}
	t.Logf("3 runs, 3 landed, pursuit done; the forge saw %d calls, all PRState; events %v", len(calls), e.events())
}

func TestALookWhoseBindFailsStartsNothingAndSaysWhy(t *testing.T) {
	e := newEnv(t, nil)
	e.pursuit("quiet", change("a"))
	e.set(4, 0, errors.New("the repo has no harness binding: .physa/harness.toml is missing"))
	e.drive("quiet", "ana")
	e.tick()
	e.wantRuns("with no binding", "quiet")
	if out := e.lastLook(); out.BindError != "the repo has no harness binding: .physa/harness.toml is missing" {
		t.Fatalf("the look's result says %q, want why no run can start", out.BindError)
	}
	e.wantStates("with no binding", "quiet", "a ready")

	// Once the binding loads, the next look starts the change.
	e.set(4, 0, nil)
	e.tick()
	e.wantRuns("with the binding back", "quiet", "a unended -")
}

func TestSlotsCutWhatALookStarts(t *testing.T) {
	e := newEnv(t, nil)
	e.pursuit("quiet", change("a"), change("b"), change("c"))
	e.set(3, 1, nil) // three slots, one held by a run of another store
	e.drive("quiet", "ana")
	e.wantRuns("with two slots free", "quiet", "a unended -", "b unended -")
	e.tick()
	e.wantRuns("with no slot free", "quiet", "a unended -", "b unended -")
	if out := e.lastLook(); out.Slots != 3 {
		t.Fatalf("the look read %d slots, want 3", out.Slots)
	}
}

// A PR the forge cannot read stays unseen and holds its change as an open PR
// would; it never hides the PRs after it, and no backoff is moved for it.
func TestAnUnreadablePRHoldsItsChangeAndHidesNoOther(t *testing.T) {
	e := newEnv(t, newForge())
	e.pursuit("quiet", change("a"), change("b"))
	e.drive("quiet", "ana")
	e.ff.fail(pr(1), &forge.Error{Class: forge.ErrNotFound, Reason: "no such PR"})
	e.ff.say(pr(2), forge.PROpen)
	e.result(e.run("quiet", "a"), pr(1))
	e.result(e.run("quiet", "b"), pr(2))
	e.tick()
	e.wantRuns("with one PR unreadable", "quiet", "a ended -", "b ended open")
	e.wantStates("with one PR unreadable", "quiet", "a held: "+decide.ReasonOpenPR+pr(1), "b held: "+decide.ReasonOpenPR+pr(2))
	if out := e.lastLook(); out.Forge != look.ForgeOK || len(out.Unread) != 1 {
		t.Fatalf("the look's forge = %q, unread %v; want ok with one PR unread", out.Forge, out.Unread)
	}
	if n := e.count(`SELECT drive_forge_failures FROM pursuits WHERE slug = 'quiet'`); n != 0 {
		t.Fatalf("drive_forge_failures = %d, want 0: one PR's error is not the forge failing", n)
	}
	if got, want := e.ff.urls(), []string{pr(1), pr(2)}; !slices.Equal(got, want) {
		t.Fatalf("asked = %v, want %v", got, want)
	}
}

// A PR closed without merging is recorded as abandoned once, asks a person,
// and holds its change until that person answers.
func TestAbandonedChangeWaitsForAPersonsAnswer(t *testing.T) {
	e := newEnv(t, newForge())
	e.pursuit("quiet", change("a"))
	e.drive("quiet", "ana")
	first := e.run("quiet", "a")
	e.ff.say(pr(1), forge.PRClosed)
	e.result(first, pr(1))
	for range 3 {
		e.tick()
	}
	e.wantRuns("after the PR closed", "quiet", "a ended closed")
	e.wantStates("after the PR closed", "quiet", "a held: "+decide.ReasonAbandoned)
	e.wantEvents("after the PR closed", map[string]int{"change.abandoned": 1, "run.pr": 1, "run.created": 1})
	if n := e.count(`SELECT count(*) FROM needs_you WHERE kind = 'abandoned' AND person = 'ana' AND run_id = ? AND done_at IS NULL`, first); n != 1 {
		t.Fatalf("%d open abandoned items for the run, want 1", n)
	}
	want := `the change "quiet/a" was abandoned: its PR ` + pr(1) + ` was closed without merging; to run it again: physa pursuit drive quiet --again a`
	if text := e.text(`SELECT text FROM needs_you WHERE kind = 'abandoned' AND run_id = ?`, first); text != want {
		t.Fatalf("the item says %q, want %q", text, want)
	}
	if asked := e.ff.urls(); len(asked) != 1 {
		t.Fatalf("the forge was asked %d times, want once: a closed PR is not asked about again", len(asked))
	}

	// The person answers: the item is ended with their name, and the next
	// look, not the answer, starts exactly one new run.
	e.c.Add(time.Second)
	st, err := Again(bg, e.s, AgainIn{Pursuit: "quiet", Change: "a", By: " ana "})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(states(st), []string{"a ready"}) {
		t.Fatalf("status after the answer = %v, want a ready", states(st))
	}
	e.wantRuns("right after the answer", "quiet", "a ended closed")
	if by := e.text(`SELECT done_by FROM needs_you WHERE kind = 'abandoned' AND run_id = ? AND done_at IS NOT NULL`, first); by != "ana" {
		t.Fatalf("the item's done_by = %q, want ana", by)
	}
	if got := e.count(`SELECT again_run FROM changes WHERE name = 'a'`); int64(got) != first {
		t.Fatalf("again_run = %d, want the run %d", got, first)
	}
	if at := e.text(`SELECT again_at FROM changes WHERE name = 'a'`); at != e.c.Now().Format(time.RFC3339) {
		t.Fatalf("again_at = %q, want now in whole seconds", at)
	}
	e.wantEvents("after the answer", map[string]int{"change.again": 1})
	e.tick()
	e.tick()
	e.wantRuns("after the answer's look", "quiet", "a ended closed", "a unended -")
	if n := e.count(`SELECT count(*) FROM needs_you`); n != 1 {
		t.Fatalf("%d Needs you items, want the one answered", n)
	}
}

func TestAgainRefusals(t *testing.T) {
	e := newEnv(t, nil)
	e.pursuit("idle", change("a"))
	e.pursuit("quiet", change("a"), change("b", "a"))
	e.drive("quiet", "ana")
	for _, c := range []struct {
		name string
		kind error
		in   AgainIn
		says string
	}{
		{"empty by", work.ErrNoPerson, AgainIn{Pursuit: "quiet", Change: "a", By: " "}, `a person must be named to answer for the change "quiet/a"`},
		{"unknown pursuit", work.ErrUnknownPursuit, AgainIn{Pursuit: "nope", Change: "a", By: "ana"}, `no pursuit has the slug "nope"`},
		{"unknown change", stateplan.ErrUnknownChange, AgainIn{Pursuit: "quiet", Change: "z", By: "ana"}, `the pursuit "quiet" has no planned change "z"`},
		{"not driven", ErrNotDriven, AgainIn{Pursuit: "idle", Change: "a", By: "ana"}, `the pursuit "idle" is not driven; turn the loop on with physa pursuit drive idle`},
		{"a running change", ErrNotWaiting, AgainIn{Pursuit: "quiet", Change: "a", By: "ana"}, `the change "quiet/a" is not waiting on a person`},
		{"a change held by the plan", ErrNotWaiting, AgainIn{Pursuit: "quiet", Change: "b", By: "ana"}, `the change "quiet/b" is not waiting on a person`},
	} {
		t.Run(c.name, func(t *testing.T) {
			events := e.count(`SELECT count(*) FROM events`)
			_, err := Again(bg, e.s, c.in)
			var refusal *work.Refusal
			if !errors.As(err, &refusal) || !errors.Is(err, c.kind) || err.Error() != c.says {
				t.Fatalf("Again = %v, want the refusal %q", err, c.says)
			}
			if got := e.count(`SELECT count(*) FROM events`); got != events || e.count(`SELECT count(*) FROM changes WHERE again_at IS NOT NULL`) != 0 {
				t.Fatalf("a refused answer wrote something (%d events, was %d)", got, events)
			}
		})
	}
}

// Each look deletes its pursuit's done looks older than a day; failed looks
// and other pursuits' looks are kept.
func TestDoneLooksAreKeptADay(t *testing.T) {
	e := newEnv(t, nil)
	e.pursuit("quiet", change("a"))
	e.set(4, 0, errors.New("no binding here")) // only looks, no runs
	e.drive("quiet", "ana")
	for range 4 {
		e.tick()
	}
	looks := func(where string) int {
		return e.count(`SELECT count(*) FROM intents WHERE kind = ? AND `+where, LookKind)
	}
	if n := looks(`state = 'done'`); n != 5 {
		t.Fatalf("%d done looks, want 5", n)
	}
	old := e.c.Now().Add(-time.Hour).UTC().Format(intentStamp)
	for _, row := range []struct{ payload, state string }{
		{`{"pursuit":"quiet"}`, "failed"},
		{`{"pursuit":"other"}`, "done"},
	} {
		if _, err := e.st.DB().Exec(`INSERT INTO intents (kind, payload, state, attempts, next_at, created_at, done_at) VALUES (?, ?, ?, 10, ?, ?, ?)`,
			LookKind, row.payload, row.state, old, old, old); err != nil {
			t.Fatal(err)
		}
	}
	e.c.Add(25 * time.Hour)
	e.settle()
	if n := looks(`state = 'done' AND json_extract(payload, '$.pursuit') = 'quiet'`); n != 1 {
		t.Fatalf("%d done looks of the pursuit after a day, want only the newest", n)
	}
	if looks(`state = 'failed'`) != 1 || looks(`json_extract(payload, '$.pursuit') = 'other'`) != 1 {
		t.Fatal("a failed look or another pursuit's look was deleted")
	}
}

// A forge that fails is backed off, doubling, and asked again when its next
// time has come; a success resets it. What it said before failing is kept.
func TestAFailingForgeIsBackedOffAndAskedAgain(t *testing.T) {
	e := newEnv(t, newForge())
	e.pursuit("quiet", change("a"), change("b"))
	e.drive("quiet", "ana")
	e.ff.say(pr(1), forge.PROpen)
	e.ff.fail(pr(2), &forge.RateLimit{RetryAfter: 10 * time.Minute})
	e.result(e.run("quiet", "a"), pr(1))
	e.result(e.run("quiet", "b"), pr(2))
	e.tick()
	failed := e.c.Now()
	backoff := func() (int, string) {
		return e.count(`SELECT drive_forge_failures FROM pursuits WHERE slug = 'quiet'`),
			e.text(`SELECT drive_forge_next_at FROM pursuits WHERE slug = 'quiet'`)
	}
	if n, next := backoff(); n != 1 || next != failed.Add(10*time.Minute).Format(time.RFC3339) {
		t.Fatalf("backoff = %d failures, next %s; want 1 and the rate limit's time %s", n, next, failed.Add(10*time.Minute).Format(time.RFC3339))
	}
	e.wantRuns("after the rate limit", "quiet", "a ended open", "b ended -")
	asked := len(e.ff.urls())
	for range 9 {
		e.tick()
	}
	if got := len(e.ff.urls()); got != asked {
		t.Fatalf("the forge was asked %d more times before its next time", got-asked)
	}
	// Its next time has come: it fails again, with no time named, and waits
	// its own doubled backoff of 2 minutes.
	e.ff.fail(pr(2), &forge.Error{Class: forge.ErrUnavailable, Reason: "gh is not installed"})
	e.tick()
	if n, next := backoff(); n != 2 || next != e.c.Now().Add(2*time.Minute).Format(time.RFC3339) {
		t.Fatalf("backoff = %d failures, next %s; want 2 and two minutes out", n, next)
	}
	e.ff.say(pr(2), forge.PRMerged)
	e.tick()
	asked = len(e.ff.urls())
	e.tick()
	if got := len(e.ff.urls()); got != asked+2 {
		t.Fatalf("the forge was asked about %d PRs when its next time came, want 2", got-asked)
	}
	if n, next := backoff(); n != 0 || next != e.c.Now().Add(time.Minute).Format(time.RFC3339) {
		t.Fatalf("backoff = %d failures, next %s; want 0 and a minute out", n, next)
	}
	e.wantRuns("after the forge answered", "quiet", "a ended open", "b ended merged")
	e.wantStates("after the forge answered", "quiet", "a held: "+decide.ReasonOpenPR+pr(1), "b held: "+decide.ReasonMerged+pr(2))
}

// A run that ended without a PR holds its change until a person says to run
// it again; only a run after that answer counts as new. A run that ended in
// error also has one error item in Needs you (this plan's change: before it,
// such a hold showed only in the status); a person's answer ends it, naming
// them, and the next look starts a new run.
func TestARunThatEndedWithoutAPRHoldsItsChange(t *testing.T) {
	e := newEnv(t, nil)
	e.pursuit("quiet", change("a"))
	e.drive("quiet", "ana")
	end := func() int64 {
		t.Helper()
		run := e.run("quiet", "a")
		if _, err := needsyou.SetState(bg, e.s, staterun.StateIn{Run: run, State: staterun.StateError, Reason: "it crashed"}); err != nil {
			t.Fatal(err)
		}
		for range 3 {
			e.tick()
		}
		return run
	}
	first := end()
	e.wantRuns("after the run failed", "quiet", "a ended -")
	e.wantStates("after the run failed", "quiet", "a held: "+decide.ReasonNoPR)
	open := `SELECT count(*) FROM needs_you WHERE kind = 'error' AND person = 'ana' AND run_id = ? AND done_at IS NULL`
	if n := e.count(open, first); n != 1 {
		t.Fatalf("%d open error items for the run, want 1", n)
	}
	if n := e.count(`SELECT count(*) FROM needs_you`); n != 1 {
		t.Fatalf("%d Needs you items, want the run's one error item", n)
	}
	e.c.Add(time.Second)
	if _, err := Again(bg, e.s, AgainIn{Pursuit: "quiet", Change: "a", By: "ana"}); err != nil {
		t.Fatal(err)
	}
	if n := e.count(`SELECT count(*) FROM needs_you WHERE kind = 'error' AND run_id = ? AND done_at = ? AND done_by = 'ana'`,
		first, e.c.Now().Format(time.RFC3339)); n != 1 {
		t.Fatal("the answer did not end the error item now, naming ana")
	}
	e.tick()
	e.wantRuns("after the answer", "quiet", "a ended -", "a unended -")
	second := end()
	e.wantRuns("after the second run failed", "quiet", "a ended -", "a ended -")
	e.wantStates("after the second run failed", "quiet", "a held: "+decide.ReasonNoPR)
	if n := e.count(open, second); n != 1 {
		t.Fatalf("%d open error items for the second run, want 1", n)
	}
}

// The loop starts a run through Needs you, so a later run of a change ends
// the open error items of its earlier runs, naming nobody. A person's answer
// already ends them; to see the start's own end, the test opens the first
// run's item again by SQL after the answer, before the look that starts.
func TestALaterRunEndsTheEarlierRunsErrorItem(t *testing.T) {
	e := newEnv(t, nil)
	e.pursuit("quiet", change("a"))
	e.drive("quiet", "ana")
	first := e.run("quiet", "a")
	if _, err := needsyou.SetState(bg, e.s, staterun.StateIn{Run: first, State: staterun.StateError, Reason: "it crashed"}); err != nil {
		t.Fatal(err)
	}
	e.tick()
	if _, err := Again(bg, e.s, AgainIn{Pursuit: "quiet", Change: "a", By: "ana"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.DB().Exec(`UPDATE needs_you SET done_at = NULL, done_by = NULL WHERE kind = 'error' AND run_id = ?`, first); err != nil {
		t.Fatal(err)
	}
	e.tick()
	e.wantRuns("after the answer's look", "quiet", "a ended -", "a unended -")
	if n := e.count(`SELECT count(*) FROM needs_you WHERE kind = 'error' AND run_id = ? AND done_at IS NOT NULL AND done_by IS NULL`, first); n != 1 {
		t.Fatal("the later run's start did not end the earlier run's error item with nobody named")
	}
}

// The trap: a run that asked has an ask item, and its PR closed without
// merging still makes its change abandoned. Only an abandoned item stops a
// second one; with the query that counted any item, none would be added.
func TestAskedRunWithClosedPRIsAbandoned(t *testing.T) {
	e := newEnv(t, newForge())
	e.pursuit("quiet", change("a"))
	e.drive("quiet", "ana")
	first := e.run("quiet", "a")
	if _, err := needsyou.Ask(bg, e.s, staterun.AskIn{Run: first, Question: "Which store?"}); err != nil {
		t.Fatal(err)
	}
	if n := e.count(`SELECT count(*) FROM needs_you WHERE kind = 'ask' AND run_id = ? AND done_at IS NULL`, first); n != 1 {
		t.Fatalf("%d open ask items, want 1", n)
	}
	e.ff.say(pr(1), forge.PRClosed)
	e.result(first, pr(1))
	for range 3 {
		e.tick()
	}
	e.wantRuns("after the PR closed", "quiet", "a ended closed")
	e.wantStates("after the PR closed", "quiet", "a held: "+decide.ReasonAbandoned)
	e.wantEvents("after the PR closed", map[string]int{"change.abandoned": 1})
	if got := e.text(`SELECT group_concat(kind || ' ' || CASE WHEN done_at IS NULL THEN 'open' ELSE 'ended' END, ',')
		FROM (SELECT kind, done_at FROM needs_you WHERE run_id = ? ORDER BY id)`, first); got != "ask ended,abandoned open" {
		t.Fatalf("the run's items = %q, want its ended ask item and one open abandoned item", got)
	}
}

// A look whose binding has a stall time starts a run whose start intent and
// watch timer carry it.
func TestLoopCarriesTheStallTime(t *testing.T) {
	was := testBind
	t.Cleanup(func() { testBind = was }) // registered first, so it runs after the env is closed
	testBind.Stall = 45 * time.Minute
	e := newEnv(t, newForge())
	e.pursuit("quiet", change("a"))
	e.drive("quiet", "ana")
	e.wantRuns("after driving", "quiet", "a unended -")
	if got := e.lastLook().Bind.Stall; got != 45*time.Minute {
		t.Fatalf("the look's binding has a stall of %v, want 45m", got)
	}
	for _, q := range []string{
		`SELECT payload FROM intents WHERE kind = '` + staterun.StartKind + `'`,
		`SELECT payload FROM timers WHERE kind = '` + staterun.WatchKind + `'`,
	} {
		body := e.text(q)
		var p staterun.StartPayload
		if err := json.Unmarshal([]byte(body), &p); err != nil || p.Change != "a" || p.Stall != 45*time.Minute {
			t.Fatalf("%s: payload %q (%v), want the run of a with a stall of 45m", q, body, err)
		}
	}
}
