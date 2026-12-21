package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dphaener/physa/internal/state"
)

// startKinds registers the run's two kinds as a test needs them: the start
// intent's Do waits until hold is closed and does nothing, and the watch
// timer's Fire sets nothing again.
func startKinds(hold chan struct{}) ([]state.TimerKind, []state.IntentKind) {
	return []state.TimerKind{{Name: WatchKind, Fire: func(*state.Tx, state.Timer) error { return nil }}},
		[]state.IntentKind{{Name: StartKind, Repeat: "the test's Do does nothing.", Do: func(ctx context.Context, _ state.Intent) (string, error) {
			select {
			case <-hold:
				return "", nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}}}
}

var startIn = StartIn{Pursuit: "quiet", Change: "flag", Level: 2, StartCmd: "harness start {change}", ResultCmd: "harness result {run}", StopCmd: "harness stop"}

func (e *env) start() Run {
	e.t.Helper()
	e.c.tick()
	r, err := Start(bg, e.s, startIn)
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

func (e *env) stop(id int64, by string) Run {
	e.t.Helper()
	e.c.tick()
	r, err := Stop(bg, e.s, StopIn{Run: id, By: by})
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

// newest is the newest event and its data.
func (e *env) newest() (state.Event, map[string]any) {
	e.t.Helper()
	evs, err := e.s.Events(bg, 1)
	if err != nil || len(evs) != 1 {
		e.t.Fatalf("events = %v, %v", evs, err)
	}
	var data map[string]any
	if err := json.Unmarshal(evs[0].Data, &data); err != nil {
		e.t.Fatal(err)
	}
	return evs[0], data
}

func TestSetStateRefusesStopped(t *testing.T) {
	e := newEnv(t)
	r := e.create("flag")
	err := e.refused(ErrBadState, func() error { _, err := SetState(bg, e.s, StateIn{Run: r.ID, State: StateStopped}); return err })
	if want := `the state "stopped" is not working, blocked, done or error`; err.Error() != want {
		t.Fatalf("message = %q, want %q", err, want)
	}
	t.Logf("refused: %v", err)
}

func TestStopEndsTheRunAsStopped(t *testing.T) {
	e := newEnv(t)
	r := e.create("flag")
	e.state(StateIn{Run: r.ID, State: StateBlocked})
	events := e.count("events")
	got := e.stop(r.ID, " ana ")
	if got.State != StateStopped || !got.Ended.Equal(e.c.Now()) || got.EndReason != "stopped by ana" {
		t.Fatalf("after stop = %+v, want stopped now, by ana", got)
	}
	if d := e.show(r.ID); d.Run != got {
		t.Fatalf("show = %+v, want %+v", d.Run, got)
	}
	if n := e.count("events"); n != events+1 {
		t.Fatalf("stop added %d events, want 1", n-events)
	}
	ev, data := e.newest()
	if ev.Kind != "run.stopped" || ev.Subject != "run" || ev.SubjectID != r.ID || data["state"] != StateStopped || data["reason"] != "stopped by ana" {
		t.Fatalf("event = %+v %v, want run.stopped with its state and reason", ev, data)
	}
	t.Logf("stopped: state %s, ended %s, reason %q; event %s %v", got.State, got.Ended.Format(time.RFC3339), got.EndReason, ev.Kind, data)
}

func TestStopRefusals(t *testing.T) {
	e := newEnv(t)
	merged := e.create("flag")
	e.result(merged.ID, shaA)
	failed := e.create("flag")
	e.state(StateIn{Run: failed.ID, State: StateError, Reason: "it crashed"})
	bare := e.create("flag")
	e.state(StateIn{Run: bare.ID, State: StateError})
	stopped := e.create("flag")
	e.stop(stopped.ID, "ana")
	open := e.create("flag")
	for _, c := range []struct {
		name string
		kind error
		in   StopIn
		says string
	}{
		{"empty by", ErrMissing, StopIn{Run: open.ID, By: " "}, "the by is missing"},
		{"unknown run", ErrUnknownRun, StopIn{Run: 999, By: "ana"}, "999"},
		{"ended at its pull request", ErrEnded, StopIn{Run: merged.ID, By: "ana"}, "has ended at its pull request"},
		{"ended in error", ErrEnded, StopIn{Run: failed.ID, By: "ana"}, "has ended in error: it crashed"},
		{"ended in error with no reason", ErrEnded, StopIn{Run: bare.ID, By: "ana"}, "has ended in error;"},
		{"already stopped", ErrEnded, StopIn{Run: stopped.ID, By: "bo"}, "was stopped by ana"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e.t = t
			err := e.refused(c.kind, func() error { _, err := Stop(bg, e.s, c.in); return err })
			if !strings.Contains(err.Error(), c.says) {
				t.Errorf("message %q does not say %q", err, c.says)
			}
			t.Logf("refused: %v", err)
		})
	}
}

func TestStoppedRunRefusesResultAndState(t *testing.T) {
	e := newEnv(t)
	r := e.create("flag")
	end := e.stop(r.ID, "ana").Ended
	e.c.tick()
	err := e.refused(ErrEnded, func() error {
		_, err := Result(bg, e.s, ResultIn{Run: r.ID, Branch: "b", Commit: shaA, PR: "https://example.test/pr/1"})
		return err
	})
	if !strings.Contains(err.Error(), "was stopped by ana") || !strings.Contains(err.Error(), "a retry is a new run") {
		t.Errorf("result after stop: message %q does not say it was stopped and a retry is a new run", err)
	}
	t.Logf("result refused: %v", err)
	for _, st := range []string{StateWorking, StateBlocked, StateDone, StateError} {
		err := e.refused(ErrEnded, func() error {
			_, err := SetState(bg, e.s, StateIn{Run: r.ID, State: st, StderrTail: "late"})
			return err
		})
		if !strings.Contains(err.Error(), "was stopped by ana") {
			t.Errorf("state %s after stop: message %q does not say it was stopped", st, err)
		}
		t.Logf("state %s refused: %v", st, err)
	}
	e.reports(r.ID)
	if d := e.show(r.ID); d.State != StateStopped || d.Commit != "" || d.StderrTail != "" || !d.Ended.Equal(end) {
		t.Fatalf("after the refusals = %+v, want it as Stop left it", d.Run)
	}
}

func TestStartWritesRunIntentAndTimer(t *testing.T) {
	e := newEnv(t)
	events := e.count("events")
	r := e.start()
	if r.State != StateWorking || r.Level != 2 || r.Pursuit != "quiet" || r.Change != "flag" || !r.Ended.IsZero() || !r.Started.Equal(e.c.Now()) {
		t.Fatalf("run = %+v, want a working run on quiet/flag at level 2", r)
	}
	if n := e.count("events"); n != events+1 {
		t.Fatalf("start added %d events, want 1", n-events)
	}
	if ev, data := e.newest(); ev.Kind != "run.created" || ev.SubjectID != r.ID || data["level"] != float64(2) {
		t.Fatalf("event = %+v %v, want run.created as Create writes it", ev, data)
	}
	want := StartPayload{Run: r.ID, Store: e.dir, Root: filepath.Dir(filepath.Dir(e.dir)), Pursuit: "quiet", Change: "flag",
		Start: startIn.StartCmd, Result: startIn.ResultCmd, Stop: startIn.StopCmd}
	var kind, intentState, intentBody string
	if err := e.st.DB().QueryRow(`SELECT kind, state, payload FROM intents`).Scan(&kind, &intentState, &intentBody); err != nil {
		t.Fatal(err)
	}
	var key, due, timerBody string
	if err := e.st.DB().QueryRow(`SELECT key, due_at, payload FROM timers WHERE kind = ?`, WatchKind).Scan(&key, &due, &timerBody); err != nil {
		t.Fatal(err)
	}
	for what, body := range map[string]string{"intent": intentBody, "timer": timerBody} {
		var got StartPayload
		if err := json.Unmarshal([]byte(body), &got); err != nil || got != want {
			t.Fatalf("%s payload = %s (%v), want %+v", what, body, err, want)
		}
	}
	if kind != StartKind || intentState != "pending" {
		t.Fatalf("intent = %s %s, want a pending %s", kind, intentState, StartKind)
	}
	if at, err := time.Parse(time.RFC3339Nano, due); err != nil || key != fmt.Sprint(r.ID) || !at.Equal(e.c.Now().Add(WatchEvery)) {
		t.Fatalf("timer = key %s due %s (%v), want key %d due %s", key, due, err, r.ID, e.c.Now().Add(WatchEvery))
	}
	t.Logf("run %d %s; intent %s %s %s; timer %s %s due %s %s", r.ID, r.State, kind, intentState, intentBody, WatchKind, key, due, timerBody)
}

func TestStartWithUnregisteredKindsStoresNothing(t *testing.T) {
	e := openEnv(t, false)
	before := e.dump() + fmt.Sprint(e.count("intents"), e.count("timers"))
	_, err := Start(bg, e.s, startIn)
	if err == nil {
		t.Fatal("start with no run kinds registered succeeded")
	}
	if after := e.dump() + fmt.Sprint(e.count("intents"), e.count("timers")); after != before {
		t.Fatalf("a failed start stored something:\nbefore %s\nafter %s", before, after)
	}
	t.Logf("refused: %v", err)
}

func TestStartRefusals(t *testing.T) {
	e := newEnv(t)
	with := func(f func(*StartIn)) StartIn { in := startIn; f(&in); return in }
	for _, c := range []struct {
		name string
		kind error
		in   StartIn
		says string
	}{
		{"unknown change", ErrUnknownChange, with(func(in *StartIn) { in.Change = "nope" }), `"nope"`},
		{"level above 3", ErrBadLevel, with(func(in *StartIn) { in.Level = 4 }), "4"},
		{"no start command", ErrMissing, with(func(in *StartIn) { in.StartCmd = " " }), "start command"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e.t = t
			before := fmt.Sprint(e.count("intents"), e.count("timers"))
			err := e.refused(c.kind, func() error { _, err := Start(bg, e.s, c.in); return err })
			if !strings.Contains(err.Error(), c.says) {
				t.Errorf("message %q does not name %q", err, c.says)
			}
			if after := fmt.Sprint(e.count("intents"), e.count("timers")); after != before {
				t.Fatalf("intents and timers %s, want %s", after, before)
			}
		})
	}
}

func (e *env) pending(id int64) bool {
	e.t.Helper()
	var got bool
	if err := e.s.Submit(bg, func(tx *state.Tx) (err error) { got, err = StartPending(tx, id); return err }); err != nil {
		e.t.Fatal(err)
	}
	return got
}

func TestStartPendingUntilItsIntentIsDone(t *testing.T) {
	e := newEnv(t)
	r := e.start()
	if !e.pending(r.ID) || e.pending(r.ID+1) {
		t.Fatalf("pending = %v for the run and %v for another, want true and false", e.pending(r.ID), e.pending(r.ID+1))
	}
	close(e.hold)
	for deadline := time.Now().Add(10 * time.Second); e.pending(r.ID); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the start intent is still pending after its Do returned")
		}
	}
}

func (e *env) lost(id int64, reason string) {
	e.t.Helper()
	if err := e.s.Submit(bg, func(tx *state.Tx) error { return Lost(tx, id, reason) }); err != nil {
		e.t.Fatal(err)
	}
}

func TestLostEndsARunAsError(t *testing.T) {
	e := newEnv(t)
	r := e.start()
	e.state(StateIn{Run: r.ID, State: StateBlocked})
	events := e.count("events")
	e.lost(r.ID, "the engine stopped while the run's process was running")
	d := e.show(r.ID)
	if d.State != StateError || !d.Ended.Equal(e.c.Now()) || d.EndReason != "the engine stopped while the run's process was running" {
		t.Fatalf("after lost = %+v, want ended now as error with the reason", d.Run)
	}
	if n := e.count("events"); n != events+1 {
		t.Fatalf("lost added %d events, want 1", n-events)
	}
	if ev, data := e.newest(); ev.Kind != "run.state" || data["state"] != StateError || data["reason"] != d.EndReason || len(data) != 4 {
		t.Fatalf("event = %+v %v, want run.state as an error set through SetState", ev, data)
	}
	var found Run
	if err := e.s.Submit(bg, func(tx *state.Tx) (err error) { found, err = Lookup(tx, r.ID); return err }); err != nil || found != d.Run {
		t.Fatalf("lookup = %+v, %v; want %+v", found, err, d.Run)
	}
}

func TestLostOnAnEndedRunChangesNothing(t *testing.T) {
	e := newEnv(t)
	merged := e.create("flag")
	e.result(merged.ID, shaA)
	stopped := e.create("flag")
	e.stop(stopped.ID, "ana")
	failed := e.create("flag")
	e.state(StateIn{Run: failed.ID, State: StateError, Reason: "it crashed"})
	before := e.dump()
	for _, id := range []int64{merged.ID, stopped.ID, failed.ID} {
		e.lost(id, "the engine stopped while the run's process was running")
	}
	if after := e.dump(); after != before {
		t.Fatalf("lost on ended runs wrote:\nbefore %s\nafter %s", before, after)
	}
	if err := e.s.Submit(bg, func(tx *state.Tx) error { return Lost(tx, 999, "r") }); !errors.Is(err, ErrUnknownRun) {
		t.Fatalf("lost of an unknown run = %v, want %v", err, ErrUnknownRun)
	}
}

func TestStartPayloadCarriesTheStallTime(t *testing.T) {
	e := newEnv(t)
	in := startIn
	in.Stall = 45 * time.Minute
	e.c.tick()
	r, err := Start(bg, e.s, in)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`SELECT payload FROM intents WHERE kind = ?`, `SELECT payload FROM timers WHERE kind = ?`} {
		kind := StartKind
		if strings.Contains(q, "timers") {
			kind = WatchKind
		}
		var body string
		if err := e.st.DB().QueryRow(q, kind).Scan(&body); err != nil {
			t.Fatal(err)
		}
		var got StartPayload
		if err := json.Unmarshal([]byte(body), &got); err != nil || got.Run != r.ID || got.Stall != 45*time.Minute {
			t.Fatalf("%s payload = %s (%v), want run %d with a stall of 45m", kind, body, err, r.ID)
		}
	}
}

func TestStartPayloadWithoutStallReadsZero(t *testing.T) {
	e := newEnv(t)
	r := e.start() // startIn has no stall time: the default
	var body string
	if err := e.st.DB().QueryRow(`SELECT payload FROM intents WHERE kind = ?`, StartKind).Scan(&body); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(body, `"stall"`) {
		t.Fatalf("payload = %s, want no stall key for the default", body)
	}
	// A payload stored before the stall time existed, as an older engine wrote it.
	old := fmt.Sprintf(`{"run":%d,"store":%q,"root":"/r","pursuit":"quiet","change":"flag","start":"s","result":"r","stop":"x"}`, r.ID, e.dir)
	for what, b := range map[string]string{"stored": body, "older": old} {
		var got StartPayload
		if err := json.Unmarshal([]byte(b), &got); err != nil {
			t.Fatalf("%s payload %s: %v", what, b, err)
		}
		if got.Stall != 0 || got.Run != r.ID {
			t.Fatalf("%s payload %s reads %+v, want run %d with a stall of 0, the default", what, b, got, r.ID)
		}
		t.Logf("%s payload %s reads a stall of %v (0 is the default)", what, b, got.Stall)
	}
}
