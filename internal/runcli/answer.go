package runcli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/dphaener/physa/client/run"
	"github.com/dphaener/physa/internal/command"
	"github.com/dphaener/physa/internal/ideacli"
	"github.com/dphaener/physa/internal/output"
	"github.com/dphaener/physa/internal/workapi"
)

const usageAnswer = "physa run answer <ask> <text> [--json]"

func (r reports) answerCommand() *cobra.Command {
	var asJSON bool
	return leaf("answer", usageAnswer,
		"Answer a run's ask as yourself: the answer is stored with who gave it and when, and a run the engine started gets it "+
			"as the file answer-<ask>.json in the directory of its spec file. The ask's number is the one physa run ask and physa needs-you print. "+
			"Only a person answers: inside an agent's session or a run it is refused. An ask already answered, or of a run that has ended, is refused.",
		job(func(args []string, stdout, stderr io.Writer) int {
			if len(args) != 2 || args[0] == "" || args[1] == "" {
				return command.BadUsage
			}
			return r.answer(args[0], args[1], asJSON, stdout, stderr)
		}),
		func(fs *pflag.FlagSet) { ideacli.JSON(fs, &asJSON) })
}

// answer gives a person's answer, text, to the ask arg names. It is refused
// before any engine is reached inside an agent's session, and inside a run:
// the engine takes the agent's session markers out of a run's environment,
// so a harness's own process would otherwise be recorded as the person.
func (r reports) answer(arg, text string, asJSON bool, stdout, stderr io.Writer) int {
	const name = "run answer"
	if agent, ok := r.Agent(); ok {
		fmt.Fprintf(stderr, "physa %s: %s\n", name, workapi.Refusal("run.answer", agent))
		return 2
	}
	if in := r.Getenv(runVar); in != "" {
		fmt.Fprintf(stderr, "physa %s: A run cannot answer its own ask: physa is running inside run %s; a person answers from their own terminal.\n", name, in)
		return 2
	}
	ask, ok := whole(arg)
	if !ok || ask < 1 {
		fmt.Fprintf(stderr, "physa %s: %q is not an ask: an ask is a whole number of at least 1\n", name, arg)
		return command.BadUsage
	}
	repo, err := r.Repo()
	if err != nil {
		return ideacli.Failed(stderr, name, err)
	}
	by := r.Who(repo, stderr)
	if by == "" {
		return 2
	}
	var out run.AnswerOut
	if err := r.Call("run.answer", run.AnswerIn{Repo: repo, Ask: ask, Answer: text, By: by}, &out); err != nil {
		return ideacli.Failed(stderr, name, err)
	}
	if asJSON {
		return ideacli.Written(stderr, name, output.JSON(stdout, out))
	}
	v := r.View(stdout)
	v.Line(fmt.Sprintf("Answered ask %d on run %d as %s.", out.Ask, out.Run, oneLine(out.AnsweredBy)))
	v.Line(fmt.Sprintf("A run the engine started gets the answer as answer-%d.json in the directory of its spec file.", out.Ask))
	return 0
}
