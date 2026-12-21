package runcli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/dphaener/physa/client/run"
	"github.com/dphaener/physa/internal/command"
	"github.com/dphaener/physa/internal/ideacli"
)

// The usage line of each report.
const (
	usageState   = "physa run state <state> [--reason <text>] [--run <run>] [--json]"
	usageAsk     = "physa run ask <text> [--run <run>] [--json]"
	usageCall    = "physa run call <choice> --reason <text> [--run <run>] [--json]"
	usageFinding = "physa run finding --check <name> --level <level> <text> [--run <run>] [--json]"
	usageOutcome = "physa run outcome --item <n> --verdict <verdict> --commit <sha> --by <who> [--run <run>] [--json]"
)

// one returns the one positional argument in args, and false when there is
// none, more than one, or it is empty.
func one(args []string) (string, bool) {
	if len(args) != 1 || args[0] == "" {
		return "", false
	}
	return args[0], true
}

func (r reports) stateCommand() *cobra.Command {
	var reason, flag string
	var asJSON bool
	return leaf("state", usageState,
		"Report the run's state: working, blocked, done or error. Only error ends the run, and --reason, which says why, goes only with it.",
		job(func(args []string, stdout, stderr io.Writer) int {
			state, ok := one(args)
			if !ok {
				return command.BadUsage
			}
			var out run.Out
			return r.report("state", flag, "run.state", func(repo string, id int64) any {
				return run.StateIn{Repo: repo, Run: id, State: state, Reason: reason}
			}, &out, asJSON, func(id int64) string {
				if out.Ended != "" && out.State == "error" {
					return fmt.Sprintf("Recorded the state %s on run %d, which ended it.", out.State, id)
				}
				return fmt.Sprintf("Recorded the state %s on run %d.", out.State, id)
			}, stdout, stderr)
		}),
		func(fs *pflag.FlagSet) { ideacli.String(fs, "reason", &reason); runFlags(fs, &flag, &asJSON) })
}

func (r reports) askCommand() *cobra.Command {
	var flag string
	var asJSON bool
	return leaf("ask", usageAsk,
		"Record an ask: what the run needs from a person, an answer, a choice or a permission. It prints the ask's number. "+
			"An ask on a run that has not ended blocks the run and waits in Needs you until a person answers with physa run answer.",
		job(func(args []string, stdout, stderr io.Writer) int {
			text, ok := one(args)
			if !ok {
				return command.BadUsage
			}
			var out run.ReportOut
			return r.report("ask", flag, "run.ask", func(repo string, id int64) any {
				return run.AskIn{Repo: repo, Run: id, Question: text}
			}, &out, asJSON, func(id int64) string {
				return asked(out, id)
			}, stdout, stderr)
		}),
		func(fs *pflag.FlagSet) { runFlags(fs, &flag, &asJSON) })
}

// asked says which ask was recorded on the run and where its answer will
// be: an ask that waits is in Needs you until a person answers, and an ask
// of a run that has ended waits for nobody.
func asked(out run.ReportOut, id int64) string {
	s := fmt.Sprintf("Recorded ask %d on run %d.\n", out.ID, id)
	if !out.Waits {
		return s + "The run has ended, so nobody is asked."
	}
	return s + fmt.Sprintf("It waits in Needs you for a person's answer. For a run the engine started, the answer will be "+
		"the file answer-%d.json in the directory of the run's spec file; physa run show %d shows the answer for any run.", out.ID, id)
}

func (r reports) callCommand() *cobra.Command {
	var reason, flag string
	var asJSON bool
	return leaf("call", usageCall,
		"Record a call: a small choice the run made on a person's behalf to keep going, with its reason, left for that person to check.",
		job(func(args []string, stdout, stderr io.Writer) int {
			choice, ok := one(args)
			if !ok || reason == "" {
				return command.BadUsage
			}
			var out run.ReportOut
			return r.report("call", flag, "run.call", func(repo string, id int64) any {
				return run.CallIn{Repo: repo, Run: id, Choice: choice, Reason: reason}
			}, &out, asJSON, func(id int64) string {
				return fmt.Sprintf("Recorded a call on run %d.", id)
			}, stdout, stderr)
		}),
		func(fs *pflag.FlagSet) { ideacli.String(fs, "reason", &reason); runFlags(fs, &flag, &asJSON) })
}

func (r reports) findingCommand() *cobra.Command {
	var check, level, flag string
	var asJSON bool
	return leaf("finding", usageFinding,
		"Record a finding: what one of the harness's checks found, at a level the harness names. It is the harness's word, never Physa's.",
		job(func(args []string, stdout, stderr io.Writer) int {
			text, ok := one(args)
			if !ok || check == "" || level == "" {
				return command.BadUsage
			}
			var out run.ReportOut
			return r.report("finding", flag, "run.finding", func(repo string, id int64) any {
				return run.FindingIn{Repo: repo, Run: id, Check: check, Level: level, Text: text}
			}, &out, asJSON, func(id int64) string {
				return fmt.Sprintf("Recorded a finding on run %d, as the harness's word.", id)
			}, stdout, stderr)
		}),
		func(fs *pflag.FlagSet) {
			ideacli.String(fs, "check", &check)
			ideacli.String(fs, "level", &level)
			runFlags(fs, &flag, &asJSON)
		})
}

func (r reports) outcomeCommand() *cobra.Command {
	var item, verdict, commit, by, flag string
	var asJSON bool
	return leaf("outcome", usageOutcome,
		"Record the harness's verdict on one acceptance item of the run's change, for a commit: passed, failed or judged, "+
			"and who vouches for it. Items count from 1. An outcome for a commit other than the run's latest result's is stale.",
		job(func(args []string, stdout, stderr io.Writer) int {
			n, ok := whole(item)
			if len(args) > 0 || !ok || n > int64(maxItem) || verdict == "" || commit == "" || by == "" {
				return command.BadUsage
			}
			var out run.ReportOut
			return r.report("outcome", flag, "run.outcome", func(repo string, id int64) any {
				return run.OutcomeIn{Repo: repo, Run: id, Item: int(n), Verdict: verdict, Commit: commit, VouchedBy: by}
			}, &out, asJSON, func(id int64) string {
				s := fmt.Sprintf("Recorded the outcome %s on item %d of run %d.", verdict, n, id)
				if out.Stale {
					s += " It is stale: its commit is not the run's latest result's."
				}
				return s
			}, stdout, stderr)
		}),
		func(fs *pflag.FlagSet) {
			ideacli.String(fs, "item", &item)
			ideacli.String(fs, "verdict", &verdict)
			ideacli.String(fs, "commit", &commit)
			ideacli.String(fs, "by", &by)
			runFlags(fs, &flag, &asJSON)
		})
}

// maxItem is the largest item number an int holds on every platform, so a
// longer one is bad usage rather than a number cut short.
const maxItem = 1<<31 - 1
