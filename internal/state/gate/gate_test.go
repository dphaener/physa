package gate

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dphaener/physa/internal/forge"
	"github.com/dphaener/physa/internal/plan"
	"github.com/dphaener/physa/internal/signal"
	"github.com/dphaener/physa/internal/state"
	stateplan "github.com/dphaener/physa/internal/state/plan"
	staterun "github.com/dphaener/physa/internal/state/run"
	"github.com/dphaener/physa/internal/state/work"
	"github.com/dphaener/physa/internal/store"
	"github.com/dphaener/physa/internal/vcs"
)

var bg = context.Background()

// What the tests' repo holds: the pursuit quiet, whose plan's change flag has
// two acceptance items, worked on the branch feat/flag.
const (
	flagChange  = "quiet/flag"
	flagBranch  = "feat/flag"
	flagTrailer = "feat: add the flag\n\nChange: " + flagChange
	waitFor     = 20 * time.Second // bounds every wait; reaching it fails the test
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

func (c *clock) Add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// status is one SetStatus call the fake forge got.
type status struct {
	Commit string
	forge.Status
}

// fakeForge records every call made on it, by method name, and every status
// set; SetStatus fails with err while one is set.
type fakeForge struct {
	mu    sync.Mutex
	calls []string
	sent  []status
	tried int
	err   error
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
func (f *fakeForge) MergedPRs(context.Context, time.Time, int) ([]forge.PR, bool, error) {
	f.call("MergedPRs")
	return nil, false, nil
}
func (f *fakeForge) SetStatus(_ context.Context, commit string, s forge.Status) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "SetStatus")
	f.tried++
	if f.err != nil {
		return f.err
	}
	f.sent = append(f.sent, status{commit, s})
	return nil
}

func (f *fakeForge) fail(err error) { f.mu.Lock(); f.err = err; f.mu.Unlock() }
func (f *fakeForge) tries() int     { f.mu.Lock(); defer f.mu.Unlock(); return f.tried }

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
	return append([]status{}, f.sent...)
}

// plainForge is a forge that sets no commit status.
type plainForge struct{ calls int }

func (p *plainForge) Name() string                                { p.calls++; return "plain" }
func (p *plainForge) PRExists(context.Context, int) (bool, error) { p.calls++; return false, nil }
func (p *plainForge) ChangePR(context.Context, string) (forge.PR, bool, error) {
	p.calls++
	return forge.PR{}, false, nil
}

type env struct {
	t    *testing.T
	dir  string // the repo root
	c    *clock
	ff   *fakeForge
	st   *store.Store
	s    *state.State
	file int
}

// newEnv makes a git repo with the branch feat/flag, its store at .git/physa
// and the engine's state on it with the gate's kinds and a fake forge that
// records every call.
func newEnv(t *testing.T) *env {
	t.Helper()
	ff := &fakeForge{}
	return openEnv(t, true, ff, func(string) forge.Forge { return ff })
}

// openEnv is newEnv with the forge closure given, and with or without git
// under the root. The pursuit quiet has the plan's change flag with two
// acceptance items.
func openEnv(t *testing.T, repo bool, ff *fakeForge, newForge func(string) forge.Forge) *env {
	t.Helper()
	e := &env{t: t, dir: t.TempDir(), ff: ff, c: &clock{t: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)}}
	if repo {
		e.git("init", "-q", "-b", "main")
		e.commit("chore: base")
		e.git("checkout", "-q", "-b", flagBranch)
	}
	dir := filepath.Join(e.dir, ".git", "physa")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(bg, dir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := state.Open(st, state.Options{StoreDir: dir, Now: e.c.Now, Intents: Options(os.Environ(), newForge)})
	if err != nil {
		t.Fatal(err)
	}
	e.st, e.s = st, s
	t.Cleanup(func() {
		if err := s.Close(bg); err != nil {
			t.Error(err)
		}
		st.Close()
	})
	sig := signal.Signal{Claim: "People get fewer pings.", For: "pings fall", Against: "pings stay", Window: "2026-12-15", Resolver: "ana"}
	if _, err := work.AddIdea(bg, s, work.IdeaIn{Text: "quiet", Slug: "quiet", Person: "ana"}); err != nil {
		t.Fatal(err)
	}
	if _, err := work.StartPursuit(bg, s, work.PursueIn{Slug: "quiet", Signal: sig, Person: "ana"}); err != nil {
		t.Fatal(err)
	}
	p := plan.Plan{Changes: []plan.Change{{Name: "flag", Capability: "ideas", What: "Add the flag.", Acceptance: []string{"it is quiet", "it stays quiet"}}}}
	if _, err := stateplan.Set(bg, s, stateplan.SetIn{Pursuit: "quiet", Person: "ana", Plan: p}); err != nil {
		t.Fatal(err)
	}
	return e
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

// commit makes a commit with the message on the checked-out branch and
// returns its full id.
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

// eventually polls until f holds, on a ticker, and fails at the deadline.
func (e *env) eventually(what string, f func() bool) {
	e.t.Helper()
	tick := time.NewTicker(2 * time.Millisecond)
	defer tick.Stop()
	end := time.NewTimer(waitFor)
	defer end.Stop()
	for !f() {
		select {
		case <-tick.C:
		case <-end.C:
			e.t.Fatalf("never happened: %s", what)
		}
	}
}

// settle waits until no intent is pending: every verdict asked for is decided
// and every status it wrote is sent.
func (e *env) settle() {
	e.t.Helper()
	e.eventually("the intents settle", func() bool { return e.s.PendingIntents() == 0 })
}

func (e *env) create() staterun.Run {
	e.t.Helper()
	r, err := staterun.Create(bg, e.s, staterun.CreateIn{Pursuit: "quiet", Change: "flag", Level: 1})
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

// result records a result without waiting for its verdict.
func (e *env) result(run int64, branch, commit string) {
	e.t.Helper()
	e.c.Add(time.Minute)
	if _, err := staterun.Result(bg, e.s, staterun.ResultIn{Run: run, Branch: branch, Commit: commit, PR: "https://example.test/pr/1"}); err != nil {
		e.t.Fatal(err)
	}
}

// outcome records an outcome without waiting for its verdict.
func (e *env) outcome(run int64, item int, verdict, commit string) {
	e.t.Helper()
	e.c.Add(time.Minute)
	if _, err := staterun.Outcome(bg, e.s, staterun.OutcomeIn{Run: run, Item: item, Verdict: verdict, Commit: commit, VouchedBy: "the checker"}); err != nil {
		e.t.Fatal(err)
	}
}

// stored is the four verdict columns of a run's row, as the store has them.
type stored struct {
	Verdict, Commit, Reasons, At sql.NullString
}

func (e *env) stored(run int64) stored {
	e.t.Helper()
	var v stored
	if err := e.st.DB().QueryRow(`SELECT verdict, verdict_commit, verdict_reasons, verdict_at FROM runs WHERE id = ?`, run).
		Scan(&v.Verdict, &v.Commit, &v.Reasons, &v.At); err != nil {
		e.t.Fatal(err)
	}
	return v
}

// reasons reads the stored reasons as kind and item pairs, such as
// "missing 2" or "no-result 0", and their texts, one a line.
func (e *env) reasons(run int64) (kinds []string, texts string) {
	e.t.Helper()
	v := e.stored(run)
	var rs []Reason
	if err := json.Unmarshal([]byte(v.Reasons.String), &rs); err != nil {
		e.t.Fatalf("the stored reasons %q: %v", v.Reasons.String, err)
	}
	kinds, lines := []string{}, []string{}
	for _, r := range rs {
		kinds = append(kinds, fmt.Sprintf("%s %d", r.Kind, r.Item))
		lines = append(lines, r.Text)
	}
	return kinds, strings.Join(lines, "\n")
}

// wantStored fails unless the run's row holds the verdict for the commit with
// exactly these reasons, in order.
func (e *env) wantStored(run int64, verdict, commit string, kinds ...string) {
	e.t.Helper()
	v := e.stored(run)
	if v.Verdict.String != verdict || v.Commit.String != commit || !v.At.Valid {
		e.t.Fatalf("stored verdict = %+v, want %s for commit %q with a time", v, verdict, commit)
	}
	if commit == "" && v.Commit.Valid {
		e.t.Errorf("stored verdict_commit = %q, want NULL with no result", v.Commit.String)
	}
	got, _ := e.reasons(run)
	if !reflect.DeepEqual(got, append([]string{}, kinds...)) {
		e.t.Fatalf("stored reasons = %v (%s), want %v", got, v.Reasons.String, kinds)
	}
	e.t.Logf("run %d stored: verdict=%s commit=%s reasons=%s", run, v.Verdict.String, v.Commit.String, v.Reasons.String)
}

// intents returns the state, attempts, error and result of every intent of
// the kind, oldest first.
type intentRow struct {
	State    string
	Attempts int
	Err, Res sql.NullString
}

func (e *env) intents(kind string) []intentRow {
	e.t.Helper()
	rows, err := e.st.DB().Query(`SELECT state, attempts, last_error, result FROM intents WHERE kind = ? ORDER BY id`, kind)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	out := []intentRow{}
	for rows.Next() {
		var r intentRow
		if err := rows.Scan(&r.State, &r.Attempts, &r.Err, &r.Res); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		e.t.Fatal(err)
	}
	return out
}

func (e *env) events(kind string) []json.RawMessage {
	e.t.Helper()
	evs, err := e.s.Events(bg, 500)
	if err != nil {
		e.t.Fatal(err)
	}
	var out []json.RawMessage
	for _, ev := range evs {
		if ev.Kind == kind {
			out = append(out, ev.Data)
		}
	}
	return out
}

func (e *env) seen(run int64) View {
	e.t.Helper()
	v, err := Show(bg, e.s, run)
	if err != nil {
		e.t.Fatal(err)
	}
	return v
}

func TestGateCompleteRecordIsReady(t *testing.T) {
	e := newEnv(t)
	c := e.commit(flagTrailer)
	r := e.create()
	e.result(r.ID, flagBranch, c)
	e.outcome(r.ID, 1, "passed", c)
	e.outcome(r.ID, 2, "passed", c)
	e.settle()

	e.wantStored(r.ID, Ready, c)
	if v := e.stored(r.ID); v.Reasons.String != "[]" || v.At.String != e.c.Now().Format(time.RFC3339) {
		t.Errorf("stored = %+v, want reasons [] decided at the last outcome's time", v)
	}
	sent := e.ff.statuses(t)
	if len(sent) == 0 {
		t.Fatal("no status was sent")
	}
	last := sent[len(sent)-1]
	if last.Commit != c || StatusContext != "physa/record" || last.Context != "physa/record" || last.State != forge.StateSuccess || last.Description != "The record is complete." {
		t.Errorf("the last status = %+v, want success physa/record on the result's commit", last)
	}
	for _, s := range sent {
		if s.Commit != c || s.Context != "physa/record" {
			t.Errorf("status %+v is not physa/record on the result's commit", s)
		}
	}
	t.Logf("the forge got only SetStatus calls; the last: commit=%s context=%s state=%s description=%q", last.Commit, last.Context, last.State, last.Description)
	if evs := e.events("run.verdict"); len(evs) != 3 || !strings.Contains(string(evs[0]), `"verdict":"ready"`) || !strings.Contains(string(evs[0]), c) {
		t.Errorf("run.verdict events = %s, want three, the newest ready for the commit", evs)
	}
	if v := e.seen(r.ID); v.Verdict != Ready || v.Commit != c || len(v.Reasons) != 0 || v.Reasons == nil {
		t.Errorf("a reader sees %+v, want ready for the commit with no reasons", v)
	}
}

func TestGateHeldStoresItsReasonsAndSendsPending(t *testing.T) {
	e := newEnv(t)
	c := e.commit(flagTrailer)
	r := e.create()
	e.result(r.ID, flagBranch, c)
	e.settle()

	e.wantStored(r.ID, Held, c, "missing 1", "missing 2")
	_, texts := e.reasons(r.ID)
	sent := e.ff.statuses(t)
	if len(sent) != 1 || sent[0].Commit != c || sent[0].Context != "physa/record" || sent[0].State != forge.StatePending ||
		sent[0].Description != "acceptance item 1 has no outcome" || !strings.HasPrefix(texts, sent[0].Description) {
		t.Errorf("statuses = %+v, want one pending with the first reason's text (reasons: %s)", sent, texts)
	}
}

// TestGateStatusIsSuccessOnlyWhenComplete drives one run from held to ready,
// outcome by outcome, and checks every status sent on the way against the
// stored verdict of that moment.
func TestGateStatusIsSuccessOnlyWhenComplete(t *testing.T) {
	e := newEnv(t)
	c := e.commit(flagTrailer)
	r := e.create()
	steps := []struct {
		do      func()
		verdict string
		kinds   []string
		state   string
	}{
		{func() { e.result(r.ID, flagBranch, c) }, Held, []string{"missing 1", "missing 2"}, forge.StatePending},
		{func() { e.outcome(r.ID, 2, "passed", c) }, Held, []string{"missing 1"}, forge.StatePending},
		{func() { e.outcome(r.ID, 1, "passed", c) }, Ready, nil, forge.StateSuccess},
	}
	for i, step := range steps {
		step.do()
		e.settle()
		e.wantStored(r.ID, step.verdict, c, step.kinds...)
		sent := e.ff.statuses(t)
		if len(sent) != i+1 {
			t.Fatalf("after step %d the forge has %d statuses, want %d: %+v", i+1, len(sent), i+1, sent)
		}
		if got := sent[i]; got.State != step.state || got.Commit != c || got.Context != "physa/record" {
			t.Errorf("step %d sent %+v, want %s", i+1, got, step.state)
		}
		t.Logf("step %d: stored %s, status %s %q", i+1, step.verdict, sent[i].State, sent[i].Description)
	}
	for i, s := range e.ff.statuses(t)[:2] {
		if s.State == forge.StateSuccess {
			t.Errorf("status %d was success while an acceptance item was missing: %+v", i+1, s)
		}
	}
}

func TestGateFailedOutcomeLeavesItReady(t *testing.T) {
	e := newEnv(t)
	c := e.commit(flagTrailer)
	r := e.create()
	e.result(r.ID, flagBranch, c)
	e.outcome(r.ID, 1, "failed", c)
	e.outcome(r.ID, 2, "judged", c)
	e.settle()
	e.wantStored(r.ID, Ready, c)
	if sent := e.ff.statuses(t); sent[len(sent)-1].State != forge.StateSuccess {
		t.Errorf("the last status = %+v, want success: a failed outcome holds nothing by itself", sent[len(sent)-1])
	}
	var failed int
	if err := e.st.DB().QueryRow(`SELECT count(*) FROM run_outcomes WHERE run_id = ? AND verdict = 'failed'`, r.ID).Scan(&failed); err != nil || failed != 1 {
		t.Errorf("failed outcomes kept = %d, %v, want the failure recorded", failed, err)
	}
}

func TestGateLaterResultHoldsAgain(t *testing.T) {
	e := newEnv(t)
	c1 := e.commit(flagTrailer)
	r := e.create()
	e.result(r.ID, flagBranch, c1)
	e.outcome(r.ID, 1, "passed", c1)
	e.outcome(r.ID, 2, "passed", c1)
	e.settle()
	e.wantStored(r.ID, Ready, c1)

	c2 := e.commit("fix: quieter\n\nChange: " + flagChange)
	e.result(r.ID, flagBranch, c2)
	e.settle()
	e.wantStored(r.ID, Held, c2, "stale 1", "stale 2")
	sent := e.ff.statuses(t)
	if last := sent[len(sent)-1]; last.Commit != c2 || last.State != forge.StatePending || !strings.Contains(last.Description, "acceptance item 1") {
		t.Errorf("the last status = %+v, want pending on the new commit naming item 1", last)
	}
	for _, s := range sent {
		if s.Commit == c2 && s.State == forge.StateSuccess {
			t.Errorf("the new commit got success before its record was complete: %+v", s)
		}
	}
	e.outcome(r.ID, 1, "passed", c2)
	e.settle()
	e.wantStored(r.ID, Held, c2, "stale 2")
	e.outcome(r.ID, 2, "passed", c2)
	e.settle()
	e.wantStored(r.ID, Ready, c2)
}

func TestGateNoResultHoldsAndSendsNothing(t *testing.T) {
	e := newEnv(t)
	c := e.commit(flagTrailer)
	r := e.create()
	if v := e.stored(r.ID); v.Verdict.Valid || v.Commit.Valid || v.Reasons.Valid || v.At.Valid {
		t.Fatalf("a new run's verdict columns = %+v, want all NULL", v)
	}
	e.outcome(r.ID, 1, "passed", c)
	e.settle()
	e.wantStored(r.ID, Held, "", "no-result 0", "missing 1", "missing 2")
	if sent := e.ff.statuses(t); len(sent) != 0 || e.ff.tries() != 0 {
		t.Errorf("statuses = %+v, want none: a run with no result sends nothing", sent)
	}
	if got := e.intents(StatusKind); len(got) != 0 {
		t.Errorf("status intents = %+v, want none", got)
	}
}

// TestGateOutcomeBeforeTheResult is acceptance 4: an outcome reported before
// any result counts only once the result arrives with the same commit.
func TestGateOutcomeBeforeTheResult(t *testing.T) {
	e := newEnv(t)
	c1 := e.commit(flagTrailer)
	c2 := e.commit("fix: quieter\n\nChange: " + flagChange)

	same := e.create()
	e.outcome(same.ID, 1, "passed", c2)
	e.outcome(same.ID, 2, "passed", c2)
	e.settle()
	e.wantStored(same.ID, Held, "", "no-result 0", "missing 1", "missing 2")
	e.result(same.ID, flagBranch, c2)
	e.settle()
	e.wantStored(same.ID, Ready, c2)

	other := e.create()
	e.outcome(other.ID, 1, "passed", c1)
	e.outcome(other.ID, 2, "passed", c2)
	e.settle()
	e.result(other.ID, flagBranch, c2)
	e.settle()
	e.wantStored(other.ID, Held, c2, "stale 1")
	for _, s := range e.ff.statuses(t) {
		if s.Commit == c1 {
			t.Errorf("a status went on %s, which was never a result's commit: %+v", c1, s)
		}
	}
}

func TestGateBranchOnlyOnOrigin(t *testing.T) {
	e := newEnv(t)
	c := e.commit(flagTrailer)
	e.git("update-ref", "refs/remotes/origin/feat/remote", c)
	if out := e.git("branch", "--list", "feat/remote"); out != "" {
		t.Fatalf("a local branch feat/remote exists: %q", out)
	}
	r := e.create()
	e.result(r.ID, "feat/remote", c)
	e.outcome(r.ID, 1, "passed", c)
	e.outcome(r.ID, 2, "passed", c)
	e.settle()
	e.wantStored(r.ID, Ready, c)
}

func TestGateBranchResolvesNowhere(t *testing.T) {
	e := newEnv(t)
	c := e.commit(flagTrailer)
	r := e.create()
	e.result(r.ID, "feat/nowhere", c)
	e.outcome(r.ID, 1, "passed", c)
	e.outcome(r.ID, 2, "passed", c)
	e.settle()
	e.wantStored(r.ID, Held, c, "not-on-branch 0")
	_, texts := e.reasons(r.ID)
	for _, ref := range []string{"refs/heads/feat/nowhere", "refs/remotes/origin/feat/nowhere"} {
		if !strings.Contains(texts, ref) {
			t.Errorf("the reason %q does not name the ref %s", texts, ref)
		}
	}
	sent := e.ff.statuses(t)
	if last := sent[len(sent)-1]; last.State != forge.StatePending || !strings.Contains(last.Description, "refs/remotes/origin/feat/nowhere") {
		t.Errorf("the last status = %+v, want pending naming the refs tried", last)
	}
	t.Logf("held: %s", texts)
}

func TestGateCommitNotOnTheBranch(t *testing.T) {
	e := newEnv(t)
	e.commit(flagTrailer)
	e.git("checkout", "-q", "-b", "feat/elsewhere", "main")
	c := e.commit(flagTrailer)
	r := e.create()
	e.result(r.ID, flagBranch, c)
	e.settle()
	e.wantStored(r.ID, Held, c, "not-on-branch 0", "missing 1", "missing 2")
	if _, texts := e.reasons(r.ID); !strings.Contains(texts, "is not on branch "+flagBranch) {
		t.Errorf("the reason %q does not say the commit is not on the branch", texts)
	}

	gone := strings.Repeat("d", 40)
	e.result(r.ID, flagBranch, gone)
	e.settle()
	e.wantStored(r.ID, Held, gone, "not-on-branch 0", "missing 1", "missing 2")
	if _, texts := e.reasons(r.ID); !strings.Contains(texts, "is not in this repository") {
		t.Errorf("the reason %q does not say the commit is not in the repository", texts)
	}
}

func TestGateCommitWithoutTheTrailer(t *testing.T) {
	e := newEnv(t)
	e.commit(flagTrailer) // an older commit's trailer is not the result's own
	bare := e.commit("feat: no trailer here")
	r := e.create()
	e.result(r.ID, flagBranch, bare)
	e.outcome(r.ID, 1, "passed", bare)
	e.outcome(r.ID, 2, "passed", bare)
	e.settle()
	e.wantStored(r.ID, Held, bare, "no-trailer 0")
	if _, texts := e.reasons(r.ID); !strings.Contains(texts, "has no Change: trailer") || !strings.Contains(texts, flagChange) {
		t.Errorf("the reason %q does not say the trailer is missing and which is needed", texts)
	}
	sent := e.ff.statuses(t)
	if last := sent[len(sent)-1]; last.State != forge.StatePending || !strings.Contains(last.Description, "Change: trailer") {
		t.Errorf("the last status = %+v, want pending naming the trailer", last)
	}

	wrong := e.commit("feat: another change\n\nChange: quiet/docs")
	e.result(r.ID, flagBranch, wrong)
	e.outcome(r.ID, 1, "passed", wrong)
	e.outcome(r.ID, 2, "passed", wrong)
	e.settle()
	e.wantStored(r.ID, Held, wrong, "no-trailer 0")
	if _, texts := e.reasons(r.ID); !strings.Contains(texts, "quiet/docs") || !strings.Contains(texts, flagChange) {
		t.Errorf("the reason %q does not name the change the commit carries and the one it needs", texts)
	}
	for _, s := range sent {
		if s.State == forge.StateSuccess {
			t.Errorf("a status was success for a commit without the trailer: %+v", s)
		}
	}
}

// TestGateOlderDecisionNeverOverwritesANewer carries out the Record of a
// decision for an older result after a newer result's verdict is stored.
func TestGateOlderDecisionNeverOverwritesANewer(t *testing.T) {
	e := newEnv(t)
	c1 := e.commit(flagTrailer)
	c2 := e.commit("fix: quieter\n\nChange: " + flagChange)
	r := e.create()
	e.result(r.ID, flagBranch, c1)
	e.settle()
	e.result(r.ID, flagBranch, c2)
	e.outcome(r.ID, 1, "passed", c2)
	e.settle()
	e.wantStored(r.ID, Held, c2, "missing 2")
	before, statuses, events := e.stored(r.ID), len(e.intents(StatusKind)), len(e.events("run.verdict"))

	good := Facts{Found: true, Refs: BranchRefs(flagBranch), Resolved: true, OnBranch: true, Changes: []string{flagChange}}
	for name, old := range map[string]read{
		"an older commit":  {Commit: c1, Branch: flagBranch, Facts: good},
		"another branch":   {Commit: c2, Branch: "feat/before", Facts: good},
		"no result at all": {Facts: Facts{Refs: BranchRefs(""), Changes: []string{}}},
	} {
		payload, _ := json.Marshal(staterun.GatePayload{Run: r.ID, Store: filepath.Join(e.dir, ".git", "physa"), Commit: old.Commit, Branch: old.Branch, Pursuit: "quiet", Change: "flag"})
		result, _ := json.Marshal(old)
		e.c.Add(time.Hour)
		if err := e.s.Submit(bg, func(tx *state.Tx) error {
			return recordGate(tx, state.Intent{Kind: staterun.GateKind, Payload: payload}, string(result))
		}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		e.settle()
		if after := e.stored(r.ID); after != before {
			t.Errorf("a decision for %s changed the stored verdict: %+v, was %+v", name, after, before)
		}
		if n, m := len(e.intents(StatusKind)), len(e.events("run.verdict")); n != statuses || m != events {
			t.Errorf("a decision for %s wrote a status or an event: %d status intents (was %d), %d events (was %d)", name, n, statuses, m, events)
		}
	}
	t.Logf("the stored verdict stayed %s for %s after three older decisions were recorded", before.Verdict.String, before.Commit.String)

	// Two results close together: the stored verdict ends as the second's.
	two := e.create()
	e.result(two.ID, flagBranch, c1)
	e.result(two.ID, flagBranch, c2)
	e.settle()
	e.wantStored(two.ID, Held, c2, "missing 1", "missing 2")
	e.result(two.ID, flagBranch, c2)
	e.result(two.ID, flagBranch, c1)
	e.settle()
	e.wantStored(two.ID, Held, c1, "missing 1", "missing 2")
}

func TestGateForgeFailureRetriesAndKeepsTheVerdict(t *testing.T) {
	e := newEnv(t)
	c := e.commit(flagTrailer)
	r := e.create()
	e.ff.fail(&forge.Error{Class: forge.ErrUnavailable, Reason: "the forge is down"})
	e.result(r.ID, flagBranch, c)
	e.eventually("the status is tried and set to retry", func() bool {
		got := e.intents(StatusKind)
		return len(got) == 1 && got[0].Attempts >= 1
	})
	e.wantStored(r.ID, Held, c, "missing 1", "missing 2")
	before := e.stored(r.ID)
	got := e.intents(StatusKind)[0]
	if got.State != "pending" || !strings.Contains(got.Err.String, "the forge is down") || !strings.Contains(got.Err.String, "physa/record") {
		t.Fatalf("the status intent = %+v, want pending with the forge's error", got)
	}
	if len(e.events("intent.retry")) != 1 || len(e.ff.statuses(t)) != 0 {
		t.Errorf("retries = %d, statuses set = %d, want one retry and nothing set", len(e.events("intent.retry")), len(e.ff.statuses(t)))
	}
	t.Logf("the status intent is %s after %d attempt(s): %s; the stored verdict is still %s", got.State, got.Attempts, got.Err.String, before.Verdict.String)

	// The forge answers again; once the backoff has run out the status is sent.
	e.ff.fail(nil)
	e.c.Add(2 * time.Minute)
	e.settle()
	set := e.ff.statuses(t)
	if len(set) != 1 || set[0].State != forge.StatePending || set[0].Commit != c {
		t.Errorf("statuses after the retry = %+v, want the one pending status", set)
	}
	if after := e.stored(r.ID); after != before {
		t.Errorf("the retry changed the stored verdict: %+v, was %+v", after, before)
	}
	if got := e.intents(StatusKind)[0]; got.State != "done" || got.Attempts != 2 || got.Res.String != sent {
		t.Errorf("the status intent = %+v, want done at its second attempt", got)
	}
}

// TestGateLaterVerdictEndsAnOlderStatus: a status still waiting for its retry
// is never sent after a newer verdict's, so the commit ends saying the newest.
func TestGateLaterVerdictEndsAnOlderStatus(t *testing.T) {
	e := newEnv(t)
	c := e.commit(flagTrailer)
	r := e.create()
	e.outcome(r.ID, 1, "passed", c)
	e.outcome(r.ID, 2, "passed", c)
	e.settle()
	e.ff.fail(errors.New("the forge is down"))
	e.git("branch", "-m", flagBranch, "feat/renamed")
	e.result(r.ID, flagBranch, c) // held: the branch resolves nowhere
	e.eventually("the pending status is tried", func() bool { return e.ff.tries() >= 1 })
	e.eventually("the pending status waits for its retry", func() bool {
		got := e.intents(StatusKind)
		return len(got) == 1 && got[0].Attempts == 1 && got[0].State == "pending"
	})
	e.wantStored(r.ID, Held, c, "not-on-branch 0")

	// The forge answers again, and the next result comes before the clock
	// reaches the older status's retry.
	e.ff.fail(nil)
	if _, err := staterun.Result(bg, e.s, staterun.ResultIn{Run: r.ID, Branch: "feat/renamed", Commit: c, PR: "https://example.test/pr/1"}); err != nil {
		t.Fatal(err)
	}
	e.settle()
	e.wantStored(r.ID, Ready, c)
	got := e.intents(StatusKind)
	if len(got) != 2 || got[0].State != "done" || !strings.HasPrefix(got[0].Res.String, "not sent") || got[1].State != "done" || got[1].Res.String != sent {
		t.Fatalf("status intents = %+v, want the older ended unsent and the newer sent", got)
	}
	if set := e.ff.statuses(t); len(set) != 1 || set[0].State != forge.StateSuccess {
		t.Errorf("statuses = %+v, want only the success of the newest verdict", set)
	}
	replaced := 0
	for _, ev := range e.events("intent.done") {
		var d struct {
			Kind, Result string
			Attempts     int
		}
		if err := json.Unmarshal(ev, &d); err != nil {
			t.Fatal(err)
		}
		if d.Kind == StatusKind && d.Result == replacedText {
			replaced++
			if d.Attempts != 1 {
				t.Errorf("the replaced status's event says %d attempts, want 1", d.Attempts)
			}
		}
	}
	if replaced != 1 {
		t.Errorf("%d intent.done events for a replaced status, want 1: ending an intent is a state change and appends its event", replaced)
	}
	t.Logf("the older status ended as %q; the commit says %s", got[0].Res.String, forge.StateSuccess)
}

func TestGateWithNoForgeSendsNothing(t *testing.T) {
	plain := &plainForge{}
	for name, newForge := range map[string]func(string) forge.Forge{
		"a nil closure":            nil,
		"a nil forge":              func(string) forge.Forge { return nil },
		"a nil forge in a pointer": func(string) forge.Forge { var p *plainForge; return p },
		"a forge with no Statuses": func(string) forge.Forge { return plain },
	} {
		t.Run(name, func(t *testing.T) {
			e := openEnv(t, true, nil, newForge)
			c := e.commit(flagTrailer)
			r := e.create()
			e.result(r.ID, flagBranch, c)
			e.settle()
			e.wantStored(r.ID, Held, c, "missing 1", "missing 2")
			got := e.intents(StatusKind)
			if len(got) != 1 || got[0].State != "done" || got[0].Attempts != 1 || got[0].Err.Valid || got[0].Res.String != notSent {
				t.Errorf("the status intent = %+v, want done without error and nothing sent", got)
			}
			if n := len(e.events("intent.retry")) + len(e.events("intent.failed")); n != 0 {
				t.Errorf("%d intents failed or were retried, want none", n)
			}
		})
	}
	if plain.calls != 0 {
		t.Errorf("the forge with no Statuses got %d calls, want none", plain.calls)
	}
}

// TestGateAsksForTheForgeOfTheRepoRoot: the closure gets the store
// directory's grandparent.
func TestGateAsksForTheForgeOfTheRepoRoot(t *testing.T) {
	ff, asked := &fakeForge{}, make(chan string, 1)
	e := openEnv(t, true, ff, func(root string) forge.Forge { asked <- root; return ff })
	c := e.commit(flagTrailer)
	r := e.create()
	e.result(r.ID, flagBranch, c)
	e.settle()
	if got := <-asked; got != e.dir {
		t.Errorf("the forge was asked for %s, want the repo root %s", got, e.dir)
	}
	if set := ff.statuses(t); len(set) != 1 {
		t.Errorf("statuses = %+v, want one", set)
	}
}

func TestGateEndedRunShowsNone(t *testing.T) {
	e := newEnv(t)
	c := e.commit(flagTrailer)
	for name, end := range map[string]func(id int64) error{
		"stopped": func(id int64) error {
			_, err := staterun.Stop(bg, e.s, staterun.StopIn{Run: id, By: "ana"})
			return err
		},
		"ended in error": func(id int64) error {
			_, err := staterun.SetState(bg, e.s, staterun.StateIn{Run: id, State: staterun.StateError, Reason: "it broke"})
			return err
		},
	} {
		r := e.create()
		e.outcome(r.ID, 1, "passed", c)
		e.settle()
		e.wantStored(r.ID, Held, "", "no-result 0", "missing 1", "missing 2")
		if err := end(r.ID); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if v := e.seen(r.ID); v.Verdict != None || v.Commit != "" || v.Reasons == nil || len(v.Reasons) != 0 {
			t.Errorf("%s: a reader sees %+v, want none with no reasons", name, v)
		}
		// An outcome is still stored on an ended run; deciding again clears
		// the verdict stored before the run ended.
		e.outcome(r.ID, 2, "passed", c)
		e.settle()
		if v := e.stored(r.ID); v.Verdict.Valid || v.Commit.Valid || v.Reasons.Valid || v.At.Valid {
			t.Errorf("%s: stored verdict = %+v, want all four columns NULL", name, v)
		}
		if v := e.seen(r.ID); v.Verdict != None || len(v.Reasons) != 0 {
			t.Errorf("%s: a reader sees %+v after the verdict was cleared, want none", name, v)
		}
		if evs := e.events("run.verdict"); !strings.Contains(string(evs[0]), `"verdict":"none"`) {
			t.Errorf("%s: the newest run.verdict event = %s, want none", name, evs[0])
		}
		n := len(e.events("run.verdict"))
		e.outcome(r.ID, 2, "failed", c)
		e.settle()
		if m := len(e.events("run.verdict")); m != n {
			t.Errorf("%s: clearing a verdict that is not there appended %d events", name, m-n)
		}
	}
	if sent := e.ff.statuses(t); len(sent) != 0 || e.ff.tries() != 0 || len(e.intents(StatusKind)) != 0 {
		t.Errorf("statuses = %+v, want none for runs that ended in error or were stopped", sent)
	}
}

// TestGateReader covers the four things a reader sees.
func TestGateReader(t *testing.T) {
	e := newEnv(t)
	c1 := e.commit(flagTrailer)
	c2 := e.commit("fix: quieter\n\nChange: " + flagChange)
	// moved stores a result's commit as Result does, without the gate's
	// intent: the moment before the verdict for the latest result is decided.
	moved := func(run int64, commit string) {
		t.Helper()
		if err := e.s.Submit(bg, func(tx *state.Tx) error {
			if _, err := tx.Exec(`UPDATE runs SET branch = ?, commit_sha = ?, pr = 'pr', ended_at = coalesce(ended_at, ?) WHERE id = ?`,
				flagBranch, commit, tx.Now().UTC().Format(time.RFC3339), run); err != nil {
				return err
			}
			return tx.Event("test.moved", "run", run, "", nil)
		}); err != nil {
			t.Fatal(err)
		}
	}
	undecided := []Reason{{Kind: Undecided, Text: "not decided yet for the latest result"}}

	// No result: held for that; with a verdict stored for no commit, its reasons.
	r := e.create()
	if v := e.seen(r.ID); v.Verdict != Held || v.Commit != "" || len(v.Reasons) != 1 || v.Reasons[0].Kind != NoResult || v.Reasons[0].Text == "" {
		t.Errorf("no result, nothing stored: %+v, want held for no-result", v)
	}
	e.outcome(r.ID, 1, "passed", c1)
	e.settle()
	if v := e.seen(r.ID); v.Verdict != Held || v.Commit != "" || len(v.Reasons) != 3 || v.Reasons[0].Kind != NoResult || v.Reasons[2].Item != 2 {
		t.Errorf("no result, a verdict stored for no commit: %+v, want held with the stored reasons", v)
	}

	// A result, and no verdict for it yet: never the one stored before.
	moved(r.ID, c1)
	if v := e.seen(r.ID); v.Verdict != Held || v.Commit != c1 || !reflect.DeepEqual(v.Reasons, undecided) {
		t.Errorf("a result newer than the verdict stored for no commit: %+v, want held as not decided yet", v)
	}

	// A result and a stored verdict for its commit: the stored one.
	e.result(r.ID, flagBranch, c1)
	e.outcome(r.ID, 2, "passed", c1)
	e.settle()
	e.wantStored(r.ID, Ready, c1)
	if v := e.seen(r.ID); v.Verdict != Ready || v.Commit != c1 || v.Reasons == nil || len(v.Reasons) != 0 {
		t.Errorf("a stored verdict for the result's commit: %+v, want ready", v)
	}
	if body, _ := json.Marshal(e.seen(r.ID)); string(body) != `{"verdict":"ready","commit":"`+c1+`","reasons":[]}` {
		t.Errorf("the view as JSON = %s", body)
	}

	// A result newer than the stored verdict: held, never the older ready.
	moved(r.ID, c2)
	if v := e.seen(r.ID); v.Verdict != Held || v.Commit != c2 || !reflect.DeepEqual(v.Reasons, undecided) {
		t.Errorf("a result newer than the stored verdict: %+v, want held as not decided yet", v)
	}
	e.wantStored(r.ID, Ready, c1) // the reader wrote nothing

	// A result with nothing stored yet.
	fresh := e.create()
	moved(fresh.ID, c1)
	if v := e.seen(fresh.ID); v.Verdict != Held || v.Commit != c1 || !reflect.DeepEqual(v.Reasons, undecided) {
		t.Errorf("a result and nothing stored: %+v, want held as not decided yet", v)
	}

	// A held verdict for the result's commit shows its stored reasons.
	held := e.create()
	e.result(held.ID, flagBranch, c2)
	e.settle()
	if v := e.seen(held.ID); v.Verdict != Held || v.Commit != c2 || len(v.Reasons) != 2 || v.Reasons[0].Kind != Missing || v.Reasons[0].Item != 1 {
		t.Errorf("a held verdict for the result's commit: %+v, want its two stored reasons", v)
	}

	// Ended in error or stopped: none, whatever is stored (see TestGateEndedRunShowsNone).
	if _, err := Show(bg, e.s, 999); !errors.Is(err, staterun.ErrUnknownRun) {
		t.Errorf("an unknown run: err = %v, want it refused", err)
	}
}

func TestGateRootNotUnderVersionControl(t *testing.T) {
	ff := &fakeForge{}
	e := openEnv(t, false, ff, func(string) forge.Forge { return ff })
	c := strings.Repeat("a", 40)
	r := e.create()
	e.result(r.ID, flagBranch, c)
	e.settle()
	e.wantStored(r.ID, Held, c, "not-on-branch 0", "missing 1", "missing 2")
	if got := e.intents(staterun.GateKind); len(got) != 1 || got[0].State != "done" || got[0].Attempts != 1 {
		t.Errorf("the gate intent = %+v, want done at once: a root with no repository is a fact, not a failure", got)
	}
}

func TestGateLongDescriptionIsCut(t *testing.T) {
	e := newEnv(t)
	c := e.commit(flagTrailer)
	long := "feat/" + strings.Repeat("é", 200)
	r := e.create()
	e.result(r.ID, long, c)
	e.settle()
	sent := e.ff.statuses(t)
	if len(sent) != 1 || utf8.RuneCountInString(sent[0].Description) != 140 || !utf8.ValidString(sent[0].Description) {
		t.Fatalf("statuses = %+v, want one whose description is 140 whole characters", sent)
	}
	_, texts := e.reasons(r.ID)
	if !strings.HasPrefix(texts, sent[0].Description) || utf8.RuneCountInString(texts) <= 140 {
		t.Errorf("the description %q is not the start of the stored reason %q, which stays whole", sent[0].Description, texts)
	}
	if got := cut("héllo", 2); got != "hé" {
		t.Errorf(`cut("héllo", 2) = %q`, got)
	}
	if got := cut("short", 140); got != "short" {
		t.Errorf(`cut("short", 140) = %q`, got)
	}
}

// fakeRepo is version control as ReadFacts sees it.
type fakeRepo struct {
	refs    map[string]string // ref or commit to the commit it names
	parents map[string]string // a commit to the tip it is part of
	trailer vcs.Change
	has     bool
	err     error
	asked   []string
}

func (f *fakeRepo) Resolve(_ context.Context, ref string) (string, bool) {
	f.asked = append(f.asked, "Resolve "+ref)
	id, ok := f.refs[ref]
	return id, ok
}
func (f *fakeRepo) IsAncestor(_ context.Context, a, b string) bool {
	f.asked = append(f.asked, "IsAncestor")
	return a == b || f.parents[a] == b
}
func (f *fakeRepo) Trailer(_ context.Context, ref, key string) (vcs.Change, bool, error) {
	f.asked = append(f.asked, "Trailer "+ref+" "+key)
	return f.trailer, f.has, f.err
}

func TestGateReadFacts(t *testing.T) {
	const tip = "3333333333333333333333333333333333333333"
	mine := vcs.Change{ID: shaNew, Message: "feat: x\n\nChange: a/b\nChange: " + flagChange}
	for _, c := range []struct {
		name string
		repo fakeRepo
		want Facts
		err  bool
	}{
		{"the tip of the local branch", fakeRepo{refs: map[string]string{shaNew: shaNew, "refs/heads/b": shaNew}, trailer: mine, has: true},
			Facts{Found: true, Resolved: true, OnBranch: true, Changes: []string{"a/b", flagChange}}, false},
		{"part of origin's branch only", fakeRepo{refs: map[string]string{shaNew: shaNew, "refs/remotes/origin/b": tip}, parents: map[string]string{shaNew: tip}, trailer: mine, has: true},
			Facts{Found: true, Resolved: true, OnBranch: true, Changes: []string{"a/b", flagChange}}, false},
		{"on neither branch that resolves", fakeRepo{refs: map[string]string{shaNew: shaNew, "refs/heads/b": tip, "refs/remotes/origin/b": shaOld}, trailer: mine, has: true},
			Facts{Found: true, Resolved: true, Changes: []string{"a/b", flagChange}}, false},
		{"no branch resolves", fakeRepo{refs: map[string]string{shaNew: shaNew}, trailer: mine, has: true},
			Facts{Found: true, Changes: []string{"a/b", flagChange}}, false},
		{"the trailer is an older commit's", fakeRepo{refs: map[string]string{shaNew: shaNew, "refs/heads/b": shaNew}, trailer: vcs.Change{ID: shaOld, Message: mine.Message}, has: true},
			Facts{Found: true, Resolved: true, OnBranch: true, Changes: []string{}}, false},
		{"no commit carries the trailer", fakeRepo{refs: map[string]string{shaNew: shaNew, "refs/heads/b": shaNew}},
			Facts{Found: true, Resolved: true, OnBranch: true, Changes: []string{}}, false},
		{"the commit is not there", fakeRepo{refs: map[string]string{"refs/heads/b": tip}}, Facts{Changes: []string{}}, false},
		{"version control fails", fakeRepo{refs: map[string]string{shaNew: shaNew}, err: errors.New("git broke")}, Facts{}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := ReadFacts(bg, &c.repo, shaNew, "b")
			if c.err {
				if err == nil || !strings.Contains(err.Error(), "git broke") {
					t.Fatalf("err = %v, want version control's failure", err)
				}
				return
			}
			c.want.Refs = []string{"refs/heads/b", "refs/remotes/origin/b"}
			if err != nil || !reflect.DeepEqual(got, c.want) {
				t.Errorf("facts = %+v, %v, want %+v", got, err, c.want)
			}
			if !c.want.Found && len(c.repo.asked) != 1 {
				t.Errorf("a commit that is not there was asked about further: %v", c.repo.asked)
			}
		})
	}
	ctx, cancel := context.WithCancel(bg)
	cancel()
	if _, err := ReadFacts(ctx, &fakeRepo{}, shaNew, "b"); !errors.Is(err, context.Canceled) {
		t.Errorf("a cancelled read: err = %v, want the context's error, never a fact", err)
	}
}

func TestGateOptionsAndChecks(t *testing.T) {
	kinds := Options(nil, nil)
	if len(kinds) != 2 || staterun.GateKind != "run.gate" || kinds[0].Name != "run.gate" || kinds[1].Name != StatusKind || StatusKind != "run.status" {
		t.Fatalf("kinds = %+v", kinds)
	}
	gk, sk := kinds[0], kinds[1]
	if gk.Check == nil || gk.Do == nil || gk.Record == nil || strings.TrimSpace(gk.Repeat) == "" {
		t.Errorf("the gate kind lacks a Check, Do, Record or Repeat")
	}
	if sk.Check == nil || sk.Do == nil || sk.Record != nil || strings.TrimSpace(sk.Repeat) == "" {
		t.Errorf("the status kind needs a Check, Do and Repeat, and no Record")
	}
	for payload, ok := range map[string]bool{
		`{"run":1,"store":"/r/.git/physa"}`:                             true,
		`{"run":1,"store":"/r/.git/physa","commit":"abc","branch":"b"}`: true,
		`{"run":0,"store":"/r/.git/physa"}`:                             false,
		`{"run":1}`:                                                     false,
		`[]`:                                                            false,
		`{"run":1,"store":"/r/.git/physa","commit":"abc","branch":false}`: false,
	} {
		if err := gk.Check(json.RawMessage(payload)); (err == nil) != ok {
			t.Errorf("the gate's Check of %s: err = %v, want accepted %v", payload, err, ok)
		}
	}
	for payload, ok := range map[string]bool{
		`{"store":"/s","commit":"abc","state":"success","description":"d"}`: true,
		`{"store":"/s","commit":"abc","state":"pending"}`:                   true,
		`{"store":"/s","commit":"abc","state":"failure"}`:                   false,
		`{"store":"/s","commit":"abc","state":"error"}`:                     false,
		`{"store":"/s","commit":"","state":"success"}`:                      false,
		`{"commit":"abc","state":"success"}`:                                false,
		`"x"`:                                                               false,
	} {
		if err := sk.Check(json.RawMessage(payload)); (err == nil) != ok {
			t.Errorf("the status's Check of %s: err = %v, want accepted %v", payload, err, ok)
		}
	}
	// With no commit in its payload the gate's Do reads nothing: a store
	// directory that leads nowhere is never opened.
	out, err := gk.Do(bg, state.Intent{Payload: json.RawMessage(`{"run":1,"store":"/nowhere/.git/physa"}`)})
	var got read
	if err != nil || json.Unmarshal([]byte(out), &got) != nil || got.Commit != "" || got.Facts.Found {
		t.Errorf("Do with no commit = %s, %v, want no facts read", out, err)
	}
}
