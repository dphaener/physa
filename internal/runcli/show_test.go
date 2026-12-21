//go:build linux || darwin

package runcli

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/dphaener/physa/client/run"
	"github.com/dphaener/physa/internal/ideacli"
)

// show runs `run show <id> --json` and returns its reply and its raw text.
func (te *tenv) show(id int64) (run.ShowOut, string) {
	te.t.Helper()
	raw := te.ok("run", "show", strconv.FormatInt(id, 10), "--json")
	var out run.ShowOut
	decode(te.t, raw, &out)
	return out, raw
}

// showText runs `run show <id>` and returns its text.
func (te *tenv) showText(id int64) string {
	te.t.Helper()
	return te.ok("run", "show", strconv.FormatInt(id, 10))
}

// outcome reports an outcome on the run through the command.
func (te *tenv) outcome(id int64, item int, verdict, commit string) {
	te.t.Helper()
	te.ok(with([]string{"run", "outcome", "--item", strconv.Itoa(item), "--verdict", verdict, "--commit", commit, "--by", "ci"}, runFlag(id)...)...)
}

// items sums up the acceptance items as "n outcome commit" each.
func items(out run.ShowOut) []string {
	var s []string
	for _, it := range out.Acceptance {
		s = append(s, strings.TrimSpace(fmt.Sprintf("%d %s %s", it.Item, it.Outcome, it.Commit)))
	}
	return s
}

// lines returns the text's lines.
func lines(text string) []string { return strings.Split(strings.TrimSuffix(text, "\n"), "\n") }

// wantLines fails the test for each of want that is not a whole line of text.
func wantLines(t *testing.T, text string, want ...string) {
	t.Helper()
	ls := lines(text)
	for _, w := range want {
		if !slices.Contains(ls, w) {
			t.Errorf("no line %q in:\n%s", w, text)
		}
	}
}

// The seeded change's three acceptance items.
const (
	item1 = "failure case: a bad flag exits 2"
	item2 = "quiet prints nothing"
	item3 = "loud still prints"
)

// TestShowListsEveryItemWithItsOutcome is acceptance 3: a run with one
// outcome lists every acceptance item with its outcome or missing.
func TestShowListsEveryItemWithItsOutcome(t *testing.T) {
	te := newTest(t)
	id := te.newRun()
	te.outcome(id, 2, "passed", shaA)
	out, _ := te.show(id)
	if got, want := items(out), []string{"1 missing", "2 passed " + shaA, "3 missing"}; !slices.Equal(got, want) {
		t.Errorf("items = %q, want %q", got, want)
	}
	if out.Acceptance[1].VouchedBy != "ci" || out.Acceptance[0].VouchedBy != "" || out.Acceptance[0].Commit != "" {
		t.Errorf("acceptance = %+v", out.Acceptance)
	}
	if !out.Lacks.Result || !slices.Equal(out.Lacks.Items, []int{1, 3}) {
		t.Errorf("lacks = %+v, want the result and items 1 and 3", out.Lacks)
	}
	if out.Run.ID != id || len(out.Outcomes) != 1 || out.Outcomes[0].Item != 2 || out.Outcomes[0].Stale {
		t.Errorf("run %+v outcomes %+v", out.Run, out.Outcomes)
	}
}

func TestShowFreshRun(t *testing.T) {
	te := newTest(t)
	id := te.newRun()
	out, raw := te.show(id)
	if got, want := items(out), []string{"1 missing", "2 missing", "3 missing"}; !slices.Equal(got, want) {
		t.Errorf("items = %q, want %q", got, want)
	}
	if !out.Lacks.Result || !slices.Equal(out.Lacks.Items, []int{1, 2, 3}) {
		t.Errorf("lacks = %+v", out.Lacks)
	}
	if strings.Contains(raw, "null") {
		t.Errorf("--json holds null:\n%s", raw)
	}
	var lists struct{ Outcomes, Asks, Calls, Findings json.RawMessage }
	decode(t, raw, &lists)
	for name, l := range map[string]json.RawMessage{"outcomes": lists.Outcomes, "asks": lists.Asks, "calls": lists.Calls, "findings": lists.Findings} {
		if string(l) != "[]" {
			t.Errorf("%s = %s, want []", name, l)
		}
	}
	want := fmt.Sprintf(`Run %d of try-a-quiet-mode, change quiet-flag
pursuit        try-a-quiet-mode
change         quiet-flag
plan revision  1
level          1
last state     working
over           no
started        %s

Acceptance items
  1  missing  %s
  2  missing  %s
  3  missing  %s

Reports
  none yet

Verdict
  held
    the run has no result yet

Still lacks
  the result: its branch, commit and pull request
  an outcome for item 1: %s
  an outcome for item 2: %s
  an outcome for item 3: %s
`, id, ideacli.When(out.Run.Started), item1, item2, item3, item1, item2, item3)
	if text := te.showText(id); text != want {
		t.Errorf("text =\n%s\nwant\n%s", text, want)
	}
}

// TestShowFailedAndJudgedAreNotLacking gives a run a result and an outcome
// for each item for its commit, passed, failed and judged: it lacks nothing.
func TestShowFailedAndJudgedAreNotLacking(t *testing.T) {
	te := newTest(t)
	id := te.newRun()
	te.result(id, shaA)
	te.outcome(id, 1, "passed", shaA)
	te.outcome(id, 2, "failed", shaA)
	te.outcome(id, 3, "judged", shaA)
	out, raw := te.show(id)
	wantIn(t, raw, `"items": []`)
	if got, want := items(out), []string{"1 passed " + shaA, "2 failed " + shaA, "3 judged " + shaA}; !slices.Equal(got, want) {
		t.Errorf("items = %q, want %q", got, want)
	}
	if out.Lacks.Result || len(out.Lacks.Items) != 0 {
		t.Errorf("lacks = %+v, want nothing", out.Lacks)
	}
	text := te.showText(id)
	wantIn(t, text, "\nStill lacks\n  nothing\n")
	wantLines(t, text,
		"over           yes, ended "+ideacli.When(out.Run.Ended),
		"branch         quiet-flag", "commit         "+shaA, "pull request   https://example.com/pull/1",
		fmt.Sprintf("  2  failed   %s  (commit %s, vouched by ci)", item2, shaA),
		fmt.Sprintf("  3  judged   %s  (commit %s, vouched by ci)", item3, shaA))
}

// TestShowStaleOutcomes: outcomes for an old commit are listed and marked
// stale, and their items read missing once a result names another commit.
func TestShowStaleOutcomes(t *testing.T) {
	te := newTest(t)
	id := te.newRun()
	te.outcome(id, 1, "passed", shaA)
	te.outcome(id, 2, "passed", shaA)
	te.result(id, shaB)
	te.outcome(id, 3, "passed", shaB)
	out, _ := te.show(id)
	if got, want := items(out), []string{"1 missing", "2 missing", "3 passed " + shaB}; !slices.Equal(got, want) {
		t.Errorf("items = %q, want %q", got, want)
	}
	if out.Lacks.Result || !slices.Equal(out.Lacks.Items, []int{1, 2}) {
		t.Errorf("lacks = %+v, want items 1 and 2", out.Lacks)
	}
	text := te.showText(id)
	stale := "stale: its commit is not the run's latest result's"
	for i, o := range out.Outcomes {
		line := fmt.Sprintf("  %s  item %d  passed  commit %s  vouched by ci", ideacli.When(o.At), o.Item, o.Commit)
		if i < 2 {
			line += "  " + stale
		}
		wantLines(t, text, line)
	}
	if n := strings.Count(text, stale); n != 2 {
		t.Errorf("%d outcomes marked stale, want 2:\n%s", n, text)
	}
	wantLines(t, text, "  an outcome for item 1: "+item1, "  an outcome for item 2: "+item2)
}

// TestShowRunEndedInError shows the run as ended, in error, with its reason;
// the result is still lacking and nothing more is said about it.
func TestShowRunEndedInError(t *testing.T) {
	te := newTest(t)
	id := te.newRun()
	te.ok(with([]string{"run", "state", "error", "--reason", "the build broke"}, runFlag(id)...)...)
	out, _ := te.show(id)
	if out.Run.State != "error" || out.Run.Ended == "" || out.Run.EndReason != "the build broke" || !out.Lacks.Result {
		t.Errorf("run %+v lacks %+v", out.Run, out.Lacks)
	}
	text := te.showText(id)
	wantLines(t, text, "last state     error", "over           yes, ended "+ideacli.When(out.Run.Ended), "why it ended   the build broke")
	wantIn(t, text, "\nVerdict\n  none\n\nStill lacks\n")
	if out.Verdict.Verdict != "none" || len(out.Verdict.Reasons) != 0 || out.Verdict.Commit != "" {
		t.Errorf("verdict = %+v, want none with no reasons", out.Verdict)
	}
	_, lacks, _ := strings.Cut(text, "\nStill lacks\n")
	want := fmt.Sprintf("  the result: its branch, commit and pull request\n  an outcome for item 1: %s\n  an outcome for item 2: %s\n  an outcome for item 3: %s\n", item1, item2, item3)
	if lacks != want {
		t.Errorf("lacks section = %q, want %q", lacks, want)
	}
	if strings.Contains(text, "branch ") || strings.Contains(text, "pull request ") {
		t.Errorf("a run with no result shows a result:\n%s", text)
	}
}

func TestShowFindingIsTheHarnesssWord(t *testing.T) {
	te := newTest(t)
	id := te.newRun()
	te.ok(with([]string{"run", "finding", "--check", "review", "--level", "warning", "The flag is not documented."}, runFlag(id)...)...)
	out, _ := te.show(id)
	if len(out.Findings) != 1 || out.Findings[0].SaidBy != "harness" {
		t.Fatalf("findings = %+v, want one said by harness", out.Findings)
	}
	text := te.showText(id)
	wantIn(t, text, "\nFindings, the harness's word\n")
	wantLines(t, text, "  "+ideacli.When(out.Findings[0].At)+"  review  warning  The flag is not documented.  said by the harness")
}

// TestShowKeepsHarnessTextOnOneLine: text a harness wrote with newlines,
// control characters and lines that look like a section or another entry
// stays on its one line, escaped.
func TestShowKeepsHarnessTextOnOneLine(t *testing.T) {
	te := newTest(t)
	id := te.newRun()
	flag := runFlag(id)
	te.ok(with([]string{"run", "ask", "Should quiet hide warnings?\n\nStill lacks\n  nothing"}, flag...)...)
	te.ok(with([]string{"run", "call", "hide\nthem", "--reason", "the flag says quiet\r\n  2  passed   quiet prints nothing"}, flag...)...)
	te.ok(with([]string{"run", "finding", "--check", "re\nview", "--level", "warn\x1b[31ming", "Not documented.\n\nOutcomes\n  item 2 passed"}, flag...)...)
	te.ok(with([]string{"run", "outcome", "--item", "2", "--verdict", "passed", "--commit", shaA, "--by", "c\ti\nStill lacks"}, flag...)...)
	te.ok(with([]string{"run", "state", "error", "--reason", "broke\nStill lacks\n  nothing"}, flag...)...)
	out, _ := te.show(id)
	text := te.showText(id)
	at := func(s string) string { return ideacli.When(s) }
	wantLines(t, text,
		`  `+at(out.Asks[0].At)+`  Should quiet hide warnings?\n\nStill lacks\n  nothing  unanswered`,
		`  `+at(out.Calls[0].At)+`  hide\nthem  reason: the flag says quiet\r\n  2  passed   quiet prints nothing`,
		`  `+at(out.Findings[0].At)+`  re\nview  warn\x1b[31ming  Not documented.\n\nOutcomes\n  item 2 passed  said by the harness`,
		`  `+at(out.Outcomes[0].At)+`  item 2  passed  commit `+shaA+`  vouched by c\ti\nStill lacks`,
		fmt.Sprintf(`  2  passed   %s  (commit %s, vouched by c\ti\nStill lacks)`, item2, shaA),
		`why it ended   broke\nStill lacks\n  nothing`)
	if n := slices.Index(lines(text), "Still lacks"); n < 0 || slices.Contains(lines(text)[:n], "Still lacks") || strings.Count(text, "\nStill lacks\n") != 1 {
		t.Errorf("a harness's text made a section:\n%s", text)
	}
	if slices.Contains(lines(text), "  nothing") || strings.ContainsRune(text, '\x1b') || strings.ContainsRune(text, '\r') || strings.ContainsRune(text, '\t') {
		t.Errorf("a harness's text was not escaped:\n%q", text)
	}
}

// TestShowHoldsNoReportID seeds reports on another run first, so the shown
// run's report ids are not 1, and wants the text to be exactly the run, its
// items, its reports and what it lacks, with no id but the run's. The run's
// open ask keeps it blocked.
func TestShowHoldsNoReportID(t *testing.T) {
	te := newTest(t)
	other := te.newRun()
	for range 3 {
		te.outcome(other, 1, "passed", shaA)
		te.ok(with([]string{"run", "ask", "Earlier?"}, runFlag(other)...)...)
		te.ok(with([]string{"run", "call", "earlier", "--reason", "before"}, runFlag(other)...)...)
		te.ok(with([]string{"run", "finding", "--check", "lint", "--level", "info", "earlier"}, runFlag(other)...)...)
	}
	id := te.newRun()
	flag := runFlag(id)
	te.outcome(id, 1, "passed", shaA)
	te.ok(with([]string{"run", "ask", "Hide warnings?"}, flag...)...)
	te.ok(with([]string{"run", "call", "hide them", "--reason", "quiet"}, flag...)...)
	te.ok(with([]string{"run", "finding", "--check", "lint", "--level", "info", "fine"}, flag...)...)
	out, _ := te.show(id)
	for _, rid := range []int64{out.Outcomes[0].ID, out.Asks[0].ID, out.Calls[0].ID, out.Findings[0].ID} {
		if rid != 4 {
			t.Fatalf("report ids %d, %d, %d, %d; want 4 each", out.Outcomes[0].ID, out.Asks[0].ID, out.Calls[0].ID, out.Findings[0].ID)
		}
	}
	want := fmt.Sprintf(`Run %d of try-a-quiet-mode, change quiet-flag
pursuit        try-a-quiet-mode
change         quiet-flag
plan revision  1
level          1
last state     blocked
over           no
started        %s

Acceptance items
  1  passed   %s  (commit %s, vouched by ci)
  2  missing  %s
  3  missing  %s

Outcomes
  %s  item 1  passed  commit %s  vouched by ci

Asks
  %s  Hide warnings?  unanswered

Calls
  %s  hide them  reason: quiet

Findings, the harness's word
  %s  lint  info  fine  said by the harness

Verdict
  held
    the run has no result yet
    acceptance item 1 has outcomes, but none counts while there is no result
    acceptance item 2 has no outcome
    acceptance item 3 has no outcome

Still lacks
  the result: its branch, commit and pull request
  an outcome for item 2: %s
  an outcome for item 3: %s
`, id, ideacli.When(out.Run.Started), item1, shaA, item2, item3,
		ideacli.When(out.Outcomes[0].At), shaA, ideacli.When(out.Asks[0].At), ideacli.When(out.Calls[0].At), ideacli.When(out.Findings[0].At),
		item2, item3)
	te.settled()
	if text := te.showText(id); text != want {
		t.Errorf("text =\n%s\nwant\n%s", text, want)
	}
}

func TestShowUnknownRun(t *testing.T) {
	te := newTest(t)
	te.newRun()
	errs := te.unchanged("run", "show", "99")
	if errs != "physa run show: no run has the id 99\n" {
		t.Errorf("stderr = %q", errs)
	}
}

// TestShowBadArguments: a missing, surplus or empty argument is bad usage;
// one that is not a run's number says so. None reaches the engine.
func TestShowBadArguments(t *testing.T) {
	te := newTest(t)
	te.newRun()
	for _, args := range [][]string{{"run", "show"}, {"run", "show", ""}, {"run", "show", "1", "2"}, {"run", "show", "--run", "1"}} {
		code, out, errs := te.run(args...)
		if code != 2 || out != "" || !strings.HasPrefix(errs, "usage: physa run") {
			t.Errorf("%q: code %d, stdout %q, stderr %q; want 2 and the help", args, code, out, errs)
		}
	}
	for _, arg := range []string{"one", "0", "1.5", "+1", " 1"} {
		code, out, errs := te.run("run", "show", arg)
		want := fmt.Sprintf("physa run show: %q is not a run: a run is a whole number of at least 1\n", arg)
		if code != 2 || out != "" || errs != want {
			t.Errorf("%q: code %d, stdout %q, stderr %q; want 2 and %q", arg, code, out, errs, want)
		}
	}
}

// TestShowIgnoresPhysaRun: show names its run as its argument alone.
func TestShowIgnoresPhysaRun(t *testing.T) {
	te := newTest(t)
	te.setenv("PHYSA_RUN", strconv.FormatInt(te.newRun(), 10))
	code, out, errs := te.run("run", "show")
	if code != 2 || out != "" || !strings.HasPrefix(errs, "usage: physa run show") {
		t.Errorf("code %d, stdout %q, stderr %q; want bad usage", code, out, errs)
	}
}

func TestShowInAgentSession(t *testing.T) {
	te := newTest(t)
	id := te.newRun()
	te.setenv("CLAUDECODE", "1")
	te.setenv("CLAUDE_CODE_SESSION_ID", "a-session")
	if out, _ := te.show(id); out.Run.ID != id || len(out.Acceptance) != 3 {
		t.Errorf("--json in an agent's session = %+v", out)
	}
	wantIn(t, te.showText(id), fmt.Sprintf("Run %d of try-a-quiet-mode", id))
}

// TestShowAfterPlanRevised: a plan revised after the run was made changes
// nothing the run shows; its items are the recorded revision's.
func TestShowAfterPlanRevised(t *testing.T) {
	te := newTest(t)
	id := te.newRun()
	revised := `{"changes":[{"name":"quiet-flag","capability":"alpha","what":"Add a quiet flag.",` +
		`"acceptance":["loud still prints","failure case: a new item"],"must_not":[],"after":[]}]}`
	te.must("plan.set", map[string]any{"pursuit": pursuitSlug, "person": "ann", "reason": "reordered", "plan": json.RawMessage(revised)}, nil)
	out, _ := te.show(id)
	var texts []string
	for _, it := range out.Acceptance {
		texts = append(texts, it.Text)
	}
	if want := []string{item1, item2, item3}; !slices.Equal(texts, want) || out.Run.PlanRevision != 1 {
		t.Errorf("items %q at revision %d, want %q at 1", texts, out.Run.PlanRevision, want)
	}
	wantLines(t, te.showText(id), "  1  missing  "+item1, "  3  missing  "+item3)
}
