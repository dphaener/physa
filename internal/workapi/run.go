package workapi

import (
	"context"

	"github.com/dphaener/physa/client"
	"github.com/dphaener/physa/internal/api"
	staterun "github.com/dphaener/physa/internal/state/run"
)

func runOut(r staterun.Run) client.RunOut {
	return client.RunOut{ID: r.ID, Pursuit: r.Pursuit, Change: r.Change, PlanRevision: r.PlanRevision, Level: r.Level, State: r.State, Branch: r.Branch, Commit: r.Commit,
		PR: r.PR, EndReason: r.EndReason, StderrTail: r.StderrTail, Started: stamp(r.Started), Ended: stamp(r.Ended)}
}

func reportOut(r staterun.Report) client.RunReportOut {
	return client.RunReportOut{ID: r.ID, Stale: r.Stale, SaidBy: r.SaidBy}
}

// runMethods are the seven methods that record a run and what its harness
// reports on it: each one command with one event.
func runMethods(g getter) []api.Method {
	const (
		repo       = `"repo":"/home/me/code/shop"`
		sha        = "0123456789abcdef0123456789abcdef01234567"
		runJSON    = `{"id":1,"pursuit":"try-a-quiet-mode","change":"quiet-flag","plan_revision":1,"level":1,"state":"working","started":"2026-11-22T10:00:00Z"}`
		reportJSON = `{"id":1,"stale":false}`
		runNotes   = "An unknown run replies bad_request naming it."
	)
	return []api.Method{
		api.Define("run.create", "Starts a run of a planned change, in the state working.",
			[]string{"The pursuit and the change must exist and the change must be in the pursuit's current plan; the level is 0 to 3. Anything else replies bad_request naming the problem.",
				"plan_revision is read from the pursuit's current plan and kept for the run's life, so an outcome's item counts in that revision."},
			`{`+repo+`,"pursuit":"try-a-quiet-mode","change":"quiet-flag","level":1}`, runJSON,
			func(ctx context.Context, _ *api.Conn, in client.RunCreateIn) (client.RunOut, error) {
				st, err := g.open(ctx, in.Repo)
				if err != nil {
					return client.RunOut{}, err
				}
				r, err := staterun.Create(ctx, st, staterun.CreateIn{Pursuit: in.Pursuit, Change: in.Change, Level: in.Level})
				return runOut(r), refused(err)
			}),
		api.Define("run.result", "Records where a run's work ended up: its branch, its commit and its pull request.",
			[]string{"The commit is a full sha. The first result ends the run. A later one replaces its commit, making outcomes for the old commit stale, and keeps its end time.",
				"A result for a run that ended in error replies bad_request and stores nothing: a retry is a new run.", runNotes},
			`{`+repo+`,"run":1,"branch":"quiet-flag","commit":"`+sha+`","pr":"https://github.com/me/shop/pull/7"}`, runJSON,
			func(ctx context.Context, _ *api.Conn, in client.RunResultIn) (client.RunOut, error) {
				st, err := g.open(ctx, in.Repo)
				if err != nil {
					return client.RunOut{}, err
				}
				r, err := staterun.Result(ctx, st, staterun.ResultIn{Run: in.Run, Branch: in.Branch, Commit: in.Commit, PR: in.PR})
				return runOut(r), refused(err)
			}),
		api.Define("run.state", "Sets a run's state: working, blocked, done or error.",
			[]string{"working, blocked and done are reports and never end a run; error ends it, as a result does. Whether a run is over is its ended time, never its state.",
				"Any state for an ended run, a late error included, replies bad_request saying how it ended. reason is optional and only goes with error.",
				"stderr_tail is optional and kept to its last 4096 bytes.", runNotes},
			`{`+repo+`,"run":1,"state":"done"}`, runJSON,
			func(ctx context.Context, _ *api.Conn, in client.RunStateIn) (client.RunOut, error) {
				st, err := g.open(ctx, in.Repo)
				if err != nil {
					return client.RunOut{}, err
				}
				r, err := staterun.SetState(ctx, st, staterun.StateIn{Run: in.Run, State: in.State, Reason: in.Reason, StderrTail: in.StderrTail})
				return runOut(r), refused(err)
			}),
		api.Define("run.outcome", "Records the harness's verdict on one acceptance item, for a commit, and who vouched for it.",
			[]string{"The verdict is passed, failed or judged; the commit is a full sha; item counts from 1; vouched_by is required, and an outcome without it replies bad_request and stores nothing.",
				"An outcome for a commit other than the run's latest result is stored and marked stale in the reply, and reads as stale afterwards. An outcome before any result is not stale.", runNotes},
			`{`+repo+`,"run":1,"item":1,"verdict":"passed","commit":"`+sha+`","vouched_by":"ann"}`, reportJSON,
			func(ctx context.Context, _ *api.Conn, in client.RunOutcomeIn) (client.RunReportOut, error) {
				st, err := g.open(ctx, in.Repo)
				if err != nil {
					return client.RunReportOut{}, err
				}
				r, err := staterun.Outcome(ctx, st, staterun.OutcomeIn{Run: in.Run, Item: in.Item, Verdict: in.Verdict, Commit: in.Commit, VouchedBy: in.VouchedBy})
				return reportOut(r), refused(err)
			}),
		api.Define("run.ask", "Records a question the harness asks a person.",
			[]string{"The question must not be empty. It is taken after the run has ended.", runNotes},
			`{`+repo+`,"run":1,"question":"Should quiet also hide warnings?"}`, reportJSON,
			func(ctx context.Context, _ *api.Conn, in client.RunAskIn) (client.RunReportOut, error) {
				st, err := g.open(ctx, in.Repo)
				if err != nil {
					return client.RunReportOut{}, err
				}
				r, err := staterun.Ask(ctx, st, staterun.AskIn{Run: in.Run, Question: in.Question})
				return reportOut(r), refused(err)
			}),
		api.Define("run.call", "Records a call the harness made, and why.",
			[]string{"The choice and the reason must not be empty. It is taken after the run has ended.", runNotes},
			`{`+repo+`,"run":1,"choice":"hide warnings too","reason":"the flag's name says quiet"}`, reportJSON,
			func(ctx context.Context, _ *api.Conn, in client.RunCallIn) (client.RunReportOut, error) {
				st, err := g.open(ctx, in.Repo)
				if err != nil {
					return client.RunReportOut{}, err
				}
				r, err := staterun.Call(ctx, st, staterun.CallIn{Run: in.Run, Choice: in.Choice, Reason: in.Reason})
				return reportOut(r), refused(err)
			}),
		api.Define("run.finding", "Records what one of the harness's checks found.",
			[]string{"A finding is recorded as the harness's word: said_by is harness, never Physa. The check, level and text must not be empty.", runNotes},
			`{`+repo+`,"run":1,"check":"review","level":"warning","text":"The flag is not documented."}`, `{"id":1,"stale":false,"said_by":"harness"}`,
			func(ctx context.Context, _ *api.Conn, in client.RunFindingIn) (client.RunReportOut, error) {
				st, err := g.open(ctx, in.Repo)
				if err != nil {
					return client.RunReportOut{}, err
				}
				r, err := staterun.Finding(ctx, st, staterun.FindingIn{Run: in.Run, Check: in.Check, Level: in.Level, Text: in.Text})
				return reportOut(r), refused(err)
			}),
	}
}
