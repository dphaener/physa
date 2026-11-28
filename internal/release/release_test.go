package release

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func TestJudge(t *testing.T) {
	t.Parallel()
	p := Policy{Bar: 100, InternalBar: 5, Margin: 0.02, Dwell: time.Hour}
	base := Counts{Users: 200, Exposures: 1000, Errors: 10, Successes: 900} // 1% errors, 90% completions
	good := Counts{Users: 100, Exposures: 500, Errors: 5, Successes: 450}
	cases := []struct {
		name         string
		rung         Rung
		e            Evidence
		trip, earned bool
	}{
		{"dark waits for a baseline", Dark, Evidence{Baseline: Counts{Users: 4, Exposures: 150, Successes: 140}}, false, false},
		{"dark with an internal baseline has earned internal", Dark, Evidence{Baseline: Counts{Users: 5, Exposures: 150, Successes: 140}}, false, true},
		{"a baseline too thin to compare", Dark, Evidence{Baseline: Counts{Users: 5, Exposures: 60, Successes: 59}}, false, false},
		{"internal earns nothing before the guardrails could judge", Internal, Evidence{On: Counts{Users: 5, Exposures: 60, Successes: 60}, Baseline: Counts{Users: 5, Exposures: 150, Successes: 140}, Since: 2 * time.Hour}, false, false},
		{"silence earns nothing", Dark, Evidence{Baseline: Counts{Users: 5, Exposures: 150}}, false, false},
		{"too few people", Five, Evidence{On: Counts{Users: 99, Exposures: 5000, Successes: 4500}, Baseline: base, Since: 2 * time.Hour}, false, false},
		{"too soon", Five, Evidence{On: good, Baseline: base, Since: time.Minute}, false, false},
		{"good evidence earns the next rung", Five, Evidence{On: good, Baseline: base, Since: 2 * time.Hour}, false, true},
		{"just past the error margin is not earned, nor a trip", Five, Evidence{On: Counts{Users: 100, Exposures: 100, Errors: 4, Successes: 90}, Baseline: base, Since: 2 * time.Hour}, false, false},
		{"far past the error margin trips", Five, Evidence{On: Counts{Users: 100, Exposures: 100, Errors: 15, Successes: 80}, Baseline: base}, true, false},
		{"one error in twenty is noise", Five, Evidence{On: Counts{Users: 20, Exposures: TripMinimum, Errors: 1, Successes: 18}, Baseline: base}, false, false},
		{"two errors stay under the floor", Five, Evidence{On: Counts{Users: 20, Exposures: TripMinimum, Errors: 2, Successes: 18}, Baseline: base}, false, false},
		{"enough errors at the minimum trip", Five, Evidence{On: Counts{Users: 20, Exposures: TripMinimum, Errors: 6, Successes: 14}, Baseline: base}, true, false},
		{"quiet failure: completions fall, errors don't", TwentyFive, Evidence{On: Counts{Users: 100, Exposures: 300, Successes: 150}, Baseline: base}, true, false},
		{"a fresh internal rung short of completions doesn't trip, and earns nothing", Internal, Evidence{On: Counts{Users: 10, Exposures: 120, Successes: 60}, Baseline: Counts{Users: 10, Exposures: 150, Successes: 150}, Since: 2 * time.Hour}, false, false},
		{"everyone can still trip", Everyone, Evidence{On: Counts{Users: 500, Exposures: 500, Errors: 50, Successes: 400}, Baseline: base, Historic: true}, true, false},
		{"everyone has nothing to earn", Everyone, Evidence{On: good, Baseline: base, Historic: true}, false, false},
		{"dark never trips", Dark, Evidence{On: Counts{Exposures: 500, Errors: 500}, Baseline: Counts{Users: 5, Exposures: 150, Successes: 140}}, false, true},
	}
	for _, c := range cases {
		v := Judge(c.rung, p, c.e)
		if v.Trip != c.trip || v.Earned != c.earned {
			t.Errorf("%s: got trip %v earned %v (%s), want trip %v earned %v", c.name, v.Trip, v.Earned, v.Why, c.trip, c.earned)
		}
		if v.Why == "" {
			t.Errorf("%s: no reason given", c.name)
		}
	}
}

// A bar below the trip minimum must not let an idea running past the margin
// widen before the guardrail is allowed to judge it.
func TestJudgeNeverEarnsPastTheMargin(t *testing.T) {
	t.Parallel()
	v := Judge(Five, Policy{Bar: 10, InternalBar: 1, Margin: 0.02}, Evidence{
		On: Counts{Users: 10, Exposures: 100, Errors: 4, Successes: 90}, Baseline: Counts{Users: 100, Exposures: 200, Errors: 2, Successes: 180}})
	if v.Earned || v.Trip {
		t.Fatalf("got %+v, want neither earned nor tripped", v)
	}
}

func TestOn(t *testing.T) {
	t.Parallel()
	if On("x", Dark, "u", true) || !On("x", Everyone, "u", false) {
		t.Fatal("dark must be off for everyone and everyone on for everyone")
	}
	if !On("x", Internal, "u", true) || On("x", Internal, "u", false) {
		t.Fatal("internal must reach internal people only")
	}
	// A person who sees it keeps seeing it as it widens, and the shares hold.
	seen := map[Rung]int{}
	for i := range 10000 {
		u := fmt.Sprintf("user-%d", i)
		was := false
		for r := Five; r <= Everyone; r++ {
			on := On("checkout", r, u, false)
			if was && !on {
				t.Fatalf("%s lost the idea widening to %s", u, r)
			}
			was = on
			if on {
				seen[r]++
			}
		}
	}
	for r, want := range map[Rung]int{Five: 500, TwentyFive: 2500, Fifty: 5000} {
		if got := seen[r]; got < want*8/10 || got > want*12/10 {
			t.Errorf("%s reached %d of 10000, want about %d", r, got, want)
		}
	}
}

func TestStoreMoves(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "r.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	f, err := s.Add(ctx, "checkout", Policy{Bar: 10, InternalBar: 2, Margin: 0.02, Dwell: time.Minute}, true, "dana")
	if err != nil || f.Rung != Dark || f.Policy.Dwell != time.Minute {
		t.Fatalf("add: %+v, %v", f, err)
	}
	if _, err := s.Add(ctx, "checkout", Policy{Bar: 10}, false, "dana"); !errors.Is(err, ErrExists) {
		t.Fatalf("second add: %v, want ErrExists", err)
	}
	count := func(f Flag, tl Tally) {
		t.Helper()
		if err := s.Count(ctx, f, tl); err != nil {
			t.Fatal(err)
		}
	}
	count(f, Tally{Person: "ana", Internal: true, Exposures: 1})
	count(f, Tally{Person: "ana", Internal: true, Exposures: 1, Successes: 1})
	count(f, Tally{Person: "bo", Internal: true, Exposures: 1, Errors: 1})
	count(f, Tally{Person: "cy", Exposures: 1}) // not internal: no part of the dark baseline
	e, _ := s.Evidence(ctx, f)
	if e.Baseline != (Counts{Users: 2, Exposures: 3, Errors: 1, Successes: 1}) {
		t.Fatalf("dark baseline %+v", e.Baseline)
	}
	f, _ = s.Move(ctx, f, Move{Kind: Widened, From: Dark, To: Internal, By: "evidence", Why: "w"})
	f, _ = s.Move(ctx, f, Move{Kind: Widened, From: Internal, To: Five, By: "evidence", Why: "w"})
	count(f, Tally{Person: "dee", Value: true, Exposures: 1})
	count(f, Tally{Person: "eve", Exposures: 1})
	count(f, Tally{Person: "ana", Value: true, Internal: true, Exposures: 1}) // internal: left out at 5%
	e, _ = s.Evidence(ctx, f)
	if e.On != (Counts{Users: 1, Exposures: 1}) || e.Baseline != (Counts{Users: 1, Exposures: 1}) {
		t.Fatalf("5%% evidence %+v", e)
	}
	stale := f
	f, err = s.Move(ctx, f, Move{Kind: RolledBack, From: Five, To: Dark, By: "guardrail", Why: "r"})
	if err != nil || !f.Fallen || f.Epoch != 1 || f.Rung != Dark {
		t.Fatalf("roll back: %+v, %v", f, err)
	}
	if _, err := s.Move(ctx, stale, Move{Kind: Widened, From: Five, To: TwentyFive, By: "evidence"}); err == nil {
		t.Fatal("a move from a stale flag must be refused")
	}
	// The climb after the fall starts its counts afresh.
	f, _ = s.Move(ctx, f, Move{Kind: Widened, From: Dark, To: Internal, By: "dana", Why: "fixed"})
	e, _ = s.Evidence(ctx, f)
	if e.On.Exposures != 0 || f.Fallen {
		t.Fatalf("after the climb: %+v, %+v", f, e)
	}
	moves, _ := s.Moves(ctx, "checkout")
	if len(moves) != 5 || moves[3].Kind != RolledBack {
		t.Fatalf("moves %+v", moves)
	}
}
