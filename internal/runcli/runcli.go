// Package runcli is the run command, with which a harness reports on a run:
// its state, an ask, a call, a finding and an outcome on an acceptance item,
// each recorded on the run --run or PHYSA_RUN names through the engine's run
// methods, and show, which prints a run with its acceptance items, its
// reports, the answers to its asks and what its record still lacks, as
// run.show replies. Start asks the engine to start a run of a planned change
// in a terminal it owns, and stop asks it to end a run as stopped, saying
// who stopped it. Answer is a person's answer to a run's ask, and needs-you
// (package needscli) prints everything open in Needs you. It adds no rule of
// its own: the engine decides what a run takes and what it lacks, and the
// command shows its refusal. A harness reports from inside an agent's
// session, and agents may start and stop runs, so every command but answer
// is open there; answer is a person's alone, refused inside an agent's
// session and inside a run before any engine is reached.
package runcli

import (
	"context"
	"fmt"
	"io"
	"strconv"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/dphaener/physa/internal/command"
	"github.com/dphaener/physa/internal/ideacli"
	"github.com/dphaener/physa/internal/output"
	"github.com/dphaener/physa/internal/proc"
	"github.com/dphaener/physa/internal/runcli/needscli"
)

// runVar is the environment variable that names the run a harness reports on.
const runVar = "PHYSA_RUN"

// Commands returns the run command and physa needs-you for the process st.
// The person who stops a run or answers an ask is named as the other
// commands name them, without a forge: the person file or git's email.
func Commands(st proc.State) []*cobra.Command {
	return commandsFor(ideacli.New(st, nil))
}

// commandsFor builds the run group and physa needs-you on env, the seam
// tests replace.
func commandsFor(env *ideacli.Env) []*cobra.Command {
	return []*cobra.Command{commandFor(env), needscli.Command(env)}
}

// reports is the run command's way to the engine.
type reports struct{ *ideacli.Env }

// commandFor builds the run group on env.
func commandFor(env *ideacli.Env) *cobra.Command {
	r := reports{env}
	return command.New("run",
		"Start a run of a planned change in a terminal the engine owns, or stop one. "+
			"Report on a run as its harness: its state, an ask, a call, a finding or an outcome on an acceptance item. "+
			"A report goes on the run --run names, else the one PHYSA_RUN names. The engine decides what a run takes: "+
			"what it refuses is shown and the command exits non-zero. Show a run with its reports and what its record "+
			"still lacks. Answer a run's ask as a person. Agents may start, stop, report and show; only a person answers, "+
			"and inside an agent's session or a run answer is refused.",
		[]string{usageStart, usageStop, usageState, usageAsk, usageCall, usageFinding, usageOutcome, usageShow, usageAnswer}, nil,
		r.startCommand(), r.stopCommand(),
		r.stateCommand(), r.askCommand(), r.callCommand(), r.findingCommand(), r.outcomeCommand(), r.showCommand(), r.answerCommand())
}

// leaf builds one of the run command's subcommands, with its one usage line.
func leaf(name, usage, summary string, run command.Run, flags func(*pflag.FlagSet)) *cobra.Command {
	return command.Declare(command.New(name, summary, []string{usage}, run), flags)
}

// runFlags declares the flags every report takes: --run and --json.
func runFlags(fs *pflag.FlagSet, run *string, asJSON *bool) {
	ideacli.String(fs, "run", run)
	ideacli.JSON(fs, asJSON)
}

// which returns the run --run names, else the one PHYSA_RUN names, read from
// the command's process state. An empty PHYSA_RUN is not set. With neither,
// or with a value that is not a run's number, it says so on stderr and
// returns a non-zero exit code, before anything could reach an engine.
func (r reports) which(name, flag string, stderr io.Writer) (int64, int) {
	from, value := "--run", flag
	if value == "" {
		from, value = runVar, r.Getenv(runVar)
	}
	if value == "" {
		fmt.Fprintf(stderr, "physa %s: no run: set %s or pass --run\n", name, runVar)
		return 0, 2
	}
	id, ok := whole(value)
	if !ok || id < 1 {
		fmt.Fprintf(stderr, "physa %s: %s is %q, which is not a run: a run is a whole number of at least 1\n", name, from, value)
		return 0, 2
	}
	return id, 0
}

// whole parses s as a whole number written in decimal digits alone: no sign,
// no space, nothing else.
func whole(s string) (int64, bool) {
	if s == "" {
		return 0, false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil
}

// report sends one report on the run flag or PHYSA_RUN names: it calls
// method with what in builds for the repo and the run, and prints the reply
// into out as JSON, or the line say makes of it.
func (r reports) report(leaf, flag, method string, in func(repo string, run int64) any, out any, asJSON bool,
	say func(run int64) string, stdout, stderr io.Writer) int {
	name := "run " + leaf
	id, code := r.which(name, flag, stderr)
	if code != 0 {
		return code
	}
	repo, err := r.Repo()
	if err != nil {
		return ideacli.Failed(stderr, name, err)
	}
	if err := r.Call(method, in(repo, id), out); err != nil {
		return ideacli.Failed(stderr, name, err)
	}
	if asJSON {
		return ideacli.Written(stderr, name, output.JSON(stdout, out))
	}
	r.View(stdout).Line(say(id))
	return 0
}

// job adapts a report's function of its positionals to a command.Run.
func job(f func(args []string, stdout, stderr io.Writer) int) command.Run {
	return func(_ context.Context, args []string, stdout, stderr io.Writer) int {
		return f(args, stdout, stderr)
	}
}
