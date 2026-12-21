package list_test

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/dphaener/physa/internal/plan"
	"github.com/dphaener/physa/internal/signal"
	"github.com/dphaener/physa/internal/state"
	"github.com/dphaener/physa/internal/state/needsyou"
	"github.com/dphaener/physa/internal/state/needsyou/answerfile"
	"github.com/dphaener/physa/internal/state/needsyou/list"
	stateplan "github.com/dphaener/physa/internal/state/plan"
	staterun "github.com/dphaener/physa/internal/state/run"
	"github.com/dphaener/physa/internal/state/work"
	"github.com/dphaener/physa/internal/store"
)

var bg = context.Background()

var testSignal = signal.Signal{Claim: "People get fewer pings.", For: "pings fall", Against: "pings stay", Window: "2099-01-01", Resolver: "ana"}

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
	t  *testing.T
	c  *clock
	st *store.Store
	s  *state.State
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, c: &clock{t: time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)}}
	dir := filepath.Join(t.TempDir(), "repo", ".git", "physa")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(bg, dir)
	if err != nil {
		t.Fatal(err)
	}
	nothing := func(context.Context, state.Intent) (string, error) { return "", nil }
	s, err := state.Open(st, state.Options{StoreDir: dir, Now: e.c.Now,
		Timers: []state.TimerKind{{Name: staterun.WatchKind, Fire: func(*state.Tx, state.Timer) error { return nil }}},
		Intents: append([]state.IntentKind{
			{Name: staterun.StartKind, Repeat: "the test's Do does nothing.", Do: nothing},
			{Name: staterun.GateKind, Repeat: "the test's Do does nothing.", Do: nothing},
		}, answerfile.Kinds()...)})
	if err != nil {
		t.Fatal(err)
	}
	e.st, e.s = st, s
	t.Cleanup(func() { s.Close(bg); st.Close() })
	if _, err := work.AddIdea(bg, s, work.IdeaIn{Text: "quiet", Slug: "quiet", Person: "ana"}); err != nil {
		t.Fatal(err)
	}
	if _, err := work.StartPursuit(bg, s, work.PursueIn{Slug: "quiet", Signal: testSignal, Person: "ana"}); err != nil {
		t.Fatal(err)
	}
	var p plan.Plan
	for _, n := range []string{"flag", "docs"} {
		p.Changes = append(p.Changes, plan.Change{Name: n, Capability: "ideas", What: "Do " + n + ".", Acceptance: []string{"it works"}})
	}
	if _, err := stateplan.Set(bg, s, stateplan.SetIn{Pursuit: "quiet", Person: "ana", Plan: p}); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *env) start(change string) staterun.Run {
	e.t.Helper()
	r, err := needsyou.Start(bg, e.s, staterun.StartIn{Pursuit: "quiet", Change: change, Level: 2,
		StartCmd: "harness start {change}", ResultCmd: "harness result {run}", StopCmd: "harness stop"})
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

func (e *env) ask(run int64, text string) int64 {
	e.t.Helper()
	a, err := needsyou.Ask(bg, e.s, staterun.AskIn{Run: run, Question: text})
	if err != nil {
		e.t.Fatal(err)
	}
	return a.ID
}

func (e *env) call(run int64, choice, reason string) {
	e.t.Helper()
	if _, err := needsyou.Call(bg, e.s, staterun.CallIn{Run: run, Choice: choice, Reason: reason}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) exec(query string, args ...any) {
	e.t.Helper()
	err := e.s.Submit(bg, func(tx *state.Tx) error {
		if _, err := tx.Exec(query, args...); err != nil {
			return err
		}
		return tx.Event("test.sql", "test", 0, "", nil)
	})
	if err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) open() []list.Item {
	e.t.Helper()
	items, err := list.Open(bg, e.s)
	if err != nil {
		e.t.Fatal(err)
	}
	return items
}

// byKind is the open items of one kind.
func byKind(items []list.Item, kind string) []list.Item {
	var out []list.Item
	for _, it := range items {
		if it.Kind == kind {
			out = append(out, it)
		}
	}
	return out
}

func TestOpenListsEveryKind(t *testing.T) {
	e := newEnv(t)
	r1 := e.start("flag")
	askID := e.ask(r1.ID, "Which flag name?")
	e.c.add(time.Minute)
	e.call(r1.ID, "snake_case", "the repo uses it")
	r2 := e.start("docs")
	e.exec(`INSERT INTO needs_you (person, kind, pursuit_id, change_id, run_id, text, created_at) VALUES ('ana', 'stall', 1, ?, ?, 'the run is quiet', ?)`,
		r2.ID, r2.ID, e.c.Now().Format(time.RFC3339))
	e.exec(`INSERT INTO needs_you (person, kind, pursuit_id, text, created_at) VALUES ('ana', 'appetite', 1, 'the appetite is spent', ?)`, e.c.Now().Format(time.RFC3339))
	e.exec(`INSERT INTO needs_you (person, kind, pursuit_id, text, created_at) VALUES ('ana', 'breaker', 1, 'the breaker tripped', ?)`, e.c.Now().Format(time.RFC3339))
	e.exec(`INSERT INTO needs_you (person, kind, pursuit_id, change_id, run_id, text, created_at) VALUES ('ana', 'abandoned', 1, ?, ?, 'the PR closed', ?)`,
		r1.ID, r1.ID, e.c.Now().Format(time.RFC3339))
	e.c.add(time.Minute)
	e.exec(`UPDATE runs SET state = 'error', ended_at = ?, end_reason = 'it broke' WHERE id = ?`, e.c.Now().Format(time.RFC3339), r2.ID)
	e.exec(`INSERT INTO needs_you (person, kind, pursuit_id, change_id, run_id, text, created_at) VALUES ('ana', 'error', 1, ?, ?, 'ended in error', ?)`,
		r2.ID, r2.ID, e.c.Now().Format(time.RFC3339))

	items := e.open()
	if len(items) != 7 {
		t.Fatalf("got %d items, want 7: %+v", len(items), items)
	}
	for _, k := range []string{"ask", "stall", "error", "call", "appetite", "breaker", "abandoned"} {
		if len(byKind(items, k)) != 1 {
			t.Errorf("kind %q listed %d times, want once", k, len(byKind(items, k)))
		}
	}
	a := byKind(items, "ask")[0]
	if a.Run != r1.ID || a.Ask != askID || a.Change != "flag" || a.Pursuit != "quiet" || a.Person != "ana" || a.Text != "Which flag name?" {
		t.Errorf("ask item = %+v", a)
	}
	if want := "physa run answer " + itoa(askID) + " <text>"; a.HowTo != want {
		t.Errorf("ask HowTo = %q, want %q", a.HowTo, want)
	}
	if s := byKind(items, "stall")[0]; s.HowTo != "physa run stop "+itoa(r2.ID) || s.Run != r2.ID || s.Change != "docs" {
		t.Errorf("stall item = %+v", s)
	}
	c := byKind(items, "call")[0]
	if c.Text != "snake_case: the repo uses it" || c.Run != r1.ID || c.Change != "flag" ||
		c.MadeBy != "the harness of run "+itoa(r1.ID)+", on behalf of ana" || c.HowTo != "" {
		t.Errorf("call item = %+v", c)
	}
	if ap := byKind(items, "appetite")[0]; ap.Pursuit != "quiet" || ap.Change != "" || ap.Run != 0 {
		t.Errorf("appetite item = %+v", ap)
	}
	for _, it := range items {
		if it.At.IsZero() || it.ID == "" {
			t.Errorf("item without time or id: %+v", it)
		}
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestOpenDropsEndedThings(t *testing.T) {
	e := newEnv(t)
	// An answered ask is no longer open.
	r1 := e.start("flag")
	answered := e.ask(r1.ID, "Which name?")
	if _, err := needsyou.Answer(bg, e.s, needsyou.AnswerIn{Ask: answered, Text: "snake", By: "ana"}); err != nil {
		t.Fatal(err)
	}
	// An ended run's ask, stall and call are gone with it.
	r2 := e.start("docs")
	e.ask(r2.ID, "Which words?")
	e.call(r2.ID, "short", "readers skim")
	e.exec(`INSERT INTO needs_you (person, kind, pursuit_id, change_id, run_id, text, created_at) VALUES ('ana', 'stall', 1, ?, ?, 'quiet', ?)`,
		r2.ID, r2.ID, e.c.Now().Format(time.RFC3339))
	e.call(r1.ID, "keep", "a call of the run that will end in error")
	if n := len(e.open()); n != 4 { // the ask, call and stall of run 2, and the call of run 1
		t.Fatalf("before the ends %d items are open, want 4", n)
	}
	e.c.add(time.Minute)
	if _, err := needsyou.Stop(bg, e.s, staterun.StopIn{Run: r2.ID, By: "ana"}); err != nil {
		t.Fatal(err)
	}
	// A run ended in error has an error item, which the change's next run ends.
	if _, err := needsyou.SetState(bg, e.s, staterun.StateIn{Run: r1.ID, State: staterun.StateError, Reason: "exit 3"}); err != nil {
		t.Fatal(err)
	}
	if n := len(byKind(e.open(), "error")); n != 1 {
		t.Fatalf("an error item should be open, got %d", n)
	}
	e.start("flag")
	if items := e.open(); len(items) != 0 {
		t.Fatalf("everything ended, got %+v", items)
	}
}

func TestOpenIsNewestFirst(t *testing.T) {
	e := newEnv(t)
	r := e.start("flag")
	e.ask(r.ID, "first")
	e.c.add(time.Minute)
	e.call(r.ID, "second", "a call")
	e.c.add(time.Minute)
	e.ask(r.ID, "third")
	items := e.open()
	if len(items) != 3 {
		t.Fatalf("got %+v", items)
	}
	if items[0].Text != "third" || items[1].Text != "second: a call" || items[2].Text != "first" {
		t.Errorf("order = %q, %q, %q", items[0].Text, items[1].Text, items[2].Text)
	}
}

func TestOpenOnAnEmptyStore(t *testing.T) {
	e := newEnv(t)
	items, err := list.Open(bg, e.s)
	if err != nil {
		t.Fatal(err)
	}
	if items == nil || len(items) != 0 {
		t.Errorf("items = %#v, want an empty list", items)
	}
}
