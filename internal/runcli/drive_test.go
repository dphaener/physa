//go:build linux || darwin

package runcli

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dphaener/physa/client"
	"github.com/dphaener/physa/internal/forge"
	"github.com/dphaener/physa/internal/state/drive"
	"github.com/dphaener/physa/internal/state/drive/decide"
)

// The tests in this file prove the loop through a real engine: the test's
// engine with its run supervisor, a fake harness whose scripts report
// through OSC 7501, and the fake forge te.ff, which answers PR states the
// test sets. Each starts an engine, so none is parallel; each ends its engine
// and waits for every harness process it started to be gone.

// prOf is the PR the fake harness's result gives for the change: one URL per
// change.
func prOf(change string) string { return "https://example.com/pull/" + change }

// slots writes the machine's slots file, holding 4, into the engine's
// settings directory, so no test rides on the host's cores.
func (te *tenv) slots() {
	te.t.Helper()
	if err := os.WriteFile(filepath.Join(te.dir, "slots"), []byte("4\n"), 0o644); err != nil {
		te.t.Fatal(err)
	}
}

// drive turns the loop on for the pursuit through the engine, as ann, and
// returns the reply.
func (te *tenv) drive(pursuit string) client.DriveOut {
	te.t.Helper()
	var out client.DriveOut
	te.must("pursuit.drive", map[string]any{"pursuit": pursuit, "person": "ann"}, &out)
	return out
}

// driveHarness binds the repo to a harness whose start script reports
// working then done and waits, and whose result command prints, for each
// change named in commits, a result on the branch named after the change
// with that change's commit and its PR, prOf; any other change gets no
// result.
func (te *tenv) driveHarness(h *harness, pursuit string, commits map[string]string) {
	te.t.Helper()
	var b strings.Builder
	b.WriteString("#!/bin/sh\ncase \"$PHYSA_CHANGE\" in\n")
	for _, name := range slices.Sorted(maps.Keys(commits)) {
		fmt.Fprintf(&b, "%s/%s) printf '{\"branch\":\"%s\",\"commit\":\"%s\",\"pr\":\"%s\"}' ;;\n", pursuit, name, name, commits[name], prOf(name))
	}
	b.WriteString("*) exit 1 ;;\nesac\n")
	// Not h.script: that records the pid of the run's start script, which
	// the result command would overwrite.
	put(te.t, h.dir, "result.sh", b.String())
	te.bind(h.script("start.sh", working+done+wait), "exec "+h.path("result.sh"), "")
}

// change makes a commit for the change on a branch named after it, carrying
// the change's trailer, and returns its full sha: the commit the harness's
// result names.
func (te *tenv) change(pursuit, name string) string {
	te.t.Helper()
	return te.commit(name, "feat: "+name+"\n\nChange: "+pursuit+"/"+name)
}

// merge is what a person merging the change's PR leaves: a commit on the
// scratch default branch with the change's trailer, and the forge saying the
// PR merged.
func (te *tenv) merge(pursuit, name string) {
	te.t.Helper()
	te.commit("main", "feat: "+name+" (#1)\n\nChange: "+pursuit+"/"+name)
	te.ff.say(prOf(name), forge.PRMerged)
}

// waitFor polls, with a deadline, until cond holds.
func (te *tenv) waitFor(what string, cond func() bool) {
	te.t.Helper()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	end := time.NewTimer(30 * time.Second)
	defer end.Stop()
	for !cond() {
		select {
		case <-tick.C:
		case <-end.C:
			te.t.Fatalf("%s did not happen within 30s", what)
		}
	}
}

// looks counts the loop's looks the engine has carried out and recorded.
func (te *tenv) looks() int {
	te.t.Helper()
	return te.count(`SELECT count(*) FROM intents WHERE kind = ? AND state = 'done'`, drive.LookKind)
}

// waitLooks waits until the engine has recorded n more looks than now, so at
// least n-1 of them read everything after this moment.
func (te *tenv) waitLooks(n int) {
	te.t.Helper()
	want := te.looks() + n
	te.waitFor(fmt.Sprintf("%d more looks", n), func() bool { return te.looks() >= want })
}

// runsOf counts the pursuit's runs of the change, ended or not.
func (te *tenv) runsOf(pursuit, change string) int {
	te.t.Helper()
	return te.count(`SELECT count(*) FROM runs r JOIN changes c ON c.id = r.change_id JOIN pursuits p ON p.id = r.pursuit_id
		WHERE p.slug = ? AND c.name = ?`, pursuit, change)
}

// runOf returns the number of the pursuit's newest run of the change.
func (te *tenv) runOf(pursuit, change string) int64 {
	te.t.Helper()
	var id int64
	if err := te.db().QueryRow(`SELECT r.id FROM runs r JOIN changes c ON c.id = r.change_id JOIN pursuits p ON p.id = r.pursuit_id
		WHERE p.slug = ? AND c.name = ? ORDER BY r.id DESC LIMIT 1`, pursuit, change).Scan(&id); err != nil {
		te.t.Fatalf("the run of %s/%s: %v", pursuit, change, err)
	}
	return id
}

// runRow is what the store holds of a run that the loop reads: its state,
// whether it ended, its PR and the PR's state the forge last gave ("" when
// none).
func (te *tenv) runRow(id int64) (state string, ended bool, pr, prState string) {
	te.t.Helper()
	var endedAt string
	if err := te.db().QueryRow(`SELECT state, coalesce(ended_at, ''), coalesce(pr, ''), coalesce(pr_state, '') FROM runs WHERE id = ?`, id).
		Scan(&state, &endedAt, &pr, &prState); err != nil {
		te.t.Fatal(err)
	}
	return state, endedAt != "", pr, prState
}

// changeState reads the pursuit's change's state: open or landed.
func (te *tenv) changeState(pursuit, change string) string {
	te.t.Helper()
	var s string
	if err := te.db().QueryRow(`SELECT c.state FROM changes c JOIN pursuits p ON p.id = c.pursuit_id WHERE p.slug = ? AND c.name = ?`,
		pursuit, change).Scan(&s); err != nil {
		te.t.Fatal(err)
	}
	return s
}

// pursuitState reads the pursuit's state: active, done or stopped.
func (te *tenv) pursuitState(pursuit string) string {
	te.t.Helper()
	var s string
	if err := te.db().QueryRow(`SELECT state FROM pursuits WHERE slug = ?`, pursuit).Scan(&s); err != nil {
		te.t.Fatal(err)
	}
	return s
}

// wantOnlyReads fails the test if the forge got any call that is not Name,
// PRState or the gate's SetStatus: nothing that opens, edits, merges or
// closes a PR.
func (te *tenv) wantOnlyReads() {
	te.t.Helper()
	for _, c := range te.ff.names() {
		if c != "Name" && c != "PRState" && c != "SetStatus" {
			te.t.Errorf("the forge got the call %s; the loop only reads it (calls: %v)", c, te.ff.names())
		}
	}
}

// heldFor wants pursuit.drive, called again on the driven pursuit, to say it
// was already on and to show the change held with a reason starting with
// reason.
func (te *tenv) heldFor(pursuit, change, reason string) {
	te.t.Helper()
	out := te.drive(pursuit)
	if !out.Already || !out.Driven {
		te.t.Errorf("pursuit.drive again = %+v; want already driven", out)
	}
	for _, c := range out.Changes {
		if c.Change == change && (c.State != "held" || !strings.HasPrefix(c.Reason, reason)) {
			te.t.Errorf("change %s = %+v; want held: %s", change, c, reason)
		}
	}
}

// TestDriveThreeChanges is acceptance 2 through the engine: a plan of three
// changes, a and b independent and c after both. Driving it starts runs of a
// and b and none of c; both end at their PRs and c still waits; merging a
// alone does not start c; merging b does; once c ends and is merged the
// pursuit is done with its three changes landed by exactly three runs, and
// the forge got nothing but reads and the gate's statuses.
func TestDriveThreeChanges(t *testing.T) {
	te := newTest(t)
	const p = pursuitSlug
	te.must("plan.set", map[string]any{"pursuit": p, "person": "ann", "reason": "three changes", "plan": json.RawMessage(
		`{"changes":[` +
			`{"name":"a","capability":"alpha","what":"Add a.","acceptance":["failure case: a bad a exits 2"],"must_not":[],"after":[]},` +
			`{"name":"b","capability":"alpha","what":"Add b.","acceptance":["failure case: a bad b exits 2"],"must_not":[],"after":[]},` +
			`{"name":"c","capability":"alpha","what":"Add c.","acceptance":["failure case: a bad c exits 2"],"must_not":[],"after":["a","b"]}]}`)}, nil)
	h := te.newHarness()
	commits := map[string]string{"a": te.change(p, "a"), "b": te.change(p, "b"), "c": te.change(p, "c")}
	te.driveHarness(h, p, commits)
	for name := range commits {
		te.ff.say(prOf(name), forge.PROpen)
	}
	te.slots()
	if out := te.drive(p); out.Already || !out.Driven || out.By != "ann" {
		t.Fatalf("pursuit.drive = %+v", out)
	}

	te.waitFor("runs of a and b", func() bool { return te.runsOf(p, "a") == 1 && te.runsOf(p, "b") == 1 })
	runA, runB := te.runOf(p, "a"), te.runOf(p, "b")
	te.waitEnded(runA)
	te.waitEnded(runB)
	for name, id := range map[string]int64{"a": runA, "b": runB} {
		if state, ended, pr, _ := te.runRow(id); !ended || state == "error" || state == "stopped" || pr != prOf(name) {
			t.Errorf("run %d of %s: state %s, ended %v, pr %q; want ended at %s", id, name, state, ended, pr, prOf(name))
		}
	}
	te.waitLooks(3)
	if n := te.runsOf(p, "c"); n != 0 {
		t.Fatalf("%d runs of c before a and b merged; want 0", n)
	}
	if n := te.count(`SELECT count(*) FROM runs`); n != 2 {
		t.Fatalf("%d runs before any merge; want 2", n)
	}

	te.merge(p, "a")
	te.waitFor("a landed", func() bool { return te.changeState(p, "a") == "landed" })
	te.waitLooks(3)
	if n := te.runsOf(p, "c"); n != 0 {
		t.Fatalf("%d runs of c with only a merged; want 0", n)
	}
	te.heldFor(p, "c", decide.AfterPrefix+"b"+decide.AfterSuffix)

	te.merge(p, "b")
	te.waitFor("a run of c", func() bool { return te.runsOf(p, "c") == 1 })
	if s := te.changeState(p, "b"); s != "landed" {
		t.Errorf("c started while b is %s; want landed", s)
	}
	runC := te.runOf(p, "c")
	te.waitEnded(runC)
	te.merge(p, "c")
	te.waitFor("the pursuit done", func() bool { return te.pursuitState(p) == "done" })

	for _, name := range []string{"a", "b", "c"} {
		if s := te.changeState(p, name); s != "landed" {
			t.Errorf("change %s is %s; want landed", name, s)
		}
	}
	if n := te.count(`SELECT count(*) FROM runs`); n != 3 {
		t.Errorf("%d runs; want exactly 3", n)
	}
	if n := te.count(`SELECT count(*) FROM timers WHERE kind = ? AND key = ?`, drive.TickKind, p); n != 0 {
		t.Errorf("the done pursuit still has %d tick timers", n)
	}
	if te.ff.asked("PRState") == 0 {
		t.Error("the loop never asked the forge for a PR's state")
	}
	te.wantOnlyReads()
	te.stopEngine()
	for _, id := range []int64{runA, runB, runC} {
		waitGone(t, h.pid(id))
	}
	t.Logf("runs %d (a), %d (b), %d (c); the forge's calls: PRState %d, SetStatus %d, Name %d",
		runA, runB, runC, te.ff.asked("PRState"), te.ff.asked("SetStatus"), te.ff.asked("Name"))
}

// TestDriveRestartUnendedRun is acceptance 5 through the engine: a driven
// change whose harness works and never gives a result, its engine stopped
// while the run is working and another started on the same store. The new
// engine starts no second run of the change, at its first looks and after
// several more. Through a real engine the new engine's watch timer ends the
// first run as error (03 §24), so from then on what holds the change is A3
// (its last run ended without a PR), not an unended run; the run count is
// asserted at both moments, and the pure unended case is the state's
// restart test.
func TestDriveRestartUnendedRun(t *testing.T) {
	te := newTest(t)
	h := te.newHarness()
	te.bind(h.script("start.sh", working+wait), "exit 1", "")
	te.slots()
	te.drive(pursuitSlug)
	te.waitFor("a run of the change", func() bool { return te.runsOf(pursuitSlug, changeName) == 1 })
	id := te.runOf(pursuitSlug, changeName)
	te.waitStates(id, "working")
	pid := h.pid(id)

	te.restart()
	waitGone(t, pid)
	te.waitLooks(2)
	if n := te.runsOf(pursuitSlug, changeName); n != 1 {
		t.Fatalf("after the restart's first looks the change has %d runs; want 1", n)
	}
	te.waitEnded(id)
	if state, _, pr, _ := te.runRow(id); state != "error" || pr != "" {
		t.Errorf("the first run after the restart: state %s, pr %q; want error with no PR", state, pr)
	}
	te.waitLooks(5)
	if n := te.runsOf(pursuitSlug, changeName); n != 1 {
		t.Fatalf("after several more looks the change has %d runs; want 1", n)
	}
	te.heldFor(pursuitSlug, changeName, decide.ReasonNoPR)
	te.wantOnlyReads()
	te.stopEngine()
}

// TestDriveRestartOpenPR is acceptance 6 through the engine: a driven
// change's run ends at a PR the forge says is open; after its engine is
// stopped and another started on the same store, and the new engine has
// asked the forge several times, the change still has its one run, ended,
// with its PR open.
func TestDriveRestartOpenPR(t *testing.T) {
	te := newTest(t)
	h := te.newHarness()
	pr := prOf(changeName)
	te.bind(h.script("start.sh", working+done+wait), validResult(pr), "")
	te.ff.say(pr, forge.PROpen)
	te.slots()
	te.drive(pursuitSlug)
	te.waitFor("a run of the change", func() bool { return te.runsOf(pursuitSlug, changeName) == 1 })
	id := te.runOf(pursuitSlug, changeName)
	te.waitEnded(id)
	te.waitFor("the PR seen open", func() bool { _, _, _, st := te.runRow(id); return st == "open" })
	waitGone(t, h.pid(id))

	te.restart()
	asked := te.ff.asked("PRState")
	te.waitFor("three more asks of the forge", func() bool { return te.ff.asked("PRState") >= asked+3 })
	te.waitLooks(2)
	if n := te.runsOf(pursuitSlug, changeName); n != 1 {
		t.Fatalf("after the restart the change has %d runs; want 1", n)
	}
	if state, ended, got, st := te.runRow(id); !ended || got != pr || st != "open" || state == "error" {
		t.Errorf("the run after the restart: state %s, ended %v, pr %q (%s); want ended at its open PR %s", state, ended, got, st, pr)
	}
	te.heldFor(pursuitSlug, changeName, decide.ReasonOpenPR+pr)
	te.wantOnlyReads()
	te.stopEngine()
}

// TestDriveNotDriven: in a repo with two pursuits with plans and a binding,
// only one driven, the engine runs through several looks of the driven one
// and the other has no run, no tick and is not driven.
func TestDriveNotDriven(t *testing.T) {
	te := newTest(t)
	const loud = "try-a-loud-mode"
	te.must("idea.add", map[string]any{"text": "Try a loud mode", "person": "ann"}, nil)
	te.must("pursuit.start", map[string]any{"slug": loud, "appetite": "100k", "signal": goodSignal, "person": "ann"}, nil)
	te.must("plan.set", map[string]any{"pursuit": loud, "person": "ann", "plan": json.RawMessage(
		`{"changes":[{"name":"loud-flag","capability":"alpha","what":"Add a loud flag.","acceptance":["failure case: a bad level exits 2"],"must_not":[],"after":[]}]}`)}, nil)
	h := te.newHarness()
	te.bind(h.script("start.sh", working+wait), "exit 1", "")
	te.slots()
	te.drive(loud)
	te.waitFor("a run of the driven pursuit", func() bool { return te.runsOf(loud, "loud-flag") == 1 })
	pid := h.pid(te.runOf(loud, "loud-flag"))
	te.waitLooks(5)

	if n := te.count(`SELECT count(*) FROM runs r JOIN pursuits p ON p.id = r.pursuit_id WHERE p.slug = ?`, pursuitSlug); n != 0 {
		t.Errorf("the undriven pursuit has %d runs; want 0", n)
	}
	if n := te.count(`SELECT count(*) FROM pursuits WHERE slug = ? AND driven_at IS NULL AND driven_by IS NULL`, pursuitSlug); n != 1 {
		t.Error("the undriven pursuit is recorded as driven")
	}
	if n := te.count(`SELECT count(*) FROM timers WHERE kind = ? AND key = ?`, drive.TickKind, pursuitSlug); n != 0 {
		t.Errorf("the undriven pursuit has %d tick timers", n)
	}
	if n := te.count(`SELECT count(*) FROM intents WHERE kind = ? AND json_extract(payload, '$.pursuit') = ?`, drive.LookKind, pursuitSlug); n != 0 {
		t.Errorf("the undriven pursuit had %d looks", n)
	}
	te.wantOnlyReads()
	te.stopEngine()
	waitGone(t, pid)
}
