//go:build linux || darwin

package runs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dphaener/physa/internal/state/needsyou"
	staterun "github.com/dphaener/physa/internal/state/run"
)

// absent checks the run's directory is gone.
func (e *env) absent(id int64) {
	e.t.Helper()
	if _, err := os.Stat(runDir(e.store, id)); !errors.Is(err, os.ErrNotExist) {
		e.t.Fatalf("the run directory of run %d is still there (%v)", id, err)
	}
}

// stop stops the run as ana, with stopLine as the binding's stop line.
func (e *env) stop(ctx context.Context, id int64, stopLine string) (staterun.Run, error) {
	return e.sup.Stop(ctx, e.st, StopIn{Run: id, By: "ana", Store: e.store, Root: e.root, StopCmd: stopLine})
}

// stopped checks a Stop's reply and the stored run: stopped by ana.
func (e *env) stopped(id int64, got staterun.Run, err error) {
	e.t.Helper()
	if err != nil {
		e.t.Fatalf("Stop: %v", err)
	}
	if r := e.run(id); r != got || r.State != staterun.StateStopped || r.EndReason != "stopped by ana" || r.Ended.IsZero() {
		e.t.Fatalf("after Stop the run is %+v (Stop replied %+v); want it stopped by ana", r, got)
	}
	e.t.Logf("run %d: state %s, %s", id, got.State, got.EndReason)
}

// Test 1: the start, result and stop lines each get {change} and {run}
// filled.
func TestLinesAreFilled(t *testing.T) {
	e := newEnv(t, false, nil)
	args := func(name string) string { return `echo "$1 $2" > "$D/` + name + `.args"` + "\n" }
	r := e.start("flag", args("start")+done+stay, args("result")+valid, args("stop"))
	e.ended(r.ID)
	e.released(e.sup, r.ID)
	want := "quiet/flag " + strconv.FormatInt(r.ID, 10)
	for _, name := range []string{"start", "result", "stop"} {
		if got := e.file(name + ".args"); got != want {
			t.Errorf("the %s line was given %q, want %q", name, got, want)
		}
	}
}

// Test 2: the start command gets PHYSA_RUN, PHYSA_CHANGE and PHYSA_SPEC,
// and the spec file is there with its five headings in order, each once as a
// whole line before the slice's own text.
func TestStartGetsTheEnvironmentAndTheSpecFile(t *testing.T) {
	e := newEnv(t, false, nil)
	r := e.start("flag", `cp "$PHYSA_SPEC" "$D/spec.copy"; echo "$PHYSA_RUN|$PHYSA_CHANGE|$PHYSA_SPEC" > "$D/env"`+"\n"+stay, "", "")
	path := filepath.Join(runDir(e.store, r.ID), "spec.md")
	if got, want := e.wrote("env"), fmt.Sprintf("%d|quiet/flag|%s", r.ID, path); got != want {
		t.Fatalf("the start command's variables = %q, want %q", got, want)
	}
	b, err := os.ReadFile(filepath.Join(e.dir, "spec.copy"))
	if err != nil {
		t.Fatal(err)
	}
	spec := string(b)
	slice, err := sliceText(bg, e.root, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	at := strings.Index(spec, slice)
	if at < 0 {
		t.Fatalf("the spec file lacks the slice:\n%s", spec)
	}
	head, last := strings.Split(spec[:at], "\n"), -1
	for _, h := range []string{"## What", "## Acceptance", "## Must not", "## Capability", "## Slice"} {
		i := lineIndex(t, head, h)
		if i <= last {
			t.Errorf("the heading %q is out of order", h)
		}
		last = i
	}
	for _, want := range []string{"# quiet/flag\n", "Add the flag.", "1. it is quiet\n2. it stays quiet\n", "- break the bell\n", "\nalpha\n"} {
		if !strings.Contains(spec[:at], want) {
			t.Errorf("the spec file lacks %q:\n%s", want, spec)
		}
	}
}

// Test 4: a harness that reports working, then done, with a valid result,
// ends the run: both states stored in order, then the result, and the run
// directory is gone.
func TestWorkingThenDoneEndsWithTheResult(t *testing.T) {
	e := newEnv(t, false, nil)
	r := e.start("flag", working+done+stay, valid, "")
	got := e.ended(r.ID)
	e.sees(r.ID, "run.created", "run.state working", "run.state done", "run.result")
	if got.Branch != "feat/flag" || got.Commit != sha || got.PR != "https://example.test/pr/1" || got.State != staterun.StateDone {
		t.Fatalf("the run ended as %+v, want the result stored and the state done", got)
	}
	e.released(e.sup, r.ID)
	e.absent(r.ID)
}

// Test 5: a report written in two writes, with a pause the test controls
// between them, is still read.
func TestReportSplitAcrossWrites(t *testing.T) {
	e := newEnv(t, false, nil)
	r := e.start("flag", working+`printf '\033]7501;state=blo'; read x < "$D/gate"; printf 'cked:app=fake\007'`+"\n"+stay, "", "")
	e.sees(r.ID, "run.state working")
	e.open()
	e.sees(r.ID, "run.state working", "run.state blocked")
}

// Test 6: done with an invalid result, then working: the run goes on, not
// ended and not an error.
func TestDoneWithInvalidResultThenWorkingGoesOn(t *testing.T) {
	e := newEnv(t, false, nil)
	r := e.start("flag", done+`read x < "$D/gate"`+"\n"+working+stay, `echo x >> "$D/asks"; echo no >&2; exit 1`, "")
	e.sees(r.ID, "run.state done")
	e.wrote("asks")
	e.open()
	e.sees(r.ID, "run.created", "run.state done", "run.state working")
	if got := e.run(r.ID); !got.Ended.IsZero() || got.State != staterun.StateWorking || got.EndReason != "" || got.Commit != "" {
		t.Fatalf("after an invalid result the run is %+v, want it working and not ended", got)
	}
}

// Test 7: a valid result at done, while the process keeps running, ends the
// run, runs the stop line and ends the process.
func TestValidResultAtDoneEndsTheRunningProcess(t *testing.T) {
	e := newEnv(t, false, nil)
	r := e.start("flag", pid+done+stay, valid, `echo ran > "$D/stop-ran"`)
	if got := e.ended(r.ID); got.Commit != sha {
		t.Fatalf("the run ended as %+v, want its result", got)
	}
	e.released(e.sup, r.ID)
	if e.file("stop-ran") != "ran" {
		t.Fatal("the stop line did not run")
	}
	e.gone("pid")
	e.absent(r.ID)
}

// Test 8: after the process has exited, a result with no pr, and one whose
// commit is no full sha, each end the run as error with the reason and the
// end of the result command's stderr.
func TestExitNoPROrShortCommitEndsAsError(t *testing.T) {
	for name, c := range map[string]struct{ result, reason string }{
		"NoPR":        {`{"branch":"feat/flag","commit":"` + sha + `"}`, "the pr is missing"},
		"ShortCommit": {`{"branch":"feat/flag","commit":"abc1234","pr":"https://example.test/pr/1"}`, `the commit "abc1234" is not a full sha: 40 or 64 lowercase hex digits`},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, false, nil)
			r := e.start("flag", working, `echo "it went wrong" >&2; printf '`+c.result+`'`, "")
			got := e.errorWith(r.ID, c.reason)
			if got.StderrTail != "it went wrong\n" || got.Commit != "" {
				t.Fatalf("the run ended as %+v, want the stderr tail and no result", got)
			}
			t.Logf("stderr tail: %q", got.StderrTail)
			e.released(e.sup, r.ID)
			e.absent(r.ID)
		})
	}
}

// Test 9: the result command never runs twice at once: with two done
// reports it runs twice, the second only after the first has returned.
func TestResultNeverRunsTwiceAtOnce(t *testing.T) {
	e := newEnv(t, false, nil)
	result := `mkdir "$D/lock" || echo overlap >> "$D/overlap"` + "\n" + `echo x >> "$D/asks"; read x < "$D/gate"; rmdir "$D/lock"; exit 1`
	e.start("flag", done+done+stay, result, "")
	e.wrote("asks")
	e.open()
	e.eventually("the result command runs a second time", func() bool { return e.file("asks") == "x\nx" })
	e.open()
	e.eventually("the second result command returns", func() bool {
		_, err := os.Stat(filepath.Join(e.dir, "lock"))
		return errors.Is(err, os.ErrNotExist)
	})
	if e.file("overlap") != "" || e.file("asks") != "x\nx" {
		t.Fatalf("the result command overlapped (%q) or ran %q, want twice in turn", e.file("overlap"), e.file("asks"))
	}
}

// Test 12, first part: a stop of a held run ends it as stopped by who asked,
// runs the stop line it was started with, not the one given, and ends the
// process.
func TestStopOfAHeldRun(t *testing.T) {
	e := newEnv(t, false, nil)
	r := e.start("flag", pid+working+stay, "", `echo ran > "$D/stop-ran"`)
	e.sees(r.ID, "run.state working")
	got, err := e.stop(bg, r.ID, `echo ran > "$D/given-ran"`)
	e.stopped(r.ID, got, err)
	e.sees(r.ID, "run.stopped")
	if e.file("stop-ran") != "ran" || e.file("given-ran") != "" {
		t.Fatal("the stop line the run was started with did not run, or the given one did")
	}
	e.gone("pid")
	e.released(e.sup, r.ID)
	e.absent(r.ID)
}

// Test 12, second part: with no stop line, a stop only ends the process.
func TestStopWithNoStopLine(t *testing.T) {
	e := newEnv(t, false, nil)
	r := e.start("flag", pid+working+stay, "", "")
	e.sees(r.ID, "run.state working")
	got, err := e.stop(bg, r.ID, "")
	e.stopped(r.ID, got, err)
	e.gone("pid")
}

// Test 12, third part: a stop of a run with no process runs the stop line
// given, filled, and ends the run as stopped.
func TestStopOfARunWithNoProcess(t *testing.T) {
	e := newEnv(t, false, nil)
	r, err := staterun.Create(bg, e.st, staterun.CreateIn{Pursuit: "quiet", Change: "flag", Level: 1})
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.stop(bg, r.ID, e.line("stop", `echo "$1 $2 $PHYSA_RUN" > "$D/stop-ran"`))
	e.stopped(r.ID, got, err)
	if want := fmt.Sprintf("quiet/flag %d %d", r.ID, r.ID); e.file("stop-ran") != want {
		t.Fatalf("the stop line was given %q, want %q", e.file("stop-ran"), want)
	}
}

// Test 12, last part: a stop of a run that has ended is refused, naming how
// it ended, and runs nothing; so is a stop that names nobody.
func TestStopOfAnEndedRunIsRefused(t *testing.T) {
	e := newEnv(t, false, nil)
	r, err := staterun.Create(bg, e.st, staterun.CreateIn{Pursuit: "quiet", Change: "flag", Level: 1})
	if err != nil {
		t.Fatal(err)
	}
	line := e.line("stop", `echo ran > "$D/stop-ran"`)
	if _, err := e.sup.Stop(bg, e.st, StopIn{Run: r.ID, By: " ", Store: e.store, Root: e.root, StopCmd: line}); !errors.Is(err, staterun.ErrMissing) {
		t.Fatalf("a stop naming nobody: %v, want it refused", err)
	}
	if _, err := needsyou.SetState(bg, e.st, staterun.StateIn{Run: r.ID, State: staterun.StateError, Reason: "it crashed"}); err != nil {
		t.Fatal(err)
	}
	_, err = e.stop(bg, r.ID, line)
	if !errors.Is(err, staterun.ErrEnded) || !strings.Contains(err.Error(), "has ended in error: it crashed") {
		t.Fatalf("a stop of an ended run: %v, want it refused naming how it ended", err)
	}
	t.Logf("refused: %v", err)
	if e.file("stop-ran") != "" {
		t.Fatal("a refused stop ran the stop line")
	}
	e.errorWith(r.ID, "it crashed")
}

// Test 13: Close ends the held processes, returns only when the supervisor's
// goroutines have finished, and writes nothing to the store.
func TestCloseEndsHeldProcesses(t *testing.T) {
	e := newEnv(t, false, nil)
	r := e.start("flag", pid+working+stay, "", `echo ran > "$D/stop-ran"`)
	e.sees(r.ID, "run.state working")
	h := e.sup.runs[e.key(r.ID)]
	e.sup.Close()
	select {
	case <-h.done:
	default:
		t.Fatal("Close returned before the run's loop had")
	}
	e.gone("pid")
	if got := e.run(r.ID); !got.Ended.IsZero() || e.file("stop-ran") != "" {
		t.Fatalf("Close wrote to the run or ran its stop line: %+v", got)
	}
	if _, err := os.Stat(filepath.Join(runDir(e.store, r.ID), markName)); err != nil {
		t.Fatalf("Close removed the run's mark: %v", err)
	}
}

// Test 14: a result command that never returns, asked after the process has
// exited, is cut at its deadline: the run ends as error, and the command's
// own child is gone.
func TestResultTimeoutEndsAsError(t *testing.T) {
	// The deadline may pass before the command has started its child: try
	// with a longer one until an attempt got that far, so the test never
	// depends on how fast a shell starts.
	for timeout := 20 * time.Millisecond; ; timeout *= 2 {
		e := newEnv(t, false, func(o *Options) { o.ResultTimeout = timeout })
		r := e.start("flag", working, `sleep 600 & echo $! > "$D/child"; wait`, "")
		e.errorWith(r.ID, "the result command timed out")
		e.released(e.sup, r.ID)
		if e.file("child") != "" {
			e.gone("child")
			return
		}
		if timeout > deadline {
			t.Fatal("the result command never got as far as its child")
		}
	}
}

// Test 15: a stop while a result command is in flight cuts the command and
// ends the run as stopped, never as error.
func TestStopDuringAResultNeverEndsAsError(t *testing.T) {
	e := newEnv(t, false, nil)
	r := e.start("flag", pid+done+stay, `echo $$ > "$D/result-pid"; read x < "$D/gate"`, "")
	e.wrote("result-pid")
	got, err := e.stop(bg, r.ID, "")
	e.stopped(r.ID, got, err)
	e.gone("result-pid")
	e.gone("pid")
	e.sees(r.ID, "run.state done", "run.stopped")
}

// Test 16: a stop whose context is cancelled just after it has begun still
// ends the process and records the run as stopped.
func TestStopFinishesAfterItsContextIsCancelled(t *testing.T) {
	e := newEnv(t, false, nil)
	r := e.start("flag", pid+working+stay, "", `echo x > "$D/stopping"; read x < "$D/gate"`)
	e.sees(r.ID, "run.state working")
	ctx, cancel := context.WithCancel(bg)
	defer cancel()
	type reply struct {
		run staterun.Run
		err error
	}
	out := make(chan reply, 1)
	go func() {
		run, err := e.stop(ctx, r.ID, "")
		out <- reply{run, err}
	}()
	e.wrote("stopping")
	cancel()
	e.open()
	got := <-out
	e.stopped(r.ID, got.run, got.err)
	e.gone("pid")
}

// Test 17: a harness that exits leaving a child of its own holding the
// terminal still ends: the result is asked for and the run ends, and the
// child is ended with the rest of the process group.
func TestExitLeavingAChildOnTheTerminalStillEnds(t *testing.T) {
	e := newEnv(t, false, nil)
	r := e.start("flag", `(trap '' HUP TERM; exec sleep 600) & echo $! > "$D/child"`+"\n"+working, valid, "")
	if got := e.ended(r.ID); got.Commit != sha {
		t.Fatalf("the run ended as %+v, want its result", got)
	}
	e.released(e.sup, r.ID)
	e.gone("child")
}

// Test 22: a harness that reports working and done and exits at once, with
// a valid result: both states are stored before the result, and the result
// once.
func TestWorkingDoneAndExitAtOnce(t *testing.T) {
	e := newEnv(t, false, nil)
	r := e.start("flag", working+done, valid, "")
	e.ended(r.ID)
	e.released(e.sup, r.ID)
	want := []string{"run.created", "run.state working", "run.state done", "run.result"}
	if got := e.events(r.ID); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("the run's events = %v, want %v", got, want)
	}
	e.absent(r.ID)
}

// Test 23: a final write that fails because the state is closed is lost: the
// supervisor writes nothing more and leaves the run directory and its mark
// for the next engine's watch timer.
func TestFinalWriteLostToAClosedStateLeavesTheRunDirectory(t *testing.T) {
	e := newEnv(t, false, nil)
	r := e.start("flag", `echo up > "$D/up"; read x < "$D/gate"`, `echo "no result" >&2; exit 1`, "")
	e.wrote("up")
	if err := e.st.Close(bg); err != nil {
		t.Fatal(err)
	}
	e.open()
	e.released(e.sup, r.ID)
	if _, err := os.Stat(filepath.Join(runDir(e.store, r.ID), markName)); err != nil {
		t.Fatalf("the run's mark is gone: %v", err)
	}
	var ended, state string
	if err := e.db.QueryRow(`SELECT coalesce(ended_at, ''), state FROM runs WHERE id = ?`, r.ID).Scan(&ended, &state); err != nil {
		t.Fatal(err)
	}
	if ended != "" || state != staterun.StateWorking {
		t.Fatalf("the run was written after the state closed: state %q, ended %q", state, ended)
	}
	t.Logf("run %d: state %s, not ended; its mark is kept", r.ID, state)
}
