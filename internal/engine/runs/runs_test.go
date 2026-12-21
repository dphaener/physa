//go:build linux || darwin

package runs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	specfile "github.com/dphaener/physa/internal/engine/runs/spec"
	"github.com/dphaener/physa/internal/mapfolder"
	"github.com/dphaener/physa/internal/plan"
	"github.com/dphaener/physa/internal/signal"
	"github.com/dphaener/physa/internal/state"
	stategate "github.com/dphaener/physa/internal/state/gate"
	"github.com/dphaener/physa/internal/state/needsyou"
	"github.com/dphaener/physa/internal/state/needsyou/answerfile"
	stateplan "github.com/dphaener/physa/internal/state/plan"
	staterun "github.com/dphaener/physa/internal/state/run"
	"github.com/dphaener/physa/internal/state/work"
	"github.com/dphaener/physa/internal/store"
)

var bg = context.Background()

// deadline bounds every wait in these tests; reaching it is a failure, never
// a measurement.
const deadline = 30 * time.Second

const sha = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// What the harness scripts of these tests are made of. $D is the test's
// scratch directory, which the supervisor's environment names.
const (
	working = `printf '\033]7501;state=working:app=fake\007'` + "\n"
	blocked = `printf '\033]7501;state=blocked:app=fake:kind=permission\033\\'` + "\n"
	done    = `printf '\033]7501;state=done:app=fake\007'` + "\n"
	pid     = `echo $$ > "$D/pid"` + "\n"
	stay    = `exec sleep 600` + "\n"
	valid   = `printf '{"branch":"feat/flag","commit":"` + sha + `","pr":"https://example.test/pr/1","more":1}'` + "\n"
)

// clock is the one fake clock the state and the supervisor share. It stands
// still until a test moves it.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

// advance moves the clock on by d.
func (e *env) advance(d time.Duration) {
	e.c.mu.Lock()
	defer e.c.mu.Unlock()
	e.c.t = e.c.t.Add(d)
}

// holds reports whether s holds the run, starting or live.
func (s *Supervisor) holds(k key) bool {
	_, held := s.output(k)
	return held
}

// env is a repo with a map, a store with the pursuit quiet and its plan, and
// a state whose run kinds are the supervisor sup's.
type env struct {
	t                *testing.T
	c                *clock
	stall            time.Duration // the stall time start gives a run; 0 is none, the default
	root, store, dir string        // the repo's root, its store directory, the scripts' directory
	st               *state.State
	db               *sql.DB
	o                Options
	sup              *Supervisor
	hold             chan struct{} // when set, sup's start waits until it is closed
	gate             *os.File      // see open
}

// newEnv makes the env. Its setup is the one of internal/state/run's tests
// (an idea, its pursuit and a plan, on a store under <root>/.git/physa),
// with the map of smallMap at the root, so a slice can be read: the
// change flag is in the map's capability alpha, and docs in one the map does
// not have. The state's clock, which is the supervisor's too, stands still
// until a test moves it, so the watch timer never fires by itself before:
// a test fires it. With held, the supervisor's start waits in its
// State function until the test closes hold or the state closes, so a test
// can carry a start out by hand on another supervisor.
func newEnv(t *testing.T, held bool, set func(*Options)) *env {
	t.Helper()
	e := &env{t: t, root: smallMap(t), dir: t.TempDir(), c: &clock{t: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)}}
	e.store = filepath.Join(e.root, ".git", "physa")
	if err := os.MkdirAll(e.store, 0o700); err != nil {
		t.Fatal(err)
	}
	gate := filepath.Join(e.dir, "gate")
	if err := syscall.Mkfifo(gate, 0o600); err != nil {
		t.Fatal(err)
	}
	var err error
	if e.gate, err = os.OpenFile(gate, os.O_RDWR, 0); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(bg, e.store)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e.db = st.DB()
	e.o = Options{Env: []string{"PATH=" + os.Getenv("PATH"), "D=" + e.dir}, Grace: 100 * time.Millisecond, Now: e.c.Now}
	if set != nil {
		set(&e.o)
	}
	if held {
		e.hold = make(chan struct{})
	}
	o := e.o
	o.State = func(ctx context.Context, root string) (*state.State, error) {
		if e.hold != nil {
			select {
			case <-e.hold:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return e.st, nil
	}
	e.sup = New(o)
	so := state.Options{StoreDir: e.store, Now: e.c.Now}
	so.Timers, so.Intents = e.sup.Kinds()
	// A result or an outcome writes the gate's intent; with no forge, the
	// gate decides the verdict and sends nothing. An answer writes its file's.
	so.Intents = append(so.Intents, stategate.Options(e.o.Env, nil)...)
	so.Intents = append(so.Intents, answerfile.Kinds()...)
	if e.st, err = state.Open(st, so); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		e.gate.Close()
		if err := e.st.Close(bg); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(e.sup.Close)
	sig := signal.Signal{Claim: "People get fewer pings.", For: "pings fall", Against: "pings stay", Window: "2026-12-15", Resolver: "ana"}
	if _, err := work.AddIdea(bg, e.st, work.IdeaIn{Text: "quiet", Slug: "quiet", Person: "ana"}); err != nil {
		t.Fatal(err)
	}
	if _, err := work.StartPursuit(bg, e.st, work.PursueIn{Slug: "quiet", Signal: sig, Person: "ana"}); err != nil {
		t.Fatal(err)
	}
	e.plan("Add the flag.")
	return e
}

// plan sets the pursuit's plan, the change flag saying what.
func (e *env) plan(what string) {
	e.t.Helper()
	p := plan.Plan{Changes: []plan.Change{
		{Name: "flag", Capability: "alpha", What: what, Acceptance: []string{"it is quiet", "it stays quiet"}, MustNot: []string{"break the bell"}},
		{Name: "docs", Capability: "nosuch", What: "Write it up.", Acceptance: []string{"it reads well"}},
	}}
	if _, err := stateplan.Set(bg, e.st, stateplan.SetIn{Pursuit: "quiet", Reason: "reworded", Person: "ana", Plan: p}); err != nil {
		e.t.Fatal(err)
	}
}

// fresh is another supervisor on the same repo, as a later engine has one:
// it holds nothing, and reaches the state at once.
func (e *env) fresh() *Supervisor {
	o := e.o
	o.State = func(context.Context, string) (*state.State, error) { return e.st, nil }
	s := New(o)
	e.t.Cleanup(s.Close)
	return s
}

// line writes a harness script and returns the bound line that runs it with
// the change and the run as its arguments; no body is no line.
func (e *env) line(name, body string) string {
	e.t.Helper()
	if body == "" {
		return ""
	}
	path := filepath.Join(e.dir, name+".sh")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		e.t.Fatal(err)
	}
	return "sh " + path + " {change} {run}"
}

// start starts a run of the change with the three scripts as its bound
// commands and the env's stall time. Each start is counted in the file
// starts.
func (e *env) start(change, start, result, stop string) staterun.Run {
	e.t.Helper()
	r, err := needsyou.Start(bg, e.st, staterun.StartIn{Pursuit: "quiet", Change: change, Level: 2, Stall: e.stall,
		StartCmd:  e.line("start", `echo x >> "$D/starts"`+"\n"+start),
		ResultCmd: e.line("result", result), StopCmd: e.line("stop", stop)})
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

func (e *env) key(id int64) key { return key{e.store, id} }

// eventually polls until f holds.
func (e *env) eventually(what string, f func() bool) {
	e.t.Helper()
	for end := time.Now().Add(deadline); !f(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			e.t.Fatalf("never happened: %s", what)
		}
	}
}

// released waits until s no longer holds the run: its loop has finished, or
// its start's Record has run.
func (e *env) released(s *Supervisor, id int64) {
	e.t.Helper()
	e.eventually(fmt.Sprintf("the supervisor lets go of run %d", id), func() bool { return !s.holds(e.key(id)) })
}

func (e *env) run(id int64) staterun.Run {
	e.t.Helper()
	d, err := staterun.Show(bg, e.st, id)
	if err != nil {
		e.t.Fatal(err)
	}
	return d.Run
}

// ended waits for the run to end and returns it.
func (e *env) ended(id int64) staterun.Run {
	e.t.Helper()
	e.eventually(fmt.Sprintf("run %d ends", id), func() bool { return !e.run(id).Ended.IsZero() })
	return e.run(id)
}

// events is the run's events, oldest first, a run.state with its state. The
// gate's run.verdict is left out: it follows a result or an outcome whenever
// the gate's intent is carried out, and is not the supervisor's to write.
func (e *env) events(id int64) []string {
	e.t.Helper()
	evs, err := e.st.Events(bg, 500)
	if err != nil {
		e.t.Fatal(err)
	}
	var out []string
	for i := len(evs) - 1; i >= 0; i-- {
		if ev := evs[i]; ev.Subject == "run" && ev.SubjectID == id && ev.Kind != "run.verdict" {
			var d struct{ State string }
			if err := json.Unmarshal(ev.Data, &d); err != nil {
				e.t.Fatal(err)
			}
			if ev.Kind != "run.state" {
				d.State = ""
			}
			out = append(out, strings.TrimSpace(ev.Kind+" "+d.State))
		}
	}
	return out
}

// sees waits until the run's events end with the wanted ones.
func (e *env) sees(id int64, want ...string) {
	e.t.Helper()
	var got []string
	defer func() { e.t.Logf("run %d events: %v", id, got) }()
	e.eventually(fmt.Sprintf("run %d's events end with %v", id, want), func() bool {
		got = e.events(id)
		return len(got) >= len(want) && fmt.Sprint(got[len(got)-len(want):]) == fmt.Sprint(want)
	})
}

// file reads a file the scripts wrote; one that is not there is empty.
func (e *env) file(name string) string {
	b, err := os.ReadFile(filepath.Join(e.dir, name))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		e.t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

// wrote waits until a script has written the file, and returns its text.
func (e *env) wrote(name string) string {
	e.t.Helper()
	e.eventually("a script writes "+name, func() bool { return e.file(name) != "" })
	return e.file(name)
}

// gone waits until the process whose pid a script wrote to the file is gone.
func (e *env) gone(name string) {
	e.t.Helper()
	n, err := strconv.Atoi(e.wrote(name))
	if err != nil {
		e.t.Fatal(err)
	}
	e.eventually(fmt.Sprintf("pid %d (%s) is gone", n, name), func() bool { return errors.Is(syscall.Kill(n, 0), syscall.ESRCH) })
	e.t.Logf("pid %d (%s) is gone", n, name)
}

// open lets one script that waits on the gate (read x < "$D/gate") go on.
// The gate is a fifo the env made and holds open, so a line written before
// the script reads is kept for it, and nothing here waits.
func (e *env) open() {
	e.t.Helper()
	if _, err := e.gate.WriteString("go\n"); err != nil {
		e.t.Fatal(err)
	}
}

// payload is the run's start payload: its start intent's, or one made here
// for a run that has none.
func (e *env) payload(id int64) json.RawMessage {
	e.t.Helper()
	var body string
	err := e.db.QueryRow(`SELECT payload FROM intents WHERE kind = ? AND json_extract(payload, '$.run') = ?`, staterun.StartKind, id).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		b, err := json.Marshal(staterun.StartPayload{Run: id, Store: e.store, Root: e.root, Pursuit: "quiet", Change: "flag", Start: "true"})
		if err != nil {
			e.t.Fatal(err)
		}
		return b
	} else if err != nil {
		e.t.Fatal(err)
	}
	return json.RawMessage(body)
}

// do carries the run's start intent out on s, as the intent worker would.
func (e *env) do(s *Supervisor, id int64) string {
	e.t.Helper()
	_, intents := s.Kinds()
	res, err := intents[0].Do(bg, state.Intent{Kind: staterun.StartKind, Payload: e.payload(id)})
	if err != nil {
		e.t.Fatalf("Do returned an error, which would retry the start: %v", err)
	}
	e.t.Logf("run %d: Do = %q", id, res)
	return res
}

// record runs the start intent's Record on s with what Do found.
func (e *env) record(s *Supervisor, id int64, result string) {
	e.t.Helper()
	_, intents := s.Kinds()
	in := state.Intent{Kind: staterun.StartKind, Payload: e.payload(id)} // read first: the store has one connection
	if err := e.st.Submit(bg, func(tx *state.Tx) error {
		return intents[0].Record(tx, in, result)
	}); err != nil {
		e.t.Fatal(err)
	}
}

// fire fires the run's watch timer on s and says whether it was set again.
func (e *env) fire(s *Supervisor, id int64) bool {
	e.t.Helper()
	timers, _ := s.Kinds()
	k := strconv.FormatInt(id, 10)
	timer := state.Timer{Kind: staterun.WatchKind, Key: k, Payload: e.payload(id)}
	if err := e.st.Submit(bg, func(tx *state.Tx) error {
		if err := tx.DeleteTimer(staterun.WatchKind, k); err != nil {
			return err
		}
		return timers[0].Fire(tx, timer)
	}); err != nil {
		e.t.Fatal(err)
	}
	var n int
	if err := e.db.QueryRow(`SELECT count(*) FROM timers WHERE kind = ? AND key = ?`, staterun.WatchKind, k).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	e.t.Logf("run %d: Fire set the timer again: %v", id, n == 1)
	return n == 1
}

// errorWith checks the run ended as error with the reason.
func (e *env) errorWith(id int64, reason string) staterun.Run {
	e.t.Helper()
	r := e.ended(id)
	if r.State != staterun.StateError || r.EndReason != reason {
		e.t.Fatalf("run %d ended in state %q, reason %q; want error, %q", id, r.State, r.EndReason, reason)
	}
	e.t.Logf("run %d ended as error: %s", id, r.EndReason)
	return r
}

func TestCheckRefusesAnIncompleteStart(t *testing.T) {
	full := staterun.StartPayload{Run: 1, Store: "/s", Root: "/r", Start: "go"}
	for name, change := range map[string]func(*staterun.StartPayload){
		"run": func(p *staterun.StartPayload) { p.Run = 0 }, "store": func(p *staterun.StartPayload) { p.Store = "" },
		"root": func(p *staterun.StartPayload) { p.Root = "" }, "start": func(p *staterun.StartPayload) { p.Start = " " },
	} {
		p := full
		change(&p)
		b, _ := json.Marshal(p)
		if check(b) == nil {
			t.Errorf("a start with no %s was accepted", name)
		}
	}
	if b, _ := json.Marshal(full); check(b) != nil {
		t.Error("a whole start was refused")
	}
}

// Test 3: the spec file comes from the plan revision the run recorded, not
// from a later one.
func TestSpecComesFromTheRecordedRevision(t *testing.T) {
	e := newEnv(t, true, nil)
	r := e.start("flag", stay, "", "")
	e.plan("Add a louder flag.")
	if res := e.do(e.fresh(), r.ID); res != resStarted {
		t.Fatalf("Do = %q, want started", res)
	}
	b, err := os.ReadFile(filepath.Join(runDir(e.store, r.ID), "spec.md"))
	if err != nil {
		t.Fatal(err)
	}
	if spec := string(b); !strings.Contains(spec, "Add the flag.") || strings.Contains(spec, "louder") {
		t.Fatalf("the spec file is not the recorded revision's:\n%s", spec)
	}
}

// Test 10: a start carried out a second time, on a new supervisor as after
// an engine's restart, starts no process, and its Record ends the run as
// error.
func TestRepeatStartsNoSecondProcess(t *testing.T) {
	e := newEnv(t, true, nil)
	r := e.start("flag", pid+stay, "", "")
	first := e.fresh()
	if res := e.do(first, r.ID); res != resStarted {
		t.Fatalf("Do = %q, want started", res)
	}
	e.wrote("pid")
	first.Close()
	e.gone("pid")
	second := e.fresh()
	res := e.do(second, r.ID)
	if res != resLost {
		t.Fatalf("the repeated Do = %q, want lost", res)
	}
	e.record(second, r.ID, res)
	e.errorWith(r.ID, reasonLost)
	if starts := e.file("starts"); starts != "x" {
		t.Fatalf("the start command ran %q, want once", starts)
	}
	if second.holds(e.key(r.ID)) {
		t.Fatal("the run is still registered after its Record")
	}
}

// Test 11: the watch timer is set again while the run is held; a marked run
// a new supervisor does not hold is lost and ends as error; an unmarked one
// whose start is pending is watched on; an ended one sets nothing, and its
// process, still held, is ended.
func TestFireWatchesHeldLostAndEndedRuns(t *testing.T) {
	e := newEnv(t, true, nil)
	r := e.start("flag", pid+stay, "", "")
	holder, later := e.fresh(), e.fresh()
	if res := e.do(holder, r.ID); res != resStarted {
		t.Fatalf("Do = %q, want started", res)
	}
	e.wrote("pid")
	if !e.fire(holder, r.ID) {
		t.Fatal("the timer of a held run was not set again")
	}
	if e.fire(later, r.ID) {
		t.Fatal("the timer of a lost run was set again")
	}
	e.errorWith(r.ID, reasonLost)
	if e.fire(holder, r.ID) {
		t.Fatal("the timer of an ended run was set again")
	}
	e.gone("pid")
	e.released(holder, r.ID)
	unmarked := e.start("flag", stay, "", "")
	if !e.fire(later, unmarked.ID) {
		t.Fatal("the timer of a run whose start is pending was not set again")
	}
	if got := e.run(unmarked.ID); !got.Ended.IsZero() {
		t.Fatalf("a run whose start is pending was ended: %+v", got)
	}
}

// Test 18: with no mark and no supervisor holding it, a run is watched on
// while its start is pending, and ends as error once no start is.
func TestFireNeverCarriedOutStartEndsTheRun(t *testing.T) {
	e := newEnv(t, true, nil)
	later := e.fresh()
	pending := e.start("flag", stay, "", "")
	if !e.fire(later, pending.ID) {
		t.Fatal("the timer of a run whose start is pending was not set again")
	}
	bare, err := staterun.Create(bg, e.st, staterun.CreateIn{Pursuit: "quiet", Change: "flag", Level: 1})
	if err != nil {
		t.Fatal(err)
	}
	if e.fire(later, bare.ID) {
		t.Fatal("the timer of a run with no start was set again")
	}
	e.errorWith(bare.ID, reasonNever)
}

// Test 19: a start whose spec file cannot be built ends the run as error
// with that reason, and a watch timer firing between Do and Record does not
// put another reason in its place.
func TestDoInvalidSpecEndsTheRunWithItsReason(t *testing.T) {
	e := newEnv(t, true, nil)
	r := e.start("docs", stay, "", "")
	s := e.fresh()
	res := e.do(s, r.ID)
	reason, failed := strings.CutPrefix(res, resFailed)
	if !failed || !strings.Contains(reason, "nosuch") {
		t.Fatalf("Do = %q, want a failure naming the capability", res)
	}
	if !e.fire(s, r.ID) {
		t.Fatal("the timer was not set again between Do and Record")
	}
	if got := e.run(r.ID); !got.Ended.IsZero() {
		t.Fatalf("the watch timer ended the run before its Record: %+v", got)
	}
	e.record(s, r.ID, res)
	e.errorWith(r.ID, reason)
	if e.file("starts") != "" || s.holds(e.key(r.ID)) {
		t.Fatal("a process was started, or the run is still registered")
	}
}

// Test 20: a start for a run that has already ended starts nothing.
func TestDoEndedRunStartsNothing(t *testing.T) {
	e := newEnv(t, true, nil)
	r := e.start("flag", stay, "", "")
	e.eventually("the start is registered", func() bool { return e.sup.holds(e.key(r.ID)) })
	if _, err := needsyou.SetState(bg, e.st, staterun.StateIn{Run: r.ID, State: staterun.StateError, Reason: "it crashed"}); err != nil {
		t.Fatal(err)
	}
	close(e.hold)
	e.released(e.sup, r.ID)
	e.errorWith(r.ID, "it crashed")
	if _, err := os.Stat(runDir(e.store, r.ID)); e.file("starts") != "" || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a process was started, or the run directory made (%v)", err)
	}
}

// Test 21: a stop that arrives while the start is between registering the
// run and starting its process ends the run as stopped, and no process is
// started.
func TestStopWhileStartingNeverStartsAProcess(t *testing.T) {
	e := newEnv(t, true, nil)
	r := e.start("flag", pid+stay, "", `touch "$D/stop-ran"`)
	e.eventually("the start is registered", func() bool { return e.sup.holds(e.key(r.ID)) })
	type stopped struct {
		run staterun.Run
		err error
	}
	out := make(chan stopped, 1)
	go func() {
		run, err := e.sup.Stop(bg, e.st, StopIn{Run: r.ID, By: "ana", Store: e.store, Root: e.root})
		out <- stopped{run, err}
	}()
	e.eventually("the stop is asked of the starting run", func() bool {
		e.sup.mu.Lock()
		defer e.sup.mu.Unlock()
		return e.sup.runs[e.key(r.ID)].abort == resStopped
	})
	close(e.hold)
	got := <-out
	if got.err != nil || got.run.State != staterun.StateStopped || got.run.EndReason != "stopped by ana" {
		t.Fatalf("Stop = %+v, %v; want the run stopped by ana", got.run, got.err)
	}
	t.Logf("stopped while starting: %s, %s", got.run.State, got.run.EndReason)
	e.eventually("the start intent is done", func() bool { return e.st.PendingIntents() == 0 })
	if e.file("starts") != "" || e.file("pid") != "" || e.sup.holds(e.key(r.ID)) {
		t.Fatal("a process was started, or the run is still registered")
	}
}

// A start on a supervisor that was never told how to reach a repo's state is
// the run's failure, never a panic; once UseState has said how, it starts.
func TestDoInvalidWithoutAStateFunction(t *testing.T) {
	e := newEnv(t, true, nil)
	r := e.start("flag", stay, "", "")
	s := New(e.o)
	t.Cleanup(s.Close)
	res := e.do(s, r.ID)
	if reason, failed := strings.CutPrefix(res, resFailed); !failed || !strings.Contains(reason, "no way to reach the repo's state") {
		t.Fatalf("Do = %q, want a failure saying the state cannot be reached", res)
	}
	if e.file("starts") != "" {
		t.Fatal("a process was started")
	}
	s.UseState(func(context.Context, string) (*state.State, error) { return e.st, nil })
	if res := e.do(s, r.ID); res != resStarted {
		t.Fatalf("after UseState, Do = %q, want started", res)
	}
}

// sliceText is the slice a run's spec file carries, for the tests that
// compare a spec file with it.
var sliceText = specfile.Slice

func lineIndex(t *testing.T, lines []string, want string) int {
	t.Helper()
	at := -1
	for i, l := range lines {
		if l == want {
			if at >= 0 {
				t.Errorf("heading %q appears twice", want)
			}
			at = i
		}
	}
	if at < 0 {
		t.Fatalf("heading %q missing", want)
	}
	return at
}

// put writes text at rel under root.
func put(t *testing.T, root, rel, text string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// putFolder writes one capability or the product, given as a single text, as
// the folder the map reads.
func putFolder(t *testing.T, root, dir, text string) {
	t.Helper()
	f, err := mapfolder.Split(text)
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range f.Files {
		put(t, root, dir+"/"+name, body)
	}
}

// smallMap writes a map the check accepts, with one capability, alpha. It is
// the smallest map of internal/mapslice's tests, with alpha for x.
func smallMap(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	put(t, root, ".physa/README.md", "# Map\n\nRead the product first.\n")
	put(t, root, ".physa/glossary.md", "# Glossary\n\n**Map**: The product's knowledge.\n")
	putFolder(t, root, ".physa/product", "---\npromise: Teams ship.\n---\n\n# Mini\n\n## Rules\n\n### Never log emails\n`no-emails` · #1\nNever log customer emails.\nBecause: customers trust us.\n")
	putFolder(t, root, ".physa/capabilities/alpha", "---\npromise: Alpha works.\nstewards: [dana]\n---\n\n# Alpha\n\n## Rules\n\n### Keep it short\n`alpha-short` · #2 1a2b3c4\nKeep it short.\nBecause: it reads fast.\n")
	return root
}

// heldFor registers two runs for store a and one for b in a new
// supervisor's table, as a start intent's Do does, and marks a's first run
// live, which counts as a starting run does. It returns the supervisor, the
// two stores and a's first run.
func heldFor(t *testing.T) (s *Supervisor, a, b string, first *held) {
	t.Helper()
	s = New(Options{})
	a, b = filepath.Join(t.TempDir(), "a"), filepath.Join(t.TempDir(), "b")
	first, _ = s.register(staterun.StartPayload{Store: a, Run: 1})
	s.register(staterun.StartPayload{Store: a, Run: 2})
	s.register(staterun.StartPayload{Store: b, Run: 1})
	s.mu.Lock()
	first.live = true
	s.mu.Unlock()
	return s, a, b, first
}

func TestLiveCountsRunsHeldForOtherStores(t *testing.T) {
	s, a, b, _ := heldFor(t)
	if got := s.Live(a); got != 1 {
		t.Errorf("Live(a) = %d, want 1", got)
	}
	if got := s.Live(b); got != 2 {
		t.Errorf("Live(b) = %d, want 2", got)
	}
}

func TestLiveUnknownStoreSeesEveryRun(t *testing.T) {
	s, _, _, _ := heldFor(t)
	if got := s.Live(filepath.Join(t.TempDir(), "c")); got != 3 {
		t.Errorf("Live of a store with no run = %d, want every held run, 3", got)
	}
	if got := s.Live(""); got != 3 {
		t.Errorf("Live(\"\") = %d, want 3", got)
	}
}

func TestLiveDroppedRunNoLongerCounts(t *testing.T) {
	s, a, b, first := heldFor(t)
	s.drop(first)
	if got := s.Live(b); got != 1 {
		t.Errorf("Live(b) after a's live run was dropped = %d, want 1", got)
	}
	if got := s.Live(a); got != 1 {
		t.Errorf("Live(a) after its own run was dropped = %d, want 1", got)
	}
}
