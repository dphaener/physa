package decide

import (
	"reflect"
	"testing"
)

func abc() []Change {
	return []Change{{Name: "a"}, {Name: "b"}, {Name: "c", After: []string{"a", "b"}}}
}

func landed(names ...string) map[string]bool {
	m := map[string]bool{}
	for _, n := range names {
		m[n] = true
	}
	return m
}

func holds(o Output) map[string]string {
	m := map[string]string{}
	for _, h := range o.Held {
		m[h.Change] = h.Reason
	}
	return m
}

func TestDecideThreeChangePlan(t *testing.T) {
	running := RunFacts{Unended: true}
	cases := []struct {
		name  string
		in    Input
		start []string
		held  map[string]string
	}{
		{"nothing started", Input{Landed: landed(), Free: 5}, []string{"a", "b"},
			map[string]string{"c": "after a has not landed"}},
		{"both running", Input{Landed: landed(), Free: 5, Runs: map[string]RunFacts{"a": running, "b": running}}, nil,
			map[string]string{"a": ReasonUnended, "b": ReasonUnended, "c": "after a has not landed"}},
		{"one landed", Input{Landed: landed("a"), Free: 5, Runs: map[string]RunFacts{"b": running}}, nil,
			map[string]string{"b": ReasonUnended, "c": "after b has not landed"}},
		{"both landed", Input{Landed: landed("a", "b"), Free: 5}, []string{"c"}, map[string]string{}},
		{"c running", Input{Landed: landed("a", "b"), Free: 5, Runs: map[string]RunFacts{"c": running}}, nil,
			map[string]string{"c": ReasonUnended}},
		{"all landed", Input{Landed: landed("a", "b", "c"), Free: 5}, nil, map[string]string{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.in.Changes = abc()
			got := Decide(c.in)
			if !reflect.DeepEqual(got.Start, c.start) {
				t.Errorf("Start = %v, want %v", got.Start, c.start)
			}
			if h := holds(got); !reflect.DeepEqual(h, c.held) {
				t.Errorf("Held = %v, want %v", h, c.held)
			}
		})
	}
}

func TestDecideHoldsEachRuleAlone(t *testing.T) {
	cases := []struct {
		name   string
		change Change
		facts  RunFacts
		want   string
	}{
		{"after not landed", Change{Name: "x", After: []string{"y"}}, RunFacts{}, "after y has not landed"},
		{"unended", Change{Name: "x"}, RunFacts{Unended: true}, ReasonUnended},
		{"open pr", Change{Name: "x"}, RunFacts{OpenPR: "https://h/1"}, ReasonOpenPR + "https://h/1"},
		{"merged pr", Change{Name: "x"}, RunFacts{MergedPR: "https://h/2"}, ReasonMerged + "https://h/2"},
		{"abandoned", Change{Name: "x"}, RunFacts{Abandoned: true}, ReasonAbandoned},
		{"no pr", Change{Name: "x"}, RunFacts{NoPR: true}, ReasonNoPR},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Decide(Input{
				Changes: []Change{{Name: "y"}, c.change},
				Landed:  landed("z"),
				Runs:    map[string]RunFacts{"x": c.facts},
				Free:    3,
			})
			if h := holds(got)["x"]; h != c.want {
				t.Errorf("reason = %q, want %q", h, c.want)
			}
			for _, s := range got.Start {
				if s == "x" {
					t.Errorf("x was started")
				}
			}
		})
	}
}

func TestDecideRuleOrder(t *testing.T) {
	cases := []struct {
		name  string
		after []string
		facts RunFacts
		want  string
	}{
		{"after before unended", []string{"y"}, RunFacts{Unended: true}, "after y has not landed"},
		{"unended before open pr", nil, RunFacts{Unended: true, OpenPR: "https://h/1"}, ReasonUnended},
		{"open pr before merged", nil, RunFacts{OpenPR: "https://h/1", MergedPR: "https://h/2"}, ReasonOpenPR + "https://h/1"},
		{"merged before abandoned", nil, RunFacts{MergedPR: "https://h/2", Abandoned: true}, ReasonMerged + "https://h/2"},
		{"abandoned before no pr", nil, RunFacts{Abandoned: true, NoPR: true}, ReasonAbandoned},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Decide(Input{
				Changes: []Change{{Name: "y"}, {Name: "x", After: c.after}},
				Runs:    map[string]RunFacts{"x": c.facts, "y": {Unended: true}},
				Free:    3,
			})
			if h := holds(got)["x"]; h != c.want {
				t.Errorf("reason = %q, want %q", h, c.want)
			}
		})
	}
}

func TestDecideFirstUnlandedAfterInChangesOwnOrder(t *testing.T) {
	got := Decide(Input{
		Changes: []Change{{Name: "a"}, {Name: "b"}, {Name: "c", After: []string{"b", "a"}}},
		Landed:  landed(),
		Free:    0,
	})
	if r := holds(got)["c"]; r != "after b has not landed" {
		t.Errorf("reason = %q", r)
	}
}

func TestDecideAfterNameNotInPlan(t *testing.T) {
	got := Decide(Input{Changes: []Change{{Name: "x", After: []string{"ghost"}}}, Free: 2})
	if r := holds(got)["x"]; r != "after ghost has not landed" {
		t.Errorf("reason = %q", r)
	}
	if len(got.Start) != 0 {
		t.Errorf("Start = %v", got.Start)
	}
}

func TestDecideSlots(t *testing.T) {
	ready := []Change{{Name: "a"}, {Name: "b"}, {Name: "c"}}
	cases := []struct {
		name  string
		free  int
		start []string
		noFit []string
	}{
		{"no free slot zero", 0, nil, []string{"a", "b", "c"}},
		{"no free slot negative", -2, nil, []string{"a", "b", "c"}},
		{"one free slot keeps plan order", 1, []string{"a"}, []string{"b", "c"}},
		{"more free than ready", 9, []string{"a", "b", "c"}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Decide(Input{Changes: ready, Free: c.free})
			if !reflect.DeepEqual(got.Start, c.start) {
				t.Errorf("Start = %v, want %v", got.Start, c.start)
			}
			h := holds(got)
			if len(h) != len(c.noFit) {
				t.Errorf("Held = %v, want %v", h, c.noFit)
			}
			for _, n := range c.noFit {
				if h[n] != ReasonNoSlot {
					t.Errorf("%s reason = %q, want %q", n, h[n], ReasonNoSlot)
				}
			}
		})
	}
}

func TestDecideSlotsSkipHeldChanges(t *testing.T) {
	got := Decide(Input{
		Changes: []Change{{Name: "a"}, {Name: "b"}, {Name: "c"}},
		Runs:    map[string]RunFacts{"a": {Unended: true}},
		Free:    1,
	})
	if !reflect.DeepEqual(got.Start, []string{"b"}) {
		t.Errorf("Start = %v, want [b]", got.Start)
	}
	if r := holds(got)["c"]; r != ReasonNoSlot {
		t.Errorf("c reason = %q", r)
	}
}

func TestDecideUnseenPRCountsAsOpen(t *testing.T) {
	// The caller sets OpenPR for a PR the forge has never described.
	got := Decide(Input{
		Changes: []Change{{Name: "a"}},
		Runs:    map[string]RunFacts{"a": {OpenPR: "https://h/9"}},
		Free:    1,
	})
	if len(got.Start) != 0 || holds(got)["a"] != ReasonOpenPR+"https://h/9" {
		t.Errorf("got %+v", got)
	}
}

func TestDecideAnsweredAbandonedNoLongerHolds(t *testing.T) {
	// The closed PR sets no fact once answered: the caller leaves
	// Abandoned false and OpenPR empty, so the change is ready again.
	got := Decide(Input{
		Changes: []Change{{Name: "a"}},
		Runs:    map[string]RunFacts{"a": {}},
		Free:    1,
	})
	if !reflect.DeepEqual(got.Start, []string{"a"}) || len(got.Held) != 0 {
		t.Errorf("got %+v", got)
	}
}

func TestDecideLandedIsNeitherStartedNorHeld(t *testing.T) {
	got := Decide(Input{
		Changes: []Change{{Name: "a"}},
		Landed:  landed("a"),
		Runs:    map[string]RunFacts{"a": {Unended: true, Abandoned: true}},
		Free:    1,
	})
	if len(got.Start) != 0 || len(got.Held) != 0 {
		t.Errorf("got %+v", got)
	}
}
