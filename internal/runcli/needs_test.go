//go:build linux || darwin

package runcli

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dphaener/physa/client"
	"github.com/dphaener/physa/client/run"
	"github.com/dphaener/physa/internal/ideacli"
	"github.com/dphaener/physa/internal/repos"
)

// itoa writes a run's or an ask's number as a command line takes it.
func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// startAny runs physa run start on the seeded change with --json and returns
// the run it started, at whatever level the binding meets.
func (te *tenv) startAny() run.Out {
	te.t.Helper()
	var out run.Out
	decode(te.t, te.ok("run", "start", pursuitSlug, changeName, "--json"), &out)
	if out.ID == 0 || out.Ended != "" {
		te.t.Fatalf("run start = %+v", out)
	}
	return out
}

// live starts a run of the seeded change whose harness reports working and
// then waits until it is ended, and returns the run and its process's pid
// once the working state is stored.
func (te *tenv) live(h *harness) (run.Out, int) {
	te.t.Helper()
	te.bind(h.script("start.sh", working+wait), "exit 1", "")
	r := te.start()
	pid := h.pid(r.ID)
	te.waitStates(r.ID, "working")
	return r, pid
}

// askOn records an ask on the run through physa run ask, as the run's
// harness would, and returns its number.
func (te *tenv) askOn(id int64, text string) int64 {
	te.t.Helper()
	var out run.ReportOut
	decode(te.t, te.ok("run", "ask", text, "--run", itoa(id), "--json"), &out)
	if out.ID == 0 {
		te.t.Fatalf("run ask = %+v", out)
	}
	return out.ID
}

// needs is what physa needs-you --json lists.
func (te *tenv) needs() []client.NeedsYouItem {
	te.t.Helper()
	var out client.NeedsYouOut
	decode(te.t, te.ok("needs-you", "--json"), &out)
	if out.Items == nil {
		te.t.Fatal("needs-you --json gave no items list")
	}
	return out.Items
}

// needsOf keeps the items that name the run.
func needsOf(items []client.NeedsYouItem, id int64) []client.NeedsYouItem {
	var out []client.NeedsYouItem
	for _, it := range items {
		if it.Run == id {
			out = append(out, it)
		}
	}
	return out
}

// answerRow is an ask's answer as the store holds it.
type answerRow struct{ answer, by, at sql.NullString }

// answerOf reads the ask's answer columns from the store.
func (te *tenv) answerOf(ask int64) answerRow {
	te.t.Helper()
	var s answerRow
	if err := te.db().QueryRow(`SELECT answer, answered_by, answered_at FROM run_asks WHERE id = ?`, ask).Scan(&s.answer, &s.by, &s.at); err != nil {
		te.t.Fatal(err)
	}
	return s
}

// unanswered fails the test when the ask has an answer stored.
func (te *tenv) unanswered(ask int64) {
	te.t.Helper()
	if s := te.answerOf(ask); s.answer.Valid || s.by.Valid || s.at.Valid {
		te.t.Errorf("ask %d has an answer stored: %+v", ask, s)
	}
}

// answerFile is the path of the ask's answer file in the run's directory.
func (te *tenv) answerFile(id, ask int64) string {
	te.t.Helper()
	store, err := repos.StoreDir(te.repo, te.genv)
	if err != nil {
		te.t.Fatal(err)
	}
	return filepath.Join(store, "runs", itoa(id), fmt.Sprintf("answer-%d.json", ask))
}

// noFile fails the test when path exists.
func noFile(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("%s exists (%v); want none", path, err)
	}
}

// items counts the run's Needs you rows of kind; open counts only those not
// done.
func (te *tenv) items(id int64, kind string, open bool) int {
	te.t.Helper()
	q := `SELECT count(*) FROM needs_you WHERE run_id = ? AND kind = ?`
	if open {
		q += ` AND done_at IS NULL`
	}
	return te.count(q, id, kind)
}

// TestAskBlocksAndShowsInNeedsYou is acceptance 2 through the engine: with a
// fake run live, physa run ask leaves the run blocked in the store, and
// physa needs-you lists the ask with its run, change, number and how to
// answer it.
func TestAskBlocksAndShowsInNeedsYou(t *testing.T) {
	te := newTest(t)
	h := te.newHarness()
	r, pid := te.live(h)
	out := te.ok("run", "ask", "Should quiet hide warnings?", "--run", itoa(r.ID))
	want := fmt.Sprintf("Recorded ask 1 on run %d.\nIt waits in Needs you for a person's answer. For a run the engine started, the answer will be "+
		"the file answer-1.json in the directory of the run's spec file; physa run show %d shows the answer for any run.\n", r.ID, r.ID)
	if out != want {
		t.Errorf("run ask printed %q, want %q", out, want)
	}
	if state, ended := te.runState(r.ID); state != "blocked" || ended != "" {
		t.Errorf("stored run: state %q, ended %q; want blocked and not ended", state, ended)
	}
	if n := te.items(r.ID, "ask", true); n != 1 {
		t.Errorf("%d open ask items stored, want 1", n)
	}
	items := te.needs()
	if len(items) != 1 {
		t.Fatalf("needs-you lists %+v; want the one ask", items)
	}
	it := items[0]
	if it.Kind != "ask" || it.Run != r.ID || it.Change != changeName || it.Pursuit != pursuitSlug || it.Ask != 1 ||
		it.Person != "ann" || it.Text != "Should quiet hide warnings?" || it.HowTo != "physa run answer 1 <text>" || it.At == "" {
		t.Errorf("needs-you's ask = %+v", it)
	}
	text := te.ok("needs-you")
	wantIn(t, text, "An ask\n", "pursuit      "+pursuitSlug+"\n", "change       "+changeName+"\n", fmt.Sprintf("run          %d\n", r.ID),
		"ask          1\n", "text         Should quiet hide warnings?\n", "answer with  physa run answer 1 <text>\n")
	te.ok("run", "stop", itoa(r.ID))
	waitGone(t, pid)
}

// TestAnswerIsWrittenAsAFile is acceptance 3 through the engine: physa run
// answer stores the answer with who and when and writes it as
// answer-<ask>.json, mode 0600, in the run's directory, both in a repo with
// no asks command and in one whose asks and outcome commands leave a mark
// file if they ever run; neither mark is ever made.
func TestAnswerIsWrittenAsAFile(t *testing.T) {
	te := newTest(t)
	h := te.newHarness()
	marks := []string{h.path("mark-asks"), h.path("mark-outcome")}
	for _, c := range []struct{ name, report string }{
		{"no asks command", ""},
		{"asks and outcome commands bound", fmt.Sprintf("[report]\nasks = %q\noutcome = %q\n", "touch "+marks[0], "touch "+marks[1])},
	} {
		start := h.script("start.sh", working+wait)
		put(t, te.repo, ".physa/harness.toml", fmt.Sprintf("[run]\nstart = %q\nresult = %q\n", start, "exit 1")+c.report)
		r := te.startAny()
		pid := h.pid(r.ID)
		te.waitStates(r.ID, "working")
		ask := te.askOn(r.ID, "Should quiet hide warnings?")
		te.ok("run", "outcome", "--item", "1", "--verdict", "passed", "--commit", shaA, "--by", "ci", "--run", itoa(r.ID))

		out := te.ok("run", "answer", itoa(ask), "Yes, hide them.")
		want := fmt.Sprintf("Answered ask %d on run %d as cy.\nA run the engine started gets the answer as answer-%d.json in the directory of its spec file.\n", ask, r.ID, ask)
		if out != want {
			t.Errorf("%s: run answer printed %q, want %q", c.name, out, want)
		}
		path := te.answerFile(r.ID, ask)
		var f struct {
			Run        int64  `json:"run"`
			Ask        int64  `json:"ask"`
			Question   string `json:"question"`
			Answer     string `json:"answer"`
			AnsweredBy string `json:"answered_by"`
			AnsweredAt string `json:"answered_at"`
		}
		if err := json.Unmarshal([]byte(waitFile(t, path)), &f); err != nil {
			t.Fatalf("%s: the answer file is not JSON: %v", c.name, err)
		}
		fi, err := os.Stat(path)
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: the answer file's mode is %v (%v), want 0600", c.name, fi.Mode().Perm(), err)
		}
		if _, err := time.Parse(time.RFC3339, f.AnsweredAt); err != nil || f.Run != r.ID || f.Ask != ask ||
			f.Question != "Should quiet hide warnings?" || f.Answer != "Yes, hide them." || f.AnsweredBy != "cy" {
			t.Errorf("%s: the answer file holds %+v", c.name, f)
		}
		s := te.answerOf(ask)
		if s.answer.String != "Yes, hide them." || s.by.String != "cy" || s.at.String != f.AnsweredAt {
			t.Errorf("%s: the stored answer is %+v; want the file's answer, who and when", c.name, s)
		}
		if state, _ := te.runState(r.ID); state != "working" {
			t.Errorf("%s: the run is %s after its last ask was answered, want working, as the harness last reported", c.name, state)
		}
		if n := te.items(r.ID, "ask", true); n != 0 {
			t.Errorf("%s: %d open ask items after the answer, want 0", c.name, n)
		}
		wantIn(t, te.ok("run", "show", itoa(r.ID)), "Should quiet hide warnings?  answered by cy at "+ideacli.When(f.AnsweredAt)+": Yes, hide them.\n")
		te.ok("run", "stop", itoa(r.ID))
		waitGone(t, pid)
		for _, m := range marks {
			noFile(t, m)
		}
	}
}

// TestAnswerForAnEndedRunIsRefused is acceptance 8 through the engine: an
// ask of a run that was stopped, that ended in error and that ended at its
// PR cannot be answered: the command exits non-zero naming how the run
// ended, nothing is stored and no file is written.
func TestAnswerForAnEndedRunIsRefused(t *testing.T) {
	te := newTest(t)
	h := te.newHarness()
	gate := "while [ ! -e " + h.dir + "/go.$PHYSA_RUN ]; do sleep 0.05; done\n"
	for _, c := range []struct{ name, start, result, how string }{
		{"stopped", working + wait, "exit 1", "was stopped by cy"},
		{"error", working + gate, "exit 1", "has ended in error: "},
		{"pr", working + gate + done + wait, validResult("https://example.com/pull/9"), "has ended at its pull request"},
	} {
		te.bind(h.script("start-"+c.name+".sh", c.start), c.result, "")
		r := te.start()
		pid := h.pid(r.ID)
		te.waitStates(r.ID, "working")
		ask := te.askOn(r.ID, "Hide warnings?")
		if c.name == "stopped" {
			te.ok("run", "stop", itoa(r.ID))
		} else {
			put(t, h.dir, "go."+itoa(r.ID), "")
		}
		te.waitEnded(r.ID)
		waitGone(t, pid)
		errs := te.unchanged("run", "answer", itoa(ask), "Yes.")
		wantIn(t, errs, fmt.Sprintf("physa run answer: the run %d %s", r.ID, c.how), fmt.Sprintf("its ask %d can no longer be answered", ask))
		te.unanswered(ask)
		noFile(t, te.answerFile(r.ID, ask))
		if n := te.events("run.answered", ask); n != 0 {
			t.Errorf("%s: %d run.answered events, want 0", c.name, n)
		}
	}
}

// TestAnswerRefusedInAnAgentSession: inside an agent's session physa run
// answer is refused with the person-only words before any engine is
// reached, and nothing is stored.
func TestAnswerRefusedInAnAgentSession(t *testing.T) {
	te := newTest(t)
	id := te.newRun()
	ask := te.askOn(id, "Hide warnings?")
	before := te.snapshot()
	nowhere := filepath.Join(te.tmp, "nowhere")
	te.setenv("CLAUDECODE", "1")
	te.setenv("CLAUDE_CODE_SESSION_ID", "a-session")
	te.setenv("XDG_CONFIG_HOME", nowhere) // no engine there; noStart fails the test if the command tries to start one
	code, out, errs := te.run("run", "answer", itoa(ask), "Yes.")
	if want := "physa run answer: A person must answer this ask: physa is running inside a Claude Code session.\n"; code != 2 || out != "" || errs != want {
		t.Errorf("code %d, stdout %q, stderr %q; want 2, nothing and %q", code, out, errs, want)
	}
	noFile(t, nowhere)
	if after := te.snapshot(); after != before {
		t.Errorf("a refused answer changed the store:\nbefore\n%s\nafter\n%s", before, after)
	}
	te.unanswered(ask)
	if n := te.items(id, "ask", true); n != 1 {
		t.Errorf("%d open ask items, want 1", n)
	}
}

// TestAnswerRefusedInsideARun: a process with PHYSA_RUN set, as a run's own
// harness is, cannot answer: the engine takes the agent's session markers
// out of a run's environment, so it would otherwise be recorded as the
// person. It is refused before any engine is reached, and nothing is stored.
func TestAnswerRefusedInsideARun(t *testing.T) {
	te := newTest(t)
	id := te.newRun()
	ask := te.askOn(id, "Hide warnings?")
	before := te.snapshot()
	nowhere := filepath.Join(te.tmp, "nowhere")
	te.setenv("PHYSA_RUN", itoa(id))
	te.setenv("XDG_CONFIG_HOME", nowhere)
	code, out, errs := te.run("run", "answer", itoa(ask), "Yes.")
	want := fmt.Sprintf("physa run answer: A run cannot answer its own ask: physa is running inside run %d; a person answers from their own terminal.\n", id)
	if code != 2 || out != "" || errs != want {
		t.Errorf("code %d, stdout %q, stderr %q; want 2, nothing and %q", code, out, errs, want)
	}
	noFile(t, nowhere)
	if after := te.snapshot(); after != before {
		t.Errorf("a refused answer changed the store:\nbefore\n%s\nafter\n%s", before, after)
	}
	te.unanswered(ask)
}

// TestStoppedRunLeavesNeedsYouEmpty is acceptance 6 through the engine: a
// live run's ask and call are in Needs you; once a person stops the run,
// physa needs-you has nothing of it, and no error item was made.
func TestStoppedRunLeavesNeedsYouEmpty(t *testing.T) {
	te := newTest(t)
	h := te.newHarness()
	r, pid := te.live(h)
	te.askOn(r.ID, "Hide warnings?")
	te.ok("run", "call", "hide them", "--reason", "the flag says quiet", "--run", itoa(r.ID))
	if items := needsOf(te.needs(), r.ID); len(items) != 2 {
		t.Fatalf("before the stop needs-you lists %+v of the run; want its ask and its call", items)
	}
	te.ok("run", "stop", itoa(r.ID))
	waitGone(t, pid)
	te.stopped(r.ID, "cy")
	if items := te.needs(); len(items) != 0 {
		t.Errorf("after the stop needs-you lists %+v; want nothing", items)
	}
	if out := te.ok("needs-you"); out != "Nothing needs you.\n" {
		t.Errorf("needs-you printed %q", out)
	}
	if n := te.count(`SELECT count(*) FROM needs_you WHERE run_id = ? AND (done_at IS NULL OR kind = 'error')`, r.ID); n != 0 {
		t.Errorf("%d open or error items of the stopped run, want 0", n)
	}
}

// TestTwoAnswersAtOnceStoreOne: two people answering one ask at once store
// exactly one answer; the other is refused, naming who answered.
func TestTwoAnswersAtOnceStoreOne(t *testing.T) {
	te := newTest(t)
	id := te.newRun()
	ask := te.askOn(id, "Hide warnings?")
	texts := []string{"Yes.", "No."}
	type got struct {
		code      int
		out, errs string
	}
	res := make([]got, len(texts))
	var wg sync.WaitGroup
	begin := make(chan struct{})
	for i, text := range texts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-begin
			code, out, errs := execute(te.e, "run", "answer", itoa(ask), text)
			res[i] = got{code, out, errs}
		}()
	}
	close(begin)
	wg.Wait()
	won := -1
	for i, r := range res {
		if r.code == 0 {
			if won >= 0 {
				t.Fatalf("both answers were stored: %+v", res)
			}
			won = i
		}
	}
	if won < 0 {
		t.Fatalf("no answer was stored: %+v", res)
	}
	lost := res[1-won]
	if lost.out != "" || !strings.Contains(lost.errs, fmt.Sprintf("the ask %d was already answered by cy", ask)) {
		t.Errorf("the other answer: %+v; want refused, naming who answered", lost)
	}
	if s := te.answerOf(ask); s.answer.String != texts[won] || s.by.String != "cy" {
		t.Errorf("stored %+v; want %q by cy", s, texts[won])
	}
	if n := te.count(`SELECT count(*) FROM events WHERE kind = 'run.answered'`); n != 1 {
		t.Errorf("%d run.answered events, want 1", n)
	}
}

// TestErrorItemEndsAtALaterStart: a run ended by physa run state error shows
// one error item with its reason and how to run it again; a later physa run
// start of the change ends it.
func TestErrorItemEndsAtALaterStart(t *testing.T) {
	te := newTest(t)
	h := te.newHarness()
	r, _ := te.live(h)
	te.ok("run", "state", "error", "--reason", "the build broke", "--run", itoa(r.ID))
	items := te.needs()
	if len(items) != 1 || items[0].Kind != "error" || items[0].Run != r.ID || items[0].Change != changeName ||
		!strings.Contains(items[0].Text, "the build broke") || !strings.Contains(items[0].Text, "physa run start "+pursuitSlug+" "+changeName) {
		t.Fatalf("needs-you lists %+v; want one error item of run %d with its reason and how to run it again", items, r.ID)
	}
	wantIn(t, te.ok("needs-you"), "A run ended in error\n")
	if n := te.items(r.ID, "error", false); n != 1 {
		t.Errorf("%d error items, want 1", n)
	}
	next := te.start()
	if items := te.needs(); len(items) != 0 {
		t.Errorf("after a later start needs-you lists %+v; want nothing", items)
	}
	if n := te.count(`SELECT count(*) FROM needs_you WHERE run_id = ? AND kind = 'error' AND done_at IS NOT NULL AND done_by IS NULL`, r.ID); n != 1 {
		t.Errorf("%d error items ended with nobody named, want 1", n)
	}
	pid := h.pid(next.ID)
	te.ok("run", "stop", itoa(next.ID))
	waitGone(t, pid)
}

// TestCallShowsWhileItsRunIsLive: a call shows in Needs you, labelled with
// who made it, while its run has not ended, and is gone once the run ends,
// staying on the run's record.
func TestCallShowsWhileItsRunIsLive(t *testing.T) {
	te := newTest(t)
	id := te.newRun()
	te.ok("run", "call", "hide them", "--reason", "the flag says quiet", "--run", itoa(id))
	items := te.needs()
	if len(items) != 1 || items[0].Kind != "call" || items[0].Run != id || items[0].Person != "ann" || items[0].Text != "hide them: the flag says quiet" ||
		items[0].MadeBy != fmt.Sprintf("the harness of run %d, on behalf of ann", id) || items[0].HowTo != "" || items[0].Ask != 0 {
		t.Fatalf("needs-you lists %+v; want the one call with its label", items)
	}
	wantIn(t, te.ok("needs-you"), "A call\n", fmt.Sprintf("made by       the harness of run %d, on behalf of ann\n", id))
	te.result(id, shaA)
	if items := te.needs(); len(items) != 0 {
		t.Errorf("after the run ended needs-you lists %+v; want nothing", items)
	}
	if n := te.reports("run_calls", id); n != 1 {
		t.Errorf("%d calls on the run's record, want 1", n)
	}
}

// TestRestartEndsAnOpenAsk: after the engine that held a run is stopped and
// another started, the new engine ends the run in error; its open ask's item
// ends with it, unanswered and with nobody named, and its error item shows.
func TestRestartEndsAnOpenAsk(t *testing.T) {
	te := newTest(t)
	h := te.newHarness()
	r, pid := te.live(h)
	ask := te.askOn(r.ID, "Hide warnings?")
	te.restart()
	waitGone(t, pid)
	te.waitEnded(r.ID)
	if state, _ := te.runState(r.ID); state != "error" {
		t.Errorf("the run after the restart is %s, want error", state)
	}
	if n := te.count(`SELECT count(*) FROM needs_you WHERE ask_id = ? AND done_at IS NOT NULL AND done_by IS NULL`, ask); n != 1 {
		t.Errorf("%d ended ask items with nobody named, want 1", n)
	}
	te.unanswered(ask)
	items := te.needs()
	if len(items) != 1 || items[0].Kind != "error" || items[0].Run != r.ID {
		t.Errorf("needs-you lists %+v; want the run's one error item", items)
	}
	wantIn(t, te.unchanged("run", "answer", itoa(ask), "Yes."), fmt.Sprintf("the run %d has ended in error", r.ID))
}
