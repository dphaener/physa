// Package runout converts the state's run records to the wire types of
// client/run, for the engine's run methods and Needs you's: a run, its
// detail with its verdict, a report, an ask with whether it waits, and an
// answer.
package runout

import (
	"time"

	"github.com/dphaener/physa/client/run"
	"github.com/dphaener/physa/internal/state/gate"
	"github.com/dphaener/physa/internal/state/needsyou"
	staterun "github.com/dphaener/physa/internal/state/run"
)

// stamp is t as RFC 3339 in UTC, "" for the zero time.
func stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// Run converts a run.
func Run(r staterun.Run) run.Out {
	return run.Out{ID: r.ID, Pursuit: r.Pursuit, Change: r.Change, PlanRevision: r.PlanRevision, Level: r.Level, State: r.State, Branch: r.Branch, Commit: r.Commit,
		PR: r.PR, EndReason: r.EndReason, StderrTail: r.StderrTail, Started: stamp(r.Started), Ended: stamp(r.Ended)}
}

// Show converts a run's detail and its verdict at the boundary: every list
// is non-nil, so it is [] in JSON, and what the record lacks is read off the
// items as given.
func Show(d staterun.Detail, v gate.View) run.ShowOut {
	out := run.ShowOut{Run: Run(d.Run), Acceptance: []run.ItemOut{}, Outcomes: []run.OutcomeOut{}, Asks: []run.AskOut{}, Calls: []run.CallOut{}, Findings: []run.FindingOut{},
		Lacks: run.LacksOut{Result: d.Commit == "", Items: []int{}}, Verdict: run.VerdictOut{Verdict: v.Verdict, Commit: v.Commit, Reasons: []run.ReasonOut{}}}
	for _, r := range v.Reasons {
		out.Verdict.Reasons = append(out.Verdict.Reasons, run.ReasonOut{Kind: r.Kind, Item: r.Item, Text: r.Text})
	}
	for _, it := range d.Acceptance {
		item := run.ItemOut{Item: it.Item, Text: it.Text, Outcome: "missing"}
		if o := it.Outcome; o != nil {
			item.Outcome, item.Commit, item.VouchedBy = o.Verdict, o.Commit, o.VouchedBy
		} else {
			out.Lacks.Items = append(out.Lacks.Items, it.Item)
		}
		out.Acceptance = append(out.Acceptance, item)
	}
	for _, o := range d.Outcomes {
		out.Outcomes = append(out.Outcomes, run.OutcomeOut{ID: o.ID, Item: o.Item, Verdict: o.Verdict, Commit: o.Commit, VouchedBy: o.VouchedBy, Stale: o.Stale, At: stamp(o.At)})
	}
	for _, a := range d.Asks {
		out.Asks = append(out.Asks, run.AskOut{ID: a.ID, Question: a.Question, At: stamp(a.At), Answer: a.Answer, AnsweredBy: a.AnsweredBy, AnsweredAt: stamp(a.AnsweredAt)})
	}
	for _, c := range d.Calls {
		out.Calls = append(out.Calls, run.CallOut{ID: c.ID, Choice: c.Choice, Reason: c.Reason, At: stamp(c.At)})
	}
	for _, f := range d.Findings {
		out.Findings = append(out.Findings, run.FindingOut{ID: f.ID, Check: f.Check, Level: f.Level, Text: f.Text, SaidBy: f.SaidBy, At: stamp(f.At)})
	}
	return out
}

// Report converts one thing a harness reported on a run.
func Report(r staterun.Report) run.ReportOut {
	return run.ReportOut{ID: r.ID, Stale: r.Stale, SaidBy: r.SaidBy}
}

// Asked converts a stored ask, saying whether it waits in Needs you.
func Asked(a needsyou.Asked) run.ReportOut {
	out := Report(a.Report)
	out.Waits = a.Waits
	return out
}

// Answer converts a stored answer, with the state the answer left its run in.
func Answer(a needsyou.Answered) run.AnswerOut {
	return run.AnswerOut{Run: a.Run.ID, Ask: a.Ask, Answer: a.Answer, AnsweredBy: a.By, AnsweredAt: stamp(a.At), State: a.Run.State}
}
