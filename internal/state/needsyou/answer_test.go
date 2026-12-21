package needsyou

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dphaener/physa/internal/state"
	"github.com/dphaener/physa/internal/state/needsyou/answerfile"
	staterun "github.com/dphaener/physa/internal/state/run"
	"github.com/dphaener/physa/internal/state/work"
)

func (e *env) answer(ask int64, text, by string) Answered {
	e.t.Helper()
	a, err := Answer(bg, e.s, AnswerIn{Ask: ask, Text: text, By: by})
	if err != nil {
		e.t.Fatal(err)
	}
	return a
}

// settle waits for every pending intent to be recorded.
func (e *env) settle() {
	e.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); e.s.PendingIntents() != 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			e.t.Fatal("timed out waiting for the intents to be done")
		}
	}
}

func TestAnswerIsStoredWithWhoAndWhen(t *testing.T) {
	e := newEnv(t)
	r := e.start("flag")
	a := e.ask(r.ID, "May I drop the old flag?")
	e.settle()
	asked := e.text(`SELECT progress_at FROM runs WHERE id = ?`, r.ID)
	if err := os.MkdirAll(answerfile.Dir(e.dir, r.ID), 0o700); err != nil {
		t.Fatal(err)
	}

	e.c.add(10 * time.Minute)
	now := e.c.Now()
	got := e.answer(a.ID, "  Yes, drop it.  ", " ben ")
	file := filepath.Join(e.dir, "runs", "1", "answer-1.json")
	if got.Ask != a.ID || got.Asked != "May I drop the old flag?" || got.Answer != "Yes, drop it." || got.By != "ben" || !got.At.Equal(now) || got.File != file {
		t.Fatalf("the answer's reply is %+v", got)
	}
	if got.Run.ID != r.ID || got.Run.State != staterun.StateWorking {
		t.Fatalf("the reply's run is %d, %s, want the run %d working again", got.Run.ID, got.Run.State, r.ID)
	}

	var d staterun.Detail
	var err error
	if d, err = staterun.Show(bg, e.s, r.ID); err != nil {
		t.Fatal(err)
	}
	if len(d.Asks) != 1 || d.Asks[0].Answer != "Yes, drop it." || d.Asks[0].AnsweredBy != "ben" || !d.Asks[0].AnsweredAt.Equal(now) {
		t.Fatalf("the run's record shows the ask as %+v", d.Asks)
	}
	if n := e.count(`SELECT count(*) FROM needs_you WHERE ask_id = ? AND done_at = ? AND done_by = 'ben'`, a.ID, stamp(now)); n != 1 {
		t.Fatalf("the ask's item was not ended now naming ben (%d)", n)
	}
	if n := e.count(`SELECT count(*) FROM events WHERE kind = ? AND person = 'ben' AND subject = 'run' AND subject_id = ?
		AND json_extract(data, '$.ask') = ? AND json_extract(data, '$.change') = 'flag'`, EventAnswered, r.ID, a.ID); n != 1 {
		t.Fatalf("%d run.answered events naming ben, the run and the ask, want 1", n)
	}
	// An answer is a person's act, not the run's progress.
	if got := e.text(`SELECT progress_at FROM runs WHERE id = ?`, r.ID); got != asked {
		t.Fatalf("the answer moved the run's progress from %q to %q", asked, got)
	}

	// One intent, holding the whole file.
	if n := e.count(`SELECT count(*) FROM intents WHERE kind = ?`, answerfile.Kind); n != 1 {
		t.Fatalf("%d intents for the answer's file, want 1", n)
	}
	var p answerfile.Payload
	if err := json.Unmarshal([]byte(e.text(`SELECT payload FROM intents WHERE kind = ?`, answerfile.Kind)), &p); err != nil {
		t.Fatal(err)
	}
	if want := (answerfile.Payload{Store: e.dir, Run: r.ID, Ask: a.ID, Question: "May I drop the old flag?",
		Answer: "Yes, drop it.", AnsweredBy: "ben", AnsweredAt: stamp(now)}); p != want {
		t.Fatalf("the intent's payload is %+v, want %+v", p, want)
	}
	e.settle()
	body, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var f answerfile.File
	if err := json.Unmarshal(body, &f); err != nil {
		t.Fatal(err)
	}
	if want := (answerfile.File{Run: r.ID, Ask: a.ID, Question: p.Question, Answer: p.Answer, AnsweredBy: "ben", AnsweredAt: stamp(now)}); f != want {
		t.Fatalf("the answer's file holds %+v, want %+v", f, want)
	}
}

// A state with no store directory has no run directory either: the answer is
// stored and no intent is written.
func TestAnswerWithNoStoreDirectoryWritesNoFile(t *testing.T) {
	e := &env{t: t, dir: filepath.Join(t.TempDir(), "physa"), c: &clock{t: time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)}}
	if err := os.MkdirAll(e.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	e.open("", answerfile.Kinds())
	t.Cleanup(e.close)
	e.seed()
	r, err := Create(bg, e.s, staterun.CreateIn{Pursuit: "quiet", Change: "flag", Level: 0})
	if err != nil {
		t.Fatal(err)
	}
	a := e.ask(r.ID, "May I drop the old flag?")
	got := e.answer(a.ID, "Yes.", "ben")
	if got.File != "" || got.Run.State != staterun.StateWorking {
		t.Fatalf("the reply is %+v, want no file and the run working", got)
	}
	if n := e.count(`SELECT count(*) FROM intents WHERE kind = ?`, answerfile.Kind); n != 0 {
		t.Fatalf("%d intents for the answer's file, want none", n)
	}
	if got := e.text(`SELECT answer FROM run_asks WHERE id = ?`, a.ID); got != "Yes." {
		t.Fatalf("the stored answer is %q", got)
	}
}

func TestLastAnswerRestoresTheReportedState(t *testing.T) {
	for _, c := range []struct {
		name     string
		reported string // what the harness reports after the asks, "" for nothing
		want     string
		events   int // run.state events once every ask is answered
	}{
		{"nothing reported", "", staterun.StateWorking, 2},                    // the block, working again
		{"working reported", staterun.StateWorking, staterun.StateWorking, 3}, // the block, the kept report, working again
		{"done reported", staterun.StateDone, staterun.StateDone, 3},
		{"blocked reported", staterun.StateBlocked, staterun.StateBlocked, 2}, // the block and the kept report: nothing to restore
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			r := e.start("flag")
			first, second := e.ask(r.ID, "May I drop the old flag?"), e.ask(r.ID, "And the docs page?")
			if c.reported != "" {
				e.state(r.ID, c.reported)
			}
			if got := e.answer(first.ID, "Yes.", "ben"); got.Run.State != staterun.StateBlocked {
				t.Fatalf("after one of two answers the run is %s, want blocked", got.Run.State)
			}
			if n := e.items(r.ID, KindAsk, true); n != 1 {
				t.Fatalf("%d open ask items after one answer, want 1", n)
			}
			got := e.answer(second.ID, "That too.", "ben")
			if got.Run.State != c.want || e.lookup(r.ID).State != c.want {
				t.Fatalf("after the last answer the run is %s (stored %s), want %s", got.Run.State, e.lookup(r.ID).State, c.want)
			}
			if n := e.events("run.state"); n != c.events {
				t.Fatalf("%d run.state events, want %d", n, c.events)
			}
			if !e.lookup(r.ID).Ended.IsZero() {
				t.Fatal("the answers ended the run")
			}
		})
	}
}

// An ask stored before Needs you took asks has no item: it never blocked its
// run, so its answer is stored and changes no state.
func TestAnswerToAnAskWithNoItemChangesNoState(t *testing.T) {
	e := newEnv(t)
	r := e.start("flag")
	old, err := staterun.Ask(bg, e.s, staterun.AskIn{Run: r.ID, Question: "An old ask?"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := staterun.SetState(bg, e.s, staterun.StateIn{Run: r.ID, State: staterun.StateBlocked}); err != nil {
		t.Fatal(err)
	}
	if n := e.items(r.ID, KindAsk, false); n != 0 {
		t.Fatalf("an ask stored by the run's own command has %d items, want none", n)
	}
	if got := e.answer(old.ID, "Yes.", "ben"); got.Run.State != staterun.StateBlocked {
		t.Fatalf("the run is %s after the answer, want it left blocked", got.Run.State)
	}
	if got := e.text(`SELECT answered_by FROM run_asks WHERE id = ?`, old.ID); got != "ben" {
		t.Fatalf("the answer was stored as given by %q", got)
	}
}

func TestAnswerRefused(t *testing.T) {
	e := newEnv(t)
	r := e.start("flag")
	a := e.ask(r.ID, "May I drop the old flag?")
	other := e.ask(r.ID, "And the docs page?")
	e.settle()

	e.refused(ErrUnknownAsk, func() error { _, err := Answer(bg, e.s, AnswerIn{Ask: 99, Text: "Yes.", By: "ben"}); return err })
	e.refused(work.ErrNoText, func() error { _, err := Answer(bg, e.s, AnswerIn{Ask: a.ID, Text: " \n", By: "ben"}); return err })
	e.refused(work.ErrNoPerson, func() error { _, err := Answer(bg, e.s, AnswerIn{Ask: a.ID, Text: "Yes.", By: "  "}); return err })
	if n := e.count(`SELECT count(*) FROM run_asks WHERE answer IS NOT NULL OR answered_by IS NOT NULL OR answered_at IS NOT NULL`); n != 0 {
		t.Fatalf("%d asks hold an answer after three refusals, want none", n)
	}

	e.c.add(time.Minute)
	at := stamp(e.c.Now())
	e.answer(a.ID, "Yes.", "ben")
	e.settle()
	e.c.add(time.Minute)
	msg := e.refused(ErrAnswered, func() error { _, err := Answer(bg, e.s, AnswerIn{Ask: a.ID, Text: "No.", By: "cy"}); return err })
	if !strings.Contains(msg, "ben") || !strings.Contains(msg, at) {
		t.Fatalf("the refusal says %q, want it to name who answered (ben) and when (%s)", msg, at)
	}
	if got := e.text(`SELECT answer || ' by ' || answered_by FROM run_asks WHERE id = ?`, a.ID); got != "Yes. by ben" {
		t.Fatalf("the stored answer is %q, want the first", got)
	}
	if got := e.text(`SELECT answer FROM run_asks WHERE id = ?`, other.ID); got != "" {
		t.Fatalf("the other ask holds the answer %q, want none", got)
	}
}

func TestAnswerForAnEndedRunIsRefused(t *testing.T) {
	for _, c := range []struct {
		how, says string
	}{
		{"result", "has ended at its pull request"},
		{"error", "has ended in error: the harness exited 3"},
		{"stop", "was stopped by ana"},
		{"lost", "has ended in error: the engine lost the run's process"},
	} {
		t.Run(c.how, func(t *testing.T) {
			e := newEnv(t)
			r := e.start("flag")
			a := e.ask(r.ID, "May I drop the old flag?")
			e.end(r.ID, c.how)
			e.settle()

			msg := e.refused(staterun.ErrEnded, func() error { _, err := Answer(bg, e.s, AnswerIn{Ask: a.ID, Text: "Yes.", By: "ben"}); return err })
			t.Logf("refused: %s", msg)
			if !strings.Contains(msg, c.says) || !strings.Contains(msg, "the run 1 ") || !strings.Contains(msg, "its ask 1 can no longer be answered") {
				t.Fatalf("the refusal says %q, want it to name the run, the ask and how the run ended (%q)", msg, c.says)
			}
			if n := e.count(`SELECT count(*) FROM run_asks WHERE answer IS NOT NULL OR answered_by IS NOT NULL OR answered_at IS NOT NULL`); n != 0 {
				t.Fatalf("%d asks hold an answer, want none", n)
			}
			if n := e.count(`SELECT count(*) FROM intents WHERE kind = ?`, answerfile.Kind); n != 0 {
				t.Fatalf("%d intents for an answer's file, want none", n)
			}
		})
	}
}

func TestTwoAnswersAtOnceStoreOne(t *testing.T) {
	e := newEnv(t)
	r := e.start("flag")
	a := e.ask(r.ID, "May I drop the old flag?")

	people := []string{"ben", "cy"}
	errs := make([]error, len(people))
	var wg sync.WaitGroup
	for i, who := range people {
		wg.Go(func() {
			_, errs[i] = Answer(bg, e.s, AnswerIn{Ask: a.ID, Text: "Answer from " + who, By: who})
		})
	}
	wg.Wait()

	winner := -1
	for i, err := range errs {
		switch {
		case err == nil && winner < 0:
			winner = i
		case err == nil:
			t.Fatal("both answers were stored")
		case !errors.Is(err, ErrAnswered):
			t.Fatalf("the losing answer failed with %v, want it refused as already answered", err)
		}
	}
	if winner < 0 {
		t.Fatalf("neither answer was stored: %v", errs)
	}
	if !strings.Contains(errs[1-winner].Error(), people[winner]) {
		t.Fatalf("the refusal %q does not name %s, who answered", errs[1-winner], people[winner])
	}
	if got, want := e.text(`SELECT answer || '|' || answered_by FROM run_asks WHERE id = ?`, a.ID), "Answer from "+people[winner]+"|"+people[winner]; got != want {
		t.Fatalf("the stored answer is %q, want %q", got, want)
	}
	if n := e.count(`SELECT count(*) FROM intents WHERE kind = ?`, answerfile.Kind); n != 1 {
		t.Fatalf("%d intents for the answer's file, want 1", n)
	}
	if n := e.events(EventAnswered); n != 1 {
		t.Fatalf("%d run.answered events, want 1", n)
	}
	if n := e.count(`SELECT count(*) FROM needs_you WHERE ask_id = ? AND done_by = ?`, a.ID, people[winner]); n != 1 {
		t.Fatalf("the item was not ended by %s", people[winner])
	}
}

// The engine stops after the answer is stored and before its file is
// written: the intent is durable, so the engine that starts next writes it.
func TestRestartBetweenAnswerAndFile(t *testing.T) {
	e := &env{t: t, dir: filepath.Join(t.TempDir(), "repo", ".git", "physa"), c: &clock{t: time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)}}
	if err := os.MkdirAll(e.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	tried := make(chan struct{})
	var once sync.Once
	failing := answerfile.Kinds()
	failing[0].Do = func(context.Context, state.Intent) (string, error) {
		once.Do(func() { close(tried) })
		return "", errors.New("the disk is full")
	}
	e.open(e.dir, failing)
	t.Cleanup(e.close)
	e.seed()

	r := e.start("flag")
	a := e.ask(r.ID, "May I drop the old flag?")
	// The run's directory, as a started run's is made.
	if err := os.MkdirAll(answerfile.Dir(e.dir, r.ID), 0o700); err != nil {
		t.Fatal(err)
	}
	got := e.answer(a.ID, "Yes, drop it.", "ben")
	select {
	case <-tried:
	case <-time.After(20 * time.Second):
		t.Fatal("timed out waiting for the first try at the answer's file")
	}
	if _, err := os.Stat(got.File); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the file exists before the restart (%v)", err)
	}

	e.close()
	e.open(e.dir, answerfile.Kinds())
	if n := e.count(`SELECT count(*) FROM intents WHERE kind = ? AND state = 'failed'`, answerfile.Kind); n != 0 {
		t.Fatal("the intent failed for good; it must stay pending across the restart")
	}
	var body []byte
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(time.Millisecond) {
		var err error
		if body, err = os.ReadFile(got.File); err == nil {
			break
		} else if !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for the answer's file after the restart")
		}
	}
	var f answerfile.File
	if err := json.Unmarshal(body, &f); err != nil {
		t.Fatal(err)
	}
	if want := (answerfile.File{Run: r.ID, Ask: a.ID, Question: "May I drop the old flag?", Answer: "Yes, drop it.",
		AnsweredBy: "ben", AnsweredAt: stamp(got.At)}); f != want {
		t.Fatalf("the answer's file holds %+v, want %+v", f, want)
	}
	e.settle()
	if n := e.count(`SELECT count(*) FROM intents WHERE kind = ? AND state = 'done'`, answerfile.Kind); n != 1 {
		t.Fatalf("%d done intents for the answer's file, want 1", n)
	}
	if got := e.text(`SELECT answer FROM run_asks WHERE id = ?`, a.ID); got != "Yes, drop it." {
		t.Fatalf("the stored answer is %q after the restart", got)
	}
}
