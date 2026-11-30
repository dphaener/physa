package run

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dphaener/physa/internal/plan"
	"github.com/dphaener/physa/internal/signal"
	"github.com/dphaener/physa/internal/state"
	stateplan "github.com/dphaener/physa/internal/state/plan"
	"github.com/dphaener/physa/internal/state/work"
	"github.com/dphaener/physa/internal/store"
)

var bg = context.Background()

var testSignal = signal.Signal{Claim: "People get fewer pings.", For: "pings fall", Against: "pings stay", Window: "2026-12-15", Resolver: "ana"}

var (
	shaA   = strings.Repeat("a", 40)
	shaB   = strings.Repeat("b", 40)
	sha256 = strings.Repeat("c", 64)
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) tick() {
	c.mu.Lock()
	c.t = c.t.Add(time.Minute)
	c.mu.Unlock()
}

type env struct {
	t  *testing.T
	s  *state.State
	st *store.Store
	c  *clock
}

// newEnv opens a scratch store with the pursuit "quiet", whose plan has the
// changes flag and docs; a later revision dropped the change old.
func newEnv(t *testing.T) *env {
	t.Helper()
	st, err := store.Open(bg, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	c := &clock{t: time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC)}
	s, err := state.Open(st, state.Options{Now: c.Now})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close(bg) })
	e := &env{t, s, st, c}
	if _, err := work.AddIdea(bg, s, work.IdeaIn{Text: "quiet", Slug: "quiet", Person: "ana"}); err != nil {
		t.Fatal(err)
	}
	if _, err := work.StartPursuit(bg, s, work.PursueIn{Slug: "quiet", Signal: testSignal, Person: "ana"}); err != nil {
		t.Fatal(err)
	}
	for _, rev := range []struct {
		reason string
		names  []string
	}{{"", []string{"flag", "docs", "old"}}, {"old was not needed", []string{"flag", "docs"}}} {
		var p plan.Plan
		for _, n := range rev.names {
			p.Changes = append(p.Changes, plan.Change{Name: n, Capability: "ideas", What: "Do " + n + ".", Acceptance: []string{"it works"}})
		}
		if _, err := stateplan.Set(bg, s, stateplan.SetIn{Pursuit: "quiet", Reason: rev.reason, Person: "ana", Plan: p}); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

func (e *env) create(change string) Run {
	e.t.Helper()
	e.c.tick()
	r, err := Create(bg, e.s, CreateIn{Pursuit: "quiet", Change: change, Level: 1})
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

func (e *env) result(id int64, sha string) {
	e.t.Helper()
	e.c.tick()
	if _, err := Result(bg, e.s, ResultIn{Run: id, Branch: "feat/flag", Commit: sha, PR: "https://example.test/pr/1"}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) outcome(id int64, item int, sha string) Report {
	e.t.Helper()
	e.c.tick()
	rep, err := Outcome(bg, e.s, OutcomeIn{Run: id, Item: item, Verdict: "passed", Commit: sha, VouchedBy: "checker"})
	if err != nil {
		e.t.Fatal(err)
	}
	return rep
}

func (e *env) show(id int64) Detail {
	e.t.Helper()
	d, err := Show(bg, e.s, id)
	if err != nil {
		e.t.Fatal(err)
	}
	return d
}

// stales is each outcome's stale, oldest first.
func stales(d Detail) []bool {
	var out []bool
	for _, o := range d.Outcomes {
		out = append(out, o.Stale)
	}
	return out
}

// dump is every row of the run tables and of events, to tell a write.
func (e *env) dump() string {
	e.t.Helper()
	var b strings.Builder
	for _, table := range []string{"runs", "run_outcomes", "run_asks", "run_calls", "run_findings", "events"} {
		rows, err := e.st.DB().Query(`SELECT * FROM ` + table + ` ORDER BY id`)
		if err != nil {
			e.t.Fatal(err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				e.t.Fatal(err)
			}
			fmt.Fprintf(&b, "%s %v\n", table, vals)
		}
		rows.Close()
	}
	return b.String()
}

func (e *env) count(table string) int {
	e.t.Helper()
	var n int
	if err := e.st.DB().QueryRow(`SELECT count(*) FROM ` + table).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

// refused checks f fails with kind, as a work.Refusal, and writes nothing.
func (e *env) refused(kind error, f func() error) error {
	e.t.Helper()
	before := e.dump()
	err := f()
	if !errors.Is(err, kind) {
		e.t.Fatalf("err = %v, want %v", err, kind)
	}
	if !errors.As(err, new(*work.Refusal)) {
		e.t.Fatalf("err %v is not a Refusal", err)
	}
	if after := e.dump(); after != before {
		e.t.Fatalf("a refused call wrote:\nbefore %s\nafter %s", before, after)
	}
	return err
}

func TestCommandRefusals(t *testing.T) {
	e := newEnv(t)
	r := e.create("flag")
	e.result(r.ID, shaA)
	ended := e.create("docs")
	if _, err := SetState(bg, e.s, StateIn{Run: ended.ID, State: StateError}); err != nil {
		t.Fatal(err)
	}
	const unknown = 999
	res := func(in ResultIn) func() error { return func() error { _, err := Result(bg, e.s, in); return err } }
	out := func(in OutcomeIn) func() error { return func() error { _, err := Outcome(bg, e.s, in); return err } }
	okResult := ResultIn{Run: r.ID, Branch: "b", Commit: shaB, PR: "https://example.test/pr/2"}
	okOutcome := OutcomeIn{Run: r.ID, Item: 1, Verdict: "passed", Commit: shaA, VouchedBy: "checker"}
	with := func(f func(*OutcomeIn)) OutcomeIn { in := okOutcome; f(&in); return in }
	withR := func(f func(*ResultIn)) ResultIn { in := okResult; f(&in); return in }
	cases := []struct {
		name string
		kind error
		f    func() error
		says string
	}{
		{"create unknown pursuit", work.ErrUnknownPursuit, func() error {
			_, err := Create(bg, e.s, CreateIn{Pursuit: "nope", Change: "flag", Level: 1})
			return err
		}, `"nope"`},
		{"create unknown change", ErrUnknownChange, func() error {
			_, err := Create(bg, e.s, CreateIn{Pursuit: "quiet", Change: "nope", Level: 1})
			return err
		}, `"nope"`},
		{"create dropped change", ErrUnknownChange, func() error {
			_, err := Create(bg, e.s, CreateIn{Pursuit: "quiet", Change: "old", Level: 1})
			return err
		}, `"old"`},
		{"create level below 0", ErrBadLevel, func() error {
			_, err := Create(bg, e.s, CreateIn{Pursuit: "quiet", Change: "flag", Level: -1})
			return err
		}, "-1"},
		{"create level above 3", ErrBadLevel, func() error {
			_, err := Create(bg, e.s, CreateIn{Pursuit: "quiet", Change: "flag", Level: 4})
			return err
		}, "4"},
		{"result unknown run", ErrUnknownRun, res(withR(func(in *ResultIn) { in.Run = unknown })), "999"},
		{"result empty branch", ErrMissing, res(withR(func(in *ResultIn) { in.Branch = " " })), "branch"},
		{"result empty pr", ErrMissing, res(withR(func(in *ResultIn) { in.PR = "" })), "pr"},
		{"result empty commit", ErrBadCommit, res(withR(func(in *ResultIn) { in.Commit = "" })), "full sha"},
		{"result short commit", ErrBadCommit, res(withR(func(in *ResultIn) { in.Commit = "abc123" })), "abc123"},
		{"result uppercase commit", ErrBadCommit, res(withR(func(in *ResultIn) { in.Commit = strings.Repeat("A", 40) })), "full sha"},
		{"result 41 hex commit", ErrBadCommit, res(withR(func(in *ResultIn) { in.Commit = strings.Repeat("a", 41) })), "full sha"},
		{"state unknown run", ErrUnknownRun, func() error {
			_, err := SetState(bg, e.s, StateIn{Run: unknown, State: StateBlocked})
			return err
		}, "999"},
		{"state unknown state", ErrBadState, func() error {
			_, err := SetState(bg, e.s, StateIn{Run: r.ID, State: "abandoned"})
			return err
		}, `"abandoned"`},
		{"state empty state", ErrBadState, func() error {
			_, err := SetState(bg, e.s, StateIn{Run: r.ID})
			return err
		}, "working, blocked, done or error"},
		{"state for an ended run", ErrEnded, func() error {
			_, err := SetState(bg, e.s, StateIn{Run: ended.ID, State: StateWorking})
			return err
		}, "ended in error"},
		{"result for a run ended in error", ErrEnded, res(withR(func(in *ResultIn) { in.Run = ended.ID })), "a retry is a new run"},
		{"state reason without an error", ErrBadReason, func() error {
			_, err := SetState(bg, e.s, StateIn{Run: ended.ID, State: StateDone, Reason: "r"})
			return err
		}, `"done"`},
		{"outcome unknown run", ErrUnknownRun, out(with(func(in *OutcomeIn) { in.Run = unknown })), "999"},
		{"outcome item 0", ErrBadItem, out(with(func(in *OutcomeIn) { in.Item = 0 })), "0"},
		{"outcome unknown verdict", ErrBadVerdict, out(with(func(in *OutcomeIn) { in.Verdict = "maybe" })), `"maybe"`},
		{"outcome empty verdict", ErrBadVerdict, out(with(func(in *OutcomeIn) { in.Verdict = "" })), "passed, failed or judged"},
		{"outcome bad commit", ErrBadCommit, out(with(func(in *OutcomeIn) { in.Commit = "HEAD" })), `"HEAD"`},
		{"outcome missing vouched-by", ErrNoVouch, out(with(func(in *OutcomeIn) { in.VouchedBy = "" })), "vouched_by"},
		{"ask unknown run", ErrUnknownRun, func() error { _, err := Ask(bg, e.s, AskIn{Run: unknown, Question: "q?"}); return err }, "999"},
		{"ask empty question", ErrMissing, func() error { _, err := Ask(bg, e.s, AskIn{Run: r.ID, Question: "  "}); return err }, "question"},
		{"call unknown run", ErrUnknownRun, func() error {
			_, err := Call(bg, e.s, CallIn{Run: unknown, Choice: "c", Reason: "r"})
			return err
		}, "999"},
		{"call empty choice", ErrMissing, func() error { _, err := Call(bg, e.s, CallIn{Run: r.ID, Reason: "r"}); return err }, "choice"},
		{"call empty reason", ErrMissing, func() error { _, err := Call(bg, e.s, CallIn{Run: r.ID, Choice: "c"}); return err }, "reason"},
		{"finding unknown run", ErrUnknownRun, func() error {
			_, err := Finding(bg, e.s, FindingIn{Run: unknown, Check: "vet", Level: "warn", Text: "t"})
			return err
		}, "999"},
		{"finding empty check", ErrMissing, func() error {
			_, err := Finding(bg, e.s, FindingIn{Run: r.ID, Level: "warn", Text: "t"})
			return err
		}, "check"},
		{"finding empty level", ErrMissing, func() error {
			_, err := Finding(bg, e.s, FindingIn{Run: r.ID, Check: "vet", Text: "t"})
			return err
		}, "level"},
		{"finding empty text", ErrMissing, func() error {
			_, err := Finding(bg, e.s, FindingIn{Run: r.ID, Check: "vet", Level: "warn", Text: "\t"})
			return err
		}, "text"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e.t = t
			err := e.refused(c.kind, c.f)
			if !strings.Contains(err.Error(), c.says) {
				t.Errorf("message %q does not name %q", err, c.says)
			}
		})
	}
}

// TestEachWriteAddsOneEvent: each of the seven writes appends exactly one event
// of its kind, about the run, with no person, naming the pursuit and change.
func TestEachWriteAddsOneEvent(t *testing.T) {
	e := newEnv(t)
	var id int64
	writes := []struct {
		kind  string
		f     func() error
		field string
	}{
		{"run.created", func() error {
			r, err := Create(bg, e.s, CreateIn{Pursuit: "quiet", Change: "flag", Level: 2})
			id = r.ID
			return err
		}, "level"},
		{"run.state", func() error { _, err := SetState(bg, e.s, StateIn{Run: id, State: StateBlocked}); return err }, "state"},
		{"run.result", func() error {
			_, err := Result(bg, e.s, ResultIn{Run: id, Branch: "feat/flag", Commit: sha256, PR: "https://example.test/pr/1"})
			return err
		}, "commit"},
		{"run.outcome", func() error {
			_, err := Outcome(bg, e.s, OutcomeIn{Run: id, Item: 1, Verdict: "judged", Commit: sha256, VouchedBy: "checker"})
			return err
		}, "vouched_by"},
		{"run.ask", func() error { _, err := Ask(bg, e.s, AskIn{Run: id, Question: "Which flag name?"}); return err }, "question"},
		{"run.call", func() error {
			_, err := Call(bg, e.s, CallIn{Run: id, Choice: "quiet-mode", Reason: "matches the docs"})
			return err
		}, "choice"},
		{"run.finding", func() error {
			_, err := Finding(bg, e.s, FindingIn{Run: id, Check: "vet", Level: "warn", Text: "unused var"})
			return err
		}, "said_by"},
	}
	for _, w := range writes {
		e.c.tick()
		before, err := e.s.Events(bg, 500)
		if err != nil {
			t.Fatal(err)
		}
		if err := w.f(); err != nil {
			t.Fatalf("%s: %v", w.kind, err)
		}
		after, err := e.s.Events(bg, 500)
		if err != nil {
			t.Fatal(err)
		}
		if len(after) != len(before)+1 {
			t.Fatalf("%s added %d events, want 1", w.kind, len(after)-len(before))
		}
		ev := after[0]
		if ev.Kind != w.kind || ev.Subject != "run" || ev.SubjectID != id || ev.Person != "" {
			t.Fatalf("event = %+v, want kind %s about run %d with no person", ev, w.kind, id)
		}
		var data map[string]any
		if err := json.Unmarshal(ev.Data, &data); err != nil {
			t.Fatal(err)
		}
		if data["pursuit"] != "quiet" || data["change"] != "flag" || data[w.field] == nil {
			t.Fatalf("%s data = %v, want pursuit, change and %s", w.kind, data, w.field)
		}
	}
	d := e.show(id)
	if d.State != StateBlocked || d.Level != 2 || d.Commit != sha256 || len(d.Outcomes) != 1 || len(d.Asks) != 1 || len(d.Calls) != 1 || len(d.Findings) != 1 {
		t.Fatalf("show = %+v", d)
	}
	if d.Findings[0].SaidBy != SaidByHarness || d.Asks[0].Question != "Which flag name?" || d.Calls[0].Reason != "matches the docs" {
		t.Fatalf("reports = %+v %+v %+v", d.Asks, d.Calls, d.Findings)
	}
}

func TestOutcomeForAnotherCommitIsStale(t *testing.T) {
	e := newEnv(t)
	r := e.create("flag")
	e.result(r.ID, shaA)
	before := e.count("run_outcomes")
	if rep := e.outcome(r.ID, 1, shaB); !rep.Stale || rep.Kind != KindOutcome || rep.Run != r.ID {
		t.Fatalf("outcome for another commit = %+v, want stored and stale", rep)
	}
	if rep := e.outcome(r.ID, 1, shaA); rep.Stale {
		t.Fatalf("outcome for the result's commit = %+v, want not stale", rep)
	}
	if n := e.count("run_outcomes"); n != before+2 {
		t.Fatalf("run_outcomes = %d, want %d", n, before+2)
	}
	if got := stales(e.show(r.ID)); fmt.Sprint(got) != "[true false]" {
		t.Fatalf("stale on read = %v, want [true false]", got)
	}
}

func TestOutcomesGoStaleAfterALaterResult(t *testing.T) {
	e := newEnv(t)
	r := e.create("flag")
	e.result(r.ID, shaA)
	e.outcome(r.ID, 1, shaA)
	e.outcome(r.ID, 2, shaA)
	if got := stales(e.show(r.ID)); fmt.Sprint(got) != "[false false]" {
		t.Fatalf("after a result for A, stale = %v, want [false false]", got)
	}
	e.result(r.ID, shaB)
	if got := stales(e.show(r.ID)); fmt.Sprint(got) != "[true true]" {
		t.Fatalf("after a result for B, stale = %v, want [true true]", got)
	}
	if rep := e.outcome(r.ID, 1, shaA); !rep.Stale {
		t.Fatalf("a new outcome for A after a result for B = %+v, want stale", rep)
	}
}

func TestOutcomeBeforeAnyResultIsNotStale(t *testing.T) {
	e := newEnv(t)
	r := e.create("flag")
	if rep := e.outcome(r.ID, 1, shaA); rep.Stale {
		t.Fatalf("outcome before a result = %+v, want not stale", rep)
	}
	if got := stales(e.show(r.ID)); fmt.Sprint(got) != "[false]" {
		t.Fatalf("stale on read = %v, want [false]", got)
	}
}

func TestOutcomeWithoutVouchedByIsRefused(t *testing.T) {
	e := newEnv(t)
	r := e.create("flag")
	e.result(r.ID, shaA)
	outcomes, events := e.count("run_outcomes"), e.count("events")
	for _, who := range []string{"", "   \t"} {
		err := e.refused(ErrNoVouch, func() error {
			_, err := Outcome(bg, e.s, OutcomeIn{Run: r.ID, Item: 1, Verdict: "passed", Commit: shaA, VouchedBy: who})
			return err
		})
		if !strings.Contains(err.Error(), "vouched_by") {
			t.Errorf("message %q does not name vouched_by", err)
		}
	}
	if e.count("run_outcomes") != outcomes || e.count("events") != events {
		t.Fatalf("a refused outcome stored a row or an event")
	}
}

// state sets the run's state and returns the run.
func (e *env) state(in StateIn) Run {
	e.t.Helper()
	e.c.tick()
	r, err := SetState(bg, e.s, in)
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

// reports stores one of each report and checks all four are there.
func (e *env) reports(id int64) {
	e.t.Helper()
	e.outcome(id, 1, shaA)
	_, askErr := Ask(bg, e.s, AskIn{Run: id, Question: "Merge?"})
	_, callErr := Call(bg, e.s, CallIn{Run: id, Choice: "c", Reason: "r"})
	_, findErr := Finding(bg, e.s, FindingIn{Run: id, Check: "vet", Level: "warn", Text: "t"})
	if err := errors.Join(askErr, callErr, findErr); err != nil {
		e.t.Fatal(err)
	}
	if d := e.show(id); len(d.Outcomes) != 1 || len(d.Asks) != 1 || len(d.Calls) != 1 || len(d.Findings) != 1 {
		e.t.Fatalf("reports after the end = %+v, want one of each", d)
	}
}

func TestDoneAndBlockedNeverEndARun(t *testing.T) {
	for _, st := range []string{StateDone, StateBlocked} {
		t.Run(st, func(t *testing.T) {
			e := newEnv(t)
			r := e.create("flag")
			if got := e.state(StateIn{Run: r.ID, State: st}); got.State != st || !got.Ended.IsZero() {
				t.Fatalf("after %s: %+v, want it stored and not ended", st, got)
			}
			if got := e.state(StateIn{Run: r.ID, State: StateWorking}); got.State != StateWorking || !got.Ended.IsZero() {
				t.Fatalf("working after %s: %+v, want it stored and not ended", st, got)
			}
		})
	}
}

func TestErrorAfterDoneEndsTheRun(t *testing.T) {
	e := newEnv(t)
	r := e.create("flag")
	e.state(StateIn{Run: r.ID, State: StateDone})
	e.state(StateIn{Run: r.ID, State: StateError, Reason: " the result has no pr ", StderrTail: "boom"})
	d := e.show(r.ID)
	if d.State != StateError || !d.Ended.Equal(e.c.Now()) || d.EndReason != "the result has no pr" || d.StderrTail != "boom" {
		t.Fatalf("error after done = %+v, want ended now with its reason and, apart from it, its stderr", d.Run)
	}
}

func TestResultEndsTheRun(t *testing.T) {
	for _, st := range []string{StateWorking, StateBlocked, StateDone} {
		t.Run(st, func(t *testing.T) {
			e := newEnv(t)
			r := e.create("flag")
			e.state(StateIn{Run: r.ID, State: st})
			e.result(r.ID, shaA)
			first := e.c.Now()
			if d := e.show(r.ID); !d.Ended.Equal(first) || d.State != st || d.Commit != shaA {
				t.Fatalf("after a result = %+v, want ended now, its state still %s", d.Run, st)
			}
			for _, late := range []string{StateWorking, StateBlocked, StateDone, StateError} {
				err := e.refused(ErrEnded, func() error {
					_, err := SetState(bg, e.s, StateIn{Run: r.ID, State: late, StderrTail: "late"})
					return err
				})
				if !strings.Contains(err.Error(), "ended at its pull request") {
					t.Errorf("late %s: message %q does not say how the run ended", late, err)
				}
			}
			e.reports(r.ID)
			e.result(r.ID, shaB)
			d := e.show(r.ID)
			if d.Commit != shaB || !d.Ended.Equal(first) || fmt.Sprint(stales(d)) != "[true]" {
				t.Fatalf("after a second result = %+v, stale %v; want its commit, the first end time and a stale outcome", d.Run, stales(d))
			}
		})
	}
}

func TestAfterErrorAResultIsRefused(t *testing.T) {
	e := newEnv(t)
	r := e.create("flag")
	end := e.state(StateIn{Run: r.ID, State: StateError, Reason: "it crashed"}).Ended
	e.c.tick()
	e.refused(ErrEnded, func() error {
		_, err := Result(bg, e.s, ResultIn{Run: r.ID, Branch: "b", Commit: shaA, PR: "https://example.test/pr/1"})
		return err
	})
	e.refused(ErrEnded, func() error { _, err := SetState(bg, e.s, StateIn{Run: r.ID, State: StateWorking}); return err })
	e.reports(r.ID)
	if d := e.show(r.ID); d.Commit != "" || d.Branch != "" || d.PR != "" || d.State != StateError || !d.Ended.Equal(end) {
		t.Fatalf("after a refused result = %+v, want nothing of it stored", d.Run)
	}
}

func TestRunKeepsItsPlanRevision(t *testing.T) {
	e := newEnv(t)
	set := func(items ...string) {
		t.Helper()
		var p plan.Plan
		for _, n := range []string{"flag", "docs"} {
			p.Changes = append(p.Changes, plan.Change{Name: n, Capability: "ideas", What: "Do " + n + ".", Acceptance: items})
		}
		if _, err := stateplan.Set(bg, e.s, stateplan.SetIn{Pursuit: "quiet", Reason: "the items change", Person: "ana", Plan: p}); err != nil {
			t.Fatal(err)
		}
	}
	set("it works", "failure case: it refuses")
	before := e.create("flag")
	set("failure case: it refuses", "it works")
	after := e.create("flag")
	if before.PlanRevision != 3 || e.show(before.ID).PlanRevision != 3 {
		t.Errorf("the first run's revision = %d, then %d after the replan; want 3 both times", before.PlanRevision, e.show(before.ID).PlanRevision)
	}
	if after.PlanRevision != 4 {
		t.Errorf("a run created after the replan has revision %d, want 4", after.PlanRevision)
	}
}

func TestStderrTailKeepsItsEnd(t *testing.T) {
	e := newEnv(t)
	r := e.create("flag")
	long := strings.Repeat("x", 5000) + "the end"
	got, err := SetState(bg, e.s, StateIn{Run: r.ID, State: StateBlocked, StderrTail: long})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.StderrTail) != TailMax || !strings.HasSuffix(got.StderrTail, "the end") {
		t.Fatalf("tail is %d bytes ending %q, want %d ending in the end", len(got.StderrTail), got.StderrTail[len(got.StderrTail)-10:], TailMax)
	}
	// A cut inside a character starts on the next whole one.
	wide := strings.Repeat("é", 3000) + "!"
	got, err = SetState(bg, e.s, StateIn{Run: r.ID, State: StateWorking, StderrTail: wide})
	if err != nil {
		t.Fatal(err)
	}
	if !utf8.ValidString(got.StderrTail) || len(got.StderrTail) > TailMax || !strings.HasSuffix(got.StderrTail, "é!") {
		t.Fatalf("tail is %d bytes, valid %v", len(got.StderrTail), utf8.ValidString(got.StderrTail))
	}
	// A state with no tail keeps the one stored.
	got, err = SetState(bg, e.s, StateIn{Run: r.ID, State: StateBlocked})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(got.StderrTail, "é!") {
		t.Fatalf("a state with no tail dropped the stored one")
	}
	var stored sql.NullString
	if err := e.st.DB().QueryRow(`SELECT stderr_tail FROM runs WHERE id = ?`, r.ID).Scan(&stored); err != nil || stored.String != got.StderrTail {
		t.Fatalf("stored tail differs: %v", err)
	}
}

func TestShowUnknownRunIsRefused(t *testing.T) {
	e := newEnv(t)
	e.refused(ErrUnknownRun, func() error { _, err := Show(bg, e.s, 42); return err })
}
