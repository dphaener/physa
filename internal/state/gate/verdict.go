// Package gate decides whether a run's change is ready, from structure alone:
// the result's commit is on the PR's branch and carries the change's Change:
// trailer, and every acceptance item in the run's recorded plan revision has
// an outcome, for the latest result's commit, that names who vouched. It reads
// only the record and the commit's facts; it never runs a team's code, checks
// or tests, and never weighs an outcome's verdict: passed, failed and judged
// all count, since judging the code is the harness's business.
package gate

import (
	"fmt"
	"slices"
	"strings"
)

// The verdict's words: ready, held, and none for a run that ended in error or
// was stopped.
const (
	Ready = "ready"
	Held  = "held"
	None  = "none"
)

// The kinds of reason that hold a change, in the fixed order Decide gives
// them, and Undecided for a result whose verdict is not decided yet.
const (
	NoResult    = "no-result"
	NotOnBranch = "not-on-branch"
	NoTrailer   = "no-trailer"
	Missing     = "missing"
	Stale       = "stale"
	NoVoucher   = "no-voucher"
	Undecided   = "undecided"
)

// Outcome is one outcome as the run recorded it: the acceptance item it is
// for, its verdict, the commit it is for and who vouched.
type Outcome struct {
	Item      int    `json:"item"`
	Verdict   string `json:"verdict"`
	Commit    string `json:"commit"`
	VouchedBy string `json:"vouched_by"`
}

// Facts is what version control says about the result's commit: whether the
// commit is in the repository, the branch refs tried in order, whether any of
// them resolved, whether the commit is on the branch, and the values of the
// commit's own Change: trailer.
type Facts struct {
	Found    bool     `json:"found"`
	Refs     []string `json:"refs"`
	Resolved bool     `json:"resolved"`
	OnBranch bool     `json:"on_branch"`
	Changes  []string `json:"changes"`
}

// Input is everything Decide reads: the acceptance item numbers of the run's
// recorded plan revision in the plan's order, the run's outcomes in stored
// order, the latest result's commit and branch (empty when there is no
// result), the change's name as <pursuit>/<change>, and the commit's facts.
type Input struct {
	Items    []int     `json:"items"`
	Outcomes []Outcome `json:"outcomes"`
	Commit   string    `json:"commit"`
	Branch   string    `json:"branch"`
	Change   string    `json:"change"`
	Facts    Facts     `json:"facts"`
}

// Reason is one thing that holds a change: its kind, the acceptance item it is
// about (0, and left out of JSON, when it is not about an item) and one line
// naming the item or the fact.
type Reason struct {
	Kind string `json:"kind"`
	Item int    `json:"item,omitempty"`
	Text string `json:"text"`
}

// Verdict is whether a change is ready or held, with every reason that holds
// it; Reasons is empty, never nil, when it is ready.
type Verdict struct {
	Verdict string   `json:"verdict"`
	Reasons []Reason `json:"reasons"`
}

// BranchRefs returns the refs tried for a branch, in order: the local branch,
// then origin's.
func BranchRefs(branch string) []string {
	return []string{"refs/heads/" + branch, "refs/remotes/origin/" + branch}
}

// Decide returns the change's verdict and every reason that holds it, in a
// fixed order: no result, then the commit not on the branch, then no Change:
// trailer for the change, then at most one reason per acceptance item in the
// plan's order (missing, stale or no voucher). An item is satisfied by any
// outcome for the latest result's commit that names who vouched; older
// outcomes are history and hold nothing. Decide is pure: it reads only in.
func Decide(in Input) Verdict {
	reasons := []Reason{}
	if in.Commit == "" {
		reasons = append(reasons, Reason{Kind: NoResult, Text: "the run has no result yet"})
	} else {
		reasons = append(reasons, commitReasons(in)...)
	}
	for _, item := range in.Items {
		if r, held := itemReason(in, item); held {
			reasons = append(reasons, r)
		}
	}
	if len(reasons) == 0 {
		return Verdict{Verdict: Ready, Reasons: reasons}
	}
	return Verdict{Verdict: Held, Reasons: reasons}
}

// commitReasons is what the commit's facts hold: not on the branch, then no
// trailer. A commit not in the repository has no trailer to read, so it is
// held for that alone.
func commitReasons(in Input) []Reason {
	c, f := short(in.Commit), in.Facts
	if !f.Found {
		return []Reason{{Kind: NotOnBranch, Text: fmt.Sprintf("commit %s is not in this repository", c)}}
	}
	var out []Reason
	switch {
	case !f.Resolved:
		refs := f.Refs
		if len(refs) == 0 {
			refs = BranchRefs(in.Branch)
		}
		out = append(out, Reason{Kind: NotOnBranch, Text: fmt.Sprintf(
			"branch %s resolves nowhere: tried %s", in.Branch, strings.Join(refs, " and "))})
	case !f.OnBranch:
		out = append(out, Reason{Kind: NotOnBranch, Text: fmt.Sprintf(
			"commit %s is not on branch %s", c, in.Branch)})
	}
	switch {
	case len(f.Changes) == 0:
		out = append(out, Reason{Kind: NoTrailer, Text: fmt.Sprintf(
			"commit %s has no Change: trailer; it needs Change: %s", c, in.Change)})
	case !slices.Contains(f.Changes, in.Change):
		out = append(out, Reason{Kind: NoTrailer, Text: fmt.Sprintf(
			"commit %s has Change: %s, not %s", c, strings.Join(f.Changes, ", "), in.Change)})
	}
	return out
}

// itemReason is what holds one acceptance item, if anything.
func itemReason(in Input, item int) (Reason, bool) {
	var newest string
	seen, forCommit := false, false
	for _, o := range in.Outcomes {
		if o.Item != item {
			continue
		}
		seen, newest = true, o.Commit
		if in.Commit == "" || o.Commit != in.Commit {
			continue
		}
		forCommit = true
		if strings.TrimSpace(o.VouchedBy) != "" {
			return Reason{}, false
		}
	}
	name := fmt.Sprintf("acceptance item %d", item)
	switch {
	case in.Commit == "" && seen:
		return Reason{Kind: Missing, Item: item, Text: name + " has outcomes, but none counts while there is no result"}, true
	case !seen:
		return Reason{Kind: Missing, Item: item, Text: name + " has no outcome"}, true
	case !forCommit:
		return Reason{Kind: Stale, Item: item, Text: fmt.Sprintf(
			"%s's newest outcome is for commit %s, not the result's commit %s", name, short(newest), short(in.Commit))}, true
	default:
		return Reason{Kind: NoVoucher, Item: item, Text: fmt.Sprintf(
			"%s has an outcome for commit %s, but none names who vouched", name, short(in.Commit))}, true
	}
}

// short is a commit's first twelve characters, enough to name it in one line.
func short(commit string) string {
	if len(commit) > 12 {
		return commit[:12]
	}
	return commit
}
