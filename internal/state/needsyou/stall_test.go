package needsyou

import (
	"testing"
	"time"

	"github.com/dphaener/physa/internal/state"
)

// watch fires the watch timer's check once, in its own transaction.
func (e *env) watch(run int64, out time.Time, stall time.Duration) {
	e.t.Helper()
	if err := e.s.Submit(bg, func(tx *state.Tx) error { return Watch(tx, run, out, stall) }); err != nil {
		e.t.Fatal(err)
	}
}

func TestWatchStallsOnlyAtTheTimeout(t *testing.T) {
	e := newEnv(t)
	r := e.start("flag")
	e.c.add(10*time.Minute - time.Second)
	e.watch(r.ID, time.Time{}, 10*time.Minute)
	if n := e.items(r.ID, KindStall, false); n != 0 {
		t.Fatalf("%d stall items one second before the timeout", n)
	}
	e.c.add(time.Second)
	e.watch(r.ID, time.Time{}, 10*time.Minute)
	if n := e.items(r.ID, KindStall, true); n != 1 {
		t.Fatalf("%d open stall items at the timeout, want 1", n)
	}
	e.c.add(5 * time.Minute)
	e.watch(r.ID, time.Time{}, 10*time.Minute)
	e.watch(r.ID, time.Time{}, 10*time.Minute)
	if n := e.items(r.ID, KindStall, false); n != 1 {
		t.Fatalf("%d stall items after more calls, want 1", n)
	}
	if n := e.events(EventStalled); n != 1 {
		t.Fatalf("%d run.stalled events, want 1", n)
	}
	text := e.text(`SELECT text FROM needs_you WHERE run_id = ? AND kind = 'stall'`, r.ID)
	for _, want := range []string{"run 1", `"quiet/flag"`, "10m0s", "physa run stop 1"} {
		if !contains(text, want) {
			t.Errorf("item text %q lacks %q", text, want)
		}
	}
	if who := e.text(`SELECT person FROM needs_you WHERE run_id = ? AND kind = 'stall'`, r.ID); who != "ana" {
		t.Errorf("the item waits on %q, want ana", who)
	}
	if st := e.lookup(r.ID); !st.Ended.IsZero() {
		t.Error("a stall ended the run")
	}

	// 0 means 30 minutes.
	d := e.start("docs")
	e.c.add(30*time.Minute - time.Second)
	e.watch(d.ID, time.Time{}, 0)
	if n := e.items(d.ID, KindStall, false); n != 0 {
		t.Fatalf("%d items one second before the default", n)
	}
	e.c.add(time.Second)
	e.watch(d.ID, time.Time{}, 0)
	if n := e.items(d.ID, KindStall, true); n != 1 {
		t.Fatalf("%d items at the default, want 1", n)
	}
	if DefaultStall != 30*time.Minute {
		t.Errorf("DefaultStall is %v", DefaultStall)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestWatchProgressEndsTheStall(t *testing.T) {
	e := newEnv(t)
	const stall = 10 * time.Minute
	r := e.start("flag")
	e.c.add(stall)
	e.watch(r.ID, time.Time{}, stall)
	if e.items(r.ID, KindStall, true) != 1 {
		t.Fatal("no stall item")
	}

	// A report's stamp ends it.
	e.c.add(time.Minute)
	e.ask(r.ID, "which way?")
	e.watch(r.ID, time.Time{}, stall)
	if e.items(r.ID, KindStall, true) != 0 || e.events(EventUnstalled) != 1 {
		t.Fatalf("the report did not end the stall: open %d, unstalled events %d", e.items(r.ID, KindStall, true), e.events(EventUnstalled))
	}
	if by := e.text(`SELECT coalesce(done_by, '') FROM needs_you WHERE run_id = ? AND kind = 'stall'`, r.ID); by != "" {
		t.Errorf("the stall ended naming %q", by)
	}

	// A second quiet time adds a second item.
	e.c.add(stall)
	e.watch(r.ID, time.Time{}, stall)
	if e.items(r.ID, KindStall, true) != 1 || e.items(r.ID, KindStall, false) != 2 {
		t.Fatalf("second quiet time: open %d of %d", e.items(r.ID, KindStall, true), e.items(r.ID, KindStall, false))
	}

	// Later output ends it too.
	e.c.add(time.Minute)
	e.watch(r.ID, e.c.Now(), stall)
	if e.items(r.ID, KindStall, true) != 0 || e.events(EventUnstalled) != 2 {
		t.Fatal("output did not end the stall")
	}
	e.c.add(stall - time.Second)
	e.watch(r.ID, e.c.Now().Add(-stall+time.Second), stall)
	if e.items(r.ID, KindStall, false) != 2 {
		t.Fatal("a stall came before the timeout after output")
	}
}

func TestWatchRepeatedStateIsProgress(t *testing.T) {
	e := newEnv(t)
	const stall = 10 * time.Minute
	r := e.start("flag")
	e.state(r.ID, "working")
	for range 4 {
		e.c.add(stall - time.Minute)
		e.state(r.ID, "working")
		e.watch(r.ID, time.Time{}, stall)
		if n := e.items(r.ID, KindStall, false); n != 0 {
			t.Fatalf("a repeated state stalled the run: %d items", n)
		}
	}
	e.c.add(stall)
	e.watch(r.ID, time.Time{}, stall)
	if n := e.items(r.ID, KindStall, true); n != 1 {
		t.Fatalf("%d items after real quiet, want 1", n)
	}
}

func TestWatchStallsARunBlockedOnAnAsk(t *testing.T) {
	e := newEnv(t)
	const stall = 10 * time.Minute
	r := e.start("flag")
	e.ask(r.ID, "which way?")
	e.c.add(stall)
	e.watch(r.ID, time.Time{}, stall)
	if e.items(r.ID, KindAsk, true) != 1 || e.items(r.ID, KindStall, true) != 1 {
		t.Fatalf("ask items %d, stall items %d, want 1 and 1", e.items(r.ID, KindAsk, true), e.items(r.ID, KindStall, true))
	}
}

func TestWatchLeavesAnEndedRunAlone(t *testing.T) {
	for _, how := range []string{"error", "stop", "result", "lost"} {
		t.Run(how, func(t *testing.T) {
			e := newEnv(t)
			r := e.start("flag")
			e.end(r.ID, how)
			e.settle()
			events, items := e.count(`SELECT count(*) FROM events`), e.count(`SELECT count(*) FROM needs_you`)
			e.c.add(24 * time.Hour)
			e.watch(r.ID, time.Time{}, 10*time.Minute)
			if n := e.items(r.ID, KindStall, false); n != 0 {
				t.Fatalf("%d stall items on a run ended by %s", n, how)
			}
			e.settle()
			if e.count(`SELECT count(*) FROM events`) != events || e.count(`SELECT count(*) FROM needs_you`) != items {
				t.Error("Watch wrote to an ended run")
			}
		})
	}
	e := newEnv(t)
	err := e.s.Submit(bg, func(tx *state.Tx) error { return Watch(tx, 99, time.Time{}, 0) })
	if err == nil {
		t.Fatal("an unknown run was no error")
	}
}
