package pursuitcli

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/dphaener/physa/client"
	"github.com/dphaener/physa/internal/command"
	"github.com/dphaener/physa/internal/ideacli"
	"github.com/dphaener/physa/internal/output"
)

func driveCommand(p pursuits) *cobra.Command {
	var again string
	var asJSON bool
	return command.Declare(command.New("drive",
		"Turn the loop on for an active pursuit with a plan: the engine starts a run for each change the plan allows, and people keep the merge. "+
			"--again <change> is a person's answer for a held change, refused inside an agent's session. A pursuit left out is chosen from a list on a terminal.",
		[]string{"physa pursuit drive [<pursuit>] [--again <change>] [--json]"},
		func(_ context.Context, args []string, stdout, stderr io.Writer) int {
			return p.drive(args, again, asJSON, stdout, stderr)
		}), func(fs *pflag.FlagSet) { ideacli.String(fs, "again", &again); ideacli.JSON(fs, &asJSON) })
}

func (p pursuits) drive(args []string, again string, asJSON bool, stdout, stderr io.Writer) int {
	const name = "pursuit drive"
	if again != "" && p.refuse("pursuit.again", name, stderr) {
		return 2
	}
	if len(args) > 1 {
		return command.BadUsage
	}
	repo, err := p.Repo()
	if err != nil {
		return ideacli.Failed(stderr, name, err)
	}
	who := p.Who(repo, stderr)
	if who == "" {
		return 2
	}
	slug, err := p.choose(repo, firstArg(args), func(o client.PursuitOut) bool { return o.State == "active" })
	if err != nil {
		return ideacli.Failed(stderr, name, err)
	}
	var out client.DriveOut
	if again != "" {
		err = p.Call("pursuit.again", client.AgainIn{Repo: repo, Pursuit: slug, Change: again, Person: who}, &out)
	} else {
		if agent, ok := p.Agent(); ok {
			who = agent + " session, on behalf of " + who
		}
		err = p.Call("pursuit.drive", client.DriveIn{Repo: repo, Pursuit: slug, Person: who}, &out)
	}
	if err != nil {
		return ideacli.Failed(stderr, name, err)
	}
	if asJSON {
		return ideacli.Written(stderr, name, output.JSON(stdout, out))
	}
	head := fmt.Sprintf("%s/%s will be run again.", out.Pursuit, again)
	if again == "" {
		head = fmt.Sprintf("%s %s, turned on by %s.", map[bool]string{false: "Driving", true: "Already driving"}[out.Already], out.Pursuit, out.By)
	}
	v := p.View(stdout)
	v.Line(head)
	for _, c := range out.Changes {
		state := c.State
		if c.State == "held" {
			state += ": " + c.Reason
		}
		v.Line(fmt.Sprintf("  %s  %s", c.Change, state))
	}
	return 0
}
