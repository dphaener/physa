package runcli

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/dphaener/physa/client/run"
	"github.com/dphaener/physa/internal/command"
	"github.com/dphaener/physa/internal/ideacli"
	"github.com/dphaener/physa/internal/output"
)

const usageShow = "physa run show <run> [--json]"

func (r reports) showCommand() *cobra.Command {
	var asJSON bool
	return leaf("show", usageShow,
		"Show a run: the run, its acceptance items with their outcomes, every report on it with each ask's answer and who gave it, "+
			"whether its change is ready, and what its record still lacks. "+
			"The items are those of the plan revision the run recorded. A finding is the harness's word, never Physa's. "+
			"The verdict is ready, held with what holds it, or none for a run that ended in error or was stopped.",
		job(func(args []string, stdout, stderr io.Writer) int {
			arg, ok := one(args)
			if !ok {
				return command.BadUsage
			}
			return r.show(arg, asJSON, stdout, stderr)
		}),
		func(fs *pflag.FlagSet) { ideacli.JSON(fs, &asJSON) })
}

// show prints what run.show replies for the run arg names: as JSON, or as
// text in which a harness's words stay on their own line.
func (r reports) show(arg string, asJSON bool, stdout, stderr io.Writer) int {
	const name = "run show"
	id, ok := whole(arg)
	if !ok || id < 1 {
		fmt.Fprintf(stderr, "physa %s: %q is not a run: a run is a whole number of at least 1\n", name, arg)
		return 2
	}
	repo, err := r.Repo()
	if err != nil {
		return ideacli.Failed(stderr, name, err)
	}
	var out run.ShowOut
	if err := r.Call("run.show", run.ShowIn{Repo: repo, Run: id}, &out); err != nil {
		return ideacli.Failed(stderr, name, err)
	}
	if asJSON {
		return ideacli.Written(stderr, name, output.JSON(stdout, out))
	}
	v := r.View(stdout)
	showRun(v, out.Run)
	showItems(v, out.Acceptance)
	showReports(v, out)
	showVerdict(v, out.Verdict)
	showLacks(v, out)
	return 0
}

// showRun prints the run's own record. Whether it is over is read from its
// ended time, never from its state.
func showRun(v *ideacli.View, o run.Out) {
	v.Title(fmt.Sprintf("Run %d of %s, change %s", o.ID, o.Pursuit, o.Change))
	over := "no"
	if o.Ended != "" {
		over = "yes, ended " + ideacli.When(o.Ended)
	}
	pairs := [][2]string{
		{"pursuit", o.Pursuit}, {"change", o.Change},
		{"plan revision", strconv.Itoa(o.PlanRevision)}, {"level", strconv.Itoa(o.Level)},
		{"last state", o.State}, {"over", over},
	}
	if o.Commit != "" {
		pairs = append(pairs, [2]string{"branch", oneLine(o.Branch)}, [2]string{"commit", o.Commit}, [2]string{"pull request", oneLine(o.PR)})
	}
	if o.EndReason != "" {
		pairs = append(pairs, [2]string{"why it ended", oneLine(o.EndReason)})
	}
	pairs = append(pairs, [2]string{"started", ideacli.When(o.Started)})
	v.Fields(pairs...)
}

// showItems prints the acceptance items in order, each with the outcome the
// engine says it shows.
func showItems(v *ideacli.View, items []run.ItemOut) {
	if len(items) == 0 {
		v.Section("Acceptance items", "none")
		return
	}
	lines := make([]string, len(items))
	for i, it := range items {
		lines[i] = fmt.Sprintf("%d  %-7s  %s", it.Item, it.Outcome, oneLine(it.Text))
		if it.Outcome != "missing" {
			lines[i] += fmt.Sprintf("  (commit %s, vouched by %s)", it.Commit, oneLine(it.VouchedBy))
		}
	}
	v.Section("Acceptance items", strings.Join(lines, "\n"))
}

// showReports prints each kind of report, oldest first, leaving out a kind
// with none. A report's id is never shown.
func showReports(v *ideacli.View, out run.ShowOut) {
	if len(out.Outcomes)+len(out.Asks)+len(out.Calls)+len(out.Findings) == 0 {
		v.Section("Reports", "none yet")
		return
	}
	section := func(name string, lines []string) {
		if len(lines) > 0 {
			v.Section(name, strings.Join(lines, "\n"))
		}
	}
	var lines []string
	for _, o := range out.Outcomes {
		line := fmt.Sprintf("%s  item %d  %s  commit %s  vouched by %s", ideacli.When(o.At), o.Item, oneLine(o.Verdict), o.Commit, oneLine(o.VouchedBy))
		if o.Stale {
			line += "  stale: its commit is not the run's latest result's"
		}
		lines = append(lines, line)
	}
	section("Outcomes", lines)
	lines = nil
	for _, a := range out.Asks {
		answer := "unanswered"
		if a.AnsweredBy != "" {
			answer = fmt.Sprintf("answered by %s at %s: %s", oneLine(a.AnsweredBy), ideacli.When(a.AnsweredAt), oneLine(a.Answer))
		}
		lines = append(lines, ideacli.When(a.At)+"  "+oneLine(a.Question)+"  "+answer)
	}
	section("Asks", lines)
	lines = nil
	for _, c := range out.Calls {
		lines = append(lines, fmt.Sprintf("%s  %s  reason: %s", ideacli.When(c.At), oneLine(c.Choice), oneLine(c.Reason)))
	}
	section("Calls", lines)
	lines = nil
	for _, f := range out.Findings {
		lines = append(lines, fmt.Sprintf("%s  %s  %s  %s  said by the %s", ideacli.When(f.At), oneLine(f.Check), oneLine(f.Level), oneLine(f.Text), oneLine(f.SaidBy)))
	}
	section("Findings, the harness's word", lines)
}

// showVerdict prints whether the run's change is ready, as the engine last
// decided it, and when it is held each reason's text on its own line.
func showVerdict(v *ideacli.View, o run.VerdictOut) {
	lines := []string{oneLine(o.Verdict)}
	for _, r := range o.Reasons {
		lines = append(lines, "  "+oneLine(r.Text))
	}
	v.Section("Verdict", strings.Join(lines, "\n"))
}

// showLacks prints what the engine says the run's record still lacks.
func showLacks(v *ideacli.View, out run.ShowOut) {
	var lines []string
	if out.Lacks.Result {
		lines = append(lines, "the result: its branch, commit and pull request")
	}
	for _, n := range out.Lacks.Items {
		line := fmt.Sprintf("an outcome for item %d", n)
		for _, it := range out.Acceptance {
			if it.Item == n {
				line += ": " + oneLine(it.Text)
				break
			}
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		lines = []string{"nothing"}
	}
	v.Section("Still lacks", strings.Join(lines, "\n"))
}

// oneLine shows s with every character that is not printable escaped as Go
// writes it (a newline as \n, a tab as \t, an escape as \x1b), so text a
// harness wrote stays on its one line and can't pass for another entry or
// section, or style the terminal.
func oneLine(s string) string {
	var b strings.Builder
	for _, c := range s {
		if c == ' ' || unicode.IsPrint(c) {
			b.WriteRune(c)
			continue
		}
		b.WriteString(strings.Trim(strconv.QuoteRune(c), "'"))
	}
	return b.String()
}
