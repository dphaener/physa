package walkrun

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dphaener/physa/internal/adapter"
	"github.com/dphaener/physa/internal/areas"
	"github.com/dphaener/physa/internal/initrecord"
	"github.com/dphaener/physa/internal/walk"
)

// hookStore is init's record with a say in what the walk stores.
type hookStore struct {
	*initrecord.Store
	putArea func(initrecord.WalkArea) error // runs before an area is stored; its error is returned in place of storing
	putWalk error                           // when set, PutWalk fails with it
}

func (h hookStore) PutWalkArea(ctx context.Context, a initrecord.WalkArea) error {
	if h.putArea != nil {
		if err := h.putArea(a); err != nil {
			return err
		}
	}
	return h.Store.PutWalkArea(ctx, a)
}

func (h hookStore) PutWalk(ctx context.Context, w initrecord.Walk) error {
	if h.putWalk != nil {
		return h.putWalk
	}
	return h.Store.PutWalk(ctx, w)
}

// keptNames returns the areas kept in init's record, ordered by name.
func keptNames(t *testing.T, st *initrecord.Store) []string {
	t.Helper()
	rows, err := st.WalkAreas(context.WithoutCancel(t.Context()))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range rows {
		out = append(out, r.Area)
	}
	return out
}

// startedAreas returns the area of every session f started, sorted.
func startedAreas(f *fakeAgent) []string {
	var out []string
	for _, s := range f.specs {
		if !s.Resume {
			out = append(out, f.areas[s.SessionID])
		}
	}
	slices.Sort(out)
	return out
}

func capped(names ...string) func(string) error {
	return func(area string) error {
		if slices.Contains(names, area) {
			return fmt.Errorf("%w: the test's cap", adapter.ErrCapped)
		}
		return nil
	}
}

// with returns s with f as its agent.
func with(s Session, f *fakeAgent) Session {
	s.Agent = func() (adapter.Adapter, error) { return f, nil }
	return s
}

// A walk the cap stops after two of four areas keeps those two and stores no
// walk; a continued walk says so, starts sessions only for the other two and
// stores the walk.
func TestRunCapKeepsWholeAreasAndContinueWalksTheRest(t *testing.T) {
	t.Parallel()
	f := &fakeAgent{reply: answers(nil), refuse: capped("tooling", "search")}
	st, s := setup(t, f, storedFour)
	res, err := Run(t.Context(), st, s)
	var stuck *Stuck
	if !errors.Is(err, adapter.ErrCapped) || errors.As(err, &stuck) || strings.Contains(err.Error(), "did not end whole") {
		t.Fatalf("err = %v; want the cap's refusal, naming no failed area", err)
	}
	if _, ok := load(t, st); ok {
		t.Error("a capped walk stored a walk")
	}
	if got := keptNames(t, st); !slices.Equal(got, []string{"accounts", "billing"}) {
		t.Fatalf("kept %v, want accounts and billing", got)
	}
	if res.Kept != 0 || res.Done != 2 || res.Of != 4 || res.KeptLine() != "2 of 4 areas are kept, and physa init --walk walks the other 2" {
		t.Errorf("kept %d, done %d of %d: %s", res.Kept, res.Done, res.Of, res.KeptLine())
	}
	t.Logf("first run: sessions for %v, kept %v; %s; error: %v", startedAreas(f), keptNames(t, st), res.KeptLine(), err)

	again := &fakeAgent{reply: answers(nil)}
	var progress bytes.Buffer
	s = with(s, again)
	s.Progress = &progress
	res, err = Run(t.Context(), st, s)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("second run: sessions for %v\n%s", startedAreas(again), progress.String())
	if got := startedAreas(again); !slices.Equal(got, []string{"search", "tooling"}) {
		t.Errorf("the second run started sessions for %v, want only search and tooling", got)
	}
	if !strings.HasPrefix(progress.String(), "physa init: walk: 2 of 4 areas are kept from an earlier walk; walking the other 2\n") {
		t.Errorf("progress does not begin with what was kept:\n%s", progress.String())
	}
	rec, ok := load(t, st)
	if !ok {
		t.Fatal("the continued walk stored no walk")
	}
	ownedOnce(t, rec, storedFour)
	if res.Kept != 2 || res.Done != 4 || res.Of != 4 || res.Capabilities != 5 || len(res.Areas) != 4 || len(rec.Sessions) != 4 {
		t.Errorf("result %+v, sessions %v", res, rec.Sessions)
	}
	if want := (adapter.Tokens{Input: 40, CachedInput: 8, Output: 12}); res.Tokens != want {
		t.Errorf("tokens %+v, want both runs' %+v", res.Tokens, want)
	}
	if got := keptNames(t, st); len(got) != 0 {
		t.Errorf("the stored walk left %v kept", got)
	}
	var text bytes.Buffer
	if err := Text(&text, res); err != nil || !strings.Contains(text.String(), "\nAn earlier walk kept 2 of the 4 areas; this one walked the other 2.\n") {
		t.Errorf("text (%v):\n%s", err, text.String())
	}
}

// A stuck area is named and exits as stuck even when the cap refused another
// in the same run, which is not named.
func TestRunStuckBesideTheCapNamesOnlyTheStuck(t *testing.T) {
	t.Parallel()
	f := &fakeAgent{reply: answers(map[string][]string{"billing": {billingLeavesCart, `{}`, `{"add":{}}`}}), refuse: capped("search")}
	st, s := setup(t, f, storedFour)
	_, err := Run(t.Context(), st, s)
	var stuck *Stuck
	if !errors.As(err, &stuck) || stuck.Areas != 1 || stuck.Done != 2 || stuck.Of != 4 {
		t.Fatalf("err = %v; want billing stuck with 2 of 4 kept", err)
	}
	if !strings.Contains(err.Error(), "1 of 4 areas did not end whole: billing: still not whole") || !strings.HasSuffix(err.Error(), "; 2 of 4 areas are kept, and physa init --walk walks only what is left") || strings.Contains(err.Error(), "search") {
		t.Errorf("error: %v", err)
	}
	if got := keptNames(t, st); !slices.Equal(got, []string{"accounts", "tooling"}) {
		t.Errorf("kept %v", got)
	}
}

const payingLeavesCart = `{"capabilities":[{"name":"payments","promise":"People pay.","sources":["app/billing/pay.go"],"tests":[],"docs":[]}]}`

// A split area with one part whole and the other stuck is not kept, and
// nothing of its whole part is: a rerun walks it again from its split.
func TestRunSplitWithAPartNotWholeIsNotKept(t *testing.T) {
	t.Parallel()
	f := &fakeAgent{reply: answers(map[string][]string{"billing": {billingSplit}, "invoicing": {invoicingAgain, invoicingNew}, "paying": {payingLeavesCart, `{}`, `{"add":{}}`}})}
	st, s := setup(t, f, stored)
	res, err := Run(t.Context(), st, s)
	var stuck *Stuck
	if !errors.As(err, &stuck) || !strings.Contains(err.Error(), "1 of 3 areas did not end whole: paying: still not whole after 2 fix rounds") || !strings.Contains(err.Error(), "the other 2 are kept") {
		t.Fatalf("err = %v; want the part named and the others kept", err)
	}
	if strings.Contains(err.Error(), "invoicing") {
		t.Errorf("the error names the part that ended whole: %v", err)
	}
	if _, ok := load(t, st); ok {
		t.Error("a walk was stored")
	}
	if got := keptNames(t, st); !slices.Equal(got, []string{"accounts", "tooling"}) {
		t.Fatalf("kept %v, want accounts and tooling and nothing of billing", got)
	}
	if res.Done != 2 || res.Of != 3 {
		t.Errorf("done %d of %d", res.Done, res.Of)
	}
	t.Logf("first run: kept %v; error: %v", keptNames(t, st), err)

	again := &fakeAgent{reply: splitAnswers()}
	if _, err = Run(t.Context(), st, with(s, again)); err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, spec := range again.specs {
		if !spec.Resume {
			order = append(order, again.areas[spec.SessionID])
		}
	}
	t.Logf("the rerun started sessions for %v", order)
	if got := startedAreas(again); !slices.Equal(got, []string{"billing", "invoicing", "paying"}) || order[0] != "billing" {
		t.Errorf("the rerun started %v, want billing's own session and then its parts'", order)
	}
	if top := again.of("billing"); len(top) != 1 || top[0].System != walk.Walk+"\n"+walk.Split {
		t.Errorf("billing was not walked again from its split: %+v", top)
	}
	rec, ok := load(t, st)
	if !ok || len(rec.Splits) != 1 || len(rec.Sessions) != 5 {
		t.Fatalf("stored %v, splits %v, sessions %v", ok, rec.Splits, rec.Sessions)
	}
	ownedOnce(t, rec, []areas.AreaRecord{stored[0], {Name: "invoicing", Files: []string{"app/billing/invoice.go"}},
		{Name: "paying", Files: []string{"app/billing/pay.go", "web/cart/cart.js"}}, stored[2]})
}

// A cancel after one area ended whole and while the others' sessions run
// keeps the ended one, though ctx is done when it is stored, and not the cut
// ones; a continued walk walks only those.
func TestRunCancelKeepsTheEndedAreaNotTheCutOne(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	running := make(chan struct{})
	f := &fakeAgent{block: map[string]bool{"billing": true, "tooling": true}, started: make(chan struct{}, len(stored))}
	f.reply = func(area string, _ int, _ adapter.Spec) string {
		<-running // accounts answers once every session runs
		return fenceJSON(good[area])
	}
	raw, s := setup(t, f, stored)
	st := hookStore{Store: raw, putArea: func(initrecord.WalkArea) error {
		cancel() // the interrupt lands after accounts ended whole and before it is stored
		return nil
	}}
	go func() {
		for range stored {
			<-f.started
		}
		close(running)
	}()
	res, err := Run(ctx, st, s)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v; want cancelled", err)
	}
	if _, ok := load(t, raw); ok {
		t.Error("a cancelled walk stored a walk")
	}
	if got := keptNames(t, raw); !slices.Equal(got, []string{"accounts"}) {
		t.Fatalf("kept %v, want only accounts, whose session ended whole", got)
	}
	if res.Done != 1 || res.Of != 3 || res.KeptLine() != "1 of 3 areas is kept, and physa init --walk walks the other 2" {
		t.Errorf("done %d of %d: %s", res.Done, res.Of, res.KeptLine())
	}
	t.Logf("kept %v; %s; error: %v", keptNames(t, raw), res.KeptLine(), err)

	again := &fakeAgent{reply: answers(nil)}
	if _, err := Run(context.WithoutCancel(ctx), raw, with(s, again)); err != nil {
		t.Fatal(err)
	}
	if got := startedAreas(again); !slices.Equal(got, []string{"billing", "tooling"}) {
		t.Errorf("the continued walk started %v, want the two cut areas", got)
	}
	rec, _ := load(t, raw)
	ownedOnce(t, rec, stored)
}

// body returns the stored walk row and its body without its sessions.
func body(t *testing.T, st *initrecord.Store) (initrecord.Walk, string) {
	t.Helper()
	w, ok, err := st.Walk(t.Context())
	if err != nil || !ok {
		t.Fatalf("no walk stored (%v)", err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(w.Body, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["sessions"]; !ok {
		t.Fatal("the body has no sessions")
	}
	delete(m, "sessions")
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return w, string(out)
}

// A walk stopped and continued stores the body a one-run walk of the same
// answers stores, byte for byte apart from its sessions: the rename too,
// where the area holding the taken name was walked in the second run and the
// renamed one, a part of a split area, in the first.
func TestRunTwoRunsStoreTheSameWalkAsOne(t *testing.T) {
	t.Parallel()
	reply := func() func(string, int, adapter.Spec) string {
		return answers(map[string][]string{"billing": {billingSplit},
			"invoicing": {`{"capabilities":[{"name":"invoices","promise":"People get invoices.","sources":["app/billing/"],"tests":["spec/"],"docs":[]}]}`},
			"paying":    {`{"capabilities":[{"name":"sign-in","promise":"People pay signed in.","sources":["app/billing/pay.go"],"tests":[],"docs":["docs/"]}],"shared":[{"path":"web/cart/cart.js","reason":"The cart."}]}`}})
	}
	one := &fakeAgent{reply: reply()}
	stOne, sOne := setup(t, one, storedFour)
	resOne, err := Run(t.Context(), stOne, sOne)
	if err != nil {
		t.Fatal(err)
	}
	rowOne, bodyOne := body(t, stOne)

	first := &fakeAgent{reply: reply(), refuse: capped("accounts", "search")}
	st, s := setup(t, first, storedFour)
	if _, err := Run(t.Context(), st, s); !errors.Is(err, adapter.ErrCapped) {
		t.Fatalf("first run: err = %v; want the cap's refusal", err)
	}
	if got := keptNames(t, st); !slices.Equal(got, []string{"billing", "tooling"}) {
		t.Fatalf("first run kept %v, want billing and tooling", got)
	}
	second := &fakeAgent{reply: reply()}
	resTwo, err := Run(t.Context(), st, with(s, second))
	if err != nil {
		t.Fatal(err)
	}
	if got := startedAreas(second); !slices.Equal(got, []string{"accounts", "search"}) {
		t.Fatalf("second run started %v", got)
	}
	rowTwo, bodyTwo := body(t, st)
	if bodyOne != bodyTwo {
		t.Errorf("the bodies differ apart from sessions:\n one %s\n two %s", bodyOne, bodyTwo)
	}
	rec, _ := load(t, st)
	if want := []walk.Rename{{Area: "paying", From: "sign-in", To: "sign-in-2"}}; !reflect.DeepEqual(rec.Renamed, want) {
		t.Errorf("renamed %+v, want %+v", rec.Renamed, want)
	}
	t.Logf("both bodies, apart from sessions: %s", bodyTwo)

	id := func(f *fakeAgent, area string) string { return f.of(area)[0].SessionID }
	parts := []string{id(first, "invoicing"), id(first, "paying")}
	got := rec.Sessions
	if len(got) != 6 || got[0] != id(second, "accounts") || got[1] != id(first, "billing") || !slices.Contains(parts, got[2]) || !slices.Contains(parts, got[3]) || got[2] == got[3] ||
		got[4] != id(first, "tooling") || got[5] != id(second, "search") {
		t.Errorf("sessions %v are not both runs' in stored area order", got)
	}
	want := initrecord.Walk{AreasAt: areasAt, At: walkAt, Model: "fake-model", Input: 60, CachedInput: 12, Output: 18}
	rowOne.Body, rowTwo.Body = nil, nil
	if !reflect.DeepEqual(rowTwo, want) || !reflect.DeepEqual(rowOne, want) {
		t.Errorf("walk rows\n one %+v\n two %+v\nwant %+v", rowOne, rowTwo, want)
	}
	resTwo.Kept = 0
	if !reflect.DeepEqual(resOne, resTwo) {
		t.Errorf("results differ apart from what was kept:\n one %+v\n two %+v", resOne, resTwo)
	}
}

// After a whole walk nothing is kept, so another walk starts a session for
// every area; a kept row of other areas is not kept either.
func TestRunAgainAfterAWholeWalkWalksEveryArea(t *testing.T) {
	t.Parallel()
	f := &fakeAgent{reply: answers(nil)}
	st, s := setup(t, f, stored)
	if _, err := Run(t.Context(), st, s); err != nil {
		t.Fatal(err)
	}
	if got := keptNames(t, st); len(got) != 0 {
		t.Fatalf("a whole walk left %v kept", got)
	}
	for _, stale := range []initrecord.WalkArea{
		{Area: "accounts", AreasAt: areasAt.Add(-time.Hour), At: walkAt, Body: []byte(`{"name":"accounts"}`)},
		{Area: "gone", AreasAt: areasAt, At: walkAt, Body: []byte(`{"name":"gone"}`)},
		{Area: "billing", AreasAt: areasAt, At: walkAt, Body: []byte(`not json`)},
	} {
		if err := st.PutWalkArea(t.Context(), stale); err != nil {
			t.Fatal(err)
		}
	}
	again := &fakeAgent{reply: answers(nil)}
	var progress bytes.Buffer
	s = with(s, again)
	s.Progress = &progress
	res, err := Run(t.Context(), st, s)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("the second walk started sessions for %v", startedAreas(again))
	if got := startedAreas(again); !slices.Equal(got, []string{"accounts", "billing", "tooling"}) || res.Kept != 0 {
		t.Errorf("the second walk started %v and kept %d, want a session for every area", got, res.Kept)
	}
	if strings.Contains(progress.String(), "kept") {
		t.Errorf("progress speaks of kept areas:\n%s", progress.String())
	}
	var text bytes.Buffer
	if err := Text(&text, res); err != nil || strings.Contains(text.String(), "earlier walk") {
		t.Errorf("text of a one-run walk (%v):\n%s", err, text.String())
	}
}

// An area whose row cannot be stored fails with the store's error, and is
// walked again.
func TestRunKeptAreaThatCannotBeStoredFails(t *testing.T) {
	t.Parallel()
	f := &fakeAgent{reply: answers(nil)}
	raw, s := setup(t, f, stored)
	st := hookStore{Store: raw, putArea: func(a initrecord.WalkArea) error {
		if a.Area == "billing" {
			return errors.New("disk full")
		}
		return nil
	}}
	_, err := Run(t.Context(), st, s)
	var stuck *Stuck
	if !errors.As(err, &stuck) || !strings.Contains(err.Error(), "billing: disk full; the other 2 are kept") {
		t.Fatalf("err = %v", err)
	}
	if got := keptNames(t, raw); !slices.Equal(got, []string{"accounts", "tooling"}) {
		t.Errorf("kept %v", got)
	}
	if _, ok := load(t, raw); ok {
		t.Error("a walk was stored")
	}
}

// With every area kept and no walk stored, a walk resolves no agent, starts
// no session and stores the walk from the kept areas.
func TestRunEveryAreaKeptStartsNoSession(t *testing.T) {
	t.Parallel()
	f := &fakeAgent{reply: answers(nil)}
	raw, s := setup(t, f, stored)
	res, err := Run(t.Context(), hookStore{Store: raw, putWalk: errors.New("disk full")}, s)
	if err == nil || err.Error() != "disk full" || res.Done != 3 {
		t.Fatalf("err = %v, done %d", err, res.Done)
	}
	if got := keptNames(t, raw); len(got) != 3 || res.KeptLine() != "every area is kept, and physa init --walk stores the walk without walking any again" {
		t.Fatalf("kept %v: %s", got, res.KeptLine())
	}
	var progress bytes.Buffer
	s.Progress = &progress
	s.Agent = func() (adapter.Adapter, error) { return nil, errors.New("no agent is needed") }
	res, err = Run(t.Context(), raw, s)
	if err != nil {
		t.Fatal(err)
	}
	if progress.String() != "physa init: walk: every area is kept from an earlier walk; none is walked again\n" {
		t.Errorf("progress:\n%s", progress.String())
	}
	rec, ok := load(t, raw)
	if !ok || res.Kept != 3 || res.Done != 3 || len(rec.Sessions) != 3 || len(keptNames(t, raw)) != 0 {
		t.Fatalf("stored %v, result %+v, sessions %v", ok, res, rec.Sessions)
	}
	ownedOnce(t, rec, stored)
	if want := (adapter.Tokens{Input: 30, CachedInput: 6, Output: 9}); res.Tokens != want || res.Model != "fake-model" {
		t.Errorf("tokens %+v, model %q", res.Tokens, res.Model)
	}
	var text bytes.Buffer
	if err := Text(&text, res); err != nil || !strings.Contains(text.String(), "\nAn earlier walk kept every area; this one walked none.\n") {
		t.Errorf("text (%v):\n%s", err, text.String())
	}
}

func TestKeptLineAndStuckSayWhatIsKept(t *testing.T) {
	t.Parallel()
	for want, r := range map[string]Result{
		"no area was finished, so nothing of the walk was kept":                               {Of: 4},
		"1 of 4 areas is kept, and physa init --walk walks the other 3":                       {Done: 1, Of: 4},
		"3 of 4 areas are kept, and physa init --walk walks the other 1":                      {Kept: 2, Done: 3, Of: 4},
		"every area is kept, and physa init --walk stores the walk without walking any again": {Done: 4, Of: 4},
	} {
		if got := r.KeptLine(); got != want {
			t.Errorf("KeptLine of %+v = %q, want %q", r, got, want)
		}
	}
	for want, e := range map[string]Stuck{
		"1 of 4 areas did not end whole: billing: x; the other 3 are kept, and physa init --walk walks only what is left": {Reasons: []string{"billing: x"}, Areas: 1, Done: 3, Of: 4},
		"1 of 2 areas did not end whole: billing: x; the other 1 is kept, and physa init --walk walks only what is left":  {Reasons: []string{"billing: x"}, Areas: 1, Done: 1, Of: 2},
		"2 of 4 areas did not end whole: a: x; b: y; 1 of 4 areas is kept, and physa init --walk walks only what is left": {Reasons: []string{"a: x", "b: y"}, Areas: 2, Done: 1, Of: 4},
		"1 of 1 areas did not end whole: billing: x; no area was finished, so nothing of the walk was kept":               {Reasons: []string{"billing: x"}, Areas: 1, Of: 1},
	} {
		if got := e.Error(); got != want {
			t.Errorf("Stuck %+v = %q, want %q", e, got, want)
		}
	}
}
