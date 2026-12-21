//go:build linux || darwin

package workapi

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/dphaener/physa/client"
	"github.com/dphaener/physa/client/run"
	"github.com/dphaener/physa/internal/api"
	"github.com/dphaener/physa/internal/engine"
	"github.com/dphaener/physa/internal/mapfolder"
	"github.com/dphaener/physa/internal/repos"
	"github.com/dphaener/physa/internal/state"
	"github.com/dphaener/physa/internal/state/drive"
	staterun "github.com/dphaener/physa/internal/state/run"
	"github.com/dphaener/physa/internal/store"
)

// put writes text to the file rel under root, making its directories.
func put(t *testing.T, root, rel, text string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o755); err != nil {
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

// startEnvWith is an env named by name whose repo holds a map the check
// accepts, with the capabilities alpha and beta, the harness binding toml at
// .physa/harness.toml unless it is empty, a first commit, an active pursuit
// and the plan of twoChanges. The map is the smallest of internal/mapslice's
// tests, as internal/engine/runs's tests copy it.
func startEnvWith(t *testing.T, name func(context.Context, string) string, toml string) *env {
	t.Helper()
	e := newEnvNaming(t, &fakeForge{}, name)
	put(t, e.repo, ".physa/README.md", "# Map\n\nRead the product first.\n")
	put(t, e.repo, ".physa/glossary.md", "# Glossary\n\n**Map**: The product's knowledge.\n")
	putFolder(t, e.repo, ".physa/product", "---\npromise: Teams ship.\n---\n\n# Mini\n\n## Rules\n\n### Never log emails\n`no-emails` · #1\nNever log customer emails.\nBecause: customers trust us.\n")
	for _, c := range []string{"alpha", "beta"} {
		putFolder(t, e.repo, ".physa/capabilities/"+c, "---\npromise: "+c+" works.\nstewards: [dana]\n---\n\n# "+c+"\n\n## Rules\n\n### Keep it short\n`"+c+"-short` · #2 1a2b3c4\nKeep it short.\nBecause: it reads fast.\n")
	}
	if toml != "" {
		put(t, e.repo, ".physa/harness.toml", toml)
	}
	e.git("add", ".")
	e.git("commit", "-q", "-m", "chore: map")
	e.must("idea.add", map[string]any{"text": "Try a quiet mode", "person": "ann"}, nil)
	e.must("pursuit.start", map[string]any{"slug": "try-a-quiet-mode", "appetite": "100k", "signal": goodSignal, "person": "ann"}, nil)
	e.setPlan()
	return e
}

// harness writes a start script into a new directory and returns the
// directory and a binding that runs it. The script writes its pid, reports
// 7501 working, waits for the file go, reports blocked and waits to be
// ended; the result command never gives a result and the stop command writes
// the file stopped.
func harness(t *testing.T) (dir, toml string) {
	t.Helper()
	dir = t.TempDir()
	put(t, dir, "start.sh", "#!/bin/sh\n"+
		"echo $$ > "+dir+"/pid\n"+
		"printf '\\033]7501;state=working:app=fake\\007'\n"+
		"while [ ! -e "+dir+"/go ]; do sleep 0.05; done\n"+
		"printf '\\033]7501;state=blocked:app=fake\\007'\n"+
		"while :; do sleep 1; done\n")
	toml = "[run]\n" +
		"start = \"exec " + dir + "/start.sh\"\n" +
		"result = \"exit 1\"\n" +
		"stop = \"touch " + dir + "/stopped\"\n"
	return dir, toml
}

// runRows counts the runs in the repo's store, through a read-only handle
// on its file, which the running engine allows (WAL).
func (e *env) runRows() int {
	e.t.Helper()
	dir, err := repos.StoreDir(e.repo, e.env)
	if err != nil {
		e.t.Fatal(err)
	}
	db, err := store.OpenReadOnly(context.Background(), filepath.Join(dir, "physa.db"))
	if err != nil {
		e.t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow("SELECT count(*) FROM runs").Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

// waitState polls engine.events, with a deadline, until a run.state event
// for the run holds state.
func (e *env) waitState(id int64, want string) {
	e.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var evs []engine.EventOut
		e.must("engine.events", map[string]any{"limit": 500}, &evs)
		for _, ev := range evs {
			var d struct {
				Run   int64  `json:"run"`
				State string `json:"state"`
			}
			if ev.Kind == "run.state" && json.Unmarshal(ev.Data, &d) == nil && d.State == want {
				return
			}
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("no run.state event with state %s for run %d within 10s", want, id)
		}
	}
}

// waitFile polls, with a deadline, until the file exists, and returns what
// it holds.
func waitFile(t *testing.T, path string) string {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if b, err := os.ReadFile(path); err == nil && len(b) > 0 {
			return string(b)
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s was not written within 10s", path)
		}
	}
}

// waitGone polls, with a deadline, until no process has the pid.
func waitGone(t *testing.T, pid int) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the harness's process %d is still there", pid)
		}
	}
}

func TestEngineAddsTheRunAndLoopKindsToTheBase(t *testing.T) {
	t.Parallel()
	base := state.Options{Timers: []state.TimerKind{{Name: "base.timer"}}, Intents: []state.IntentKind{{Name: "base.intent"}}}
	_, opts, closeRuns := Engine(EngineIn{Env: os.Environ(), Name: func(context.Context, string) string { return "" }, State: base})
	defer closeRuns()
	var timers, intents []string
	for _, k := range opts.Timers {
		timers = append(timers, k.Name)
	}
	for _, k := range opts.Intents {
		intents = append(intents, k.Name)
	}
	if got := strings.Join(timers, " "); got != "base.timer "+staterun.WatchKind+" "+drive.TickKind {
		t.Errorf("timers = %s", got)
	}
	if got := strings.Join(intents, " "); got != "base.intent "+staterun.StartKind+" "+drive.LookKind {
		t.Errorf("intents = %s", got)
	}
	if len(base.Timers) != 1 || len(base.Intents) != 1 {
		t.Errorf("the base options changed: %+v", base)
	}
}

func TestRunStartNoBinding(t *testing.T) {
	e := startEnvWith(t, func(context.Context, string) string { return "" }, "")
	start := map[string]any{"pursuit": "try-a-quiet-mode", "change": "first-step"}
	e.badRequest("run.start", start, "no harness binding", ".physa/harness.toml")
	put(t, e.repo, ".physa/harness.toml", "[run]\nstart = 1\nresult = \"r\"\n")
	e.badRequest("run.start", start, ".physa/harness.toml", "has problems", "run.start")
	if n := e.runRows(); n != 0 {
		t.Errorf("runs = %d, want 0: a refused start creates no run", n)
	}
}

func TestRunStartAndStop(t *testing.T) {
	dir, toml := harness(t)
	e := startEnvWith(t, func(context.Context, string) string { return "cy" }, toml)
	var r run.Out
	e.must("run.start", map[string]any{"pursuit": "try-a-quiet-mode", "change": "first-step"}, &r)
	if r.ID == 0 || r.State != "working" || r.Level != 1 || r.Ended != "" || r.Change != "first-step" {
		t.Fatalf("run.start = %+v", r)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(waitFile(t, filepath.Join(dir, "pid"))))
	if err != nil {
		t.Fatal(err)
	}
	put(t, dir, "go", "go")
	e.waitState(r.ID, "blocked")
	var out run.Out
	e.must("run.stop", map[string]any{"run": r.ID}, &out)
	if out.ID != r.ID || out.State != "stopped" || out.EndReason != "stopped by cy" || out.Ended == "" {
		t.Fatalf("run.stop = %+v", out)
	}
	if _, err := os.Stat(filepath.Join(dir, "stopped")); err != nil {
		t.Errorf("the stop command did not run: %v", err)
	}
	waitGone(t, pid)
}

func TestRunStopStoppedTwice(t *testing.T) {
	dir, toml := harness(t)
	e := startEnvWith(t, func(context.Context, string) string { return "" }, toml)
	var r run.Out
	e.must("run.start", map[string]any{"pursuit": "try-a-quiet-mode", "change": "first-step"}, &r)
	pid, err := strconv.Atoi(strings.TrimSpace(waitFile(t, filepath.Join(dir, "pid"))))
	if err != nil {
		t.Fatal(err)
	}
	e.badRequest("run.stop", map[string]any{"run": r.ID}, "by")
	var out run.Out
	e.must("run.stop", map[string]any{"run": r.ID, "by": "Claude Code session, on behalf of bo"}, &out)
	if out.State != "stopped" || out.EndReason != "stopped by Claude Code session, on behalf of bo" {
		t.Fatalf("run.stop with by = %+v", out)
	}
	waitGone(t, pid)
	e.badRequest("run.stop", map[string]any{"run": r.ID, "by": "bo"}, "was stopped by", "cannot be stopped")
	e.badRequest("run.stop", map[string]any{"run": 999, "by": "bo"}, "999")
}

func TestRunStateRefusesStopped(t *testing.T) {
	e, r := runEnv(t)
	e.badRequest("run.state", map[string]any{"run": r.ID, "state": "stopped"}, "working", "blocked", "done", "error")
	var out run.Out
	e.must("run.show", map[string]any{"run": r.ID}, &struct{ Run *run.Out }{&out})
	if out.State != "working" || out.Ended != "" {
		t.Errorf("after a refused stopped: %+v", out)
	}
}

// TestRunStartWithoutSupervisor runs an engine built from Methods and
// StateOptions' shape, which holds no supervisor: run.start and run.stop
// reply internal, and nothing panics.
func TestRunStartWithoutSupervisor(t *testing.T) {
	e := startEnv(t, &fakeForge{}, func(genv []string, base state.Options) (engineMethods, state.Options, func()) {
		return Methods(genv, func(context.Context, string) string { return "ann" }), base, func() {}
	})
	for method, params := range map[string]map[string]any{
		"run.start": {"pursuit": "try-a-quiet-mode", "change": "first-step"},
		"run.stop":  {"run": 1, "by": "ann"},
	} {
		var ae *api.Error
		if err := e.call(method, params, nil); !errors.As(err, &ae) || ae.Code != api.CodeInternal || !strings.Contains(ae.Message, "no run supervisor") {
			t.Errorf("%s: err = %v, want internal saying there is no run supervisor", method, err)
		}
	}
}

// driveToml is a harness binding whose start command ends at once and whose
// result command gives no result, so a run the loop starts ends by itself, in
// error and without a PR, and no process outlives the test.
const driveToml = "[run]\nstart = \"exit 0\"\nresult = \"exit 1\"\n"

// row reads one row of the repo's store into dest, through a read-only handle
// on its file, which the running engine allows (WAL).
func (e *env) row(query string, dest ...any) {
	e.t.Helper()
	dir, err := repos.StoreDir(e.repo, e.env)
	if err != nil {
		e.t.Fatal(err)
	}
	db, err := store.OpenReadOnly(context.Background(), filepath.Join(dir, "physa.db"))
	if err != nil {
		e.t.Fatal(err)
	}
	defer db.Close()
	if err := db.QueryRow(query).Scan(dest...); err != nil {
		e.t.Fatalf("%s: %v", query, err)
	}
}

// wantNotDriven checks the store holds no driven pursuit, no tick of the loop
// and no pursuit.driven event: a refused pursuit.drive wrote nothing.
func (e *env) wantNotDriven() {
	e.t.Helper()
	var driven, ticks, events int
	e.row(`SELECT (SELECT count(*) FROM pursuits WHERE driven_at IS NOT NULL OR driven_by IS NOT NULL),
		(SELECT count(*) FROM timers WHERE kind = '`+drive.TickKind+`'),
		(SELECT count(*) FROM events WHERE kind = 'pursuit.driven')`, &driven, &ticks, &events)
	if driven != 0 || ticks != 0 || events != 0 {
		e.t.Errorf("driven pursuits %d, ticks %d, pursuit.driven events %d; want none of each", driven, ticks, events)
	}
}

func TestPursuitDriveRepliesDrivenThenAlready(t *testing.T) {
	e := startEnvWith(t, func(context.Context, string) string { return "cy" }, driveToml)
	var out client.DriveOut
	e.must("pursuit.drive", map[string]any{"pursuit": "try-a-quiet-mode", "person": "Claude Code session, on behalf of bo"}, &out)
	want := []client.DriveChangeOut{{Change: "first-step", State: "ready"}, {Change: "second-step", State: "held", Reason: "after first-step has not landed"}}
	if out.Pursuit != "try-a-quiet-mode" || !out.Driven || out.By != "Claude Code session, on behalf of bo" || !strings.HasSuffix(out.At, "Z") || out.Already ||
		!slices.Equal(out.Changes, want) {
		t.Fatalf("pursuit.drive = %+v", out)
	}
	var by, at string
	var ticks int
	e.row(`SELECT driven_by, driven_at, (SELECT count(*) FROM timers WHERE kind = '`+drive.TickKind+`' AND key = 'try-a-quiet-mode')
		FROM pursuits WHERE slug = 'try-a-quiet-mode'`, &by, &at, &ticks)
	if by != out.By || at != out.At || ticks != 1 {
		t.Errorf("stored driven_by %q, driven_at %q, ticks %d; want %q, %q, 1", by, at, ticks, out.By, out.At)
	}
	var again client.DriveOut
	e.must("pursuit.drive", map[string]any{"pursuit": "try-a-quiet-mode"}, &again)
	if !again.Already || !again.Driven || again.By != out.By || again.At != out.At || len(again.Changes) != 2 {
		t.Fatalf("pursuit.drive again = %+v, want already, still by %q", again, out.By)
	}
	var events int
	e.row(`SELECT count(*) FROM events WHERE kind = 'pursuit.driven'`, &events)
	if events != 1 {
		t.Errorf("pursuit.driven events = %d, want 1: driving twice writes once", events)
	}
}

func TestPursuitDriveShowCarriesWhoDrives(t *testing.T) {
	e := startEnvWith(t, func(context.Context, string) string { return "cy" }, driveToml)
	var p client.PursuitOut
	e.must("pursuit.show", map[string]any{"slug": "try-a-quiet-mode"}, &p)
	if p.DrivenBy != "" || p.DrivenAt != "" {
		t.Fatalf("before pursuit.drive: driven by %q at %q", p.DrivenBy, p.DrivenAt)
	}
	var out client.DriveOut
	e.must("pursuit.drive", map[string]any{"pursuit": "try-a-quiet-mode"}, &out)
	if out.By != "cy" {
		t.Fatalf("pursuit.drive with the person left out = %+v, want by cy, as the engine names them", out)
	}
	e.must("pursuit.show", map[string]any{"slug": "try-a-quiet-mode"}, &p)
	if p.DrivenBy != "cy" || p.DrivenAt != out.At {
		t.Errorf("pursuit.show: driven by %q at %q, want cy at %q", p.DrivenBy, p.DrivenAt, out.At)
	}
}

func TestPursuitDriveNoBinding(t *testing.T) {
	e := startEnvWith(t, func(context.Context, string) string { return "cy" }, "")
	in := map[string]any{"pursuit": "try-a-quiet-mode", "person": "ann"}
	e.badRequest("pursuit.drive", in, "no harness binding", ".physa/harness.toml")
	put(t, e.repo, ".physa/harness.toml", "[run]\nstart = 1\nresult = \"r\"\n")
	e.badRequest("pursuit.drive", in, ".physa/harness.toml", "has problems")
	e.wantNotDriven()
}

func TestPursuitDriveNoPlan(t *testing.T) {
	e := startEnvWith(t, func(context.Context, string) string { return "cy" }, driveToml)
	e.must("idea.add", map[string]any{"text": "A second idea", "slug": "second", "person": "ann"}, nil)
	e.must("pursuit.start", map[string]any{"slug": "second", "signal": goodSignal, "person": "ann"}, nil)
	e.badRequest("pursuit.drive", map[string]any{"pursuit": "second", "person": "ann"}, `"second"`, "has no plan", "physa pursuit plan set")
	e.wantNotDriven()
}

func TestPursuitDriveStoppedUnknownOrNobodyNamed(t *testing.T) {
	e := startEnvWith(t, func(context.Context, string) string { return "" }, driveToml)
	e.badRequest("pursuit.drive", map[string]any{"pursuit": "try-a-quiet-mode"}, "person is missing", "turn the loop on")
	e.badRequest("pursuit.drive", map[string]any{"pursuit": "nope", "person": "ann"}, `"nope"`)
	e.must("pursuit.stop", map[string]any{"slug": "try-a-quiet-mode", "person": "ann"}, nil)
	e.badRequest("pursuit.drive", map[string]any{"pursuit": "try-a-quiet-mode", "person": "ann"}, `"try-a-quiet-mode" is stopped`, "only an active pursuit is driven")
	e.wantNotDriven()
}

func TestPursuitAgainOnlyForAChangeWaiting(t *testing.T) {
	e := startEnvWith(t, func(context.Context, string) string { return "cy" }, driveToml)
	again := func(change string) map[string]any {
		return map[string]any{"pursuit": "try-a-quiet-mode", "change": change, "person": "ann"}
	}
	e.badRequest("pursuit.again", again("first-step"), "is not driven", "physa pursuit drive")
	e.must("pursuit.drive", map[string]any{"pursuit": "try-a-quiet-mode"}, nil)
	e.badRequest("pursuit.again", again("second-step"), `"try-a-quiet-mode/second-step" is not waiting on a person`)
	e.badRequest("pursuit.again", again("nope"), `"nope"`)
	// The loop's first look starts first-step; its start command ends at once
	// with no result, so the run ends in error without a PR and the change
	// waits on a person.
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var ended int
		e.row(`SELECT count(*) FROM runs WHERE ended_at IS NOT NULL`, &ended)
		if ended == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the loop's run of first-step did not end within 20s")
		}
	}
	var out client.DriveOut
	e.must("pursuit.again", again("first-step"), &out)
	if len(out.Changes) != 2 || out.Changes[0].Change != "first-step" || out.Changes[0].State == "held" {
		t.Fatalf("pursuit.again = %+v, want first-step no longer held", out)
	}
	var againRun int64
	e.row(`SELECT coalesce(again_run, 0) FROM changes WHERE name = 'first-step'`, &againRun)
	if againRun == 0 {
		t.Errorf("first-step's again_run = %d, want its run's number", againRun)
	}
	e.badRequest("pursuit.again", again("first-step"), "is not waiting on a person")
}

// TestPursuitDriveWithoutSupervisor runs an engine built from Methods, which
// holds no supervisor and registers no loop: pursuit.drive replies internal,
// as run.start does, and writes nothing.
func TestPursuitDriveWithoutSupervisor(t *testing.T) {
	e := startEnv(t, &fakeForge{}, func(genv []string, base state.Options) (engineMethods, state.Options, func()) {
		return Methods(genv, func(context.Context, string) string { return "ann" }), base, func() {}
	})
	var ae *api.Error
	if err := e.call("pursuit.drive", map[string]any{"pursuit": "try-a-quiet-mode", "person": "ann"}, nil); !errors.As(err, &ae) ||
		ae.Code != api.CodeInternal || !strings.Contains(ae.Message, "no run supervisor") {
		t.Errorf("pursuit.drive: err = %v, want internal saying there is no run supervisor", err)
	}
}

// TestPursuitDriveAndAgainSchemasDescribeTheirFields describes both methods
// and finds a description on every field of their input and output.
func TestPursuitDriveAndAgainSchemasDescribeTheirFields(t *testing.T) {
	e := newEnv(t)
	for _, m := range []string{"pursuit.drive", "pursuit.again"} {
		var d api.Description
		if err := e.c.Call(context.Background(), "api.describe", api.DescribeInput{Name: m}, &d); err != nil {
			t.Fatalf("describe %s: %v", m, err)
		}
		if d.Name != m || len(d.Notes) == 0 || !strings.Contains(strings.Join(d.Notes, " "), "nothing is merged") {
			t.Errorf("describe %s = %+v, want notes saying nothing is merged", m, d)
		}
		for name, p := range d.Input.Properties {
			if p.Description == "" {
				t.Errorf("%s: input field %s has no description", m, name)
			}
		}
		for name, p := range d.Output.Properties {
			if p.Description == "" {
				t.Errorf("%s: output field %s has no description", m, name)
			}
		}
		for _, f := range []string{"repo", "pursuit", "person"} {
			if d.Input.Properties[f] == nil {
				t.Errorf("%s: input schema has no %s", m, f)
			}
		}
		if d.Output.Properties["changes"] == nil || d.Output.Properties["changes"].Items.Properties["state"] == nil {
			t.Errorf("%s: output schema has no changes with a state", m)
		}
	}
}

func TestRunStartCarriesTheStallTime(t *testing.T) {
	dir, toml := harness(t)
	e := startEnvWith(t, func(context.Context, string) string { return "cy" }, toml+"stall = \"45m\"\n")
	var r run.Out
	e.must("run.start", map[string]any{"pursuit": "try-a-quiet-mode", "change": "first-step"}, &r)
	pid, err := strconv.Atoi(strings.TrimSpace(waitFile(t, filepath.Join(dir, "pid"))))
	if err != nil {
		t.Fatal(err)
	}
	var intent, timer string
	e.row(`SELECT payload FROM intents WHERE kind = '`+staterun.StartKind+`'`, &intent)
	e.row(`SELECT payload FROM timers WHERE kind = '`+staterun.WatchKind+`'`, &timer)
	for what, body := range map[string]string{"start intent": intent, "watch timer": timer} {
		var p staterun.StartPayload
		if err := json.Unmarshal([]byte(body), &p); err != nil || p.Run != r.ID || p.Stall != 45*time.Minute {
			t.Errorf("%s payload = %s (%v), want run %d with a stall of 45m", what, body, err, r.ID)
		}
	}
	e.must("run.stop", map[string]any{"run": r.ID}, nil)
	waitGone(t, pid)
}
