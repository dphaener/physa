//go:build linux || darwin

package runcli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/dphaener/physa/client/run"
	"github.com/dphaener/physa/internal/forge"
	"github.com/dphaener/physa/internal/ideacli"
	"github.com/dphaener/physa/internal/mapfolder"
	"github.com/dphaener/physa/internal/proc"
	"github.com/dphaener/physa/internal/repos"
)

// put writes text to the file rel under root, making its directories. The
// file is executable, so a harness script can be run as written.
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

// putMap writes into root the smallest map the map check accepts, with one
// capability, alpha, so a run's spec file can carry its slice. It is the map
// of internal/mapslice's tests, as internal/engine/runs's tests copy it.
func putMap(t *testing.T, root string) {
	t.Helper()
	put(t, root, ".physa/README.md", "# Map\n\nRead the product first.\n")
	put(t, root, ".physa/glossary.md", "# Glossary\n\n**Map**: The product's knowledge.\n")
	putFolder(t, root, ".physa/product", "---\npromise: Teams ship.\n---\n\n# Mini\n\n## Rules\n\n### Never log emails\n`no-emails` · #1\nNever log customer emails.\nBecause: customers trust us.\n")
	putFolder(t, root, ".physa/capabilities/alpha", "---\npromise: Alpha works.\nstewards: [dana]\n---\n\n# Alpha\n\n## Rules\n\n### Keep it short\n`alpha-short` · #2 1a2b3c4\nKeep it short.\nBecause: it reads fast.\n")
}

// The 7501 reports the harness scripts print, as an agent's program writes
// them, ended by BEL.
const (
	working = `printf '\033]7501;state=working:app=fake\007'` + "\n"
	blocked = `printf '\033]7501;state=blocked:app=fake\007'` + "\n"
	done    = `printf '\033]7501;state=done:app=fake\007'` + "\n"
	// wait keeps a harness running until its process is ended.
	wait = "while :; do sleep 1; done\n"
)

// harness is one test's harness: a directory holding its scripts and what
// they write.
type harness struct {
	t   *testing.T
	dir string
}

// newHarness makes the directory of the test's harness scripts.
func (te *tenv) newHarness() *harness {
	te.t.Helper()
	dir := filepath.Join(te.tmp, "h")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		te.t.Fatal(err)
	}
	return &harness{t: te.t, dir: dir}
}

// script writes the shell script name with body, after a line that records
// the script's pid in pid.<run>, and returns the line that runs it.
func (h *harness) script(name, body string) string {
	h.t.Helper()
	put(h.t, h.dir, name, "#!/bin/sh\necho $$ > "+h.dir+"/pid.$PHYSA_RUN\n"+body)
	return "exec " + filepath.Join(h.dir, name)
}

// path is the file name in the harness's directory.
func (h *harness) path(name string) string { return filepath.Join(h.dir, name) }

// pid waits for the start script of the run to record its pid.
func (h *harness) pid(id int64) int {
	h.t.Helper()
	pid, err := strconv.Atoi(strings.TrimSpace(waitFile(h.t, h.path(fmt.Sprintf("pid.%d", id)))))
	if err != nil {
		h.t.Fatal(err)
	}
	return pid
}

// validResult is a result command printing a valid result for shaA.
func validResult(pr string) string {
	return `printf '{"branch":"quiet-flag","commit":"` + shaA + `","pr":"` + pr + `"}'`
}

// bind writes the repo's harness binding with the start, result and stop
// lines; an empty stop line is left out.
func (te *tenv) bind(start, result, stop string) {
	te.t.Helper()
	toml := fmt.Sprintf("[run]\nstart = %q\nresult = %q\n", start, result)
	if stop != "" {
		toml += fmt.Sprintf("stop = %q\n", stop)
	}
	put(te.t, te.repo, ".physa/harness.toml", toml)
}

// start runs physa run start on the seeded change with --json and returns
// the run it started.
func (te *tenv) start() run.Out {
	te.t.Helper()
	var out run.Out
	decode(te.t, te.ok("run", "start", pursuitSlug, changeName, "--json"), &out)
	if out.ID == 0 || out.State != "working" || out.Ended != "" || out.Level != 1 {
		te.t.Fatalf("run start = %+v", out)
	}
	return out
}

// shown is the run as physa run show --json gives it.
func (te *tenv) shown(id int64) run.Out {
	te.t.Helper()
	var out run.ShowOut
	decode(te.t, te.ok("run", "show", strconv.FormatInt(id, 10), "--json"), &out)
	return out.Run
}

// states lists, oldest first, the states of the run.state events stored for
// the run.
func (te *tenv) states(id int64) []string {
	te.t.Helper()
	rows, err := te.db().Query(`SELECT data FROM events WHERE kind = 'run.state' AND subject_id = ? ORDER BY id`, id)
	if err != nil {
		te.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			te.t.Fatal(err)
		}
		var d struct{ State string }
		if err := json.Unmarshal([]byte(data), &d); err != nil {
			te.t.Fatal(err)
		}
		out = append(out, d.State)
	}
	if err := rows.Err(); err != nil {
		te.t.Fatal(err)
	}
	return out
}

// events counts the events of kind stored for the run.
func (te *tenv) events(kind string, id int64) int {
	te.t.Helper()
	return te.count(`SELECT count(*) FROM events WHERE kind = ? AND subject_id = ?`, kind, id)
}

// waitStates polls the store, with a deadline, until the run's run.state
// events hold want in that order, other states allowed between them.
func (te *tenv) waitStates(id int64, want ...string) {
	te.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		got := te.states(id)
		rest := want
		for _, s := range got {
			if len(rest) > 0 && s == rest[0] {
				rest = rest[1:]
			}
		}
		if len(rest) == 0 {
			return
		}
		if time.Now().After(deadline) {
			te.t.Fatalf("run %d's states are %q; want %q in order within 10s", id, got, want)
		}
	}
}

// waitEnded polls the store, with a deadline, until the run has ended.
func (te *tenv) waitEnded(id int64) {
	te.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, ended := te.runState(id); ended != "" {
			return
		}
		if time.Now().After(deadline) {
			te.t.Fatalf("run %d did not end within 10s", id)
		}
	}
}

// waitFile polls, with a deadline, until the file exists and holds
// something, and returns what it holds.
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

// stopped wants the run ended as stopped by who, as physa run show gives it.
func (te *tenv) stopped(id int64, who string) {
	te.t.Helper()
	o := te.shown(id)
	if o.State != "stopped" || o.Ended == "" || o.EndReason != "stopped by "+who {
		te.t.Errorf("run %d after stop = %+v; want stopped, ended, by %s", id, o, who)
	}
}

// TestStartA2WorkingThenDone is acceptance item 2: a harness that reports
// working then done, with a result command printing a valid result, ends its
// run with both states stored in order and the result recorded.
func TestStartA2WorkingThenDone(t *testing.T) {
	te := newTest(t)
	h := te.newHarness()
	te.bind(h.script("start.sh", working+done+wait), validResult("https://example.com/pull/7"), "")
	code, out, errs := te.run("run", "start", pursuitSlug, changeName)
	if code != 0 || errs != "" {
		t.Fatalf("run start: code %d, stderr %q", code, errs)
	}
	if want := fmt.Sprintf("Started run 1 on %s/%s.\n", pursuitSlug, changeName); out != want {
		t.Errorf("run start printed %q, want %q", out, want)
	}
	te.waitEnded(1)
	if got := te.states(1); !slices.Equal(got, []string{"working", "done"}) {
		t.Errorf("run.state events = %q, want working then done", got)
	}
	o := te.shown(1)
	if o.Branch != "quiet-flag" || o.Commit != shaA || o.PR != "https://example.com/pull/7" || o.Ended == "" {
		t.Errorf("run after its result = %+v", o)
	}
	if n := te.events("run.result", 1); n != 1 {
		t.Errorf("%d run.result events, want 1", n)
	}
	waitGone(t, h.pid(1))
}

// TestStartA3SpecAndEnvironment is acceptance item 3: the start command gets
// PHYSA_RUN, PHYSA_CHANGE and PHYSA_SPEC, the spec file holds the change and
// its slice, and the agent session the engine was started from does not
// reach it.
func TestStartA3SpecAndEnvironment(t *testing.T) {
	te := newTest(t)
	te.must("plan.set", map[string]any{"pursuit": pursuitSlug, "person": "ann", "reason": "a must not", "plan": json.RawMessage(
		`{"changes":[{"name":"quiet-flag","capability":"alpha","what":"Add a quiet flag.",` +
			`"acceptance":["failure case: a bad flag exits 2","quiet prints nothing"],"must_not":["print colour"],"after":[]}]}`)}, nil)
	h := te.newHarness()
	d := h.dir
	te.bind(h.script("start.sh", `echo "$PHYSA_RUN" > `+d+"/run\n"+
		`echo "$PHYSA_CHANGE" > `+d+"/change\n"+
		`echo "$PHYSA_SPEC" > `+d+"/specpath\n"+
		`cp "$PHYSA_SPEC" `+d+"/spec.copy\n"+
		"env > "+d+"/env\n"+
		"touch "+d+"/ready\n"+wait), "exit 1", "")
	r := te.start()
	pid := h.pid(r.ID)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(h.path("ready")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the start script did not finish writing within 10s")
		}
	}
	read := func(name string) string {
		b, err := os.ReadFile(h.path(name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if got := strings.TrimSpace(read("run")); got != strconv.FormatInt(r.ID, 10) {
		t.Errorf("PHYSA_RUN = %q, want %d", got, r.ID)
	}
	if got := strings.TrimSpace(read("change")); got != pursuitSlug+"/"+changeName {
		t.Errorf("PHYSA_CHANGE = %q", got)
	}
	store, err := repos.StoreDir(te.repo, te.genv)
	if err != nil {
		t.Fatal(err)
	}
	spec := strings.TrimSpace(read("specpath"))
	if want := filepath.Join(store, "runs", strconv.FormatInt(r.ID, 10)) + string(filepath.Separator); !filepath.IsAbs(spec) || !strings.HasPrefix(spec, want) {
		t.Errorf("PHYSA_SPEC = %q, want an absolute path under %s", spec, want)
	}
	wantIn(t, read("spec.copy"), "# "+pursuitSlug+"/"+changeName, "## What\n\nAdd a quiet flag.",
		"## Acceptance\n\n1. failure case: a bad flag exits 2\n2. quiet prints nothing\n",
		"## Must not\n\n- print colour\n", "## Capability\n\nalpha\n", "## Slice\n", "Keep it short.")
	for _, line := range strings.Split(read("env"), "\n") {
		if strings.HasPrefix(line, "CLAUDECODE=") || strings.HasPrefix(line, "CLAUDE_CODE_SESSION_ID=") {
			t.Errorf("the start command's environment holds %q", line)
		}
	}
	te.ok("run", "stop", strconv.FormatInt(r.ID, 10))
	waitGone(t, pid)
}

// TestStartA4InvalidResultWorksOn is acceptance item 4: a harness that
// reports done while its result command gives no result, then works on,
// keeps a running, unended run that is not in error.
func TestStartA4InvalidResultWorksOn(t *testing.T) {
	te := newTest(t)
	h := te.newHarness()
	te.bind(h.script("start.sh", done+"while [ ! -e "+h.path("asked")+" ]; do sleep 0.05; done\n"+working+wait),
		"touch "+h.path("asked")+"; exit 1", "")
	r := te.start()
	pid := h.pid(r.ID)
	te.waitStates(r.ID, "done", "working")
	o := te.shown(r.ID)
	if o.Ended != "" || o.State != "working" || o.EndReason != "" {
		t.Errorf("run after an invalid result = %+v; want unended, working, no end reason", o)
	}
	if n := te.events("run.result", r.ID); n != 0 {
		t.Errorf("%d run.result events, want 0", n)
	}
	te.ok("run", "stop", strconv.FormatInt(r.ID, 10))
	waitGone(t, pid)
}

// TestStartA5ResultAtDone is acceptance item 5: a harness that reports done
// and keeps running, with a valid result, has its run ended with that
// result, its stop command run and its process ended.
func TestStartA5ResultAtDone(t *testing.T) {
	te := newTest(t)
	h := te.newHarness()
	te.bind(h.script("start.sh", done+wait), validResult("https://example.com/pull/5"), "echo stopped > "+h.path("stopped"))
	r := te.start()
	pid := h.pid(r.ID)
	te.waitEnded(r.ID)
	if o := te.shown(r.ID); o.Commit != shaA || o.PR != "https://example.com/pull/5" || o.State == "error" || o.State == "stopped" {
		t.Errorf("run after a result at done = %+v", o)
	}
	waitFile(t, h.path("stopped"))
	waitGone(t, pid)
}

// TestStopA6Stopped is acceptance item 6: physa run stop ends a waiting
// harness's run as stopped, naming the person or the agent's session on
// their behalf; a later result is refused, and a harness cannot report
// stopped.
func TestStopA6Stopped(t *testing.T) {
	te := newTest(t)
	h := te.newHarness()
	te.bind(h.script("start.sh", working+blocked+wait), "exit 1", "")
	r := te.start()
	pid := h.pid(r.ID)
	te.waitStates(r.ID, "blocked")
	id := strconv.FormatInt(r.ID, 10)
	if out := te.ok("run", "stop", id); out != "Stopped run "+id+": stopped by cy.\n" {
		t.Errorf("run stop printed %q", out)
	}
	te.stopped(r.ID, "cy")
	waitGone(t, pid)
	before := te.snapshot()
	if err := te.call("run.result", map[string]any{"run": r.ID, "branch": "b", "commit": shaA, "pr": "https://example.com/pull/1"}, nil); !ideacli.BadRequest(err) ||
		!strings.Contains(err.Error(), "was stopped by cy") {
		t.Errorf("run.result after stop: %v; want a refusal saying it was stopped", err)
	}
	if after := te.snapshot(); after != before {
		t.Errorf("a refused result changed the store:\nbefore\n%s\nafter\n%s", before, after)
	}

	// Inside an agent's session start and stop are not refused, and the stop
	// names the session on the person's behalf.
	te.setenv("CLAUDECODE", "1")
	te.setenv("CLAUDE_CODE_SESSION_ID", "a-session")
	r2 := te.start()
	pid2 := h.pid(r2.ID)
	var out run.Out
	decode(t, te.ok("run", "stop", strconv.FormatInt(r2.ID, 10), "--json"), &out)
	if out.ID != r2.ID || out.State != "stopped" || out.EndReason != "stopped by Claude Code session, on behalf of cy" {
		t.Errorf("run stop --json in an agent's session = %+v", out)
	}
	te.stopped(r2.ID, "Claude Code session, on behalf of cy")
	waitGone(t, pid2)

	fresh := te.newRun()
	errs := te.unchanged("run", "state", "stopped", "--run", strconv.FormatInt(fresh, 10))
	wantIn(t, errs, `the state "stopped" is not working, blocked, done or error`)
}

// TestStartA7NoPRShortCommit is acceptance item 7: after the harness exits,
// a result with no pr, or with a commit that is not a full sha, ends the run
// as error with the reason and the result command's stderr.
func TestStartA7NoPRShortCommit(t *testing.T) {
	te := newTest(t)
	h := te.newHarness()
	start := h.script("start.sh", working)
	for _, c := range []struct {
		name, result, reason, stderr string
	}{
		{"no pr", `echo "no pr yet" >&2; printf '{"branch":"quiet-flag","commit":"` + shaA + `"}'`, "the pr is missing", "no pr yet"},
		{"short commit", `echo "short sha given" >&2; printf '{"branch":"quiet-flag","commit":"0123abc","pr":"https://example.com/pull/1"}'`,
			`the commit "0123abc" is not a full sha`, "short sha given"},
	} {
		te.bind(start, c.result, "")
		r := te.start()
		te.waitEnded(r.ID)
		o := te.shown(r.ID)
		if o.State != "error" || !strings.Contains(o.EndReason, c.reason) || o.Commit != "" {
			t.Errorf("%s: run = %+v; want error with %q and no result", c.name, o, c.reason)
		}
		if !strings.Contains(o.StderrTail, c.stderr) {
			t.Errorf("%s: stderr tail %q lacks %q", c.name, o.StderrTail, c.stderr)
		}
		if n := te.events("run.result", r.ID); n != 0 {
			t.Errorf("%s: %d run.result events, want 0", c.name, n)
		}
	}
}

// TestStartNoBinding starts a run in a repo with no harness binding: the
// command exits non-zero naming the file, and no run is created.
func TestStartNoBinding(t *testing.T) {
	te := newTest(t)
	errs := te.unchanged("run", "start", pursuitSlug, changeName)
	wantIn(t, errs, "physa run start: ", "no harness binding", ".physa/harness.toml")
	if n := te.count("SELECT count(*) FROM runs"); n != 0 {
		t.Errorf("%d runs, want 0", n)
	}
}

// TestStopWithNoStopLine stops a run whose binding has no stop command: the
// process is ended and the run stopped.
func TestStopWithNoStopLine(t *testing.T) {
	te := newTest(t)
	h := te.newHarness()
	te.bind(h.script("start.sh", working+wait), "exit 1", "")
	r := te.start()
	pid := h.pid(r.ID)
	te.ok("run", "stop", strconv.FormatInt(r.ID, 10))
	te.stopped(r.ID, "cy")
	waitGone(t, pid)
}

// TestStopEnded stops runs that have already ended: at a pull request, and
// stopped. Each exits non-zero naming how it ended and changes nothing.
func TestStopEnded(t *testing.T) {
	te := newTest(t)
	id := te.newRun()
	te.result(id, shaA)
	errs := te.unchanged("run", "stop", strconv.FormatInt(id, 10))
	wantIn(t, errs, fmt.Sprintf("physa run stop: the run %d has ended at its pull request", id))
	other := te.newRun()
	te.ok("run", "stop", strconv.FormatInt(other, 10))
	te.stopped(other, "cy")
	errs = te.unchanged("run", "stop", strconv.FormatInt(other, 10))
	wantIn(t, errs, fmt.Sprintf("the run %d was stopped by cy", other))
	errs = te.unchanged("run", "stop", "99")
	wantIn(t, errs, "99")
}

// TestStopNoPersonNotEnded stops a run with no person to name: it exits 2 and
// the run has not ended.
func TestStopNoPersonNotEnded(t *testing.T) {
	te := newTest(t)
	id := te.newRun()
	te.e.Person = func(string, forge.Forge, io.Writer) string { return "" }
	te.unchanged("run", "stop", strconv.FormatInt(id, 10))
	if _, ended := te.runState(id); ended != "" {
		t.Errorf("run %d ended with no person named", id)
	}
}

// TestStartStopUsage gives start and stop missing, surplus and bad
// arguments, with no engine: each prints the help, exits 2 and starts no
// engine.
func TestStartStopUsage(t *testing.T) {
	tmp, err := os.MkdirTemp("", "px")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(tmp) })
	te := &tenv{t: t, tmp: tmp, genv: append(os.Environ(), "XDG_CONFIG_HOME="+filepath.Join(tmp, "git"))}
	repo := te.gitRepo(filepath.Join(tmp, "repo"))
	settings := filepath.Join(tmp, "config")
	e := &ideacli.Env{Proc: proc.State{Dir: repo, Wd: repo, Env: []string{"XDG_CONFIG_HOME=" + settings}}, Start: noStart(t), IsInteractive: func() bool { return false },
		Person: func(string, forge.Forge, io.Writer) string { return "cy" }}
	for _, args := range [][]string{
		{"run", "start"}, {"run", "start", pursuitSlug}, {"run", "start", pursuitSlug, changeName, "extra"}, {"run", "start", "", changeName},
		{"run", "stop"}, {"run", "stop", "1", "2"}, {"run", "stop", ""}, {"run", "stop", "abc"}, {"run", "stop", "0"}, {"run", "stop", "1.5"},
		{"run", "stop", "1", "--run", "1"},
	} {
		code, out, errs := execute(e, args...)
		if code != 2 || out != "" || !strings.Contains(errs, "usage: physa run") {
			t.Errorf("%q: code %d, stdout %q, stderr %q; want 2 and the help", args, code, out, errs)
		}
	}
	code, _, errs := execute(e, "run", "stop", "abc")
	if code != 2 || !strings.HasPrefix(errs, `physa run stop: "abc" is not a run: a run is a whole number of at least 1`) {
		t.Errorf("run stop abc: code %d, stderr %q", code, errs)
	}
	if _, err := os.Stat(settings); !os.IsNotExist(err) {
		t.Errorf("the settings directory was made: %v", err)
	}
}
