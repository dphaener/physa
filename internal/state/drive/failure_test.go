package drive

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/dphaener/physa/internal/forge"
	"github.com/dphaener/physa/internal/state"
	"github.com/dphaener/physa/internal/state/drive/decide"
	"github.com/dphaener/physa/internal/state/drive/look"
	"github.com/dphaener/physa/internal/state/needsyou"
	staterun "github.com/dphaener/physa/internal/state/run"
	"github.com/dphaener/physa/internal/state/work"
)

// backoff reads the pursuit's stored forge failures and next time.
func (e *env) backoff(slug string) (int, string) {
	e.t.Helper()
	return e.count(`SELECT drive_forge_failures FROM pursuits WHERE slug = ?`, slug),
		e.text(`SELECT drive_forge_next_at FROM pursuits WHERE slug = ?`, slug)
}

// asked is how many times the fake forge was asked about a PR.
func (e *env) asked() int { e.t.Helper(); return len(e.ff.urls()) }

// A rate-limited forge is backed off and asked again only once its time has
// come; what version control showed meanwhile is landed once and kept.
func TestRateLimitBacksOffAndLosesNoLanding(t *testing.T) {
	e := newEnv(t, newForge())
	e.pursuit("quiet", change("a"), change("b", "a"))
	e.drive("quiet", "ana")
	e.result(e.run("quiet", "a"), pr(1))
	commitA := e.merge("quiet", "a")
	e.ff.fail(pr(1), &forge.RateLimit{RetryAfter: 10 * time.Minute})
	e.tick()
	limited := e.c.Now()
	until := limited.Add(10 * time.Minute)

	e.wantStates("after the rate limit", "quiet", "a landed", "b running")
	e.wantRuns("after the rate limit", "quiet", "a ended -", "b unended -")
	if got := e.text(`SELECT landed_commit FROM changes WHERE name = 'a'`); got != commitA {
		t.Fatalf("a's landed commit = %q, want %s from version control", got, commitA)
	}
	if n, next := e.backoff("quiet"); n != 1 || next != until.Format(time.RFC3339) {
		t.Fatalf("backoff = %d failures, next %q; want 1 and the rate limit's time %s", n, next, until.Format(time.RFC3339))
	}
	if out := e.lastLook(); out.Forge != look.ForgeFailed || !out.ForgeRetry.Equal(until) {
		t.Fatalf("the look's forge = %q, retry %s; want failed until %s", out.Forge, out.ForgeRetry, until)
	}
	e.wantEvents("after the rate limit", map[string]int{"change.landed": 1, "run.created": 2, "run.pr": 0})
	asked := e.asked()

	// Before its time, looks do not ask the forge, even once b has a PR of its
	// own to ask about (a's is not asked: a has landed).
	for range 4 {
		e.tick()
	}
	e.result(e.run("quiet", "b"), pr(2))
	e.ff.say(pr(2), forge.PROpen)
	for range 5 {
		e.tick()
	}
	if e.c.Now().Compare(until) >= 0 {
		t.Fatalf("the clock %s reached the forge's next time %s too early", e.c.Now(), until)
	}
	if got := e.asked(); got != asked {
		t.Fatalf("the forge was asked %d more times before its next time", got-asked)
	}
	e.wantRuns("while backed off", "quiet", "a ended -", "b ended -")

	// Its time has come: it is asked about b's PR only, and answers.
	e.tick()
	if got, want := e.ff.urls(), []string{pr(1), pr(2)}; !slices.Equal(got, want) {
		t.Fatalf("asked = %v, want %v", got, want)
	}
	e.wantRuns("after the forge answered", "quiet", "a ended -", "b ended open")
	if n, next := e.backoff("quiet"); n != 0 || next != e.c.Now().Add(time.Minute).Format(time.RFC3339) {
		t.Fatalf("backoff = %d failures, next %q; want 0 and a minute out", n, next)
	}
	e.wantStates("after the forge answered", "quiet", "a landed", "b held: "+decide.ReasonOpenPR+pr(2))
	e.wantEvents("after the forge answered", map[string]int{"change.landed": 1, "run.pr": 1, "run.created": 2})
	if n := e.count(`SELECT count(*) FROM changes WHERE name = 'a' AND state = 'landed'`); n != 1 {
		t.Fatalf("a is landed %d times, want once", n)
	}
}

// A forge that fails after answering for one PR keeps that PR's state: the
// look stores what it was told before the failure.
func TestRateLimitAfterOneAnswerKeepsIt(t *testing.T) {
	e := newEnv(t, newForge())
	e.pursuit("quiet", change("a"), change("b"))
	e.drive("quiet", "ana")
	e.ff.say(pr(1), forge.PRMerged)
	e.ff.fail(pr(2), &forge.RateLimit{RetryAfter: 5 * time.Minute})
	e.result(e.run("quiet", "a"), pr(1))
	e.result(e.run("quiet", "b"), pr(2))
	e.tick()
	e.wantRuns("after the failing look", "quiet", "a ended merged", "b ended -")
	e.wantEvents("after the failing look", map[string]int{"run.pr": 1})
	if n, _ := e.backoff("quiet"); n != 1 {
		t.Fatalf("drive_forge_failures = %d, want 1", n)
	}
	// Another failure, now unavailable, keeps a's state too.
	e.c.Add(5 * time.Minute)
	e.ff.fail(pr(2), &forge.Error{Class: forge.ErrUnavailable, Reason: "gh is not installed"})
	e.settle()
	e.wantRuns("after the second failure", "quiet", "a ended merged", "b ended -")
	e.wantStates("after the second failure", "quiet", "a held: "+decide.ReasonMerged+pr(1), "b held: "+decide.ReasonOpenPR+pr(2))
	if n, _ := e.backoff("quiet"); n != 2 {
		t.Fatalf("drive_forge_failures = %d, want 2", n)
	}
}

// runRow is a run's row as it ended, to show the loop leaves it as it was.
func (e *env) runRow(id int64) string {
	e.t.Helper()
	return e.text(`SELECT state || '|' || ended_at || '|' || coalesce(end_reason, '') || '|' || coalesce(branch, '') || '|' ||
		coalesce(commit_sha, '') || '|' || coalesce(pr, '') FROM runs WHERE id = ?`, id)
}

// A PR closed without merging is recorded once as abandoned, with one Needs
// you item, and starts nothing, across looks and a restart, until a person
// answers; then exactly one new run starts.
func TestClosedPRStartsNothingUntilAPersonAnswers(t *testing.T) {
	e := newEnv(t, newForge())
	e.pursuit("quiet", change("a"))
	e.drive("quiet", "ana")
	first := e.run("quiet", "a")
	e.ff.say(pr(1), forge.PRClosed)
	e.result(first, pr(1))
	ended := e.runRow(first)
	e.tick()

	e.wantRuns("after the PR closed", "quiet", "a ended closed")
	if got := e.runRow(first); got != ended {
		t.Fatalf("the run changed: %q, was %q", got, ended)
	}
	items := `SELECT count(*) FROM needs_you WHERE kind = 'abandoned' AND person = 'ana' AND run_id = ? AND done_at IS NULL
		AND change_id = (SELECT id FROM changes WHERE name = 'a') AND text LIKE '%"quiet/a"%' AND instr(text, ?) > 0`
	if n := e.count(items, first, pr(1)); n != 1 {
		t.Fatalf("%d open abandoned items naming the change and the PR, want 1", n)
	}
	e.wantEvents("after the PR closed", map[string]int{"change.abandoned": 1, "run.created": 1})

	for range 3 {
		e.tick()
	}
	e.restart()
	for range 3 {
		e.tick()
	}
	e.wantRuns("after more looks and a restart", "quiet", "a ended closed")
	e.wantStates("after more looks and a restart", "quiet", "a held: "+decide.ReasonAbandoned)
	e.wantEvents("after more looks and a restart", map[string]int{"change.abandoned": 1, "run.created": 1})
	if n := e.count(`SELECT count(*) FROM needs_you`); n != 1 {
		t.Fatalf("%d Needs you items, want the one", n)
	}

	if _, err := Again(bg, e.s, AgainIn{Pursuit: "quiet", Change: "a", By: "bo"}); err != nil {
		t.Fatal(err)
	}
	if n := e.count(`SELECT count(*) FROM needs_you WHERE kind = 'abandoned' AND run_id = ? AND done_at = ? AND done_by = 'bo'`, first, e.c.Now().Format(time.RFC3339)); n != 1 {
		t.Fatal("the answered item has no done_at now and done_by bo")
	}
	e.wantRuns("right after the answer", "quiet", "a ended closed")
	for range 3 {
		e.tick()
	}
	e.wantRuns("after the answer's looks", "quiet", "a ended closed", "a unended -")
	e.wantEvents("after the answer's looks", map[string]int{"change.abandoned": 1, "change.again": 1, "run.created": 2})
}

// With every slot taken, nothing more starts; a slot is free once a run has
// ended, whatever becomes of its PR. Runs other stores hold take slots too.
func TestSlotsFullStartNothingUntilOneFrees(t *testing.T) {
	e := newEnv(t, nil)
	e.pursuit("quiet", change("a"), change("b"))
	e.set(1, 0, nil)
	e.drive("quiet", "ana")
	e.wantRuns("with one slot", "quiet", "a unended -")
	e.tick()
	e.tick()
	e.wantRuns("with the slot taken", "quiet", "a unended -")
	e.result(e.run("quiet", "a"), pr(1))
	e.wantRuns("before the next look", "quiet", "a ended -")
	e.tick()
	e.wantRuns("after a's run ended", "quiet", "a ended -", "b unended -")

	other := newEnv(t, nil)
	other.pursuit("quiet", change("a"))
	other.set(1, 1, nil) // the one slot is held by a run of another store
	other.drive("quiet", "ana")
	for range 3 {
		other.tick()
	}
	other.wantRuns("with the slot held elsewhere", "quiet")
	other.wantEvents("with the slot held elsewhere", map[string]int{"run.created": 0})
	other.set(1, 0, nil)
	other.tick()
	other.wantRuns("once the other store's run is gone", "quiet", "a unended -")
}

// Two looks of one pursuit carried out and recorded side by side start one
// run: each record decides from the store's latest state.
func TestRacingLooksStartOneRun(t *testing.T) {
	e := newEnv(t, nil)
	e.pursuit("quiet", change("a"))
	e.set(4, 0, errors.New("no binding yet")) // the drive's own look starts nothing
	e.drive("quiet", "ana")
	e.wantRuns("before the race", "quiet")
	e.set(4, 0, nil)

	var ids [2]int64
	if err := e.s.Submit(bg, func(tx *state.Tx) error {
		for i := range ids {
			var err error
			if ids[i], err = tx.Intent(LookKind, look.In{Store: tx.StoreDir(), Pursuit: "quiet", At: tx.Now()}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	e.settle()
	if n := e.count(`SELECT count(*) FROM intents WHERE id IN (?, ?) AND state = 'done'`, ids[0], ids[1]); n != 2 {
		t.Fatalf("%d of the two looks are done, want both", n)
	}
	e.wantRuns("after two looks", "quiet", "a unended -")
	e.wantEvents("after two looks", map[string]int{"run.created": 1})
	if n := e.count(`SELECT count(*) FROM intents WHERE kind = ?`, staterun.StartKind); n != 1 {
		t.Fatalf("%d start intents, want 1", n)
	}
}

// With no forge, runs start, a change merged in version control lands and
// the next starts, a change with a PR stays held until it lands, and nothing
// is recorded as abandoned.
func TestNoForgeLandsFromVersionControl(t *testing.T) {
	e := newEnv(t, nil)
	e.pursuit("quiet", change("a"), change("b", "a"))
	e.drive("quiet", "ana")
	e.wantRuns("after driving", "quiet", "a unended -")
	e.result(e.run("quiet", "a"), pr(1))
	for range 3 {
		e.tick()
	}
	e.wantRuns("with a's PR unseen", "quiet", "a ended -")
	e.wantStates("with a's PR unseen", "quiet", "a held: "+decide.ReasonOpenPR+pr(1), "b held: after a has not landed")
	if out := e.lastLook(); out.Forge != "" || len(out.Seen) != 0 {
		t.Fatalf("the look's forge = %q, seen %v; want the forge not asked", out.Forge, out.Seen)
	}
	e.merge("quiet", "a")
	e.tick()
	e.wantRuns("after a merged", "quiet", "a ended -", "b unended -")
	e.wantStates("after a merged", "quiet", "a landed", "b running")
	e.wantEvents("after a merged", map[string]int{"change.landed": 1, "run.pr": 0, "change.abandoned": 0, "run.created": 2})
	if n := e.count(`SELECT count(*) FROM needs_you`); n != 0 {
		t.Fatalf("%d Needs you items, want none", n)
	}
	if n, next := e.backoff("quiet"); n != 0 || next != "" {
		t.Fatalf("backoff = %d, %q; want untouched", n, next)
	}
}

// A PR the forge says merged, whose commit is not on the default branch here,
// is stored as merged and holds its change, not landed and not started
// again; once the commit is here, the change lands.
func TestMergedOnTheForgeNotInTheCheckout(t *testing.T) {
	e := newEnv(t, newForge())
	e.pursuit("quiet", change("a"), change("b", "a"))
	e.drive("quiet", "ana")
	e.ff.say(pr(1), forge.PRMerged)
	e.result(e.run("quiet", "a"), pr(1))
	for range 4 {
		e.tick()
	}
	e.wantRuns("merged on the forge only", "quiet", "a ended merged")
	e.wantStates("merged on the forge only", "quiet", "a held: "+decide.ReasonMerged+pr(1), "b held: after a has not landed")
	e.wantEvents("merged on the forge only", map[string]int{"run.pr": 1, "change.landed": 0, "run.created": 1})
	if state := e.text(`SELECT state FROM changes WHERE name = 'a'`); state != "open" {
		t.Fatalf("a is %s, want open", state)
	}
	if asked := e.asked(); asked != 1 {
		t.Fatalf("the forge was asked %d times, want once: a merged PR is not asked about again", asked)
	}
	e.merge("quiet", "a")
	e.tick()
	e.wantRuns("once the commit is here", "quiet", "a ended merged", "b unended -")
	e.wantStates("once the commit is here", "quiet", "a landed", "b running")
	e.wantEvents("once the commit is here", map[string]int{"change.landed": 1, "run.created": 2})
}

// A run that ended in error and one a person stopped each hold their change:
// no new run starts until a person answers, then exactly one does. An answer
// for a change that is not waiting is refused.
func TestARunEndedWithoutAPRWaitsForAnAnswer(t *testing.T) {
	e := newEnv(t, nil)
	e.pursuit("quiet", change("a"), change("b"))
	e.drive("quiet", "ana")
	if _, err := needsyou.SetState(bg, e.s, staterun.StateIn{Run: e.run("quiet", "a"), State: staterun.StateError, Reason: "it crashed"}); err != nil {
		t.Fatal(err)
	}
	if _, err := needsyou.Stop(bg, e.s, staterun.StopIn{Run: e.run("quiet", "b"), By: "ana"}); err != nil {
		t.Fatal(err)
	}
	for range 4 {
		e.tick()
	}
	e.wantRuns("after both ended without a PR", "quiet", "a ended -", "b ended -")
	e.wantStates("after both ended without a PR", "quiet", "a held: "+decide.ReasonNoPR, "b held: "+decide.ReasonNoPR)
	if got := e.text(`SELECT group_concat(state, ',') FROM (SELECT state FROM runs ORDER BY id)`); got != "error,stopped" {
		t.Fatalf("the runs' states = %q, want error,stopped", got)
	}
	// The run that ended in error has its one error item; the stopped run has
	// none. Each answer below ends what its change has open.
	if got := e.text(`SELECT group_concat(c.name || ' ' || n.kind, ',') FROM needs_you n JOIN changes c ON c.id = n.change_id WHERE n.done_at IS NULL`); got != "a error" {
		t.Fatalf("the open items = %q, want a's one error item", got)
	}

	for _, name := range []string{"a", "b"} {
		if _, err := Again(bg, e.s, AgainIn{Pursuit: "quiet", Change: name, By: "ana"}); err != nil {
			t.Fatal(err)
		}
	}
	if n := e.count(`SELECT count(*) FROM needs_you WHERE done_at IS NULL OR done_by IS NOT 'ana'`); n != 0 {
		t.Fatalf("%d items open or ended by another, want a's error item ended by ana", n)
	}
	for _, name := range []string{"a", "b"} {
		_, err := Again(bg, e.s, AgainIn{Pursuit: "quiet", Change: name, By: "ana"})
		if !errors.Is(err, ErrNotWaiting) {
			t.Fatalf("a second answer for %s = %v, want the refusal not waiting", name, err)
		}
	}
	for range 3 {
		e.tick()
	}
	e.wantRuns("after the answers", "quiet", "a ended -", "b ended -", "a unended -", "b unended -")
	e.wantEvents("after the answers", map[string]int{"change.again": 2, "run.created": 4})
	_, err := Again(bg, e.s, AgainIn{Pursuit: "quiet", Change: "a", By: "ana"})
	var refusal *work.Refusal
	if !errors.As(err, &refusal) || !errors.Is(err, ErrNotWaiting) {
		t.Fatalf("an answer for a running change = %v, want the refusal not waiting", err)
	}
}

// A pursuit stopped while driven starts nothing more, writes no more looks,
// and its tick ends.
func TestAStoppedPursuitStartsNothingMore(t *testing.T) {
	e := newEnv(t, nil)
	e.pursuit("quiet", change("a"), change("b"))
	e.set(1, 0, nil)
	e.drive("quiet", "ana")
	e.wantRuns("after driving", "quiet", "a unended -")
	if _, err := work.StopPursuit(bg, e.s, work.StopIn{Slug: "quiet", Person: "ana"}); err != nil {
		t.Fatal(err)
	}
	e.result(e.run("quiet", "a"), pr(1)) // a slot frees
	looks := e.count(`SELECT count(*) FROM intents WHERE kind = ?`, LookKind)
	for range 5 {
		e.tick()
	}
	e.wantRuns("after the stop", "quiet", "a ended -")
	e.wantEvents("after the stop", map[string]int{"run.created": 1, "pursuit.stopped": 1})
	if e.ticking("quiet") {
		t.Fatal("the tick outlived the stop")
	}
	if got := e.count(`SELECT count(*) FROM intents WHERE kind = ?`, LookKind); got != looks {
		t.Fatalf("%d looks were written after the stop", got-looks)
	}
	if next, ok := e.s.NextTimer(); ok && !next.After(e.c.Now().Add(time.Hour)) {
		t.Fatalf("NextTimer = %s: a timer still keeps the engine up after the stop", next)
	}
}
