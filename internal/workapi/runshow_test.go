//go:build linux || darwin

package workapi

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dphaener/physa/client/run"
	"github.com/dphaener/physa/internal/repos"
	"github.com/dphaener/physa/internal/state/gate"
	staterun "github.com/dphaener/physa/internal/state/run"
	"github.com/dphaener/physa/internal/store"
)

const threeItems = `{"changes":[
 {"name":"first-step","capability":"alpha","what":"Do the first.","acceptance":["failure case: a bad input exits 2","it prints a line","it exits 0"],"must_not":[],"after":[]}]}`

const reorderedItems = `{"changes":[
 {"name":"first-step","capability":"alpha","what":"Do the first.","acceptance":["it exits 0","failure case: a bad input exits 2"],"must_not":[],"after":[]}]}`

// showEnv is a planEnv whose plan has one change of three acceptance items,
// with one run of it.
func showEnv(t *testing.T) (*env, run.Out) {
	t.Helper()
	e := planEnv(t)
	e.must("plan.set", map[string]any{"pursuit": "try-a-quiet-mode", "person": "ann", "plan": jsonRaw(threeItems)}, nil)
	var r run.Out
	e.must("run.create", map[string]any{"pursuit": "try-a-quiet-mode", "change": "first-step", "level": 1}, &r)
	return e, r
}

func (e *env) show(id int64) run.ShowOut {
	e.t.Helper()
	var out run.ShowOut
	e.must("run.show", map[string]any{"run": id}, &out)
	return out
}

func (e *env) report(id int64, item int, verdict, commit string) {
	e.t.Helper()
	e.must("run.outcome", map[string]any{"run": id, "item": item, "verdict": verdict, "commit": commit, "vouched_by": "ann"}, nil)
}

// counts reads the rows of the run tables and the events through a read-only
// handle on the store's file, which the running engine allows (WAL).
func (e *env) counts() []int {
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
	var ns []int
	for _, q := range []string{"SELECT count(*) FROM runs", "SELECT count(*) FROM run_outcomes", "SELECT count(*) FROM run_asks", "SELECT count(*) FROM run_calls",
		"SELECT count(*) FROM run_findings", "SELECT count(*) FROM events"} {
		var n int
		if err := db.QueryRow(q).Scan(&n); err != nil {
			e.t.Fatalf("%s: %v", q, err)
		}
		ns = append(ns, n)
	}
	return ns
}

// settled polls the store, with a deadline, until the engine has carried out
// every gate and status intent written so far, so the gate's run.verdict
// events have landed before a test counts events.
func (e *env) settled() {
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
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	end := time.NewTimer(20 * time.Second)
	defer end.Stop()
	for {
		var n int
		if err := db.QueryRow(`SELECT count(*) FROM intents WHERE state = 'pending' AND kind IN (?, ?)`, staterun.GateKind, gate.StatusKind).Scan(&n); err != nil {
			e.t.Fatal(err)
		}
		if n == 0 {
			return
		}
		select {
		case <-tick.C:
		case <-end.C:
			e.t.Fatal("the gate's intents never settled")
		}
	}
}

func TestRunShowFreshRunLacksEverything(t *testing.T) {
	e, r := showEnv(t)
	s := e.show(r.ID)
	if s.Run.ID != r.ID || len(s.Acceptance) != 3 || !s.Lacks.Result || len(s.Lacks.Items) != 3 {
		t.Fatalf("run.show = %+v", s)
	}
	for i, it := range s.Acceptance {
		if it.Item != i+1 || it.Outcome != "missing" || it.Commit != "" || it.VouchedBy != "" || it.Text == "" || s.Lacks.Items[i] != i+1 {
			t.Errorf("item %d = %+v", i+1, it)
		}
	}
	var raw map[string]json.RawMessage
	e.must("run.show", map[string]any{"run": r.ID}, &raw)
	for _, k := range []string{"outcomes", "asks", "calls", "findings"} {
		if string(raw[k]) != "[]" {
			t.Errorf("%s = %s, want []", k, raw[k])
		}
	}
	if strings.Contains(string(raw["lacks"]), "null") || strings.Contains(string(raw["acceptance"]), "null") {
		t.Errorf("null in lacks %s or acceptance %s", raw["lacks"], raw["acceptance"])
	}
}

// TestRunShowFreshRunIsHeldForNoResult: a fresh run's verdict is held for
// the result it lacks, and its reply holds no null anywhere.
func TestRunShowFreshRunIsHeldForNoResult(t *testing.T) {
	e, r := showEnv(t)
	s := e.show(r.ID)
	if s.Verdict.Verdict != "held" || s.Verdict.Commit != "" || len(s.Verdict.Reasons) != 1 ||
		s.Verdict.Reasons[0].Kind != "no-result" || s.Verdict.Reasons[0].Item != 0 || s.Verdict.Reasons[0].Text == "" {
		t.Fatalf("verdict = %+v; want held for no-result alone", s.Verdict)
	}
	var raw json.RawMessage
	e.must("run.show", map[string]any{"run": r.ID}, &raw)
	if strings.Contains(string(raw), "null") {
		t.Errorf("run.show holds null: %s", raw)
	}
	if !strings.Contains(string(raw), `"verdict":{"verdict":"held","reasons":[{"kind":"no-result","text":`) {
		t.Errorf("run.show's verdict = %s", raw)
	}
	t.Logf("a fresh run's reply: %s", raw)
}

func TestRunShowOutcomesBeforeAndAfterAResult(t *testing.T) {
	e, r := showEnv(t)
	e.report(r.ID, 1, "passed", shaA)
	e.report(r.ID, 2, "failed", shaB)
	e.report(r.ID, 2, "judged", shaA)
	s := e.show(r.ID)
	if s.Acceptance[0].Outcome != "passed" || s.Acceptance[0].Commit != shaA || s.Acceptance[0].VouchedBy != "ann" || s.Acceptance[1].Outcome != "judged" || s.Acceptance[2].Outcome != "missing" {
		t.Fatalf("before a result: %+v", s.Acceptance)
	}
	if len(s.Outcomes) != 3 || s.Outcomes[0].Item != 1 || s.Outcomes[1].Verdict != "failed" || s.Outcomes[2].Verdict != "judged" || s.Outcomes[0].At == "" {
		t.Fatalf("outcomes oldest first: %+v", s.Outcomes)
	}
	if len(s.Lacks.Items) != 1 || s.Lacks.Items[0] != 3 || !s.Lacks.Result {
		t.Fatalf("lacks = %+v", s.Lacks)
	}
	e.result(r.ID, shaB)
	s = e.show(r.ID)
	if s.Lacks.Result || s.Run.Commit != shaB {
		t.Fatalf("after a result: %+v", s.Run)
	}
	if s.Acceptance[0].Outcome != "missing" || s.Acceptance[1].Outcome != "failed" || s.Acceptance[1].Commit != shaB || s.Acceptance[2].Outcome != "missing" {
		t.Fatalf("after a result for B: %+v", s.Acceptance)
	}
	if len(s.Lacks.Items) != 2 || s.Lacks.Items[0] != 1 || s.Lacks.Items[1] != 3 {
		t.Fatalf("lacks items = %v", s.Lacks.Items)
	}
	stale := []bool{}
	for _, o := range s.Outcomes {
		stale = append(stale, o.Stale)
	}
	if len(stale) != 3 || !stale[0] || stale[1] || !stale[2] {
		t.Errorf("stale = %v, want [true false true]", stale)
	}
}

func TestRunShowListsReportsAndTheHarnessesWord(t *testing.T) {
	e, r := showEnv(t)
	e.must("run.ask", map[string]any{"run": r.ID, "question": "Hide warnings?"}, nil)
	e.must("run.call", map[string]any{"run": r.ID, "choice": "yes", "reason": "the name says quiet"}, nil)
	e.must("run.finding", map[string]any{"run": r.ID, "check": "review", "level": "warning", "text": "Undocumented."}, nil)
	e.report(r.ID, 9, "passed", shaA)
	s := e.show(r.ID)
	if len(s.Asks) != 1 || s.Asks[0].Question != "Hide warnings?" || len(s.Calls) != 1 || s.Calls[0].Choice != "yes" || s.Calls[0].Reason != "the name says quiet" {
		t.Fatalf("reports = %+v %+v", s.Asks, s.Calls)
	}
	if len(s.Findings) != 1 || s.Findings[0].SaidBy != "harness" || s.Findings[0].Check != "review" || s.Findings[0].Level != "warning" {
		t.Fatalf("findings = %+v", s.Findings)
	}
	if len(s.Outcomes) != 1 || s.Outcomes[0].Item != 9 {
		t.Fatalf("outcomes = %+v", s.Outcomes)
	}
	for _, it := range s.Acceptance {
		if it.Outcome != "missing" {
			t.Errorf("an outcome for item 9 landed on %+v", it)
		}
	}
}

func TestRunShowKeepsTheRecordedRevision(t *testing.T) {
	e, r := showEnv(t)
	e.must("plan.set", map[string]any{"pursuit": "try-a-quiet-mode", "person": "ann", "reason": "reordered", "plan": jsonRaw(reorderedItems)}, nil)
	s := e.show(r.ID)
	if s.Run.PlanRevision != 1 || len(s.Acceptance) != 3 || s.Acceptance[1].Text != "it prints a line" {
		t.Fatalf("after the plan was revised: %+v", s)
	}
}

func TestRunShowOfAnUnknownRunIsBadRequest(t *testing.T) {
	e, _ := showEnv(t)
	before := e.counts()
	e.badRequest("run.show", map[string]any{"run": 999}, "999")
	if after := e.counts(); !equalInts(before, after) {
		t.Errorf("counts changed: %v -> %v", before, after)
	}
}

func TestRunShowWritesNothing(t *testing.T) {
	e, r := showEnv(t)
	e.report(r.ID, 1, "passed", shaA)
	e.must("run.ask", map[string]any{"run": r.ID, "question": "q"}, nil)
	e.settled()
	before := e.counts()
	e.show(r.ID)
	e.show(r.ID)
	if after := e.counts(); !equalInts(before, after) {
		t.Errorf("rows and events changed: %v -> %v", before, after)
	}
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
