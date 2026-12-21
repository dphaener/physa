package drive

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dphaener/physa/internal/forge"
	"github.com/dphaener/physa/internal/plan"
	"github.com/dphaener/physa/internal/progress"
	"github.com/dphaener/physa/internal/signal"
	"github.com/dphaener/physa/internal/state"
	"github.com/dphaener/physa/internal/state/needsyou"
	stateplan "github.com/dphaener/physa/internal/state/plan"
	staterun "github.com/dphaener/physa/internal/state/run"
	"github.com/dphaener/physa/internal/state/work"
	"github.com/dphaener/physa/internal/store"
)

var bg = context.Background()

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) Add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// fakeForge answers PRState per URL and records every call by name, so a
// test can show the loop only reads. A URL with no answer set is an error of
// that one PR.
type fakeForge struct {
	mu     sync.Mutex
	states map[string]forge.PRState
	errs   map[string]error
	calls  []string // each call's method name
	asked  []string // each URL PRState was asked about
}

func newForge() *fakeForge {
	return &fakeForge{states: map[string]forge.PRState{}, errs: map[string]error{}}
}

func (f *fakeForge) called(name string) {
	f.mu.Lock()
	f.calls = append(f.calls, name)
	f.mu.Unlock()
}

func (f *fakeForge) Name() string { f.called("Name"); return "fake" }
func (f *fakeForge) PRExists(context.Context, int) (bool, error) {
	f.called("PRExists")
	return false, nil
}
func (f *fakeForge) ChangePR(context.Context, string) (forge.PR, bool, error) {
	f.called("ChangePR")
	return forge.PR{}, false, nil
}

func (f *fakeForge) PRState(_ context.Context, url string) (forge.PRState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls, f.asked = append(f.calls, "PRState"), append(f.asked, url)
	if err := f.errs[url]; err != nil {
		return "", err
	}
	if st, ok := f.states[url]; ok {
		return st, nil
	}
	return "", errors.New("the fake forge has no answer for " + url)
}

// say sets the forge's answer for a PR.
func (f *fakeForge) say(url string, st forge.PRState) {
	f.mu.Lock()
	f.states[url] = st
	delete(f.errs, url)
	f.mu.Unlock()
}

// fail makes the forge answer a PR with err; nil clears it.
func (f *fakeForge) fail(url string, err error) {
	f.mu.Lock()
	f.errs[url] = err
	f.mu.Unlock()
}

// names returns the name of every call the forge saw, in order.
func (f *fakeForge) names() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// urls returns every URL PRState was asked about, in order.
func (f *fakeForge) urls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.asked)
}

// The binding every test's look loads, unless the env's bind error is set.
var testBind = staterun.StartIn{Level: 2, StartCmd: "harness start {change}", ResultCmd: "harness result {run}", StopCmd: "harness stop"}

var testSignal = signal.Signal{Claim: "People get fewer pings.", For: "pings fall", Against: "pings stay", Window: "2099-01-01", Resolver: "ana"}

// env is a scratch git repo with the engine's store at .git/physa and the
// state open on it with the loop's kinds, a fake clock, and stub run kinds
// that start no process and decide nothing, so a run stays unended until the
// test ends it.
type env struct {
	t    *testing.T
	dir  string // the repo's root
	c    *clock
	ff   *fakeForge // nil is no forge
	st   *store.Store
	s    *state.State
	file int

	mu      sync.Mutex
	slots   int   // what Slots answers
	live    int   // what Live answers
	bindErr error // what Bind fails with, if set
}

// newEnv makes the repo and opens the state. The fake clock starts at the
// real now or just before it: the scratch commits carry real commit times,
// and progress.Landed drops commits older than the pursuit.
func newEnv(t *testing.T, ff *fakeForge) *env {
	t.Helper()
	e := &env{t: t, dir: t.TempDir(), ff: ff, slots: 4, c: &clock{t: time.Now().UTC().Truncate(time.Second)}}
	e.git("init", "-q", "-b", "main")
	e.commit("Start the repo")
	e.open()
	t.Cleanup(e.close)
	return e
}

func (e *env) storeDir() string { return filepath.Join(e.dir, ".git", "physa") }

// set changes what the loop's Slots, Live and Bind answer.
func (e *env) set(slots, live int, bindErr error) {
	e.mu.Lock()
	e.slots, e.live, e.bindErr = slots, live, bindErr
	e.mu.Unlock()
}

// stubKinds are the run kinds a started run and a result write, as stubs: the
// start intent starts no process, the watch timer ends nothing and is not set
// again, and the gate intent decides nothing.
func stubKinds() ([]state.TimerKind, []state.IntentKind) {
	nothing := func(context.Context, state.Intent) (string, error) { return "", nil }
	return []state.TimerKind{{Name: staterun.WatchKind, Fire: func(*state.Tx, state.Timer) error { return nil }}},
		[]state.IntentKind{
			{Name: staterun.StartKind, Repeat: "the test's Do does nothing.", Do: nothing},
			{Name: staterun.GateKind, Repeat: "the test's Do does nothing.", Do: nothing},
		}
}

// open opens the store and the state on the repo, with the loop's kinds and
// the stub run kinds. A test that restarts calls close, then open.
func (e *env) open() {
	e.t.Helper()
	st, err := store.Open(bg, e.storeDir())
	if err != nil {
		e.t.Fatal(err)
	}
	o := Options{
		Env: os.Environ(),
		Bind: func(string) (staterun.StartIn, error) {
			e.mu.Lock()
			defer e.mu.Unlock()
			return testBind, e.bindErr
		},
		Live:  func(string) int { e.mu.Lock(); defer e.mu.Unlock(); return e.live },
		Slots: func() int { e.mu.Lock(); defer e.mu.Unlock(); return e.slots },
	}
	if e.ff != nil {
		o.NewForge = func(string) forge.Forge { return e.ff }
	}
	timers, intents := Kinds(o)
	stubTimers, stubIntents := stubKinds()
	s, err := state.Open(st, state.Options{StoreDir: e.storeDir(), Now: e.c.Now,
		Timers: append(timers, stubTimers...), Intents: append(intents, stubIntents...)})
	if err != nil {
		e.t.Fatal(err)
	}
	e.st, e.s = st, s
	e.settle()
}

func (e *env) close() {
	if e.s != nil {
		e.s.Close(bg)
		e.st.Close()
		e.s, e.st = nil, nil
	}
}

// settle waits for the loop to fire what is due, then for every intent that
// wrote to be recorded. The loop fires due timers before it takes the next
// command, so the second no-op command is taken only after the fires; a look's
// record writes the start intents of the runs it starts in the transaction
// that marks the look done, so the pending count never reads 0 between them.
func (e *env) settle() {
	e.t.Helper()
	for range 2 {
		if err := e.s.Submit(bg, func(*state.Tx) error { return nil }); err != nil {
			e.t.Fatal(err)
		}
	}
	for deadline := time.Now().Add(20 * time.Second); e.s.PendingIntents() != 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			e.t.Fatal("timed out waiting for the intents to be done")
		}
	}
}

// tick moves the clock one tick on and waits for the look it brings.
func (e *env) tick() {
	e.t.Helper()
	e.c.Add(time.Minute)
	e.settle()
}

func (e *env) git(args ...string) string {
	e.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", e.dir,
		"-c", "user.name=T", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		e.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (e *env) commit(message string) string {
	e.t.Helper()
	e.file++
	if err := os.WriteFile(filepath.Join(e.dir, fmt.Sprintf("f%d", e.file)), []byte("x"), 0o644); err != nil {
		e.t.Fatal(err)
	}
	e.git("add", "-A")
	e.git("commit", "-q", "-m", message)
	return e.git("rev-parse", "HEAD")
}

// merge is a person merging the change: a commit on the scratch default
// branch carrying the change's trailer. It returns the commit.
func (e *env) merge(pursuit, change string) string {
	e.t.Helper()
	return e.commit(fmt.Sprintf("Land %s\n\n%s: %s/%s", change, progress.Trailer, pursuit, change))
}

// change is a plan's change coming after the named ones.
func change(name string, after ...string) plan.Change {
	return plan.Change{Name: name, Capability: "ideas", What: "Do " + name + ".", Acceptance: []string{"it works"}, After: after}
}

// pursuit adds an idea and starts its pursuit, with a plan when changes are
// given.
func (e *env) pursuit(slug string, changes ...plan.Change) {
	e.t.Helper()
	if _, err := work.AddIdea(bg, e.s, work.IdeaIn{Text: slug, Slug: slug, Person: "ana"}); err != nil {
		e.t.Fatal(err)
	}
	if _, err := work.StartPursuit(bg, e.s, work.PursueIn{Slug: slug, Signal: testSignal, Person: "ana"}); err != nil {
		e.t.Fatal(err)
	}
	if len(changes) == 0 {
		return
	}
	if _, err := stateplan.Set(bg, e.s, stateplan.SetIn{Pursuit: slug, Person: "ana", Plan: plan.Plan{Changes: changes}}); err != nil {
		e.t.Fatal(err)
	}
}

// drive turns the loop on and waits for its first look.
func (e *env) drive(slug, by string) Status {
	e.t.Helper()
	st, err := Drive(bg, e.s, DriveIn{Pursuit: slug, By: by})
	if err != nil {
		e.t.Fatal(err)
	}
	e.settle()
	return st
}

// result ends the run at a PR, as its harness's result does, through Needs
// you as the engine's callers write a run.
func (e *env) result(run int64, pr string) {
	e.t.Helper()
	if _, err := needsyou.Result(bg, e.s, staterun.ResultIn{Run: run, Branch: "work", Commit: strings.Repeat("a", 40), PR: pr}); err != nil {
		e.t.Fatal(err)
	}
	e.settle()
}

func (e *env) count(query string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.st.DB().QueryRow(query, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

// text reads one text value, "" for NULL.
func (e *env) text(query string, args ...any) string {
	e.t.Helper()
	var s string
	if err := e.st.DB().QueryRow("SELECT coalesce(("+query+"), '')", args...).Scan(&s); err != nil {
		e.t.Fatal(err)
	}
	return s
}

// runs lists the pursuit's runs, oldest first, each as
// "<change> <unended|ended> <pr state or ->".
func (e *env) runs(slug string) []string {
	e.t.Helper()
	rows, err := e.st.DB().Query(`SELECT c.name, CASE WHEN r.ended_at IS NULL THEN 'unended' ELSE 'ended' END, coalesce(r.pr_state, '-')
		FROM runs r JOIN changes c ON c.id = r.change_id JOIN pursuits p ON p.id = r.pursuit_id WHERE p.slug = ? ORDER BY r.id`, slug)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var name, ended, pr string
		if err := rows.Scan(&name, &ended, &pr); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, name+" "+ended+" "+pr)
	}
	return out
}

// run is the number of the change's newest run.
func (e *env) run(slug, change string) int64 {
	e.t.Helper()
	return int64(e.count(`SELECT max(r.id) FROM runs r JOIN changes c ON c.id = r.change_id JOIN pursuits p ON p.id = r.pursuit_id
		WHERE p.slug = ? AND c.name = ?`, slug, change))
}

// events counts the events of each kind, leaving out the intents' own
// (intent.done and the like), which every look appends.
func (e *env) events() map[string]int {
	e.t.Helper()
	rows, err := e.st.DB().Query(`SELECT kind, count(*) FROM events WHERE kind NOT LIKE 'intent.%' GROUP BY kind`)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var kind string
		var n int
		if err := rows.Scan(&kind, &n); err != nil {
			e.t.Fatal(err)
		}
		out[kind] = n
	}
	return out
}

// wantEvents fails unless the events of the named kinds count as given;
// kinds not named are not checked.
func (e *env) wantEvents(when string, want map[string]int) {
	e.t.Helper()
	got := e.events()
	for kind, n := range want {
		if got[kind] != n {
			e.t.Fatalf("%s: %d %s events, want %d (all: %v)", when, got[kind], kind, n, got)
		}
	}
}

// ticking reports whether the pursuit's tick timer exists.
func (e *env) ticking(slug string) bool {
	e.t.Helper()
	return e.count(`SELECT count(*) FROM timers WHERE kind = ? AND key = ?`, TickKind, slug) == 1
}

func (e *env) read(slug string) Status {
	e.t.Helper()
	st, err := Read(bg, e.s, slug)
	if err != nil {
		e.t.Fatal(err)
	}
	return st
}

// states lists a Status's changes, each as "<name> <state>" and, when held,
// ": <reason>".
func states(st Status) []string {
	out := []string{}
	for _, c := range st.Changes {
		line := c.Name + " " + c.State
		if c.Reason != "" {
			line += ": " + c.Reason
		}
		out = append(out, line)
	}
	return out
}

func TestDriveTurnsTheLoopOnOnce(t *testing.T) {
	e := newEnv(t, nil)
	e.pursuit("quiet", change("a"))
	at := e.c.Now()
	st, err := Drive(bg, e.s, DriveIn{Pursuit: "quiet", By: " claude session, on behalf of ana "})
	if err != nil {
		t.Fatal(err)
	}
	if !st.Driven || st.Already || st.By != "claude session, on behalf of ana" || !st.At.Equal(at) || st.Pursuit != "quiet" {
		t.Fatalf("status = %+v, want driven now by the trimmed name, not already", st)
	}
	if got := states(st); !slices.Equal(got, []string{"a ready"}) {
		t.Fatalf("changes = %v, want a ready", got)
	}
	if by := e.text(`SELECT driven_by FROM pursuits WHERE slug = 'quiet'`); by != "claude session, on behalf of ana" {
		t.Fatalf("driven_by = %q", by)
	}
	if got := e.text(`SELECT driven_at FROM pursuits WHERE slug = 'quiet'`); got != at.Format(time.RFC3339) {
		t.Fatalf("driven_at = %q, want %s in whole seconds", got, at.Format(time.RFC3339))
	}
	if person := e.text(`SELECT person FROM events WHERE kind = 'pursuit.driven'`); person != "claude session, on behalf of ana" {
		t.Fatalf("the event's person = %q", person)
	}
	e.settle()
	if !e.ticking("quiet") {
		t.Fatal("the tick timer is not set")
	}

	// Driving again changes nothing and appends no second event.
	e.c.Add(10 * time.Second)
	again, err := Drive(bg, e.s, DriveIn{Pursuit: "quiet", By: "bo"})
	if err != nil {
		t.Fatal(err)
	}
	if !again.Already || !again.Driven || again.By != "claude session, on behalf of ana" || !again.At.Equal(at) {
		t.Fatalf("second status = %+v, want already, by the first and at the first time", again)
	}
	e.wantEvents("after driving twice", map[string]int{"pursuit.driven": 1})
	if got := e.text(`SELECT driven_at FROM pursuits WHERE slug = 'quiet'`); got != at.Format(time.RFC3339) {
		t.Fatalf("driven_at moved to %q", got)
	}
}

func TestDriveSetsAMissingTickAgain(t *testing.T) {
	e := newEnv(t, nil)
	e.pursuit("quiet", change("a"))
	e.set(4, 0, errors.New("no binding here")) // nothing starts, so only the tick is in play
	e.drive("quiet", "ana")
	if _, err := e.st.DB().Exec(`DELETE FROM timers WHERE kind = ?`, TickKind); err != nil {
		t.Fatal(err)
	}
	if e.ticking("quiet") {
		t.Fatal("the tick was not removed")
	}
	st, err := Drive(bg, e.s, DriveIn{Pursuit: "quiet", By: "ana"})
	if err != nil || !st.Already {
		t.Fatalf("Drive = %+v, %v; want already", st, err)
	}
	if !e.ticking("quiet") {
		t.Fatal("driving a driven pursuit did not set its missing tick again")
	}
	e.wantEvents("after driving twice", map[string]int{"pursuit.driven": 1})
}

func TestDriveRefusals(t *testing.T) {
	e := newEnv(t, nil)
	e.pursuit("bare")
	e.pursuit("halted", change("a"))
	if _, err := work.StopPursuit(bg, e.s, work.StopIn{Slug: "halted", Person: "ana"}); err != nil {
		t.Fatal(err)
	}
	e.pursuit("finished", change("a"))
	landed := map[string]progress.Landing{"a": {Commit: e.merge("finished", "a"), At: e.c.Now()}}
	if err := stateplan.Land(bg, e.s, "finished", landed); err != nil {
		t.Fatal(err)
	}
	e.pursuit("quiet", change("a"))
	for _, c := range []struct {
		name string
		kind error
		in   DriveIn
		says string
	}{
		{"unknown pursuit", work.ErrUnknownPursuit, DriveIn{Pursuit: "nope", By: "ana"}, `no pursuit has the slug "nope"`},
		{"empty by", work.ErrNoPerson, DriveIn{Pursuit: "quiet", By: "  "}, `nobody is named as turning the loop on for the pursuit "quiet"`},
		{"done pursuit", work.ErrNotActive, DriveIn{Pursuit: "finished", By: "ana"}, `the pursuit "finished" is done; only an active pursuit is driven`},
		{"stopped pursuit", work.ErrNotActive, DriveIn{Pursuit: "halted", By: "ana"}, `the pursuit "halted" is stopped; only an active pursuit is driven`},
		{"no plan", stateplan.ErrNoPlan, DriveIn{Pursuit: "bare", By: "ana"}, `the pursuit "bare" has no plan; set one with physa pursuit plan set`},
	} {
		t.Run(c.name, func(t *testing.T) {
			events, timers := e.count(`SELECT count(*) FROM events`), e.count(`SELECT count(*) FROM timers`)
			_, err := Drive(bg, e.s, c.in)
			var refusal *work.Refusal
			if !errors.As(err, &refusal) || !errors.Is(err, c.kind) || err.Error() != c.says {
				t.Fatalf("Drive = %v, want the refusal %q", err, c.says)
			}
			e.settle()
			if n := e.count(`SELECT count(*) FROM pursuits WHERE driven_at IS NOT NULL OR driven_by IS NOT NULL`); n != 0 {
				t.Fatalf("%d pursuits are driven after a refusal", n)
			}
			if got := e.count(`SELECT count(*) FROM events`); got != events {
				t.Fatalf("a refusal appended %d events", got-events)
			}
			if got := e.count(`SELECT count(*) FROM timers`); got != timers || e.count(`SELECT count(*) FROM intents WHERE kind = ?`, LookKind) != 0 {
				t.Fatalf("a refusal left a timer or a look behind (%d timers, was %d)", got, timers)
			}
			t.Logf("refused: %v", err)
		})
	}
}

func TestNotDrivenStartsNothing(t *testing.T) {
	e := newEnv(t, newForge())
	e.pursuit("quiet", change("a"), change("b"), change("c", "a", "b"))
	for range 30 {
		e.tick()
	}
	e.c.Add(48 * time.Hour)
	e.settle()
	if n := e.count(`SELECT count(*) FROM runs`); n != 0 {
		t.Fatalf("%d runs started for a pursuit nobody opted in", n)
	}
	if n := e.count(`SELECT count(*) FROM intents WHERE kind = ?`, LookKind); n != 0 {
		t.Fatalf("%d looks were written for a pursuit nobody opted in", n)
	}
	if e.ticking("quiet") || e.text(`SELECT driven_at FROM pursuits WHERE slug = 'quiet'`) != "" {
		t.Fatal("the pursuit has a tick or is marked driven")
	}
	if calls := e.ff.names(); len(calls) != 0 {
		t.Fatalf("the forge was called: %v", calls)
	}
	st := e.read("quiet")
	if st.Driven || !slices.Equal(states(st), []string{"a ready", "b ready", "c held: after a has not landed"}) {
		t.Fatalf("status = %+v, want not driven and what the loop would see", st)
	}
	t.Logf("after 30 ticks and two days: 0 runs, 0 looks, no tick, status %v", states(st))
}
