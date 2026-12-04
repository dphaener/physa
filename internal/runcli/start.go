package runcli

import (
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/dphaener/physa/client/run"
	"github.com/dphaener/physa/internal/command"
	"github.com/dphaener/physa/internal/ideacli"
	"github.com/dphaener/physa/internal/output"
)

// The usage lines of start and stop.
const (
	usageStart = "physa run start <pursuit> <change> [--json]"
	usageStop  = "physa run stop <run> [--json]"
)

// stopWithin bounds run.stop's one call: the engine may rightly take a run's
// stop command's 30 seconds and twice its 5 second grace to end the process
// before it replies, so this call waits longer than the others.
const stopWithin = 60 * time.Second

func (r reports) startCommand() *cobra.Command {
	var asJSON bool
	return leaf("start", usageStart,
		"Start a run of a planned change: the engine runs the harness binding's start command (.physa/harness.toml) "+
			"in a terminal it owns and replies once the run exists, never waiting for it to end. The run's state then "+
			"comes from what the process reports, and its result from the binding's result command.",
		job(func(args []string, stdout, stderr io.Writer) int {
			if len(args) != 2 || args[0] == "" || args[1] == "" {
				return command.BadUsage
			}
			return r.start(args[0], args[1], asJSON, stdout, stderr)
		}),
		func(fs *pflag.FlagSet) { ideacli.JSON(fs, &asJSON) })
}

// start asks the engine to start a run of the pursuit's change and prints
// the run it created.
func (r reports) start(pursuit, change string, asJSON bool, stdout, stderr io.Writer) int {
	const name = "run start"
	repo, err := r.Repo()
	if err != nil {
		return ideacli.Failed(stderr, name, err)
	}
	var out run.Out
	if err := r.Call("run.start", run.StartIn{Repo: repo, Pursuit: pursuit, Change: change}, &out); err != nil {
		return ideacli.Failed(stderr, name, err)
	}
	if asJSON {
		return ideacli.Written(stderr, name, output.JSON(stdout, out))
	}
	r.View(stdout).Line(fmt.Sprintf("Started run %d on %s/%s.", out.ID, out.Pursuit, out.Change))
	return 0
}

func (r reports) stopCommand() *cobra.Command {
	var asJSON bool
	return leaf("stop", usageStop,
		"Stop a run: the engine runs the stop command, ends the run's process and ends the run in the state stopped, "+
			"saying who stopped it: the person, or the agent's session on the person's behalf. A run that has already "+
			"ended is refused, naming how it ended.",
		job(func(args []string, stdout, stderr io.Writer) int {
			arg, ok := one(args)
			if !ok {
				return command.BadUsage
			}
			id, ok := whole(arg)
			if !ok || id < 1 {
				fmt.Fprintf(stderr, "physa run stop: %q is not a run: a run is a whole number of at least 1\n", arg)
				return command.BadUsage
			}
			return r.stop(id, asJSON, stdout, stderr)
		}),
		func(fs *pflag.FlagSet) { ideacli.JSON(fs, &asJSON) })
}

// stop asks the engine to stop the run, naming who stops it, waits for the
// reply and prints how the run ended.
func (r reports) stop(id int64, asJSON bool, stdout, stderr io.Writer) int {
	const name = "run stop"
	repo, err := r.Repo()
	if err != nil {
		return ideacli.Failed(stderr, name, err)
	}
	by := r.Who(repo, stderr)
	if by == "" {
		return 2
	}
	if agent, ok := r.Agent(); ok {
		by = agent + " session, on behalf of " + by
	}
	var out run.Out
	if err := r.CallWithin(stopWithin, "run.stop", run.StopIn{Repo: repo, Run: id, By: by}, &out); err != nil {
		return ideacli.Failed(stderr, name, err)
	}
	if asJSON {
		return ideacli.Written(stderr, name, output.JSON(stdout, out))
	}
	r.View(stdout).Line(fmt.Sprintf("Stopped run %d: %s.", out.ID, oneLine(out.EndReason)))
	return 0
}
