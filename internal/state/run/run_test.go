package run

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
	t    *testing.T
	s    *state.State
	st   *store.Store
	c    *clock
	dir  string        // the store directory, <repo>/.git/physa
	hold chan struct{} // the start kind's Do waits on it
}

// newEnv opens a scratch store with the pursuit "quiet", whose plan has the
// changes flag and docs; a later revision dropped the change old. The run
// kinds are registered (see startKinds and gateKind).
func newEnv(t *testing.T) *env { return openEnv(t, true) }

// openEnv is newEnv, with the run kinds registered or not.
func openEnv(t *testing.T, kinds bool) *env {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "repo", ".git", "physa")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(bg, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	c := &clock{t: time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC)}
	hold := make(chan struct{})
	o := state.Options{Now: c.Now, StoreDir: dir}
	if kinds {
		o.Timers, o.Intents = startKinds(hold)
		o.Intents = append(o.Intents, gateKind(hold))
	}
	s, err := state.Open(st, o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close(bg) })
	e := &env{t, s, st, c, dir, hold}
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

// gateKind stands in for the gate's kind, which Result and Outcome write and
// internal/state/gate registers (this package cannot import it). As the start
// kind's does, its Do waits until hold is closed and does nothing, so no
// intent is done, and no intent.done event appended, behind a test's back.
func gateKind(hold chan struct{}) state.IntentKind {
	return state.IntentKind{Name: GateKind, Repeat: "the test's Do does nothing.", Do: func(ctx context.Context, _ state.Intent) (string, error) {
		select {
		case <-hold:
			return "", nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}}
}

// gates returns the payload of every gate intent written, oldest first.
func (e *env) gates() []GatePayload {
	e.t.Helper()
	rows, err := e.st.DB().Query(`SELECT payload FROM intents WHERE kind = ? ORDER BY id`, GateKind)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	out := []GatePayload{}
	for rows.Next() {
		var body string
		var p GatePayload
		if err := rows.Scan(&body); err != nil {
			e.t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(body), &p); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		e.t.Fatal(err)
	}
	return out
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

// TestResultAndOutcomeWriteTheGateIntent: each result and each outcome writes
// one gate intent with the run as that transaction had it, and nothing else
// a harness reports does.
func TestResultAndOutcomeWriteTheGateIntent(t *testing.T) {
	e := newEnv(t)
	r := e.create("flag")
	e.outcome(r.ID, 1, shaA)
	e.result(r.ID, shaA)
	e.outcome(r.ID, 1, shaB)
	if _, err := Result(bg, e.s, ResultIn{Run: r.ID, Branch: "feat/again", Commit: shaB, PR: "pr"}); err != nil {
		t.Fatal(err)
	}
	if _, err := Ask(bg, e.s, AskIn{Run: r.ID, Question: "Which?"}); err != nil {
		t.Fatal(err)
	}
	if _, err := Call(bg, e.s, CallIn{Run: r.ID, Choice: "this", Reason: "why"}); err != nil {
		t.Fatal(err)
	}
	if _, err := Finding(bg, e.s, FindingIn{Run: r.ID, Check: "lint", Level: "note", Text: "fine"}); err != nil {
		t.Fatal(err)
	}
	if _, err := SetState(bg, e.s, StateIn{Run: r.ID, State: StateDone}); err == nil {
		t.Fatal("a state for an ended run was accepted")
	}
	base := GatePayload{Run: r.ID, Store: e.dir, Pursuit: "quiet", Change: "flag"}
	with := func(commit, branch string) GatePayload { p := base; p.Commit, p.Branch = commit, branch; return p }
	want := []GatePayload{with("", ""), with(shaA, "feat/flag"), with(shaA, "feat/flag"), with(shaB, "feat/again")}
	if got := e.gates(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("gate intents =\n%+v\nwant\n%+v", got, want)
	}
	var raw string
	if err := e.st.DB().QueryRow(`SELECT payload FROM intents WHERE kind = ? ORDER BY id DESC LIMIT 1`, GateKind).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"run":`, `"store":`, `"commit":`, `"branch":`, `"pursuit":`, `"change":`} {
		if !strings.Contains(raw, key) {
			t.Errorf("the payload %s lacks the key %s", raw, key)
		}
	}
}

// TestResultAndOutcomeNeedTheGateKind: with the gate's kind not registered a
// result and an outcome fail whole, storing nothing.
func TestResultAndOutcomeNeedTheGateKind(t *testing.T) {
	e := openEnv(t, false)
	r := e.create("flag")
	before := e.dump() + fmt.Sprint(e.count("intents"), e.count("run_outcomes"))
	if _, err := Result(bg, e.s, ResultIn{Run: r.ID, Branch: "feat/flag", Commit: shaA, PR: "pr"}); err == nil || !strings.Contains(err.Error(), GateKind) {
		t.Errorf("a result with no gate kind: err = %v, want it to fail naming the kind", err)
	}
	if _, err := Outcome(bg, e.s, OutcomeIn{Run: r.ID, Item: 1, Verdict: "passed", Commit: shaA, VouchedBy: "checker"}); err == nil || !strings.Contains(err.Error(), GateKind) {
		t.Errorf("an outcome with no gate kind: err = %v, want it to fail naming the kind", err)
	}
	if after := e.dump() + fmt.Sprint(e.count("intents"), e.count("run_outcomes")); after != before {
		t.Fatalf("a failed write stored something:\nbefore %s\nafter %s", before, after)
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

// setItems revises the plan: flag with the acceptance items, and docs; with
// no flag, docs alone.
func (e *env) setItems(flag bool, items ...string) {
	e.t.Helper()
	e.c.tick()
	var p plan.Plan
	if flag {
		p.Changes = append(p.Changes, plan.Change{Name: "flag", Capability: "ideas", What: "Do flag.", Acceptance: items})
	}
	p.Changes = append(p.Changes, plan.Change{Name: "docs", Capability: "ideas", What: "Do docs.", Acceptance: []string{"it reads well"}})
	if _, err := stateplan.Set(bg, e.s, stateplan.SetIn{Pursuit: "quiet", Reason: "the items change", Person: "ana", Plan: p}); err != nil {
		e.t.Fatal(err)
	}
}

// threeItems is a run on flag created from a revision with three items.
func (e *env) threeItems() Run {
	e.t.Helper()
	e.setItems(true, "it works", "failure case: it refuses", "it is documented")
	return e.create("flag")
}

// outcomeFor stores an outcome with the verdict and returns its report.
func (e *env) outcomeFor(id int64, item int, sha, verdict string) Report {
	e.t.Helper()
	e.c.tick()
	rep, err := Outcome(bg, e.s, OutcomeIn{Run: id, Item: item, Verdict: verdict, Commit: sha, VouchedBy: "checker"})
	if err != nil {
		e.t.Fatal(err)
	}
	return rep
}

// shown is the id of the outcome each item shows, 0 for none.
func shown(d Detail) []int64 {
	out := []int64{}
	for _, it := range d.Acceptance {
		if it.Outcome == nil {
			out = append(out, 0)
		} else {
			out = append(out, it.Outcome.ID)
		}
	}
	return out
}

func texts(d Detail) []string {
	var out []string
	for i, it := range d.Acceptance {
		if it.Item != i+1 {
			return []string{fmt.Sprintf("item %d at place %d", it.Item, i+1)}
		}
		out = append(out, it.Text)
	}
	return out
}

func TestShowWritesNothing(t *testing.T) {
	e := newEnv(t)
	r := e.threeItems()
	e.outcome(r.ID, 1, shaA)
	e.result(r.ID, shaA)
	tables := []string{"events", "runs", "run_outcomes", "run_asks", "run_calls", "run_findings"}
	counts := func() []int {
		var n []int
		for _, table := range tables {
			n = append(n, e.count(table))
		}
		return n
	}
	before, rows := counts(), e.dump()
	e.c.tick()
	for range 2 {
		e.show(r.ID)
	}
	if after := counts(); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatalf("rows of %v = %v after show, want %v", tables, after, before)
	}
	if e.dump() != rows {
		t.Fatalf("show changed a row")
	}
}

func TestShowItemsAreTheRecordedRevisions(t *testing.T) {
	recorded := "[it works failure case: it refuses it is documented]"
	for _, c := range []struct {
		name  string
		flag  bool
		items []string
	}{
		{"items reordered", true, []string{"it is documented", "it works", "failure case: it refuses"}},
		{"items' text changed", true, []string{"it works well", "failure case: it says why", "it is documented twice"}},
		{"change dropped", false, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			r := e.threeItems()
			if got := fmt.Sprint(texts(e.show(r.ID))); got != recorded {
				t.Fatalf("before the revision, items = %s, want %s", got, recorded)
			}
			e.setItems(c.flag, c.items...)
			d := e.show(r.ID)
			if got := fmt.Sprint(texts(d)); got != recorded {
				t.Fatalf("after the revision, items = %s, want the recorded revision's %s", got, recorded)
			}
			if d.PlanRevision != r.PlanRevision {
				t.Fatalf("revision = %d, want %d", d.PlanRevision, r.PlanRevision)
			}
		})
	}
}

// failsToShow checks Show gives an error, not a refusal, naming each of says,
// and no items.
func (e *env) failsToShow(id int64, says ...string) {
	e.t.Helper()
	d, err := Show(bg, e.s, id)
	if err == nil {
		e.t.Fatalf("show = %+v, want an error", d)
	}
	if errors.As(err, new(*work.Refusal)) {
		e.t.Fatalf("err %v is a Refusal, want a plain error", err)
	}
	for _, s := range says {
		if !strings.Contains(err.Error(), s) {
			e.t.Errorf("message %q does not name %s", err, s)
		}
	}
	if d.Acceptance != nil || d.ID != 0 {
		e.t.Fatalf("show gave %+v with its error, want nothing", d)
	}
	e.t.Logf("error: %v", err)
}

func TestShowMissingRevisionIsAnError(t *testing.T) {
	e := newEnv(t)
	r := e.threeItems()
	if _, err := e.st.DB().Exec(`UPDATE runs SET plan_revision = 99 WHERE id = ?`, r.ID); err != nil {
		t.Fatal(err)
	}
	e.failsToShow(r.ID, `"quiet"`, "revision 99")
}

func TestShowChangeMissingFromRevisionIsAnError(t *testing.T) {
	e := newEnv(t)
	r := e.threeItems()
	// The change old was in revision 1 only; the run recorded a later one.
	if _, err := e.st.DB().Exec(`UPDATE runs SET change_id = (SELECT id FROM changes WHERE name = 'old') WHERE id = ?`, r.ID); err != nil {
		t.Fatal(err)
	}
	e.failsToShow(r.ID, `"old"`, fmt.Sprintf("revision %d", r.PlanRevision), `"quiet"`)
}

func TestShowItemOutcomesBeforeAResult(t *testing.T) {
	e := newEnv(t)
	r := e.threeItems()
	if got := fmt.Sprint(shown(e.show(r.ID))); got != "[0 0 0]" {
		t.Fatalf("a fresh run's items show %s, want none", got)
	}
	e.outcomeFor(r.ID, 1, shaA, "failed")
	first := e.outcomeFor(r.ID, 1, shaB, "passed")
	e.outcomeFor(r.ID, 3, shaB, "failed")
	third := e.outcomeFor(r.ID, 3, shaA, "judged")
	d := e.show(r.ID)
	if got, want := fmt.Sprint(shown(d)), fmt.Sprint([]int64{first.ID, 0, third.ID}); got != want {
		t.Fatalf("items show %s, want the newest per item and none for item 2: %s", got, want)
	}
	if o := d.Acceptance[2].Outcome; o.Verdict != "judged" || o.Commit != shaA || o.VouchedBy != "checker" || o.Stale {
		t.Fatalf("item 3 shows %+v, want the judged outcome for A", o)
	}
}

func TestShowItemOutcomesAfterAResult(t *testing.T) {
	e := newEnv(t)
	r := e.threeItems()
	forA := e.outcomeFor(r.ID, 1, shaA, "passed")
	e.outcomeFor(r.ID, 2, shaB, "passed")
	e.result(r.ID, shaA)
	if got, want := fmt.Sprint(shown(e.show(r.ID))), fmt.Sprint([]int64{forA.ID, 0, 0}); got != want {
		t.Fatalf("after a result for A, items show %s, want only A's outcomes: %s", got, want)
	}
	// A later outcome for an old commit never hides one for the result's.
	e.outcomeFor(r.ID, 1, shaB, "failed")
	if got, want := fmt.Sprint(shown(e.show(r.ID))), fmt.Sprint([]int64{forA.ID, 0, 0}); got != want {
		t.Fatalf("after a later outcome for B, items show %s, want %s", got, want)
	}
	e.result(r.ID, sha256)
	if got := fmt.Sprint(shown(e.show(r.ID))); got != "[0 0 0]" {
		t.Fatalf("after a result for another commit, items show %s, want none", got)
	}
	e.result(r.ID, shaA)
	d := e.show(r.ID)
	if got, want := fmt.Sprint(shown(d)), fmt.Sprint([]int64{forA.ID, 0, 0}); got != want {
		t.Fatalf("back at A, items show %s, want A's outcomes again: %s", got, want)
	}
	if d.Acceptance[0].Outcome.Stale {
		t.Fatalf("item 1 shows a stale outcome: %+v", d.Acceptance[0].Outcome)
	}
}

func TestShowItemPastTheEndBelongsToNoItem(t *testing.T) {
	e := newEnv(t)
	r := e.threeItems()
	past := e.outcomeFor(r.ID, 4, shaA, "passed")
	d := e.show(r.ID)
	if len(d.Outcomes) != 1 || d.Outcomes[0].ID != past.ID || d.Outcomes[0].Item != 4 {
		t.Fatalf("outcomes = %+v, want the one for item 4", d.Outcomes)
	}
	if got := fmt.Sprint(shown(d)); got != "[0 0 0]" || len(d.Acceptance) != 3 {
		t.Fatalf("items show %s, want three with none", got)
	}
}

func TestShowReturnsAnAsksAnswer(t *testing.T) {
	e := newEnv(t)
	r := e.create("flag")
	var asks []Report
	for _, q := range []string{"Which flag name?", "Ship it behind a flag?"} {
		e.c.tick()
		rep, err := Ask(bg, e.s, AskIn{Run: r.ID, Question: q})
		if err != nil {
			t.Fatal(err)
		}
		asks = append(asks, rep)
	}
	e.c.tick()
	at := e.c.Now()
	// Answering is another package's command; the test writes the columns
	// migration 0026 added, with an event in the same command.
	if err := e.s.Submit(bg, func(tx *state.Tx) error {
		if _, err := tx.Exec(`UPDATE run_asks SET answer = ?, answered_by = ?, answered_at = ? WHERE id = ?`,
			"quiet-flag", "ana", tx.Now().UTC().Format(time.RFC3339), asks[0].ID); err != nil {
			return err
		}
		return tx.Event("run.answered", "run", r.ID, "ana", map[string]any{"ask": asks[0].ID})
	}); err != nil {
		t.Fatal(err)
	}
	d := e.show(r.ID)
	if len(d.Asks) != 2 {
		t.Fatalf("asks = %+v, want 2", d.Asks)
	}
	if a := d.Asks[0]; a.ID != asks[0].ID || a.Question != "Which flag name?" || a.Answer != "quiet-flag" || a.AnsweredBy != "ana" || !a.AnsweredAt.Equal(at) {
		t.Fatalf("answered ask = %+v, want quiet-flag by ana at %s", a, at)
	}
	if a := d.Asks[1]; a.ID != asks[1].ID || a.Answer != "" || a.AnsweredBy != "" || !a.AnsweredAt.IsZero() {
		t.Fatalf("unanswered ask = %+v, want no answer, nobody and the zero time", a)
	}
	t.Logf("asks: %+v", d.Asks)
}
