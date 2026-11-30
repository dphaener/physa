package initrecord

import (
	"reflect"
	"testing"
	"time"

	"github.com/dphaener/physa/internal/store"
)

func sampleWalkArea(name string) WalkArea {
	t0 := time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)
	return WalkArea{Area: name, AreasAt: t0, At: t0.Add(time.Hour), Model: "m", Input: 10, CachedInput: 2, Output: 3, Body: []byte(`{"area":"` + name + `"}`)}
}

func putWalkAreas(t *testing.T, s *Store, names ...string) {
	t.Helper()
	for _, n := range names {
		if err := s.PutWalkArea(t.Context(), sampleWalkArea(n)); err != nil {
			t.Fatal(err)
		}
	}
}

func requireNoWalkAreas(t *testing.T, s *Store, after string) {
	t.Helper()
	got, err := s.WalkAreas(t.Context())
	if err != nil || len(got) != 0 {
		t.Errorf("WalkAreas after %s = %+v, %v; want none", after, got, err)
	}
}

func TestWalkAreaRoundTripOrdersByArea(t *testing.T) {
	s, _ := open(t)
	putWalkAreas(t, s, "search", "billing")
	got, err := s.WalkAreas(t.Context())
	want := []WalkArea{sampleWalkArea("billing"), sampleWalkArea("search")}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("WalkAreas = %+v, %v; want %+v", got, err, want)
	}
}

func TestWalkAreaReplaceKeepsTheOther(t *testing.T) {
	s, _ := open(t)
	putWalkAreas(t, s, "billing", "search")
	second := sampleWalkArea("billing")
	second.Body = []byte(`{"again":true}`)
	if err := s.PutWalkArea(t.Context(), second); err != nil {
		t.Fatal(err)
	}
	got, err := s.WalkAreas(t.Context())
	if err != nil || len(got) != 2 || string(got[0].Body) != `{"again":true}` || got[1].Area != "search" {
		t.Fatalf("WalkAreas = %+v, %v; want billing replaced and search kept", got, err)
	}
}

func TestWalkAreasEmptyStoreHasNone(t *testing.T) {
	s, _ := open(t)
	requireNoWalkAreas(t, s, "nothing")
}

func TestPutAreasClearsWalkAreas(t *testing.T) {
	s, _ := open(t)
	putWalkAreas(t, s, "billing", "search")
	if err := s.PutAreas(t.Context(), sampleAreas()); err != nil {
		t.Fatal(err)
	}
	requireNoWalkAreas(t, s, "PutAreas")
}

func TestPutWalkClearsWalkAreasAndMore(t *testing.T) {
	s, _ := open(t)
	putWalkAreas(t, s, "billing", "search")
	if err := s.PutWalk(t.Context(), sampleWalk()); err != nil {
		t.Fatal(err)
	}
	requireNoWalkAreas(t, s, "PutWalk")
	if _, ok, err := s.Walk(t.Context()); !ok || err != nil {
		t.Errorf("Walk = %v, %v; want it stored", ok, err)
	}
}

func TestPutWalkStillClearsPlaceAndConsolidateWithAreasKept(t *testing.T) {
	s, _ := open(t)
	putWalkAreas(t, s, "billing")
	if err := s.PutWalk(t.Context(), sampleWalk()); err != nil {
		t.Fatal(err)
	}
	for _, tb := range []string{"init_place", "init_consolidate", "init_walk_area"} {
		var n int
		if err := s.DB().QueryRow("SELECT count(*) FROM " + tb).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s rows = %d, %v; want 0", tb, n, err)
		}
	}
}

func TestPutGatherClearsWalkAreas(t *testing.T) {
	s, _ := open(t)
	putWalkAreas(t, s, "billing", "search")
	if err := s.PutGather(t.Context(), store.Gather{}); err != nil {
		t.Fatal(err)
	}
	requireNoWalkAreas(t, s, "a new gather")
}
