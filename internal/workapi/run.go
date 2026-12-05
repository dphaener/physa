package workapi

import (
	"context"

	"github.com/dphaener/physa/client/run"
	"github.com/dphaener/physa/internal/api"
	"github.com/dphaener/physa/internal/engine/runs"
	"github.com/dphaener/physa/internal/state/gate"
	staterun "github.com/dphaener/physa/internal/state/run"
)

func runOut(r staterun.Run) run.Out {
	return run.Out{ID: r.ID, Pursuit: r.Pursuit, Change: r.Change, PlanRevision: r.PlanRevision, Level: r.Level, State: r.State, Branch: r.Branch, Commit: r.Commit,
		PR: r.PR, EndReason: r.EndReason, StderrTail: r.StderrTail, Started: stamp(r.Started), Ended: stamp(r.Ended)}
}

// showOut converts a run's detail and its verdict at the boundary: every list
// is non-nil, so it is [] in JSON, and what the record lacks is read off the
// items as given.
func showOut(d staterun.Detail, v gate.View) run.ShowOut {
	out := run.ShowOut{Run: runOut(d.Run), Acceptance: []run.ItemOut{}, Outcomes: []run.OutcomeOut{}, Asks: []run.AskOut{}, Calls: []run.CallOut{}, Findings: []run.FindingOut{},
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
		out.Asks = append(out.Asks, run.AskOut{ID: a.ID, Question: a.Question, At: stamp(a.At)})
	}
	for _, c := range d.Calls {
		out.Calls = append(out.Calls, run.CallOut{ID: c.ID, Choice: c.Choice, Reason: c.Reason, At: stamp(c.At)})
	}
	for _, f := range d.Findings {
		out.Findings = append(out.Findings, run.FindingOut{ID: f.ID, Check: f.Check, Level: f.Level, Text: f.Text, SaidBy: f.SaidBy, At: stamp(f.At)})
	}
	return out
}

func reportOut(r staterun.Report) run.ReportOut {
	return run.ReportOut{ID: r.ID, Stale: r.Stale, SaidBy: r.SaidBy}
}

// runMethods are the ten methods on runs: run.start and run.stop start a
// run's process and stop it through the supervisor sup, seven record a run
// and what its harness reports on it, each one command with one event, and
// run.show reads them with no event.
func runMethods(g getter, name func(context.Context, string) string, sup *runs.Supervisor) []api.Method {
	const (
		repo       = `"repo":"/home/me/code/shop"`
		sha        = "0123456789abcdef0123456789abcdef01234567"
		runJSON    = `{"id":1,"pursuit":"try-a-quiet-mode","change":"quiet-flag","plan_revision":1,"level":1,"state":"working","started":"2026-11-22T10:00:00Z"}`
		reportJSON = `{"id":1,"stale":false}`
		runNotes   = "An unknown run replies bad_request naming it."
	)
	return append(startStopMethods(g, name, sup),
		api.Define("run.create", "Starts a run of a planned change, in the state working.",
			[]string{"The pursuit and the change must exist and the change must be in the pursuit's current plan; the level is 0 to 3. Anything else replies bad_request naming the problem.",
				"plan_revision is read from the pursuit's current plan and kept for the run's life, so an outcome's item counts in that revision."},
			`{`+repo+`,"pursuit":"try-a-quiet-mode","change":"quiet-flag","level":1}`, runJSON,
			func(ctx context.Context, _ *api.Conn, in run.CreateIn) (run.Out, error) {
				st, err := g.open(ctx, in.Repo)
				if err != nil {
					return run.Out{}, err
				}
				r, err := staterun.Create(ctx, st, staterun.CreateIn{Pursuit: in.Pursuit, Change: in.Change, Level: in.Level})
				return runOut(r), refused(err)
			}),
		api.Define("run.result", "Records where a run's work ended up: its branch, its commit and its pull request.",
			[]string{"The commit is a full sha. The first result ends the run. A later one replaces its commit, making outcomes for the old commit stale, and keeps its end time.",
				"A result for a run that ended in error replies bad_request and stores nothing: a retry is a new run.", runNotes},
			`{`+repo+`,"run":1,"branch":"quiet-flag","commit":"`+sha+`","pr":"https://github.com/me/shop/pull/7"}`, runJSON,
			func(ctx context.Context, _ *api.Conn, in run.ResultIn) (run.Out, error) {
				st, err := g.open(ctx, in.Repo)
				if err != nil {
					return run.Out{}, err
				}
				r, err := staterun.Result(ctx, st, staterun.ResultIn{Run: in.Run, Branch: in.Branch, Commit: in.Commit, PR: in.PR})
				return runOut(r), refused(err)
			}),
		api.Define("run.state", "Sets a run's state: working, blocked, done or error.",
			[]string{"working, blocked and done are reports and never end a run; error ends it, as a result does. Whether a run is over is its ended time, never its state.",
				"Any state for an ended run, a stopped one or a late error included, replies bad_request saying how it ended; stopped is set only by the engine, through run.stop. reason is optional and only goes with error.",
				"stderr_tail is optional and kept to its last 4096 bytes.", runNotes},
			`{`+repo+`,"run":1,"state":"done"}`, runJSON,
			func(ctx context.Context, _ *api.Conn, in run.StateIn) (run.Out, error) {
				st, err := g.open(ctx, in.Repo)
				if err != nil {
					return run.Out{}, err
				}
				r, err := staterun.SetState(ctx, st, staterun.StateIn{Run: in.Run, State: in.State, Reason: in.Reason, StderrTail: in.StderrTail})
				return runOut(r), refused(err)
			}),
		api.Define("run.outcome", "Records the harness's verdict on one acceptance item, for a commit, and who vouched for it.",
			[]string{"The verdict is passed, failed or judged; the commit is a full sha; item counts from 1; vouched_by is required, and an outcome without it replies bad_request and stores nothing.",
				"An outcome for a commit other than the run's latest result is stored and marked stale in the reply, and reads as stale afterwards. An outcome before any result is not stale.", runNotes},
			`{`+repo+`,"run":1,"item":1,"verdict":"passed","commit":"`+sha+`","vouched_by":"ann"}`, reportJSON,
			func(ctx context.Context, _ *api.Conn, in run.OutcomeIn) (run.ReportOut, error) {
				st, err := g.open(ctx, in.Repo)
				if err != nil {
					return run.ReportOut{}, err
				}
				r, err := staterun.Outcome(ctx, st, staterun.OutcomeIn{Run: in.Run, Item: in.Item, Verdict: in.Verdict, Commit: in.Commit, VouchedBy: in.VouchedBy})
				return reportOut(r), refused(err)
			}),
		api.Define("run.ask", "Records a question the harness asks a person.",
			[]string{"The question must not be empty. It is taken after the run has ended.", runNotes},
			`{`+repo+`,"run":1,"question":"Should quiet also hide warnings?"}`, reportJSON,
			func(ctx context.Context, _ *api.Conn, in run.AskIn) (run.ReportOut, error) {
				st, err := g.open(ctx, in.Repo)
				if err != nil {
					return run.ReportOut{}, err
				}
				r, err := staterun.Ask(ctx, st, staterun.AskIn{Run: in.Run, Question: in.Question})
				return reportOut(r), refused(err)
			}),
		api.Define("run.call", "Records a call the harness made, and why.",
			[]string{"The choice and the reason must not be empty. It is taken after the run has ended.", runNotes},
			`{`+repo+`,"run":1,"choice":"hide warnings too","reason":"the flag's name says quiet"}`, reportJSON,
			func(ctx context.Context, _ *api.Conn, in run.CallIn) (run.ReportOut, error) {
				st, err := g.open(ctx, in.Repo)
				if err != nil {
					return run.ReportOut{}, err
				}
				r, err := staterun.Call(ctx, st, staterun.CallIn{Run: in.Run, Choice: in.Choice, Reason: in.Reason})
				return reportOut(r), refused(err)
			}),
		api.Define("run.finding", "Records what one of the harness's checks found.",
			[]string{"A finding is recorded as the harness's word: said_by is harness, never Physa. The check, level and text must not be empty.", runNotes},
			`{`+repo+`,"run":1,"check":"review","level":"warning","text":"The flag is not documented."}`, `{"id":1,"stale":false,"said_by":"harness"}`,
			func(ctx context.Context, _ *api.Conn, in run.FindingIn) (run.ReportOut, error) {
				st, err := g.open(ctx, in.Repo)
				if err != nil {
					return run.ReportOut{}, err
				}
				r, err := staterun.Finding(ctx, st, staterun.FindingIn{Run: in.Run, Check: in.Check, Level: in.Level, Text: in.Text})
				return reportOut(r), refused(err)
			}),
		api.Define("run.show", "Shows a run, its acceptance items with their outcomes, its reports, what its record still lacks and whether its change is ready.",
			[]string{"The acceptance items are those of the plan revision the run recorded, in that plan's order, whatever the plan says now.",
				"Before a result, an item shows the newest outcome reported for it, with its commit. Once the run has a result, an item shows the newest outcome reported for that result's commit, and is missing when it has outcomes only for other commits.",
				"Outcomes, asks, calls and findings are listed oldest first. A stale outcome is listed with the reports and does not count for its item. A finding is the harness's word, said_by harness, never Physa's.",
				"lacks says what the record lacks and nothing more: result is true when the run has no result, and items are the acceptance items whose outcome is missing; a failed or judged outcome is not lacking. Every list is [] when empty.",
				"verdict says whether the change is ready, from structure alone, as last decided from the store: ready, held with every reason in a fixed order, or none for a run that ended in error or was stopped. It is decided a moment after each result and outcome; until then a new result is held as not decided yet. run.show never reads version control or the forge.",
				runNotes + " It records nothing and adds no event."},
			`{`+repo+`,"run":1}`,
			`{"run":`+runJSON+`,"acceptance":[{"item":1,"text":"failure case: a bad input exits 2","outcome":"missing"}],"outcomes":[],"asks":[],"calls":[],"findings":[],"lacks":{"result":true,"items":[1]},`+
				`"verdict":{"verdict":"held","reasons":[{"kind":"no-result","text":"the run has no result yet"}]}}`,
			func(ctx context.Context, _ *api.Conn, in run.ShowIn) (run.ShowOut, error) {
				st, err := g.open(ctx, in.Repo)
				if err != nil {
					return run.ShowOut{}, err
				}
				d, err := staterun.Show(ctx, st, in.Run)
				if err != nil {
					return run.ShowOut{}, refused(err)
				}
				v, err := gate.Show(ctx, st, in.Run)
				if err != nil {
					return run.ShowOut{}, refused(err)
				}
				return showOut(d, v), nil
			}),
	)
}
