package walkrun

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dphaener/physa/internal/adapter"
	"github.com/dphaener/physa/internal/areas"
	"github.com/dphaener/physa/internal/initrecord"
	"github.com/dphaener/physa/internal/walk"
)

// keptArea is the body of one kept area's row: a top-level area as its
// sessions named it, before any renaming. It holds the area's footprints, or
// its parts with theirs when it split, its session ids in the order they
// started (its own, then its parts') and its fix rounds (its own and its
// parts').
type keptArea struct {
	Name string `json:"name"`
	prints
	Parts     []keptPart `json:"parts"`
	Sessions  []string   `json:"sessions"`
	FixRounds int        `json:"fix_rounds"`
}

// keptPart is one part of a split area: its name, promise and files as the
// split gave them, and its footprints.
type keptPart struct {
	areas.AreaRecord
	prints
}

// prints are the footprints of one area or part: its capabilities under the
// names its session gave, and its shared files.
type prints struct {
	Capabilities []walk.CapabilityRecord `json:"capabilities"`
	Shared       []walk.SharedRecord     `json:"shared"`
}

// keptRow is a kept area's row with its body decoded.
type keptRow struct {
	row  initrecord.WalkArea
	area keptArea
}

// earlier returns the rows an earlier walk kept that this walk keeps: those
// of the stored areas' time whose area is among the stored areas.
func earlier(rows []initrecord.WalkArea, at time.Time, stored []areas.AreaRecord) map[string]keptRow {
	out := map[string]keptRow{}
	for _, row := range rows {
		var k keptArea
		among := slices.ContainsFunc(stored, func(a areas.AreaRecord) bool { return a.Name == row.Area })
		if !among || !row.AreasAt.Equal(at) || json.Unmarshal(row.Body, &k) != nil || k.Name != row.Area {
			continue // not of these areas, or unreadable: the area is walked again
		}
		out[row.Area] = keptRow{row, k}
	}
	return out
}

// found returns j's footprints as the record holds them, none when j failed.
func (j *job) found() prints {
	var p prints
	if j.err != nil {
		return p
	}
	a := j.area
	for _, c := range j.fp.Capabilities {
		named := walk.Capability{Name: c.Name, Promise: c.Promise, Sources: c.Sources, Tests: append([]string{}, c.Tests...), Docs: append([]string{}, c.Docs...), Other: append([]string{}, c.Other...)}
		ent := walk.Entries{Tests: slices.Clone(c.Entries.Tests), Docs: slices.Clone(c.Entries.Docs), Other: slices.Clone(c.Entries.Other)}
		p.Capabilities = append(p.Capabilities, walk.CapabilityRecord{Capability: named, Area: a.Name, Parent: a.Parent, Entries: ent})
	}
	for _, s := range j.fp.Shared {
		p.Shared = append(p.Shared, walk.SharedRecord{Shared: s, Area: a.Name})
	}
	return p
}

// view returns the top-level area j with its parts as a kept area holds it,
// whether or not it ended whole.
func (j *job) view() keptArea {
	k := keptArea{Name: j.area.Name, prints: j.found(), Sessions: j.ids, FixRounds: j.rounds}
	for _, p := range j.parts {
		k.Parts = append(k.Parts, keptPart{areas.AreaRecord{Name: p.area.Name, Promise: p.area.Promise, Files: p.area.Files}, p.found()})
		k.FixRounds += p.rounds
	}
	return k
}

// keep stores the top-level area j in init's record when it and every part
// of it ended whole, whatever became of ctx since. An area not whole is not
// stored, and nothing of its parts is. A row that cannot be stored fails j.
func (r *runner) keep(ctx context.Context, j *job) {
	if j.err != nil || slices.ContainsFunc(j.parts, func(p *job) bool { return p.err != nil }) {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	k := j.view()
	body, _ := json.Marshal(k) // strings and numbers only: it cannot fail
	row := initrecord.WalkArea{Area: k.Name, AreasAt: r.at, At: r.now().UTC(), Model: j.model, Input: j.used.Input, CachedInput: j.used.CachedInput, Output: j.used.Output, Body: body}
	if j.err = r.st.PutWalkArea(context.WithoutCancel(ctx), row); j.err == nil {
		r.kept[k.Name] = keptRow{row, k}
	}
}

// totals sums what the kept areas' sessions used, in stored order, with the
// model of the last row that names one.
func (r *runner) totals(stored []areas.AreaRecord) (model string, t adapter.Tokens) {
	for _, a := range stored {
		if k, ok := r.kept[a.Name]; ok {
			model = cmp.Or(k.row.Model, model)
			t = plus(t, adapter.Tokens{Input: k.row.Input, CachedInput: k.row.CachedInput, Output: k.row.Output})
		}
	}
	return model, t
}

func plus(a, b adapter.Tokens) adapter.Tokens {
	a.Input, a.CachedInput, a.Output = a.Input+b.Input, a.CachedInput+b.CachedInput, a.Output+b.Output
	return a
}

// Stuck is the error of a walk in which areas failed for a reason of their
// own: an answer still not whole after the fix rounds, an unreadable answer,
// an agent failure. An area the cap refused is not among them.
type Stuck struct {
	// Reasons holds each failed area or part with why, in stored order.
	Reasons []string
	// Areas is how many stored areas did not end whole for those reasons; Done
	// of the Of stored areas are kept.
	Areas, Done, Of int
}

func (e *Stuck) Error() string {
	kept := "no area was finished, so nothing of the walk was kept"
	switch {
	case e.Done == 0:
	case e.Done == e.Of-e.Areas:
		kept = fmt.Sprintf("the other %d %s kept, and physa init --walk walks only what is left", e.Done, are(e.Done))
	default:
		kept = fmt.Sprintf("%d of %d areas %s kept, and physa init --walk walks only what is left", e.Done, e.Of, are(e.Done))
	}
	return fmt.Sprintf("%d of %d areas did not end whole: %s; %s", e.Areas, e.Of, strings.Join(e.Reasons, "; "), kept)
}

// stopped is the error of a walk that ended with areas not kept: a *Stuck
// when any failed for a reason of its own, else the cap's refusal.
func (r *runner) stopped(jobs []*job) error {
	e := &Stuck{Done: r.res.Done, Of: r.res.Of}
	var capped error
	for _, j := range jobs {
		if _, ok := r.kept[j.area.Name]; ok {
			continue
		}
		n := len(e.Reasons)
		for _, p := range append([]*job{j}, j.parts...) {
			if errors.Is(p.err, adapter.ErrCapped) {
				capped = cmp.Or(capped, p.err)
			} else if p.err != nil {
				e.Reasons = append(e.Reasons, fmt.Sprintf("%s: %v", p.area.Name, p.err))
			}
		}
		if len(e.Reasons) > n {
			e.Areas++
		}
	}
	if e.Areas > 0 {
		return e
	}
	return fmt.Errorf("the walk stopped before every area was walked: %w", cmp.Or(capped, errors.New("an area was not kept")))
}

// KeptLine says what a stopped walk kept and what physa init --walk does
// next, for the caller to print when the cap or an interrupt stopped it.
func (r Result) KeptLine() string {
	switch {
	case r.Done == 0:
		return "no area was finished, so nothing of the walk was kept"
	case r.Done >= r.Of:
		return "every area is kept, and physa init --walk stores the walk without walking any again"
	}
	return fmt.Sprintf("%d of %d areas %s kept, and physa init --walk walks the other %d", r.Done, r.Of, are(r.Done), r.Of-r.Done)
}

// continuing is the progress line of a walk that keeps areas of an earlier one.
func continuing(kept, of int) string {
	if kept >= of {
		return "physa init: walk: every area is kept from an earlier walk; none is walked again"
	}
	return fmt.Sprintf("physa init: walk: %d of %d areas %s kept from an earlier walk; walking the other %d", kept, of, are(kept), of-kept)
}

func are(n int) string {
	if n == 1 {
		return "is"
	}
	return "are"
}
