// Package decide chooses which changes of a plan to start now and says why it
// holds each of the others. It reads nothing and writes nothing: the caller
// gathers the facts from the store and starts what it returns.
package decide

// The reasons a change is held. The ones ending in a space are followed by a
// URL; the after reason is AfterPrefix, the change's name and AfterSuffix.
const (
	AfterPrefix     = "after "
	AfterSuffix     = " has not landed"
	ReasonUnended   = "has an unended run"
	ReasonOpenPR    = "has an open PR from an earlier run: "
	ReasonMerged    = "its PR merged and is not on the default branch here yet: "
	ReasonAbandoned = "abandoned: its PR was closed without merging and a person has not answered"
	ReasonNoPR      = "its last run ended without a PR and a person has not said to run it again"
	ReasonNoSlot    = "no free slot"
)

// Change is one change of the plan with the names it comes after.
type Change struct {
	Name  string
	After []string
}

// RunFacts is what the runs of one change say.
type RunFacts struct {
	Unended   bool   // some run has not ended
	OpenPR    string // an ended run's PR the forge says is open, or has never described
	MergedPR  string // a run's PR the forge says merged, while the change has not landed
	Abandoned bool   // an abandoned item for the change is unanswered
	NoPR      bool   // the newest run ended without a PR and nobody said to run it again
}

// Input is everything Decide looks at. Changes are in plan order.
type Input struct {
	Changes []Change
	Landed  map[string]bool
	Runs    map[string]RunFacts
	Free    int // slots free for new runs
}

// Hold says why a change is not started.
type Hold struct {
	Change, Reason string
}

// Output lists the changes to start, in plan order, and the held ones.
// A landed change is in neither.
type Output struct {
	Start []string
	Held  []Hold
}

// Decide walks the changes in plan order. Each landed change is skipped; the
// first rule that applies holds each other one; the rest are ready and are
// started in plan order until Free is used up.
func Decide(in Input) Output {
	var out Output
	free := in.Free
	for _, c := range in.Changes {
		if in.Landed[c.Name] {
			continue
		}
		reason := holdReason(c, in)
		if reason == "" && free <= 0 {
			reason = ReasonNoSlot
		}
		if reason != "" {
			out.Held = append(out.Held, Hold{c.Name, reason})
			continue
		}
		out.Start = append(out.Start, c.Name)
		free--
	}
	return out
}

func holdReason(c Change, in Input) string {
	for _, a := range c.After {
		if !in.Landed[a] {
			return AfterPrefix + a + AfterSuffix
		}
	}
	f := in.Runs[c.Name]
	switch {
	case f.Unended:
		return ReasonUnended
	case f.OpenPR != "":
		return ReasonOpenPR + f.OpenPR
	case f.MergedPR != "":
		return ReasonMerged + f.MergedPR
	case f.Abandoned:
		return ReasonAbandoned
	case f.NoPR:
		return ReasonNoPR
	}
	return ""
}
