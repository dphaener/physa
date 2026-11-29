// Package release is earned release at its simplest: one flag per idea,
// keyed by the idea's slug, whose reach climbs a fixed ladder only as far as
// its evidence allows and falls to dark the moment its guardrail trips. The
// evidence is what the app reports, split by the value the flag gave:
// exposures, errors and completed work. Two guardrails fail in opposite
// directions: errors must not rise, and completions must not fall, against
// people who didn't see the idea over the same time. This file holds the rules, with
// no I/O; the store keeps the counts, and releaseserve serves them.
package release

import (
	"fmt"
	"hash/fnv"
	"math"
	"time"
)

// A Rung is how far an idea reaches: no one, the team, a share of people,
// or everyone.
type Rung int

// The ladder, in the order a flag climbs it.
const (
	Dark Rung = iota
	Internal
	Five
	TwentyFive
	Fifty
	NinetyFive
	Everyone
)

// The 95% rung keeps an off group for the largest step, from half of
// everyone, so the tripwire still has people to compare with; the last step
// adds only the 5% left.
var rungNames = []string{"dark", "internal", "5%", "25%", "50%", "95%", "everyone"}

// perTenThousand is the share of non-internal people each rung reaches.
var perTenThousand = []uint32{0, 0, 500, 2500, 5000, 9500, 10000}

func (r Rung) String() string {
	if r < Dark || r > Everyone {
		return fmt.Sprintf("rung %d", int(r))
	}
	return rungNames[r]
}

// Next is the rung above r, and false at the top.
func (r Rung) Next() (Rung, bool) {
	if r >= Everyone {
		return r, false
	}
	return r + 1, true
}

// On says whether the idea keyed key, at rung r, is on for the person
// targetingKey names. Internal people see it from the internal rung up;
// everyone else by a bucket hashed from the key and the person, so a person
// who sees it keeps seeing it as it widens, and each idea's buckets differ.
func On(key string, r Rung, targetingKey string, internal bool) bool {
	switch {
	case r <= Dark:
		return false
	case r >= Everyone:
		return true
	case internal:
		return true
	}
	return Bucket(key, targetingKey) < perTenThousand[r]
}

// Bucket is the person's place, 0 to 9999, for the idea keyed key.
func Bucket(key, targetingKey string) uint32 {
	h := fnv.New32a()
	h.Write([]byte(key))
	h.Write([]byte{0})
	h.Write([]byte(targetingKey))
	return h.Sum32() % 10000
}

// NeedsTargetingKey says whether rung r decides by bucket, so an evaluation
// with no person cannot be answered.
func NeedsTargetingKey(r Rung) bool { return r > Internal && r < Everyone }

// Counts are what one group of people did: how many of them, their
// exposures, and the errors and completions they reported.
type Counts struct {
	Users, Exposures, Errors, Successes int
}

// ErrorRate is errors per exposure, 0 with no exposures.
func (c Counts) ErrorRate() float64 { return rate(c.Errors, c.Exposures) }

// SuccessRate is completions per exposure, 0 with no exposures.
func (c Counts) SuccessRate() float64 { return rate(c.Successes, c.Exposures) }

func rate(k, n int) float64 {
	if n == 0 {
		return 0
	}
	return float64(k) / float64(n)
}

// worse is how many standard errors the rate k1/n1 runs past k2/n2 plus
// margin, on rates adjusted by one success and one failure each (Agresti and
// Caffo), so small and zero counts still give a sensible spread.
func worse(k1, n1, k2, n2 int, margin float64) float64 {
	p1 := float64(k1+1) / float64(n1+2)
	p2 := float64(k2+1) / float64(n2+2)
	se := math.Sqrt(p1*(1-p1)/float64(n1+2) + p2*(1-p2)/float64(n2+2))
	return (p1 - p2 - margin) / se
}

// detectable is the smallest rise in error rate over the baseline that the
// error guardrail would have tripped on with these counts: what "earned"
// can honestly claim to have ruled out.
func detectable(on, base Counts, margin float64) float64 {
	p1 := float64(on.Errors+1) / float64(on.Exposures+2)
	p2 := float64(base.Errors+1) / float64(base.Exposures+2)
	return margin + TripZ*math.Sqrt(p1*(1-p1)/float64(on.Exposures+2)+p2*(1-p2)/float64(base.Exposures+2))
}

// TripZ is how many standard errors a guardrail needs: one-sided 99%, above
// the usual 95% because the server looks again after every report, and each
// look is another chance to cross by luck.
const TripZ = 2.33

// Policy is what a team sets per flag. Bar is the distinct people a rung
// needs, with the idea on and off, before it may widen past it, and
// InternalBar the same for the internal rung, where the team is few. Margin
// is how far, as a rate, the idea may run worse than the people without it
// (0.02 is two points). Dwell is the least time on a rung, since some
// failures take hours to show.
type Policy struct {
	Bar, InternalBar int
	Margin           float64
	Dwell            time.Duration
}

// TripMinimum is the exposures and ErrorFloor the errors the guardrail waits
// for before it judges, so one early error cannot withdraw an idea, and
// EarnMinimum the exposures each side needs before anything is earned, so
// the guardrails have had a fair chance to catch a bad idea first. The
// internal rung's baseline is fixed when the dark period ends, so it too
// must be enough to judge by.
const (
	TripMinimum = 20
	ErrorFloor  = 3
	EarnMinimum = 100
)

// Evidence is what a verdict reads. On is the people with the idea on at
// the current rung since it began; Baseline is who it is judged against:
// internal people during the dark period for the dark and internal rungs,
// otherwise the people with it off over the same time, internal people left
// out of both. At everyone no one has it off, so the baseline is the 95%
// rung's off group and Historic says so. Since is the time at this rung.
type Evidence struct {
	On, Baseline Counts
	Historic     bool
	Since        time.Duration
}

// Verdict is what the evidence says about a flag at rung r.
type Verdict struct {
	// Trip says a guardrail tripped: withdraw the idea now.
	Trip bool
	// Earned says the idea may widen to the next rung.
	Earned bool
	// Why says it in a sentence a person reads.
	Why string
}

// Judge reads e for a flag at rung r under p.
//
// It trips when the evidence is strong that the idea is worse by more than
// the margin, both groups taken as the samples they are: with at least
// TripMinimum exposures on each side, errors at least ErrorFloor and their
// rate more than TripZ standard errors past the baseline's plus the margin,
// or completions as far short of the baseline's minus the margin. The
// completions trip needs a baseline from the same time, from 5% to 95%:
// completions arrive after exposures, so against a settled baseline a fresh
// rung always looks short. At internal a shortfall still earns nothing, so a
// quiet failure stays with the team.
//
// It has earned the next rung when both groups reach the rung's bar in
// distinct people and EarnMinimum exposures, so the guardrails could have
// tripped, the rung has lasted Dwell, the error rate is within the
// margin and the completion rate no more than the margin short. Silence is
// not evidence: a baseline with no completions earns nothing. The dark rung
// is earned by its baseline alone, since nobody has the idea on.
func Judge(r Rung, p Policy, e Evidence) Verdict {
	on, base := e.On, e.Baseline
	if r > Dark && on.Exposures >= TripMinimum && base.Exposures >= TripMinimum {
		if z := worse(on.Errors, on.Exposures, base.Errors, base.Exposures, p.Margin); on.Errors >= ErrorFloor && z > TripZ {
			return Verdict{Trip: true, Why: fmt.Sprintf("errors at %s with it on against %s %s, over %d exposures: %.1f standard errors past the margin",
				pct(on.ErrorRate()), pct(base.ErrorRate()), against(e), on.Exposures, z)}
		}
		if z := worse(base.Successes, base.Exposures, on.Successes, on.Exposures, p.Margin); concurrent(r, e) && base.Successes > 0 && z > TripZ {
			return Verdict{Trip: true, Why: fmt.Sprintf("completions at %s with it on against %s %s, over %d exposures: %.1f standard errors past the margin",
				pct(on.SuccessRate()), pct(base.SuccessRate()), against(e), on.Exposures, z)}
		}
	}
	if r >= Everyone {
		return Verdict{Why: "it reaches everyone"}
	}
	bar := p.Bar
	if r <= Internal {
		bar = p.InternalBar
	}
	if base.Users < bar {
		return Verdict{Why: fmt.Sprintf("the baseline has %d of the %d people it needs", base.Users, bar)}
	}
	if base.Exposures < EarnMinimum {
		return Verdict{Why: fmt.Sprintf("the baseline has %d of the %d exposures a comparison needs", base.Exposures, EarnMinimum)}
	}
	if base.Successes == 0 {
		return Verdict{Why: "no completions reported yet: silence isn't evidence"}
	}
	if r == Dark {
		return Verdict{Earned: true, Why: fmt.Sprintf("a baseline of %d internal people: errors %s, completions %s",
			base.Users, pct(base.ErrorRate()), pct(base.SuccessRate()))}
	}
	switch {
	case on.Users < bar:
		return Verdict{Why: fmt.Sprintf("%d of the %d people this rung needs", on.Users, bar)}
	case on.Exposures < EarnMinimum:
		return Verdict{Why: fmt.Sprintf("%d of the %d exposures this rung needs", on.Exposures, EarnMinimum)}
	case e.Since < p.Dwell:
		return Verdict{Why: fmt.Sprintf("%s of the %s this rung must last", e.Since.Round(time.Second), p.Dwell)}
	case on.ErrorRate() > base.ErrorRate()+p.Margin:
		return Verdict{Why: fmt.Sprintf("errors at %s with it on against %s %s: past the margin", pct(on.ErrorRate()), pct(base.ErrorRate()), against(e))}
	case on.SuccessRate() < base.SuccessRate()-p.Margin:
		return Verdict{Why: fmt.Sprintf("completions at %s with it on against %s %s: short by more than the margin", pct(on.SuccessRate()), pct(base.SuccessRate()), against(e))}
	}
	return Verdict{Earned: true, Why: fmt.Sprintf("no excess errors (%s against %s) and no fewer completions (%s against %s) across %d people and %d exposures, %s; a rise in errors smaller than %s would not have shown",
		pct(on.ErrorRate()), pct(base.ErrorRate()), pct(on.SuccessRate()), pct(base.SuccessRate()), on.Users, on.Exposures, against(e), pct(detectable(on, base, p.Margin)))}
}

// concurrent says the baseline is from the same time as the on group.
func concurrent(r Rung, e Evidence) bool { return r > Internal && !e.Historic }

func against(e Evidence) string {
	if e.Historic {
		return "without it before everyone had it"
	}
	return "without it"
}

func pct(f float64) string { return fmt.Sprintf("%.1f%%", f*100) }
