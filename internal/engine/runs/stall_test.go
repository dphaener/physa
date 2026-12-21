//go:build linux || darwin

package runs

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dphaener/physa/internal/state/needsyou"
	staterun "github.com/dphaener/physa/internal/state/run"
)

// wait is a script line that waits until the test opens the gate.
const wait = `read x < "$D/gate"` + "\n"

// items counts the run's Needs you items of a kind, the open ones or all.
func (e *env) items(id int64, kind string, open bool) int {
	e.t.Helper()
	q := `SELECT count(*) FROM needs_you WHERE run_id = ? AND kind = ?`
	if open {
		q += ` AND done_at IS NULL`
	}
	var n int
	if err := e.db.QueryRow(q, id, kind).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

// want checks how many items of a kind the run has: the open ones, and all.
func (e *env) want(id int64, kind string, open, all int) {
	e.t.Helper()
	gotOpen, gotAll := e.items(id, kind, true), e.items(id, kind, false)
	if gotOpen != open || gotAll != all {
		e.t.Fatalf("run %d has %d open %s items of %d; want %d of %d", id, gotOpen, kind, gotAll, open, all)
	}
	e.t.Logf("run %d: %d open %s items of %d, at %s", id, gotOpen, kind, gotAll, e.c.Now().Format(time.TimeOnly))
}

// text is the text of the run's one item of a kind.
func (e *env) text(id int64, kind string) string {
	e.t.Helper()
	var s string
	if err := e.db.QueryRow(`SELECT text FROM needs_you WHERE run_id = ? AND kind = ?`, id, kind).Scan(&s); err != nil {
		e.t.Fatal(err)
	}
	return s
}

// seen waits until the supervisor has seen the run's process write to its
// terminal at the clock's time now: the held run's last output time, read as
// the watch timer reads it.
func (e *env) seen(id int64) {
	e.t.Helper()
	now := e.c.Now()
	e.eventually(fmt.Sprintf("run %d's terminal output is seen at %s", id, now.Format(time.TimeOnly)), func() bool {
		at, held := e.sup.output(e.key(id))
		return held && at.Equal(now)
	})
}

// watched fires the run's watch timer, which must be set again.
func (e *env) watched(id int64) {
	e.t.Helper()
	if !e.fire(e.sup, id) {
		e.t.Fatalf("the timer of run %d, which is held, was not set again", id)
	}
}

func (e *env) ask(id int64, text string) needsyou.Asked {
	e.t.Helper()
	a, err := needsyou.Ask(bg, e.st, staterun.AskIn{Run: id, Question: text})
	if err != nil {
		e.t.Fatal(err)
	}
	if !a.Waits || e.run(id).State != staterun.StateBlocked {
		e.t.Fatalf("after its ask the run %d is %q (waits: %v); want it blocked, waiting", id, e.run(id).State, a.Waits)
	}
	return a
}

// answer answers the ask as ana and checks the state it leaves the run in.
func (e *env) answer(a needsyou.Asked, state string) {
	e.t.Helper()
	got, err := needsyou.Answer(bg, e.st, needsyou.AnswerIn{Ask: a.ID, Text: "the loud one", By: "ana"})
	if err != nil {
		e.t.Fatal(err)
	}
	if r := e.run(a.Run); got.Run.State != state || r.State != state || !r.Ended.IsZero() {
		e.t.Fatalf("after the answer the run is %q (the answer replied %q); want %q", r.State, got.Run.State, state)
	}
	e.t.Logf("run %d: %s after the answer", a.Run, state)
}

// Acceptance 4: a run that stays silent lands in Needs you as one stall item
// once the clock passes its stall time, not one second before: the time its
// start payload carries, or 30 minutes when it carries none. Output after
// the stall ends the item at the next firing, and a second quiet time adds a
// second item.
func TestSilentRunStalls(t *testing.T) {
	for name, c := range map[string]struct{ set, stall time.Duration }{
		"Configured": {10 * time.Minute, 10 * time.Minute},
		"Default":    {0, 30 * time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, false, nil)
			e.stall = c.set
			r := e.start("flag", pid+wait+"echo back\n"+stay, "", "")
			e.wrote("pid")
			var p staterun.StartPayload
			if err := json.Unmarshal(e.payload(r.ID), &p); err != nil || p.Stall != c.set {
				t.Fatalf("the start payload's stall time is %s (%v), want %s", p.Stall, err, c.set)
			}
			e.advance(c.stall - time.Second)
			e.watched(r.ID)
			e.want(r.ID, needsyou.KindStall, 0, 0)
			e.advance(time.Second)
			e.watched(r.ID)
			e.watched(r.ID)
			e.want(r.ID, needsyou.KindStall, 1, 1)
			text := e.text(r.ID, needsyou.KindStall)
			if !strings.Contains(text, "no progress for "+c.stall.String()) || !strings.Contains(text, fmt.Sprintf("physa run stop %d", r.ID)) {
				t.Fatalf("the stall item reads %q; want the quiet time %s and how to stop the run", text, c.stall)
			}
			t.Logf("stall item: %s", text)
			if got := e.run(r.ID); !got.Ended.IsZero() || got.State != staterun.StateWorking {
				t.Fatalf("the stall changed the run: %+v", got)
			}
			e.advance(time.Minute)
			e.open()
			e.seen(r.ID)
			e.watched(r.ID)
			e.want(r.ID, needsyou.KindStall, 0, 1)
			e.advance(c.stall - time.Second)
			e.watched(r.ID)
			e.want(r.ID, needsyou.KindStall, 0, 1)
			e.advance(time.Second)
			e.watched(r.ID)
			e.want(r.ID, needsyou.KindStall, 1, 2)
		})
	}
}

// Acceptance 5: a run that makes progress inside its stall time does not
// stall, whichever way it makes it. Each leg has a stall time of 10 minutes
// and makes progress at the start and 6 minutes in: 12 minutes in it has no
// stall item, and it gets one only 10 minutes after the second progress.
func TestRepeatedStateAndOutputDoNotStall(t *testing.T) {
	gated := func(e *env, id int64) {
		e.open()
		e.seen(id)
	}
	report := func(e *env, id int64) {
		if _, err := needsyou.SetState(bg, e.st, staterun.StateIn{Run: id, State: staterun.StateWorking}); err != nil {
			e.t.Fatal(err)
		}
	}
	for name, c := range map[string]struct {
		script string
		first  func(e *env, id int64) // waits for, or makes, the progress at the start
		again  func(e *env, id int64) // makes the same progress again
	}{
		// The loop skips a 7501 state equal to the last one it sent, so the
		// repeat writes nothing to the store: it counts as progress the way
		// any terminal output does, by the time the reader saw it.
		"RepeatedState": {working + wait + working + stay, func(e *env, id int64) { e.sees(id, "run.state working"); e.seen(id) }, gated},
		// Plain output only: no report of any kind.
		"PlainOutput": {"echo one\n" + wait + "echo two\n" + stay, (*env).seen, gated},
		// A harness that says `physa run state working` again and again,
		// which reaches the state through Needs you, and writes no output.
		"RunStateCommand": {pid + stay, func(e *env, id int64) { e.wrote("pid"); report(e, id) }, report},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, false, nil)
			e.stall = 10 * time.Minute
			r := e.start("flag", c.script, "", "")
			c.first(e, r.ID)
			e.advance(6 * time.Minute)
			c.again(e, r.ID)
			e.advance(6 * time.Minute)
			e.watched(r.ID)
			e.want(r.ID, needsyou.KindStall, 0, 0)
			e.advance(4*time.Minute - time.Second)
			e.watched(r.ID)
			e.want(r.ID, needsyou.KindStall, 0, 0)
			e.advance(time.Second)
			e.watched(r.ID)
			e.want(r.ID, needsyou.KindStall, 1, 1)
		})
	}
}

// Acceptance 6: a run stopped with Stop has no Needs you item. One that had
// asked and then stalled, as a run blocked on an ask does too, has both items
// ended by the stop and gets no error item; once it has ended, its watch
// timer adds nothing.
func TestStoppedRunLeavesNoItem(t *testing.T) {
	none := func(e *env, id int64) {
		e.t.Helper()
		var open, all int
		if err := e.db.QueryRow(`SELECT count(*) FILTER (WHERE done_at IS NULL), count(*) FROM needs_you WHERE run_id = ?`, id).Scan(&open, &all); err != nil {
			e.t.Fatal(err)
		}
		if open != 0 || e.items(id, needsyou.KindError, false) != 0 {
			e.t.Fatalf("the stopped run %d has %d open items of %d, %d of them for an error; want none open and no error item", id, open, all, e.items(id, needsyou.KindError, false))
		}
		e.t.Logf("run %d, stopped: no open item (of %d), no error item", id, all)
	}
	t.Run("Plain", func(t *testing.T) {
		e := newEnv(t, false, nil)
		r := e.start("flag", pid+working+stay, "", "")
		e.sees(r.ID, "run.state working")
		got, err := e.stop(bg, r.ID, "")
		e.stopped(r.ID, got, err)
		none(e, r.ID)
		e.want(r.ID, needsyou.KindAsk, 0, 0)
		e.want(r.ID, needsyou.KindStall, 0, 0)
	})
	t.Run("AskedAndStalled", func(t *testing.T) {
		e := newEnv(t, false, nil)
		e.stall = 10 * time.Minute
		r := e.start("flag", pid+stay, "", "")
		e.wrote("pid")
		e.ask(r.ID, "Which flag?")
		e.want(r.ID, needsyou.KindAsk, 1, 1)
		e.advance(10 * time.Minute)
		e.watched(r.ID)
		e.want(r.ID, needsyou.KindStall, 1, 1)
		e.want(r.ID, needsyou.KindAsk, 1, 1)
		got, err := e.stop(bg, r.ID, "")
		e.stopped(r.ID, got, err)
		none(e, r.ID)
		e.want(r.ID, needsyou.KindAsk, 0, 1)
		e.want(r.ID, needsyou.KindStall, 0, 1)
		e.gone("pid")
		e.advance(time.Hour)
		if e.fire(e.sup, r.ID) {
			t.Fatal("the timer of an ended run was set again")
		}
		none(e, r.ID)
		e.want(r.ID, needsyou.KindStall, 0, 1)
	})
}

// Each way the supervisor ends a run in error leaves exactly one error item
// that names the reason, and a watch timer fired again adds none.
func TestErrorPathsLeaveOneItem(t *testing.T) {
	one := func(e *env, id int64, reason string) {
		e.t.Helper()
		e.errorWith(id, reason)
		e.want(id, needsyou.KindError, 1, 1)
		if text := e.text(id, needsyou.KindError); !strings.Contains(text, "ended in error: "+reason) {
			e.t.Fatalf("the error item reads %q; want it to name the reason %q", text, reason)
		} else {
			e.t.Logf("error item: %s", text)
		}
	}
	// The supervisor's own error at exit: the process exits and the result
	// the harness gives is invalid.
	t.Run("InvalidResultAtExit", func(t *testing.T) {
		e := newEnv(t, false, nil)
		r := e.start("flag", working, `printf '{"branch":"feat/flag","commit":"`+sha+`"}'`, "")
		one(e, r.ID, "the pr is missing")
		e.released(e.sup, r.ID)
		if e.fire(e.sup, r.ID) {
			t.Fatal("the timer of an ended run was set again")
		}
		one(e, r.ID, "the pr is missing")
	})
	// Lost from the watch timer: the mark exists and no supervisor holds
	// the run, as after an engine stopped.
	t.Run("LostFromFire", func(t *testing.T) {
		e := newEnv(t, true, nil)
		r := e.start("flag", pid+stay, "", "")
		holder, later := e.fresh(), e.fresh()
		if res := e.do(holder, r.ID); res != resStarted {
			t.Fatalf("Do = %q, want started", res)
		}
		e.wrote("pid")
		if e.fire(later, r.ID) {
			t.Fatal("the timer of a lost run was set again")
		}
		one(e, r.ID, reasonLost)
		if e.fire(later, r.ID) || e.fire(holder, r.ID) {
			t.Fatal("the timer of an ended run was set again")
		}
		one(e, r.ID, reasonLost)
		e.gone("pid")
	})
	// Lost from the start intent's Record: a start that failed.
	t.Run("LostFromRecord", func(t *testing.T) {
		e := newEnv(t, true, nil)
		r := e.start("docs", stay, "", "")
		s := e.fresh()
		res := e.do(s, r.ID)
		reason, failed := strings.CutPrefix(res, resFailed)
		if !failed {
			t.Fatalf("Do = %q, want a failure", res)
		}
		e.record(s, r.ID, res)
		one(e, r.ID, reason)
		e.record(s, r.ID, res)
		if e.fire(s, r.ID) {
			t.Fatal("the timer of an ended run was set again")
		}
		one(e, r.ID, reason)
	})
}

// The 7501 states of a run that asked. While its ask is open the run stays
// blocked whatever its terminal reports, and the answer leaves it in the
// state the harness last reported, so no run is left blocked on an answered
// ask and none is shown working that said it was blocked.
func TestAskedRunIsNotLeftBlocked(t *testing.T) {
	// The harness reports working, the run asks, and the harness reports
	// working again: the loop skips the repeat, the run stays blocked, and
	// the answer makes it working. The blocked the script reports last is
	// only the test's mark that the loop has gone past the repeat: the
	// clock was moved before it, so a repeat the loop had sent on would have
	// left an event.
	t.Run("RepeatedWorking", func(t *testing.T) {
		e := newEnv(t, false, nil)
		r := e.start("flag", working+wait+working+wait+blocked+stay, "", "")
		e.sees(r.ID, "run.state working")
		a := e.ask(r.ID, "Which flag?")
		e.advance(time.Second)
		e.open()
		e.seen(r.ID)
		if got := e.run(r.ID); got.State != staterun.StateBlocked {
			t.Fatalf("with its ask open the run is %q, want blocked", got.State)
		}
		e.answer(a, staterun.StateWorking)
		e.open()
		e.sees(r.ID, "run.state working", "run.state blocked")
		want := []string{"run.created", "run.state working", "run.ask", "run.state blocked", "run.answered", "run.state working", "run.state blocked"}
		if got := e.events(r.ID); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("the run's events = %v, want %v: the repeated state must leave none", got, want)
		}
	})
	// The harness reports working, the run asks, and the harness reports
	// blocked: the report is kept, with one event, and the answer leaves the
	// run blocked, as the harness last said. A working after it makes the
	// run working.
	t.Run("ReportedBlocked", func(t *testing.T) {
		e := newEnv(t, false, nil)
		r := e.start("flag", working+wait+blocked+wait+working+stay, "", "")
		e.sees(r.ID, "run.state working")
		a := e.ask(r.ID, "Which flag?")
		e.open()
		e.sees(r.ID, "run.ask", "run.state blocked", "run.state blocked")
		e.answer(a, staterun.StateBlocked)
		want := []string{"run.created", "run.state working", "run.ask", "run.state blocked", "run.state blocked", "run.answered"}
		if got := e.events(r.ID); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("the run's events = %v, want %v: one event for the kept state", got, want)
		}
		var kept int
		if err := e.db.QueryRow(`SELECT count(*) FROM events WHERE kind = 'run.state' AND json_extract(data, '$.kept') = 'blocked'`).Scan(&kept); err != nil || kept != 1 {
			t.Fatalf("%d run.state events say the reported state was kept (%v), want 1", kept, err)
		}
		e.open()
		e.sees(r.ID, "run.answered", "run.state working")
		if got := e.run(r.ID); got.State != staterun.StateWorking || !got.Ended.IsZero() {
			t.Fatalf("after the harness reported working the run is %+v, want it working", got)
		}
	})
}
