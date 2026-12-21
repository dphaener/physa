//go:build linux || darwin

package runcli

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/dphaener/physa/client/run"
	"github.com/dphaener/physa/internal/command"
	"github.com/dphaener/physa/internal/engine"
	"github.com/dphaener/physa/internal/ideacli"
	"github.com/dphaener/physa/internal/proc"
)

// report is one of the five reports, as a command line without --run, and
// the table it is stored in ("" for a state, which is stored on the run).
type report struct {
	args  []string
	table string
}

// fiveReports are a good command line for each report.
var fiveReports = []report{
	{[]string{"run", "state", "blocked"}, ""},
	{[]string{"run", "ask", "Should quiet also hide warnings?"}, "run_asks"},
	{[]string{"run", "call", "hide warnings too", "--reason", "the flag's name says quiet"}, "run_calls"},
	{[]string{"run", "finding", "--check", "review", "--level", "warning", "The flag is not documented."}, "run_findings"},
	{[]string{"run", "outcome", "--item", "2", "--verdict", "passed", "--commit", shaA, "--by", "ci"}, "run_outcomes"},
}

// recorded says whether rep is stored on the run: one report in its table,
// or the state blocked on the run.
func (te *tenv) recorded(rep report, id int64) bool {
	te.t.Helper()
	if rep.table == "" {
		state, _ := te.runState(id)
		return state == "blocked"
	}
	return te.reports(rep.table, id) == 1
}

func with(args []string, more ...string) []string {
	return append(append([]string{}, args...), more...)
}

func runFlag(id int64) []string { return []string{"--run", strconv.FormatInt(id, 10)} }

func TestStateReports(t *testing.T) {
	te := newTest(t)
	id := te.newRun()
	if out := te.ok(with([]string{"run", "state", "blocked"}, runFlag(id)...)...); out != fmt.Sprintf("Recorded the state blocked on run %d.\n", id) {
		t.Errorf("text = %q", out)
	}
	var out run.Out
	decode(t, te.ok(with([]string{"run", "state", "working", "--json"}, runFlag(id)...)...), &out)
	if out.ID != id || out.State != "working" || out.Ended != "" {
		t.Errorf("--json = %+v, want run %d working and not ended", out, id)
	}
	if state, ended := te.runState(id); state != "working" || ended != "" {
		t.Errorf("stored state %q ended %q, want working and not ended", state, ended)
	}
	text := te.ok(with([]string{"run", "state", "error", "--reason", "the build broke"}, runFlag(id)...)...)
	if text != fmt.Sprintf("Recorded the state error on run %d, which ended it.\n", id) {
		t.Errorf("text = %q", text)
	}
	if state, ended := te.runState(id); state != "error" || ended == "" {
		t.Errorf("stored state %q ended %q, want error and ended", state, ended)
	}
	var reason string
	if err := te.db().QueryRow(`SELECT end_reason FROM runs WHERE id = ?`, id).Scan(&reason); err != nil || reason != "the build broke" {
		t.Errorf("end reason %q, %v", reason, err)
	}
}

func TestAskReports(t *testing.T) {
	te := newTest(t)
	id := te.newRun()
	want := fmt.Sprintf("Recorded ask 1 on run %d.\nIt waits in Needs you for a person's answer. For a run the engine started, the answer will be "+
		"the file answer-1.json in the directory of the run's spec file; physa run show %d shows the answer for any run.\n", id, id)
	if out := te.ok(with([]string{"run", "ask", "Should quiet also hide warnings?"}, runFlag(id)...)...); out != want {
		t.Errorf("text = %q, want %q", out, want)
	}
	var out run.ReportOut
	decode(t, te.ok(with([]string{"run", "ask", "And errors?", "--json"}, runFlag(id)...)...), &out)
	if out.ID != 2 || out.Stale || out.SaidBy != "" || !out.Waits {
		t.Errorf("--json = %+v", out)
	}
	// An ask on a run that has ended is stored and waits for nobody.
	te.result(id, shaA)
	want = fmt.Sprintf("Recorded ask 3 on run %d.\nThe run has ended, so nobody is asked.\n", id)
	if out := te.ok(with([]string{"run", "ask", "Too late?"}, runFlag(id)...)...); out != want {
		t.Errorf("text on an ended run = %q, want %q", out, want)
	}
	if n := te.reports("run_asks", id); n != 3 {
		t.Errorf("%d asks stored, want 3", n)
	}
	if q := te.text("run_asks", "question", id); q != "Too late?" {
		t.Errorf("stored ask %q", q)
	}
}

func TestCallReports(t *testing.T) {
	te := newTest(t)
	id := te.newRun()
	if out := te.ok(with([]string{"run", "call", "hide warnings too", "--reason", "quiet means quiet"}, runFlag(id)...)...); out != fmt.Sprintf("Recorded a call on run %d.\n", id) {
		t.Errorf("text = %q", out)
	}
	var out run.ReportOut
	decode(t, te.ok(with([]string{"run", "call", "keep errors", "--reason", "errors matter", "--json"}, runFlag(id)...)...), &out)
	if out.ID == 0 || out.Stale {
		t.Errorf("--json = %+v", out)
	}
	if n := te.reports("run_calls", id); n != 2 {
		t.Errorf("%d calls stored, want 2", n)
	}
	if c, r := te.text("run_calls", "choice", id), te.text("run_calls", "reason", id); c != "keep errors" || r != "errors matter" {
		t.Errorf("stored call %q, %q", c, r)
	}
}

func TestFindingReports(t *testing.T) {
	te := newTest(t)
	id := te.newRun()
	out := te.ok(with([]string{"run", "finding", "--check", "review", "--level", "warning", "Not documented."}, runFlag(id)...)...)
	if out != fmt.Sprintf("Recorded a finding on run %d, as the harness's word.\n", id) {
		t.Errorf("text = %q", out)
	}
	var rep run.ReportOut
	decode(t, te.ok(with([]string{"run", "finding", "--check", "lint", "--level", "error", "Unused import.", "--json"}, runFlag(id)...)...), &rep)
	if rep.ID == 0 || rep.SaidBy != "harness" {
		t.Errorf("--json = %+v, want said_by harness", rep)
	}
	if n := te.reports("run_findings", id); n != 2 {
		t.Errorf("%d findings stored, want 2", n)
	}
	got := []string{te.text("run_findings", "check_name", id), te.text("run_findings", "level", id), te.text("run_findings", "text", id), te.text("run_findings", "said_by", id)}
	if strings.Join(got, "|") != "lint|error|Unused import.|harness" {
		t.Errorf("stored finding %q", got)
	}
}

func TestOutcomeReports(t *testing.T) {
	te := newTest(t)
	id := te.newRun()
	out := te.ok(with([]string{"run", "outcome", "--item", "1", "--verdict", "failed", "--commit", shaA, "--by", "ci"}, runFlag(id)...)...)
	if out != fmt.Sprintf("Recorded the outcome failed on item 1 of run %d.\n", id) {
		t.Errorf("text before a result = %q", out)
	}
	te.result(id, shaA)
	out = te.ok(with([]string{"run", "outcome", "--item", "3", "--verdict", "judged", "--commit", shaB, "--by", "ann"}, runFlag(id)...)...)
	if out != fmt.Sprintf("Recorded the outcome judged on item 3 of run %d. It is stale: its commit is not the run's latest result's.\n", id) {
		t.Errorf("text for another commit = %q", out)
	}
	var rep run.ReportOut
	decode(t, te.ok(with([]string{"run", "outcome", "--item", "2", "--verdict", "passed", "--commit", shaA, "--by", "ci", "--json"}, runFlag(id)...)...), &rep)
	if rep.ID == 0 || rep.Stale {
		t.Errorf("--json for the result's commit = %+v, want not stale", rep)
	}
	decode(t, te.ok(with([]string{"run", "outcome", "--item", "2", "--verdict", "passed", "--commit", shaB, "--by", "ci", "--json"}, runFlag(id)...)...), &rep)
	if !rep.Stale {
		t.Errorf("--json for another commit = %+v, want stale", rep)
	}
	if n := te.reports("run_outcomes", id); n != 4 {
		t.Errorf("%d outcomes stored, want 4", n)
	}
	var item int
	var verdict, commit, by string
	if err := te.db().QueryRow(`SELECT item, verdict, commit_sha, vouched_by FROM run_outcomes WHERE run_id = ? ORDER BY id LIMIT 1 OFFSET 1`, id).
		Scan(&item, &verdict, &commit, &by); err != nil {
		t.Fatal(err)
	}
	if item != 3 || verdict != "judged" || commit != shaB || by != "ann" {
		t.Errorf("stored outcome %d %s %s %s", item, verdict, commit, by)
	}
}

// TestOutcomeUnderPhysaRunRecordsOnThatRunOnly is acceptance 2: with
// PHYSA_RUN set, run outcome records exactly one outcome on that run, and a
// second run gets none.
func TestOutcomeUnderPhysaRunRecordsOnThatRunOnly(t *testing.T) {
	te := newTest(t)
	first, second := te.newRun(), te.newRun()
	te.setenv("PHYSA_RUN", strconv.FormatInt(first, 10))
	te.ok("run", "outcome", "--item", "2", "--verdict", "passed", "--commit", shaA, "--by", "ci")
	if n := te.reports("run_outcomes", first); n != 1 {
		t.Errorf("%d outcomes on run %d, which PHYSA_RUN names; want 1", n, first)
	}
	if n := te.reports("run_outcomes", second); n != 0 {
		t.Errorf("%d outcomes on run %d; want 0", n, second)
	}
	var item int
	var verdict, commit, by string
	if err := te.db().QueryRow(`SELECT item, verdict, commit_sha, vouched_by FROM run_outcomes WHERE run_id = ?`, first).Scan(&item, &verdict, &commit, &by); err != nil {
		t.Fatal(err)
	}
	if item != 2 || verdict != "passed" || commit != shaA || by != "ci" {
		t.Errorf("stored outcome %d %s %s %s", item, verdict, commit, by)
	}
}

func TestRunFlagOverridesPhysaRun(t *testing.T) {
	te := newTest(t)
	first, second := te.newRun(), te.newRun()
	te.setenv("PHYSA_RUN", strconv.FormatInt(first, 10))
	for _, rep := range fiveReports {
		te.ok(with(rep.args, runFlag(second)...)...)
		if !te.recorded(rep, second) {
			t.Errorf("%q: not recorded on run %d, which --run names", rep.args, second)
		}
	}
	if n := te.count(`SELECT count(*) FROM run_outcomes WHERE run_id = ?`, first) + te.count(`SELECT count(*) FROM run_asks WHERE run_id = ?`, first) +
		te.count(`SELECT count(*) FROM run_calls WHERE run_id = ?`, first) + te.count(`SELECT count(*) FROM run_findings WHERE run_id = ?`, first); n != 0 {
		t.Errorf("%d reports on run %d, which only PHYSA_RUN names; want 0", n, first)
	}
	if state, _ := te.runState(first); state != "working" {
		t.Errorf("run %d's state is %q; want working", first, state)
	}
}

func TestEmptyPhysaRunIsNotSet(t *testing.T) {
	te := newTest(t)
	id := te.newRun()
	te.setenv("PHYSA_RUN", "")
	for _, rep := range fiveReports {
		errs := te.unchanged(rep.args...)
		wantIn(t, errs, "physa run "+rep.args[1]+": no run: set PHYSA_RUN or pass --run")
		te.ok(with(rep.args, runFlag(id)...)...)
		if !te.recorded(rep, id) {
			t.Errorf("%q --run %d: not recorded", rep.args, id)
		}
	}
}

// TestNoRunStartsNoEngine runs each report with neither --run nor PHYSA_RUN
// against a settings directory with no engine, whose Start fails the test.
func TestNoRunStartsNoEngine(t *testing.T) {
	tmp, err := os.MkdirTemp("", "px")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(tmp) })
	te := &tenv{t: t, tmp: tmp, genv: append(os.Environ(), "XDG_CONFIG_HOME="+filepath.Join(tmp, "git"))}
	repo := te.gitRepo(filepath.Join(tmp, "repo"))
	settings := filepath.Join(tmp, "config")
	e := &ideacli.Env{Proc: proc.State{Dir: repo, Wd: repo, Env: []string{"XDG_CONFIG_HOME=" + settings}}, Start: noStart(t), IsInteractive: func() bool { return false }}
	for _, rep := range fiveReports {
		code, out, errs := execute(e, rep.args...)
		if code == 0 || out != "" {
			t.Errorf("%q: code %d, stdout %q; want non-zero and nothing", rep.args, code, out)
		}
		want := "physa run " + rep.args[1] + ": no run: set PHYSA_RUN or pass --run\n"
		if errs != want {
			t.Errorf("%q: stderr %q, want %q", rep.args, errs, want)
		}
	}
	p, err := engine.PathsIn(filepath.Join(settings, "physa"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p.Socket); !os.IsNotExist(err) {
		t.Errorf("the settings directory holds a socket afterwards: %v", err)
	}
	if _, err := os.Stat(settings); !os.IsNotExist(err) {
		t.Errorf("the settings directory was made: %v", err)
	}
}

func TestBadRunNamesItsSource(t *testing.T) {
	te := newTest(t)
	id := te.newRun()
	te.setenv("PHYSA_RUN", strconv.FormatInt(id, 10))
	for _, bad := range []string{"abc", "0", "-1", "1.5", " 1", "99999999999999999999"} {
		errs := te.unchanged("run", "ask", "Hello?", "--run="+bad)
		wantIn(t, errs, fmt.Sprintf("physa run ask: --run is %q", bad), "whole number of at least 1")
		if strings.Contains(errs, "PHYSA_RUN") || strings.Contains(errs, "usage:") {
			t.Errorf("--run=%q: %q names PHYSA_RUN or prints help", bad, errs)
		}
	}
	for _, bad := range []string{"abc", "0", "-1", "1.5"} {
		te.setenv("PHYSA_RUN", bad)
		errs := te.unchanged("run", "ask", "Hello?")
		wantIn(t, errs, fmt.Sprintf("physa run ask: PHYSA_RUN is %q", bad), "whole number of at least 1")
		if strings.Contains(errs, "--run") || strings.Contains(errs, "usage:") {
			t.Errorf("PHYSA_RUN=%q: %q names --run or prints help", bad, errs)
		}
	}
}

// TestBadUsage gives each report missing, surplus and empty arguments and
// flags, with PHYSA_RUN naming a real run: each prints the command's help,
// exits 2 and stores nothing.
func TestBadUsage(t *testing.T) {
	te := newTest(t)
	te.setenv("PHYSA_RUN", strconv.FormatInt(te.newRun(), 10))
	outcome := func(drop string, more ...string) []string {
		args := []string{"run", "outcome"}
		for _, kv := range [][2]string{{"--item", "2"}, {"--verdict", "passed"}, {"--commit", shaA}, {"--by", "ci"}} {
			if kv[0] != drop {
				args = append(args, kv[0], kv[1])
			}
		}
		return append(args, more...)
	}
	for _, args := range [][]string{
		{"run"},
		{"run", "state"}, {"run", "state", ""}, {"run", "state", "done", "blocked"}, {"run", "state", "error", "--reason", ""},
		{"run", "ask"}, {"run", "ask", ""}, {"run", "ask", "one", "two"},
		{"run", "call", "a choice"}, {"run", "call", "", "--reason", "why"}, {"run", "call", "a choice", "--reason", ""}, {"run", "call", "--reason", "why"},
		{"run", "call", "a", "b", "--reason", "why"},
		{"run", "finding", "--level", "warning", "text"}, {"run", "finding", "--check", "review", "text"}, {"run", "finding", "--check", "review", "--level", "warning"},
		{"run", "finding", "--check", "review", "--level", "warning", ""}, {"run", "finding", "--check", "", "--level", "warning", "text"},
		outcome("--item"), outcome("--verdict"), outcome("--commit"), outcome("--by"), outcome("", "extra"),
		outcome("--item", "--item", "two"), outcome("--item", "--item", "2.5"), outcome("--item", "--item", "-2"), outcome("--item", "--item", ""),
		outcome("--by", "--by", ""), outcome("", "--run", ""),
	} {
		code, out, errs := te.run(args...)
		if code != 2 || out != "" || !strings.HasPrefix(errs, "usage: physa run") {
			t.Errorf("%q: code %d, stdout %q, stderr %q; want 2 and the help", args, code, out, errs)
		}
	}
	for _, table := range reportTables {
		if n := te.count("SELECT count(*) FROM " + table); n != 0 {
			t.Errorf("%d rows in %s; want 0", n, table)
		}
	}
	if n := te.count(`SELECT count(*) FROM runs WHERE state <> 'working'`); n != 0 {
		t.Errorf("%d runs changed state; want 0", n)
	}
}

// TestEngineRefusals shows every refusal the engine gives a report, with a
// non-zero exit and nothing stored.
func TestEngineRefusals(t *testing.T) {
	te := newTest(t)
	id := te.newRun()
	te.setenv("PHYSA_RUN", strconv.FormatInt(id, 10))
	good := func(more ...string) []string {
		return with([]string{"run", "outcome", "--item", "2", "--verdict", "passed", "--commit", shaA, "--by", "ci"}, more...)
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{good("--run", "99"), "physa run outcome: no run has the id 99"},
		{[]string{"run", "ask", "Hello?", "--run", "99"}, "physa run ask: no run has the id 99"},
		{[]string{"run", "state", "done", "--run", "99"}, "physa run state: no run has the id 99"},
		{[]string{"run", "outcome", "--item", "2", "--verdict", "great", "--commit", shaA, "--by", "ci"}, `the verdict "great" is not passed, failed or judged`},
		{[]string{"run", "outcome", "--item", "2", "--verdict", "passed", "--commit", "0123abc", "--by", "ci"}, `the commit "0123abc" is not a full sha`},
		{[]string{"run", "outcome", "--item", "0", "--verdict", "passed", "--commit", shaA, "--by", "ci"}, "the item 0 is not an acceptance item's place"},
		{[]string{"run", "state", "asleep"}, `the state "asleep" is not working, blocked, done or error`},
		{[]string{"run", "state", "blocked", "--reason", "waiting"}, `a reason goes with the state error, not "blocked"`},
		{[]string{"run", "finding", "--check", " ", "--level", "warning", "text"}, "is missing"},
	} {
		errs := te.unchanged(c.args...)
		wantIn(t, errs, c.want)
		if strings.Contains(errs, "usage:") {
			t.Errorf("%q: a refusal printed the help: %q", c.args, errs)
		}
	}
	// A state after the run has ended: after a result, and after an error.
	te.result(id, shaA)
	errs := te.unchanged("run", "state", "done")
	wantIn(t, errs, fmt.Sprintf("physa run state: the run %d has ended", id), "it takes no further state")
	te.unchanged("run", "state", "error", "--reason", "late")
	other := te.newRun()
	te.ok("run", "state", "error", "--reason", "the build broke", "--run", strconv.FormatInt(other, 10))
	errs = te.unchanged("run", "state", "working", "--run", strconv.FormatInt(other, 10))
	wantIn(t, errs, fmt.Sprintf("the run %d has ended", other), "it takes no further state")
}

func TestAgentSessionStillRecords(t *testing.T) {
	te := newTest(t)
	id := te.newRun()
	te.setenv("CLAUDECODE", "1")
	te.setenv("CLAUDE_CODE_SESSION_ID", "a-session")
	te.setenv("PHYSA_RUN", strconv.FormatInt(id, 10))
	for _, rep := range fiveReports {
		te.ok(rep.args...)
		if !te.recorded(rep, id) {
			t.Errorf("%q in an agent's session: not recorded", rep.args)
		}
	}
}

// TestLinkedWorktreeReportLands reports from inside a linked worktree of the
// repo: the report lands on the run, in the repo's one store.
func TestLinkedWorktreeReportLands(t *testing.T) {
	te := newTest(t)
	id := te.newRun()
	wt := filepath.Join(te.tmp, "wt")
	te.git(te.repo, "worktree", "add", "-q", wt)
	inside := filepath.Join(wt, "sub")
	if err := os.Mkdir(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	te.e.Proc.Dir, te.e.Proc.Wd = inside, inside
	te.setenv("PHYSA_RUN", strconv.FormatInt(id, 10))
	for _, rep := range fiveReports {
		te.ok(rep.args...)
		if !te.recorded(rep, id) {
			t.Errorf("%q from a linked worktree: not recorded on run %d", rep.args, id)
		}
	}
}

func TestNewlinesAreStoredUnchanged(t *testing.T) {
	te := newTest(t)
	id := te.newRun()
	te.setenv("PHYSA_RUN", strconv.FormatInt(id, 10))
	ask := "Should quiet hide warnings?\n## Lacks\n- item 1"
	reason := "the flag says quiet\r\nand\tthat is all"
	text := "Not documented.\n\nOutcomes\n  item 2 passed"
	te.ok("run", "ask", ask)
	te.ok("run", "call", "hide them", "--reason", reason)
	te.ok("run", "finding", "--check", "review", "--level", "warning", text)
	for _, c := range [][3]string{{"run_asks", "question", ask}, {"run_calls", "reason", reason}, {"run_findings", "text", text}} {
		if got := te.text(c[0], c[1], id); got != c[2] {
			t.Errorf("stored %s.%s = %q, want %q", c[0], c[1], got, c[2])
		}
	}
}

// TestUsageNamesEveryFlag ties each leaf's usage line to its flags.
func TestUsageNamesEveryFlag(t *testing.T) {
	root := command.New("physa", "", nil, nil, commandsFor(&ideacli.Env{})...)
	if problems := command.Drift(root); len(problems) > 0 {
		t.Errorf("usage drift:\n%s", strings.Join(problems, "\n"))
	}
}
