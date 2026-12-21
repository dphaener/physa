//go:build linux || darwin

package runcli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dphaener/physa/client"
	"github.com/dphaener/physa/client/run"
	"github.com/dphaener/physa/internal/command"
	"github.com/dphaener/physa/internal/engine"
	"github.com/dphaener/physa/internal/enginestart"
	"github.com/dphaener/physa/internal/forge"
	"github.com/dphaener/physa/internal/ideacli"
	"github.com/dphaener/physa/internal/proc"
	"github.com/dphaener/physa/internal/repos"
	"github.com/dphaener/physa/internal/state"
	"github.com/dphaener/physa/internal/state/gate"
	"github.com/dphaener/physa/internal/state/needsyou/answerfile"
	staterun "github.com/dphaener/physa/internal/state/run"
	"github.com/dphaener/physa/internal/store"
	"github.com/dphaener/physa/internal/workapi"
)

// Two full shas a run's result and outcomes name.
const (
	shaA = "0123456789abcdef0123456789abcdef01234567"
	shaB = "89abcdef0123456789abcdef0123456789abcdef"
)

// goodSignal is a whole signal, read on a day well after any test runs.
var goodSignal = map[string]any{"claim": "Fewer complaints.", "for": "complaints fall", "against": "complaints stay", "window": "2099-01-01", "resolver": "ann"}

// pursuitSlug and changeName name the pursuit every test seeds and its one
// planned change, which has three acceptance items.
const (
	pursuitSlug = "try-a-quiet-mode"
	changeName  = "quiet-flag"
	threeItems  = `{"changes":[{"name":"quiet-flag","capability":"alpha","what":"Add a quiet flag.",` +
		`"acceptance":["failure case: a bad flag exits 2","quiet prints nothing","loud still prints"],"must_not":[],"after":[]}]}`
)

// TestMain never lets the test binary act as an engine.
func TestMain(m *testing.M) {
	if i := slices.Index(os.Args, "engine"); i >= 0 && i+1 < len(os.Args) && os.Args[i+1] == "run" {
		fmt.Fprintln(os.Stderr, "runcli test binary: refusing to run as an engine")
		os.Exit(3)
	}
	os.Exit(m.Run())
}

// tenv is one test's engine, its repo with a pursuit and a plan, a client of
// the engine for seeding, and the Env the commands run with.
type tenv struct {
	t    *testing.T
	e    *ideacli.Env
	c    *client.Client
	tmp  string
	repo string
	genv []string   // the environment of the engine's git and of te.git
	st   *sql.DB    // the store, read-only, once opened
	ff   *fakeForge // the forge the engine's gate sets commit statuses on and the loop reads PR states from
	dir  string     // the engine's scratch settings directory
	stop func()     // ends the running engine and its run processes and waits; nil when none runs
}

// driveEvery is the test engine's tick and forge cadence for the loop, short
// so a test sees many looks; no test waits on it by time.
const driveEvery = 100 * time.Millisecond

// newTest runs an engine with the work methods and a run supervisor in this
// process on a short temporary settings directory, makes a git repo there
// with a map of one capability and a first commit, and seeds an active
// pursuit whose plan has one change with three acceptance items. The
// engine's environment marks an agent's session, which the processes it
// starts must not see; its supervisor has short durations, no evidence kinds
// and the gate's kinds with the test's fake forge te.ff, so no real forge is
// ever called, and it is closed when the test ends. Its loop reads PR states
// from te.ff too, ticks every driveEvery and reads its slots file from the
// scratch settings directory te.dir; no pursuit is driven unless a test
// drives it.
// The commands run in the repo with that settings directory, name the person
// cy, and nothing may start an engine and nothing is interactive. Tests that
// call it start an engine, so they stay serial.
func newTest(t *testing.T) *tenv {
	t.Helper()
	tmp, err := os.MkdirTemp("", "px")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(tmp) })
	genv := append(slices.Clip(os.Environ()), "XDG_CONFIG_HOME="+filepath.Join(tmp, "config"))
	te := &tenv{t: t, tmp: tmp, genv: genv, ff: &fakeForge{}}
	te.repo = te.gitRepo(filepath.Join(tmp, "repo"))
	putMap(t, te.repo)
	te.git(te.repo, "add", ".")
	te.git(te.repo, "commit", "-q", "-m", "chore: map")

	te.dir = filepath.Join(tmp, "physa")
	t.Cleanup(func() { te.stopEngine() })
	te.startEngine()

	te.must("idea.add", map[string]any{"text": "Try a quiet mode", "person": "ann"}, nil)
	te.must("pursuit.start", map[string]any{"slug": pursuitSlug, "appetite": "100k", "signal": goodSignal, "person": "ann"}, nil)
	te.must("plan.set", map[string]any{"pursuit": pursuitSlug, "person": "ann", "plan": json.RawMessage(threeItems)}, nil)

	te.e = &ideacli.Env{Proc: proc.State{Dir: te.repo, Wd: te.repo, Env: []string{"XDG_CONFIG_HOME=" + tmp}}}
	te.e.Start = noStart(t)
	te.e.IsInteractive = func() bool { return false }
	te.e.Person = func(string, forge.Forge, io.Writer) string { return "cy" }
	return te
}

// startEngine runs an engine as newTest describes on the test's settings
// directory and store, and dials it as te.c. te.stop ends it.
func (te *tenv) startEngine() {
	te.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	eenv := append(slices.Clip(te.genv), "CLAUDECODE=1", "CLAUDE_CODE_SESSION_ID=a-session")
	ff := func(string) forge.Forge { return te.ff }
	methods, opts, closeRuns := workapi.Engine(workapi.EngineIn{Env: eenv, Name: func(context.Context, string) string { return "" },
		State: state.Options{Intents: slices.Concat(gate.Options(eenv, ff), answerfile.Kinds())},
		Grace: 200 * time.Millisecond, ResultTimeout: 2 * time.Second, StopTimeout: 2 * time.Second,
		Dir: te.dir, Forge: ff, DriveEvery: driveEvery, DriveForgeEvery: driveEvery})
	go func() {
		done <- engine.Run(ctx, engine.Options{Env: eenv, Dir: te.dir, Idle: time.Minute, Version: "test", Methods: methods, State: opts})
	}()
	var c *client.Client
	te.stop = func() {
		if c != nil {
			c.Close()
		}
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			te.t.Error("Run did not return after its context was cancelled")
		}
		closeRuns()
	}
	c = dial(te.t, te.dir)
	te.c = c
}

// stopEngine ends the running engine, waits for it to return and ends every
// run process its supervisor holds; with no engine running it does nothing.
func (te *tenv) stopEngine() {
	if te.stop != nil {
		stop := te.stop
		te.stop = nil
		stop()
	}
}

// restart stops the test's engine and starts another on the same scratch
// settings directory and store, as a machine whose engine stopped and was
// started again.
func (te *tenv) restart() {
	te.t.Helper()
	te.stopEngine()
	te.startEngine()
}

// dial waits for the engine on dir to answer, as the other command packages'
// tests do: the engine runs in this process and says nothing when it is
// listening.
func dial(t *testing.T, dir string) *client.Client {
	t.Helper()
	p, err := engine.PathsIn(dir)
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		dctx, dcancel := context.WithTimeout(context.Background(), time.Second)
		c, err := client.Dial(dctx, p.Socket)
		if err == nil {
			if err = c.Call(dctx, "engine.status", nil, nil); err == nil {
				dcancel()
				return c
			}
			c.Close()
		}
		dcancel()
		if time.Now().After(deadline) {
			t.Fatalf("the engine did not answer within 5s: %v", err)
		}
	}
}

// noStart is how the commands start an engine in a test: never. A command
// that tries fails the test.
func noStart(t *testing.T) enginestart.Options {
	return enginestart.Options{Command: func(dir string, _ time.Duration) *exec.Cmd {
		t.Errorf("a command tried to start an engine on %s", dir)
		return exec.Command("false")
	}}
}

// gitRepo makes a new git repo at dir and returns its path with symlinks
// resolved.
func (te *tenv) gitRepo(dir string) string {
	te.t.Helper()
	mk := exec.Command("git", "init", "-q", dir)
	mk.Env = te.genv
	if out, err := mk.CombinedOutput(); err != nil {
		te.t.Fatalf("git init: %v: %s", err, out)
	}
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		te.t.Fatal(err)
	}
	return dir
}

// git runs git in dir with the test's git settings.
func (te *tenv) git(dir string, args ...string) {
	te.t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir, cmd.Env = dir, te.genv
	if out, err := cmd.CombinedOutput(); err != nil {
		te.t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

// gitOut runs git in the test's repo with the test's git settings and
// returns what it printed, trimmed.
func (te *tenv) gitOut(args ...string) string {
	te.t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir, cmd.Env = te.repo, te.genv
	out, err := cmd.Output()
	if err != nil {
		te.t.Fatalf("git %v: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}

// commit makes a commit with message on the tip of the branch (on the first
// commit when the branch does not exist yet), moves the branch to it without
// touching the work tree, and returns its full sha. A message ending in
// "Change: <pursuit>/<change>" gives the commit that trailer.
func (te *tenv) commit(branch, message string) string {
	te.t.Helper()
	parent := "refs/heads/" + branch
	verify := exec.Command("git", "rev-parse", "-q", "--verify", parent)
	verify.Dir, verify.Env = te.repo, te.genv
	if verify.Run() != nil {
		parent = "HEAD"
	}
	sha := te.gitOut("commit-tree", parent+"^{tree}", "-p", parent, "-m", message)
	te.git(te.repo, "update-ref", "refs/heads/"+branch, sha)
	return sha
}

// call calls method on the engine for the test's repo.
func (te *tenv) call(method string, params map[string]any, out any) error {
	te.t.Helper()
	params["repo"] = te.repo
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return te.c.Call(ctx, method, params, out)
}

// must calls method and wants it to succeed.
func (te *tenv) must(method string, params map[string]any, out any) {
	te.t.Helper()
	if err := te.call(method, params, out); err != nil {
		te.t.Fatalf("%s: %v", method, err)
	}
}

// newRun creates a run of the seeded change through the engine and returns
// its number.
func (te *tenv) newRun() int64 {
	te.t.Helper()
	var r run.Out
	te.must("run.create", map[string]any{"pursuit": pursuitSlug, "change": changeName, "level": 1}, &r)
	return r.ID
}

// result records a result for commit on the run through the engine, which
// ends it.
func (te *tenv) result(id int64, commit string) {
	te.t.Helper()
	te.must("run.result", map[string]any{"run": id, "branch": changeName, "commit": commit, "pr": "https://example.com/pull/1"}, nil)
}

// setenv sets key to value in the commands' environment; the last value set
// wins.
func (te *tenv) setenv(key, value string) {
	te.e.Proc.Env = append(te.e.Proc.Env, key+"="+value)
}

// run runs a command line under physa: "run ...".
func (te *tenv) run(args ...string) (int, string, string) {
	te.t.Helper()
	return execute(te.e, args...)
}

// execute runs a command line under a physa root holding the run command
// and physa needs-you built on e.
func execute(e *ideacli.Env, args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	root := command.New("physa", "", nil, nil, commandsFor(e)...)
	code := command.Execute(context.Background(), root, args, &out, &errb)
	return code, out.String(), errb.String()
}

// ok runs a command line and wants it to succeed, returning its stdout.
func (te *tenv) ok(args ...string) string {
	te.t.Helper()
	code, out, errs := te.run(args...)
	if code != 0 {
		te.t.Fatalf("%q: code %d, stderr %q", args, code, errs)
	}
	return out
}

// fails runs a command line and wants it to exit non-zero with nothing on
// stdout, returning its stderr.
func (te *tenv) fails(args ...string) string {
	te.t.Helper()
	code, out, errs := te.run(args...)
	if code == 0 || out != "" {
		te.t.Fatalf("%q: code %d, stdout %q; want non-zero and nothing", args, code, out)
	}
	return errs
}

// db opens the test's store read-only, beside the running engine (WAL),
// once.
func (te *tenv) db() *sql.DB {
	te.t.Helper()
	if te.st != nil {
		return te.st
	}
	dir, err := repos.StoreDir(te.repo, te.genv)
	if err != nil {
		te.t.Fatal(err)
	}
	db, err := store.OpenReadOnly(context.Background(), filepath.Join(dir, "physa.db"))
	if err != nil {
		te.t.Fatal(err)
	}
	te.t.Cleanup(func() { db.Close() })
	te.st = db
	return db
}

// count returns the one number query reads from the store.
func (te *tenv) count(query string, args ...any) int {
	te.t.Helper()
	var n int
	if err := te.db().QueryRow(query, args...).Scan(&n); err != nil {
		te.t.Fatalf("%s: %v", query, err)
	}
	return n
}

// reportTables are the tables a harness's reports are stored in.
var reportTables = []string{"run_outcomes", "run_asks", "run_calls", "run_findings"}

// settled waits until the engine has carried out every gate and status
// intent written so far: the verdict of each result and outcome is decided,
// with its events, so nothing of the gate's lands behind a test's back.
func (te *tenv) settled() {
	te.t.Helper()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	end := time.NewTimer(20 * time.Second)
	defer end.Stop()
	for te.count(`SELECT count(*) FROM intents WHERE state = 'pending' AND kind IN (?, ?)`, staterun.GateKind, gate.StatusKind) != 0 {
		select {
		case <-tick.C:
		case <-end.C:
			te.t.Fatal("the gate's intents never settled")
		}
	}
}

// snapshot is what the store holds about runs, once the gate has settled:
// each run's row and the number of reports and events.
func (te *tenv) snapshot() string {
	te.t.Helper()
	te.settled()
	var b strings.Builder
	rows, err := te.db().Query(`SELECT id, state, coalesce(branch, ''), coalesce(commit_sha, ''), coalesce(end_reason, ''), coalesce(ended_at, '') FROM runs ORDER BY id`)
	if err != nil {
		te.t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var state, branch, commit, reason, ended string
		if err := rows.Scan(&id, &state, &branch, &commit, &reason, &ended); err != nil {
			te.t.Fatal(err)
		}
		fmt.Fprintf(&b, "run %d %s %s %s %q %s\n", id, state, branch, commit, reason, ended)
	}
	if err := rows.Err(); err != nil {
		te.t.Fatal(err)
	}
	for _, table := range append(slices.Clone(reportTables), "events") {
		fmt.Fprintf(&b, "%s %d\n", table, te.count("SELECT count(*) FROM "+table))
	}
	return b.String()
}

// unchanged runs a command line, wants it to exit non-zero with nothing on
// stdout and the store left as it was, and returns its stderr.
func (te *tenv) unchanged(args ...string) string {
	te.t.Helper()
	before := te.snapshot()
	errs := te.fails(args...)
	if after := te.snapshot(); after != before {
		te.t.Errorf("%q changed the store:\nbefore\n%s\nafter\n%s", args, before, after)
	}
	return errs
}

// reports counts the reports of table stored on the run.
func (te *tenv) reports(table string, id int64) int {
	te.t.Helper()
	return te.count("SELECT count(*) FROM "+table+" WHERE run_id = ?", id)
}

// text reads one text column of the newest report in table on the run.
func (te *tenv) text(table, column string, id int64) string {
	te.t.Helper()
	var s string
	q := "SELECT " + column + " FROM " + table + " WHERE run_id = ? ORDER BY id DESC LIMIT 1"
	if err := te.db().QueryRow(q, id).Scan(&s); err != nil {
		te.t.Fatalf("%s: %v", q, err)
	}
	return s
}

// runState reads the run's last state reported and when it ended.
func (te *tenv) runState(id int64) (state, ended string) {
	te.t.Helper()
	if err := te.db().QueryRow(`SELECT state, coalesce(ended_at, '') FROM runs WHERE id = ?`, id).Scan(&state, &ended); err != nil {
		te.t.Fatal(err)
	}
	return state, ended
}

// decode reads a command's --json output into v.
func decode(t *testing.T, out string, v any) {
	t.Helper()
	if err := json.Unmarshal([]byte(out), v); err != nil {
		t.Fatalf("not JSON: %v: %q", err, out)
	}
}

// wantIn fails the test for each part of want that s lacks.
func wantIn(t *testing.T, s string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(s, w) {
			t.Errorf("%q lacks %q", s, w)
		}
	}
}
