package needsyou

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dphaener/physa/internal/plan"
	planprogress "github.com/dphaener/physa/internal/progress"
	"github.com/dphaener/physa/internal/signal"
	"github.com/dphaener/physa/internal/state"
	"github.com/dphaener/physa/internal/state/needsyou/answerfile"
	stateplan "github.com/dphaener/physa/internal/state/plan"
	staterun "github.com/dphaener/physa/internal/state/run"
	"github.com/dphaener/physa/internal/state/work"
	"github.com/dphaener/physa/internal/store"
)

var bg = context.Background()

var testSignal = signal.Signal{Claim: "People get fewer pings.", For: "pings fall", Against: "pings stay", Window: "2099-01-01", Resolver: "ana"}

var sha = strings.Repeat("a", 40)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// env is a scratch store with the pursuit "quiet", ana's, whose plan has the
// changes flag and docs, and the state open on it with a fake clock.
type env struct {
	t   *testing.T
	dir string // the store directory
	c   *clock
	st  *store.Store
	s   *state.State
}

// stubKinds are the run kinds a started run and a result write, as stubs: the
// start intent starts no process, the watch timer ends nothing and the gate
// intent decides nothing.
func stubKinds() ([]state.TimerKind, []state.IntentKind) {
	nothing := func(context.Context, state.Intent) (string, error) { return "", nil }
	return []state.TimerKind{{Name: staterun.WatchKind, Fire: func(*state.Tx, state.Timer) error { return nil }}},
		[]state.IntentKind{
			{Name: staterun.StartKind, Repeat: "the test's Do does nothing.", Do: nothing},
			{Name: staterun.GateKind, Repeat: "the test's Do does nothing.", Do: nothing},
		}
}

// newEnv opens the store with the answer file's real kind.
func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, dir: filepath.Join(t.TempDir(), "repo", ".git", "physa"),
		c: &clock{t: time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)}}
	if err := os.MkdirAll(e.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	e.open(e.dir, answerfile.Kinds())
	t.Cleanup(e.close)
	e.seed()
	return e
}

// open opens the store and the state with the stub run kinds and the given
// kinds for the answer's file. storeDir is what the state is told its store
// directory is: empty for a state with none.
func (e *env) open(storeDir string, answer []state.IntentKind) {
	e.t.Helper()
	st, err := store.Open(bg, e.dir)
	if err != nil {
		e.t.Fatal(err)
	}
	timers, intents := stubKinds()
	s, err := state.Open(st, state.Options{StoreDir: storeDir, Now: e.c.Now, Timers: timers, Intents: append(intents, answer...)})
	if err != nil {
		e.t.Fatal(err)
	}
	e.st, e.s = st, s
}

func (e *env) close() {
	if e.s != nil {
		e.s.Close(bg)
		e.st.Close()
		e.s, e.st = nil, nil
	}
}

func (e *env) seed() {
	e.t.Helper()
	if _, err := work.AddIdea(bg, e.s, work.IdeaIn{Text: "quiet", Slug: "quiet", Person: "ana"}); err != nil {
		e.t.Fatal(err)
	}
	if _, err := work.StartPursuit(bg, e.s, work.PursueIn{Slug: "quiet", Signal: testSignal, Person: "ana"}); err != nil {
		e.t.Fatal(err)
	}
	var p plan.Plan
	for _, n := range []string{"flag", "docs"} {
		p.Changes = append(p.Changes, plan.Change{Name: n, Capability: "ideas", What: "Do " + n + ".", Acceptance: []string{"it works"}})
	}
	if _, err := stateplan.Set(bg, e.s, stateplan.SetIn{Pursuit: "quiet", Person: "ana", Plan: p}); err != nil {
		e.t.Fatal(err)
	}
}

func startIn(change string) staterun.StartIn {
	return staterun.StartIn{Pursuit: "quiet", Change: change, Level: 2, StartCmd: "harness start {change}", ResultCmd: "harness result {run}", StopCmd: "harness stop"}
}

// start starts a run of the change through this package.
func (e *env) start(change string) staterun.Run {
	e.t.Helper()
	r, err := Start(bg, e.s, startIn(change))
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

func (e *env) ask(run int64, text string) Asked {
	e.t.Helper()
	a, err := Ask(bg, e.s, staterun.AskIn{Run: run, Question: text})
	if err != nil {
		e.t.Fatal(err)
	}
	return a
}

func (e *env) state(run int64, st string) staterun.Run {
	e.t.Helper()
	r, err := SetState(bg, e.s, staterun.StateIn{Run: run, State: st})
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

func (e *env) lookup(run int64) staterun.Run {
	e.t.Helper()
	var r staterun.Run
	err := e.s.Submit(bg, func(tx *state.Tx) (err error) {
		r, err = staterun.Lookup(tx, run)
		return err
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

// end ends the run in the named way, through this package.
func (e *env) end(run int64, how string) {
	e.t.Helper()
	var err error
	switch how {
	case "result":
		_, err = Result(bg, e.s, staterun.ResultIn{Run: run, Branch: "work", Commit: sha, PR: "https://example.com/pr/1"})
	case "error":
		_, err = SetState(bg, e.s, staterun.StateIn{Run: run, State: staterun.StateError, Reason: "the harness exited 3"})
	case "stop":
		_, err = Stop(bg, e.s, staterun.StopIn{Run: run, By: "ana"})
	case "lost":
		err = e.s.Submit(bg, func(tx *state.Tx) error { return Lost(tx, run, "the engine lost the run's process") })
	default:
		e.t.Fatalf("no way to end a run called %q", how)
	}
	if err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) count(query string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.st.DB().QueryRow(query, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

// text reads one text value, "" for NULL or no row.
func (e *env) text(query string, args ...any) string {
	e.t.Helper()
	var s string
	if err := e.st.DB().QueryRow("SELECT coalesce(("+query+"), '')", args...).Scan(&s); err != nil {
		e.t.Fatal(err)
	}
	return s
}

func (e *env) exec(query string, args ...any) {
	e.t.Helper()
	if _, err := e.st.DB().Exec(query, args...); err != nil {
		e.t.Fatal(err)
	}
}

// events counts the events of a kind.
func (e *env) events(kind string) int {
	e.t.Helper()
	return e.count(`SELECT count(*) FROM events WHERE kind = ?`, kind)
}

// items counts the run's items of a kind, open or all.
func (e *env) items(run int64, kind string, open bool) int {
	e.t.Helper()
	q := `SELECT count(*) FROM needs_you WHERE run_id = ? AND kind = ?`
	if open {
		q += ` AND done_at IS NULL`
	}
	return e.count(q, run, kind)
}

// stall adds an open stall item for the run with SQL, as the stall check
// will.
func (e *env) stall(run int64) {
	e.t.Helper()
	e.exec(`INSERT INTO needs_you (person, kind, pursuit_id, change_id, run_id, text, created_at)
		SELECT 'ana', 'stall', pursuit_id, change_id, id, 'the run made no progress', ? FROM runs WHERE id = ?`, stamp(e.c.Now()), run)
}

// snap is everything a refused command must leave as it was: the events, the
// items, the intents and timers, and the runs and asks, row by row.
func (e *env) snap() string {
	e.t.Helper()
	var b strings.Builder
	for _, q := range []string{
		`SELECT id, kind, coalesce(person, ''), data FROM events ORDER BY id`,
		`SELECT id, kind, person, text, coalesce(done_at, ''), coalesce(done_by, ''), coalesce(ask_id, 0) FROM needs_you ORDER BY id`,
		`SELECT id, kind, payload FROM intents ORDER BY id`,
		`SELECT kind, key FROM timers ORDER BY kind, key`,
		`SELECT id, state, coalesce(reported_state, ''), coalesce(progress_at, ''), coalesce(ended_at, ''), coalesce(stderr_tail, '') FROM runs ORDER BY id`,
		`SELECT id, question, coalesce(answer, ''), coalesce(answered_by, ''), coalesce(answered_at, '') FROM run_asks ORDER BY id`,
	} {
		rows, err := e.st.DB().Query(q)
		if err != nil {
			e.t.Fatal(err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]sql.NullString, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				e.t.Fatal(err)
			}
			for _, v := range vals {
				b.WriteString(v.String + "|")
			}
			b.WriteString("\n")
		}
		if err := rows.Close(); err != nil {
			e.t.Fatal(err)
		}
		b.WriteString("--\n")
	}
	return b.String()
}

// refused runs f, which must be refused with the kind and store nothing. It
// returns the refusal's message.
func (e *env) refused(kind error, f func() error) string {
	e.t.Helper()
	e.settle() // an intent recorded meanwhile would append its own event
	before := e.snap()
	err := f()
	var r *work.Refusal
	if !errors.As(err, &r) || !errors.Is(err, kind) {
		e.t.Fatalf("got %v, want a refusal of kind %q", err, kind)
	}
	if after := e.snap(); after != before {
		e.t.Fatalf("a refused command stored something:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	return r.Msg
}

func TestAskBlocksAndAddsOneItem(t *testing.T) {
	e := newEnv(t)
	r := e.start("flag")
	e.c.add(time.Minute)

	a := e.ask(r.ID, "  May I drop the old flag?  ")
	if !a.Waits || a.Kind != staterun.KindAsk || a.Run != r.ID || a.ID == 0 {
		t.Fatalf("the ask's reply is %+v, want one that waits on a person", a)
	}
	if got := e.lookup(r.ID).State; got != staterun.StateBlocked {
		t.Fatalf("the run is %s after its ask, want blocked", got)
	}
	var person, kind, text string
	var pursuit, change, run, ask int64
	if err := e.st.DB().QueryRow(`SELECT n.person, n.kind, n.text, pu.id, c.id, n.run_id, n.ask_id FROM needs_you n
		JOIN pursuits pu ON pu.id = n.pursuit_id JOIN changes c ON c.id = n.change_id
		WHERE pu.slug = 'quiet' AND c.name = 'flag' AND n.done_at IS NULL`).Scan(&person, &kind, &text, &pursuit, &change, &run, &ask); err != nil {
		t.Fatal(err)
	}
	if person != "ana" || kind != KindAsk || text != "May I drop the old flag?" || run != r.ID || ask != a.ID {
		t.Fatalf("the item is %s %s %q run %d ask %d, want ana's ask item with the ask's text, run %d and ask %d", person, kind, text, run, ask, r.ID, a.ID)
	}
	if got, want := e.text(`SELECT progress_at FROM runs WHERE id = ?`, r.ID), stamp(e.c.Now()); got != want {
		t.Fatalf("the run's progress is stamped %q, want %q", got, want)
	}
	if n := e.events("run.ask"); n != 1 {
		t.Fatalf("%d run.ask events, want 1", n)
	}
	if n := e.events("run.state"); n != 1 {
		t.Fatalf("%d run.state events, want 1: the block", n)
	}

	b := e.ask(r.ID, "And the docs page?")
	if !b.Waits || b.ID == a.ID {
		t.Fatalf("the second ask's reply is %+v", b)
	}
	if n := e.items(r.ID, KindAsk, true); n != 2 {
		t.Fatalf("%d open ask items after two asks, want 2", n)
	}
	if n := e.events("run.state"); n != 1 {
		t.Fatalf("%d run.state events after a second ask, want 1: the run was blocked already", n)
	}
	if n := e.count(`SELECT count(*) FROM needs_you`); n != 2 {
		t.Fatalf("%d items in all, want 2", n)
	}
}

func TestAskRefusalsAreTheRuns(t *testing.T) {
	e := newEnv(t)
	r := e.start("flag")
	e.refused(staterun.ErrMissing, func() error { _, err := Ask(bg, e.s, staterun.AskIn{Run: r.ID, Question: "  "}); return err })
	e.refused(staterun.ErrUnknownRun, func() error { _, err := Ask(bg, e.s, staterun.AskIn{Run: 99, Question: "May I?"}); return err })
}

func TestStateIsKeptWhileAnAskIsOpen(t *testing.T) {
	e := newEnv(t)
	r := e.start("flag")
	e.ask(r.ID, "May I drop the old flag?")
	kept := func() int {
		return e.count(`SELECT count(*) FROM events WHERE kind = 'run.state' AND json_extract(data, '$.kept') = 'blocked'`)
	}
	check := func(what, reported string, keptEvents, progressEvents int) {
		t.Helper()
		if got := e.lookup(r.ID).State; got != staterun.StateBlocked {
			t.Fatalf("%s: the run is %s, want blocked", what, got)
		}
		if got := e.text(`SELECT reported_state FROM runs WHERE id = ?`, r.ID); got != reported {
			t.Fatalf("%s: the state last reported is %q, want %q", what, got, reported)
		}
		if got, want := e.text(`SELECT progress_at FROM runs WHERE id = ?`, r.ID), stamp(e.c.Now()); got != want {
			t.Fatalf("%s: progress is stamped %q, want %q", what, got, want)
		}
		if got := kept(); got != keptEvents {
			t.Fatalf("%s: %d kept run.state events, want %d", what, got, keptEvents)
		}
		if got := e.events(EventProgress); got != progressEvents {
			t.Fatalf("%s: %d run.progress events, want %d", what, got, progressEvents)
		}
	}

	e.c.add(time.Minute)
	if got := e.state(r.ID, staterun.StateWorking); got.State != staterun.StateBlocked {
		t.Fatalf("working with an ask open returned the run as %s, want blocked", got.State)
	}
	check("working", "working", 1, 0)
	if got := e.text(`SELECT json_extract(data, '$.state') FROM events WHERE kind = 'run.state' ORDER BY id DESC LIMIT 1`); got != "working" {
		t.Fatalf("the kept event says the state %q was reported, want working", got)
	}

	// The same state again, later: no run.state, and the progress it is.
	e.c.add(time.Minute)
	e.state(r.ID, staterun.StateWorking)
	check("working again", "working", 1, 1)

	// And again within the same second: nothing moved, so nothing is written.
	e.state(r.ID, staterun.StateWorking)
	check("working again at once", "working", 1, 1)

	e.c.add(time.Minute)
	if got := e.state(r.ID, staterun.StateDone); got.State != staterun.StateBlocked {
		t.Fatalf("done with an ask open returned the run as %s, want blocked", got.State)
	}
	check("done", "done", 2, 1)

	// A stderr tail given with a kept state is stored, cut to its end on a
	// whole character.
	e.c.add(time.Minute)
	long := strings.Repeat("x", staterun.TailMax) + "é"
	got, err := SetState(bg, e.s, staterun.StateIn{Run: r.ID, State: staterun.StateWorking, StderrTail: long})
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.Repeat("x", staterun.TailMax-2) + "é"; got.StderrTail != want || e.lookup(r.ID).StderrTail != want {
		t.Fatalf("the kept tail has %d bytes, want the last %d on a whole character", len(got.StderrTail), len(want))
	}
	check("working with a tail", "working", 3, 1)
	if n := e.events("run.state"); n != 4 {
		t.Fatalf("%d run.state events in all, want 4: the block and three kept reports", n)
	}
}

func TestKeptStateRefusesWhatTheRunRefuses(t *testing.T) {
	e := newEnv(t)
	asked, plain := e.start("flag"), e.start("docs")
	e.ask(asked.ID, "May I drop the old flag?")

	for _, c := range []struct {
		name string
		kind error
		in   staterun.StateIn
	}{
		{"a bogus state", staterun.ErrBadState, staterun.StateIn{State: "napping"}},
		{"stopped", staterun.ErrBadState, staterun.StateIn{State: staterun.StateStopped}},
		{"working with a reason", staterun.ErrBadReason, staterun.StateIn{State: staterun.StateWorking, Reason: "because"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e.t = t
			theirs := c.in
			theirs.Run = plain.ID
			want := e.refused(c.kind, func() error { _, err := staterun.SetState(bg, e.s, theirs); return err })
			ours := c.in
			ours.Run = asked.ID
			if got := e.refused(c.kind, func() error { _, err := SetState(bg, e.s, ours); return err }); got != want {
				t.Fatalf("the kept path refuses with %q, the run's command with %q", got, want)
			}
		})
	}
	e.t = t

	// An unknown run and an ended one name the run, so both commands are
	// given the same one.
	same := func(kind error, in staterun.StateIn) {
		t.Helper()
		want := e.refused(kind, func() error { _, err := staterun.SetState(bg, e.s, in); return err })
		if got := e.refused(kind, func() error { _, err := SetState(bg, e.s, in); return err }); got != want {
			t.Fatalf("this package refuses with %q, the run's command with %q", got, want)
		}
	}
	same(staterun.ErrUnknownRun, staterun.StateIn{Run: 99, State: staterun.StateWorking})
	e.end(asked.ID, "stop")
	same(staterun.ErrEnded, staterun.StateIn{Run: asked.ID, State: staterun.StateWorking})
	same(staterun.ErrEnded, staterun.StateIn{Run: asked.ID, State: staterun.StateError})
}

func TestStateWithNoAskIsTheRunsCommand(t *testing.T) {
	e := newEnv(t)
	r := e.start("flag")
	e.c.add(time.Minute)
	if got := e.state(r.ID, staterun.StateDone); got.State != staterun.StateDone {
		t.Fatalf("done with no ask open returned the run as %s, want done", got.State)
	}
	if got := e.text(`SELECT reported_state FROM runs WHERE id = ?`, r.ID); got != "done" {
		t.Fatalf("the state last reported is %q, want done", got)
	}
	// The same state again is one more run.state, as the run's command
	// appends, and the run's progress.
	e.c.add(time.Minute)
	e.state(r.ID, staterun.StateDone)
	if n := e.events("run.state"); n != 2 {
		t.Fatalf("%d run.state events, want 2", n)
	}
	if got, want := e.text(`SELECT progress_at FROM runs WHERE id = ?`, r.ID), stamp(e.c.Now()); got != want {
		t.Fatalf("progress is stamped %q, want %q", got, want)
	}
	if n := e.count(`SELECT count(*) FROM needs_you`); n != 0 {
		t.Fatalf("%d items, want none: a reported state alone needs nobody", n)
	}
}

func TestReportsStampProgress(t *testing.T) {
	e := newEnv(t)
	r := e.start("flag")
	reports := map[string]func() error{
		"call": func() error {
			_, err := Call(bg, e.s, staterun.CallIn{Run: r.ID, Choice: "kept the flag", Reason: "it is still read"})
			return err
		},
		"finding": func() error {
			_, err := Finding(bg, e.s, staterun.FindingIn{Run: r.ID, Check: "lint", Level: "note", Text: "clean"})
			return err
		},
		"outcome": func() error {
			_, err := Outcome(bg, e.s, staterun.OutcomeIn{Run: r.ID, Item: 1, Verdict: "passed", Commit: sha, VouchedBy: "the harness"})
			return err
		},
	}
	for _, name := range []string{"call", "finding", "outcome"} {
		e.c.add(time.Minute)
		if err := reports[name](); err != nil {
			t.Fatal(err)
		}
		if got, want := e.text(`SELECT progress_at FROM runs WHERE id = ?`, r.ID), stamp(e.c.Now()); got != want {
			t.Fatalf("after a %s progress is stamped %q, want %q", name, got, want)
		}
		if n := e.events("run." + name); n != 1 {
			t.Fatalf("%d run.%s events, want 1", n, name)
		}
	}
	e.c.add(time.Minute)
	e.end(r.ID, "result")
	ended := stamp(e.c.Now())
	if got := e.text(`SELECT progress_at FROM runs WHERE id = ?`, r.ID); got != ended {
		t.Fatalf("after its first result progress is stamped %q, want %q", got, ended)
	}
	// An ended run makes no progress, whatever is still reported on it.
	for _, name := range []string{"call", "finding", "outcome"} {
		e.c.add(time.Minute)
		if err := reports[name](); err != nil {
			t.Fatal(err)
		}
	}
	e.end(r.ID, "result")
	if got := e.text(`SELECT progress_at FROM runs WHERE id = ?`, r.ID); got != ended {
		t.Fatalf("reports on an ended run moved its progress to %q, want %q", got, ended)
	}
}

func TestAskOnAnEndedRunWaitsForNobody(t *testing.T) {
	e := newEnv(t)
	r := e.start("flag")
	e.end(r.ID, "result")
	before := e.lookup(r.ID)

	a := e.ask(r.ID, "Was that the right branch?")
	if a.Waits || a.ID == 0 || a.Kind != staterun.KindAsk {
		t.Fatalf("the ask's reply is %+v, want a stored ask that waits for nobody", a)
	}
	if n := e.count(`SELECT count(*) FROM run_asks WHERE run_id = ?`, r.ID); n != 1 {
		t.Fatalf("%d asks on the run's record, want 1", n)
	}
	if n := e.count(`SELECT count(*) FROM needs_you`); n != 0 {
		t.Fatalf("%d items, want none", n)
	}
	if after := e.lookup(r.ID); after != before {
		t.Fatalf("the ended run changed: %+v, was %+v", after, before)
	}
	if got := e.text(`SELECT progress_at FROM runs WHERE id = ?`, r.ID); got != stamp(before.Ended) {
		t.Fatalf("the ended run's progress moved to %q", got)
	}
}

func TestErrorAddsExactlyOneItem(t *testing.T) {
	e := newEnv(t)

	// From a reported error, on a pursuit that is not driven.
	first := e.start("flag")
	e.end(first.ID, "error")
	if n := e.items(first.ID, KindError, true); n != 1 {
		t.Fatalf("%d open error items for the run, want 1", n)
	}
	text := e.text(`SELECT text FROM needs_you WHERE run_id = ? AND kind = 'error'`, first.ID)
	for _, want := range []string{fmt.Sprintf("the run %d ", first.ID), `"quiet/flag"`, "the harness exited 3", "physa run start quiet flag"} {
		if !strings.Contains(text, want) {
			t.Fatalf("the error item says %q, want it to hold %q", text, want)
		}
	}
	if got := e.text(`SELECT person FROM needs_you WHERE run_id = ?`, first.ID); got != "ana" {
		t.Fatalf("the error item waits on %q, want ana", got)
	}

	// From a lost run, on a driven pursuit: the way to run it again is the
	// loop's.
	e.exec(`UPDATE pursuits SET driven_by = 'ana', driven_at = ? WHERE slug = 'quiet'`, stamp(e.c.Now()))
	second := e.start("docs")
	e.end(second.ID, "lost")
	text = e.text(`SELECT text FROM needs_you WHERE run_id = ? AND kind = 'error'`, second.ID)
	for _, want := range []string{fmt.Sprintf("the run %d ", second.ID), `"quiet/docs"`, "the engine lost the run's process", "physa pursuit drive quiet --again docs"} {
		if !strings.Contains(text, want) {
			t.Fatalf("the error item says %q, want it to hold %q", text, want)
		}
	}
	e.end(second.ID, "lost")
	if n := e.items(second.ID, KindError, false); n != 1 {
		t.Fatalf("%d error items after the run was lost twice, want 1", n)
	}
	if n := e.events("run.state"); n != 2 {
		t.Fatalf("%d run.state events, want 2: a second loss appends none", n)
	}

	// An error with no reason says none.
	e.exec(`UPDATE pursuits SET driven_by = NULL, driven_at = NULL WHERE slug = 'quiet'`)
	third := e.start("docs")
	if _, err := SetState(bg, e.s, staterun.StateIn{Run: third.ID, State: staterun.StateError}); err != nil {
		t.Fatal(err)
	}
	if got, want := e.text(`SELECT text FROM needs_you WHERE run_id = ?`, third.ID),
		fmt.Sprintf(`the run %d of the change "quiet/docs" ended in error; to run it again: physa run start quiet docs`, third.ID); got != want {
		t.Fatalf("the error item says %q, want %q", got, want)
	}

	// A stopped run adds none, and neither does a run with a result.
	stopped := e.start("flag")
	e.end(stopped.ID, "stop")
	done := e.start("flag")
	e.end(done.ID, "result")
	for _, id := range []int64{stopped.ID, done.ID} {
		if n := e.count(`SELECT count(*) FROM needs_you WHERE run_id = ?`, id); n != 0 {
			t.Fatalf("%d items for the run %d, want none", n, id)
		}
	}
	if n := e.count(`SELECT count(*) FROM needs_you WHERE kind = 'error'`); n != 3 {
		t.Fatalf("%d error items in all, want 3", n)
	}
}

func TestRunEndEndsItsItems(t *testing.T) {
	for _, how := range []string{"result", "error", "stop", "lost"} {
		t.Run(how, func(t *testing.T) {
			e := newEnv(t)
			r, other := e.start("flag"), e.start("docs")
			e.ask(r.ID, "May I drop the old flag?")
			e.ask(r.ID, "And the docs page?")
			e.stall(r.ID)
			e.ask(other.ID, "Which page?")
			e.stall(other.ID)

			e.c.add(time.Minute)
			e.end(r.ID, how)
			at := stamp(e.c.Now())
			if n := e.count(`SELECT count(*) FROM needs_you WHERE run_id = ? AND kind IN ('ask', 'stall') AND done_at = ? AND done_by IS NULL`, r.ID, at); n != 3 {
				t.Fatalf("%d of the run's ask and stall items ended now with nobody named, want 3", n)
			}
			if n := e.count(`SELECT count(*) FROM run_asks WHERE run_id = ? AND answer IS NULL AND answered_by IS NULL AND answered_at IS NULL`, r.ID); n != 2 {
				t.Fatalf("%d of the run's asks are unanswered, want both", n)
			}
			wantError := 0
			if how == "error" || how == "lost" {
				wantError = 1
			}
			if n := e.items(r.ID, KindError, true); n != wantError {
				t.Fatalf("%d open error items, want %d", n, wantError)
			}
			if n := e.count(`SELECT count(*) FROM needs_you WHERE run_id = ? AND done_at IS NULL`, other.ID); n != 2 {
				t.Fatalf("%d open items left on the other run, want its 2", n)
			}
		})
	}
}

func TestLaterRunEndsTheErrorItem(t *testing.T) {
	e := newEnv(t)
	flag, docs := e.start("flag"), e.start("docs")
	e.end(flag.ID, "error")
	e.end(docs.ID, "error")

	// A refused start writes nothing, whichever way it is refused.
	e.refused(staterun.ErrUnknownChange, func() error { _, err := Start(bg, e.s, startIn("nope")); return err })
	e.refused(staterun.ErrMissing, func() error {
		in := startIn("flag")
		in.StartCmd = " "
		_, err := Start(bg, e.s, in)
		return err
	})
	e.refused(staterun.ErrBadLevel, func() error {
		_, err := Create(bg, e.s, staterun.CreateIn{Pursuit: "quiet", Change: "flag", Level: 7})
		return err
	})

	e.c.add(time.Minute)
	again := e.start("flag")
	if n := e.count(`SELECT count(*) FROM needs_you WHERE run_id = ? AND kind = 'error' AND done_at = ? AND done_by IS NULL`, flag.ID, stamp(e.c.Now())); n != 1 {
		t.Fatalf("the earlier run's error item was not ended now with nobody named (%d)", n)
	}
	if n := e.items(docs.ID, KindError, true); n != 1 {
		t.Fatalf("%d open error items for the other change's run, want 1: a run of flag ends nothing of docs", n)
	}
	if n := e.events("run.created"); n != 3 {
		t.Fatalf("%d run.created events, want 3", n)
	}

	// The new run's own error item stays open, and Create ends it as Start does.
	e.end(again.ID, "error")
	if n := e.items(again.ID, KindError, true); n != 1 {
		t.Fatalf("%d open error items for the second run of flag, want 1", n)
	}
	created, err := Create(bg, e.s, staterun.CreateIn{Pursuit: "quiet", Change: "flag", Level: 0})
	if err != nil {
		t.Fatal(err)
	}
	if n := e.count(`SELECT count(*) FROM needs_you WHERE kind = 'error' AND done_at IS NULL AND change_id = (SELECT change_id FROM runs WHERE id = ?)`, created.ID); n != 0 {
		t.Fatalf("%d open error items for flag after a created run, want none", n)
	}
	if n := e.items(docs.ID, KindError, true); n != 1 {
		t.Fatalf("%d open error items for docs, want 1", n)
	}
}

// An error item ends when its change lands or leaves the plan, so a run that
// ends in error after that adds none: no later run, --again, landing or
// replan would come to end it.
func TestErrorAfterTheChangeIsOverAddsNoItem(t *testing.T) {
	for name, over := range map[string]func(e *env) error{
		"landed": func(e *env) error {
			return stateplan.Land(bg, e.s, "quiet", map[string]planprogress.Landing{"flag": {Commit: sha, At: e.c.Now()}})
		},
		"dropped from the plan": func(e *env) error {
			_, err := stateplan.Set(bg, e.s, stateplan.SetIn{Pursuit: "quiet", Reason: "flag is not needed", Person: "ana",
				Plan: plan.Plan{Changes: []plan.Change{{Name: "docs", Capability: "ideas", What: "Do docs.", Acceptance: []string{"it works"}}}}})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			before, after := e.start("flag"), e.start("flag")
			e.end(before.ID, "error")
			if n := e.items(before.ID, KindError, true); n != 1 {
				t.Fatalf("the run that ended in error first has %d open error items, want 1", n)
			}
			if err := over(e); err != nil {
				t.Fatal(err)
			}
			e.end(after.ID, "error")
			if n := e.count(`SELECT count(*) FROM needs_you WHERE kind = 'error' AND done_at IS NULL`); n != 0 {
				t.Errorf("%d error items are open for a change that is over, want 0", n)
			}
			if r := e.lookup(after.ID); r.State != staterun.StateError || r.Ended.IsZero() {
				t.Errorf("the run is %q, ended %v, want it ended in error on its record", r.State, r.Ended)
			}
		})
	}
}
