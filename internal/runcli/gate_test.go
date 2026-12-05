//go:build linux || darwin

package runcli

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dphaener/physa/client/run"
	"github.com/dphaener/physa/internal/forge"
	"github.com/dphaener/physa/internal/state/gate"
)

// status is one SetStatus call the fake forge got.
type status struct {
	Commit string
	forge.Status
}

// fakeForge is the forge of a test's engine. It records every call made on
// it, by method name, and every commit status set; it answers PRState with
// the state the test set for the URL; it never reaches a real forge.
type fakeForge struct {
	mu     sync.Mutex
	calls  []string
	sent   []status
	states map[string]forge.PRState
}

// say sets the state PRState answers for the PR at url.
func (f *fakeForge) say(url string, st forge.PRState) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.states == nil {
		f.states = map[string]forge.PRState{}
	}
	f.states[url] = st
}

// PRState answers the state the test set for url; a URL with none set is
// that one PR's error, so its PR stays unseen.
func (f *fakeForge) PRState(_ context.Context, url string) (forge.PRState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "PRState")
	if st, ok := f.states[url]; ok {
		return st, nil
	}
	return "", errors.New("the fake forge has no answer for " + url)
}

// names returns every call the forge got so far, by method name, in order.
func (f *fakeForge) names() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// asked counts the forge's calls of the method name.
func (f *fakeForge) asked(name string) int {
	n := 0
	for _, c := range f.names() {
		if c == name {
			n++
		}
	}
	return n
}

func (f *fakeForge) call(name string) {
	f.mu.Lock()
	f.calls = append(f.calls, name)
	f.mu.Unlock()
}

func (f *fakeForge) Name() string { f.call("Name"); return "fake" }
func (f *fakeForge) PRExists(context.Context, int) (bool, error) {
	f.call("PRExists")
	return false, nil
}
func (f *fakeForge) ChangePR(context.Context, string) (forge.PR, bool, error) {
	f.call("ChangePR")
	return forge.PR{}, false, nil
}
func (f *fakeForge) SetStatus(_ context.Context, commit string, s forge.Status) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "SetStatus")
	f.sent = append(f.sent, status{commit, s})
	return nil
}

// statuses returns the statuses set so far, and fails the test if the forge
// got any call that is not SetStatus.
func (f *fakeForge) statuses(t *testing.T) []status {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if c != "SetStatus" {
			t.Errorf("the forge got the call %s; the gate may only set a status (calls: %v)", c, f.calls)
		}
	}
	return slices.Clone(f.sent)
}

// trailer is the Change: trailer naming the seeded change.
const trailer = "Change: " + pursuitSlug + "/" + changeName

// kinds lists the kinds of a verdict's reasons, in order.
func kinds(v run.VerdictOut) []string {
	var out []string
	for _, r := range v.Reasons {
		out = append(out, r.Kind)
	}
	return out
}

// waitVerdict polls physa run show --json, with a deadline, until the run's
// verdict is want with reasons of exactly the kinds given, in order, and
// returns that reply and its raw JSON.
func (te *tenv) waitVerdict(id int64, want string, reasons ...string) (run.ShowOut, string) {
	te.t.Helper()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	end := time.NewTimer(20 * time.Second)
	defer end.Stop()
	for {
		out, raw := te.show(id)
		if out.Verdict.Verdict == want && slices.Equal(kinds(out.Verdict), reasons) {
			return out, raw
		}
		select {
		case <-tick.C:
		case <-end.C:
			te.t.Fatalf("run %d's verdict is %+v; want %s with %q within 20s", id, out.Verdict, want, reasons)
		}
	}
}

// stored is the verdict stored on a run's row, once the gate has settled.
type stored struct {
	verdict, commit, reasons, at sql.NullString
}

// storedVerdict reads the verdict columns of the run's row from the scratch
// store, after the engine has carried out every gate and status intent.
func (te *tenv) storedVerdict(id int64) stored {
	te.t.Helper()
	te.settled()
	var s stored
	if err := te.db().QueryRow(`SELECT verdict, verdict_commit, verdict_reasons, verdict_at FROM runs WHERE id = ?`, id).
		Scan(&s.verdict, &s.commit, &s.reasons, &s.at); err != nil {
		te.t.Fatal(err)
	}
	return s
}

// storedKinds decodes the stored reasons' kinds.
func (te *tenv) storedKinds(s stored) []string {
	te.t.Helper()
	var rs []gate.Reason
	if err := json.Unmarshal([]byte(s.reasons.String), &rs); err != nil {
		te.t.Fatalf("stored reasons %q: %v", s.reasons.String, err)
	}
	out := []string{}
	for _, r := range rs {
		out = append(out, r.Kind)
	}
	return out
}

// TestGateCompleteRecordIsReady is acceptances 6 and 7 through the engine: a
// result whose commit is on the branch with the change's trailer, and an
// outcome for each item for that commit (passed, failed and judged alike),
// make the change ready, in text and --json and on the run's row; the forge
// is only ever asked to set a status, and it says success only once the
// record is complete.
func TestGateCompleteRecordIsReady(t *testing.T) {
	te := newTest(t)
	id := te.newRun()
	sha := te.commit(changeName, "feat: add a quiet flag\n\n"+trailer)
	te.result(id, sha)
	te.outcome(id, 1, "passed", sha)
	te.outcome(id, 2, "failed", sha)
	te.outcome(id, 3, "judged", sha)

	out, raw := te.waitVerdict(id, gate.Ready)
	if out.Verdict.Commit != sha {
		t.Errorf("verdict = %+v, want it for %s", out.Verdict, sha)
	}
	wantIn(t, raw, `"verdict": "ready"`, `"reasons": []`)
	text := te.showText(id)
	wantIn(t, text, "\nVerdict\n  ready\n\nStill lacks\n  nothing\n")
	t.Logf("physa run show:\n%s", text)

	s := te.storedVerdict(id)
	if s.verdict.String != gate.Ready || s.commit.String != sha || s.reasons.String != "[]" || s.at.String == "" {
		t.Errorf("stored = %+v; want ready for %s with reasons []", s, sha)
	}
	sts := te.ff.statuses(t)
	if len(sts) == 0 {
		t.Fatal("the forge got no status")
	}
	for i, st := range sts {
		if st.Commit != sha || st.Context != gate.StatusContext {
			t.Errorf("status %d = %+v; want one for %s in %s", i, st, sha, gate.StatusContext)
		}
		last := i == len(sts)-1
		if !last && st.State != forge.StatePending {
			t.Errorf("status %d = %+v while something was missing; want pending", i, st)
		}
		if last && (st.State != forge.StateSuccess || st.Description != "The record is complete.") {
			t.Errorf("last status = %+v; want success", st)
		}
	}
	t.Logf("the forge got only SetStatus calls, %d of them; the last: state=%s context=%s description=%q",
		len(sts), sts[len(sts)-1].State, sts[len(sts)-1].Context, sts[len(sts)-1].Description)
}

// TestGateHeldNamesEachReason: a result whose commit lacks the trailer, an
// outcome for an older commit and an item with none hold the change, and
// physa run show names each reason on its own line; no status says success.
func TestGateHeldNamesEachReason(t *testing.T) {
	te := newTest(t)
	id := te.newRun()
	sha := te.commit(changeName, "feat: add a quiet flag")
	te.result(id, sha)
	te.outcome(id, 1, "passed", sha)
	te.outcome(id, 2, "passed", shaA)

	out, _ := te.waitVerdict(id, gate.Held, gate.NoTrailer, gate.Stale, gate.Missing)
	if out.Verdict.Commit != sha || out.Verdict.Reasons[0].Item != 0 || out.Verdict.Reasons[1].Item != 2 || out.Verdict.Reasons[2].Item != 3 {
		t.Errorf("verdict = %+v", out.Verdict)
	}
	text := te.showText(id)
	want := []string{"  held"}
	for _, r := range out.Verdict.Reasons {
		want = append(want, "    "+r.Text)
	}
	wantLines(t, text, want...)
	wantIn(t, text, "has no Change: trailer", "acceptance item 2's newest outcome is for commit "+shaA[:12], "acceptance item 3 has no outcome")
	if strings.Contains(text, "current") {
		t.Errorf("the text says current:\n%s", text)
	}
	t.Logf("physa run show:\n%s", text)

	s := te.storedVerdict(id)
	if got := te.storedKinds(s); s.verdict.String != gate.Held || s.commit.String != sha || !slices.Equal(got, []string{gate.NoTrailer, gate.Stale, gate.Missing}) {
		t.Errorf("stored = %+v (kinds %q); want held for %s", s, got, sha)
	}
	sts := te.ff.statuses(t)
	if len(sts) == 0 {
		t.Fatal("the forge got no status")
	}
	for i, st := range sts {
		if st.State != forge.StatePending {
			t.Errorf("status %d = %+v; a held change is never success", i, st)
		}
	}
	if last := sts[len(sts)-1]; last.Description != out.Verdict.Reasons[0].Text {
		t.Errorf("last status says %q; want the first reason %q", last.Description, out.Verdict.Reasons[0].Text)
	}
	t.Logf("held: %d statuses, all pending; the last says %q", len(sts), sts[len(sts)-1].Description)
}

// TestGateKeepsTheRecordedRevision is acceptance 3: after a replan changes
// the change's acceptance items, the verdict is still decided against the
// items of the plan revision the run recorded. Outcomes for exactly those
// make it ready; the new revision's extra item holds nothing.
func TestGateKeepsTheRecordedRevision(t *testing.T) {
	te := newTest(t)
	id := te.newRun()
	revised := `{"changes":[{"name":"quiet-flag","capability":"alpha","what":"Add a quiet flag.",` +
		`"acceptance":["loud still prints","failure case: a new item","quiet hides warnings","a fourth item"],"must_not":[],"after":[]}]}`
	te.must("plan.set", map[string]any{"pursuit": pursuitSlug, "person": "ann", "reason": "replanned", "plan": json.RawMessage(revised)}, nil)
	sha := te.commit(changeName, "feat: add a quiet flag\n\n"+trailer)
	te.result(id, sha)
	te.outcome(id, 1, "passed", sha)
	te.outcome(id, 2, "passed", sha)

	out, _ := te.waitVerdict(id, gate.Held, gate.Missing)
	if out.Run.PlanRevision != 1 || out.Verdict.Reasons[0].Item != 3 {
		t.Errorf("at revision %d the verdict is %+v; want held for item 3 alone", out.Run.PlanRevision, out.Verdict)
	}
	te.outcome(id, 3, "passed", sha)
	out, _ = te.waitVerdict(id, gate.Ready)
	if len(out.Acceptance) != 3 || out.Acceptance[0].Text != item1 {
		t.Errorf("acceptance = %+v; want the recorded revision's three items", out.Acceptance)
	}
	t.Logf("after the replan, run %d at revision %d is %s with outcomes for its three items", id, out.Run.PlanRevision, out.Verdict.Verdict)

	s := te.storedVerdict(id)
	if s.verdict.String != gate.Ready || s.commit.String != sha || s.reasons.String != "[]" {
		t.Errorf("stored = %+v; want ready for %s", s, sha)
	}
	sts := te.ff.statuses(t)
	if len(sts) == 0 || sts[len(sts)-1].State != forge.StateSuccess {
		t.Errorf("statuses = %+v; want the last success", sts)
	}
}

// TestGateEndedRunShowsNone: a run that ended in error, and one stopped with
// physa run stop, show the verdict none with no reasons; a verdict stored
// before the run ended is cleared by its next gate intent, and the forge is
// never asked for a status, since neither run has a result.
func TestGateEndedRunShowsNone(t *testing.T) {
	te := newTest(t)
	id := te.newRun()
	te.outcome(id, 1, "passed", shaA)
	te.waitVerdict(id, gate.Held, gate.NoResult, gate.Missing, gate.Missing, gate.Missing)
	if s := te.storedVerdict(id); s.verdict.String != gate.Held || s.commit.Valid {
		t.Errorf("stored before the error = %+v; want held for no commit", s)
	}
	te.ok(with([]string{"run", "state", "error", "--reason", "the build broke"}, runFlag(id)...)...)
	te.outcome(id, 2, "passed", shaA)
	out, raw := te.waitVerdict(id, gate.None)
	if out.Verdict.Commit != "" || strings.Contains(raw, "null") {
		t.Errorf("verdict = %+v, raw:\n%s", out.Verdict, raw)
	}
	text := te.showText(id)
	wantIn(t, text, "\nVerdict\n  none\n\nStill lacks\n")
	t.Logf("ended in error:\n%s", text)
	if s := te.storedVerdict(id); s.verdict.Valid || s.commit.Valid || s.reasons.Valid || s.at.Valid {
		t.Errorf("stored after the error = %+v; want it cleared", s)
	}
	if n := te.count(`SELECT count(*) FROM events WHERE kind = 'run.verdict' AND subject_id = ? AND json_extract(data, '$.verdict') = 'none'`, id); n != 1 {
		t.Errorf("%d run.verdict events say none; want 1", n)
	}

	h := te.newHarness()
	te.bind(h.script("start.sh", working+blocked+wait), "exit 1", "")
	r := te.start()
	sid := strconv.FormatInt(r.ID, 10)
	te.ok("run", "stop", sid)
	te.stopped(r.ID, "cy")
	out, _ = te.waitVerdict(r.ID, gate.None)
	wantIn(t, te.showText(r.ID), "\nVerdict\n  none\n\nStill lacks\n")
	if s := te.storedVerdict(r.ID); s.verdict.Valid {
		t.Errorf("stored for the stopped run = %+v; want nothing", s)
	}
	if sts := te.ff.statuses(t); len(sts) != 0 {
		t.Errorf("statuses = %+v; want none for runs with no result", sts)
	}
	t.Logf("stopped run %d shows %s", r.ID, out.Verdict.Verdict)
}
