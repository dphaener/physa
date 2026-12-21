// Package harnesscli is the harness command: it checks a repo's harness
// binding, the file .physa/harness.toml, and says which level of the harness
// contract the repo meets, naming every missing or unknown key. It only reads
// the file: it runs no bound command, opens no store and calls no engine.
package harnesscli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/dphaener/physa/internal/binding"
	"github.com/dphaener/physa/internal/command"
	"github.com/dphaener/physa/internal/ideacli"
	"github.com/dphaener/physa/internal/output"
	"github.com/dphaener/physa/internal/proc"
)

// result is what check --json writes.
type result struct {
	Level   int      `json:"level"`
	Missing []string `json:"missing"`
}

// Command returns the harness command for the process st: a group whose one
// subcommand, check, is also what bare harness runs.
func Command(st proc.State) *cobra.Command {
	var groupJSON, checkJSON bool
	env := &ideacli.Env{Proc: st}
	job := func(asJSON *bool) command.Run {
		return func(_ context.Context, args []string, stdout, stderr io.Writer) int {
			if len(args) > 0 {
				return command.BadUsage
			}
			return check(env, *asJSON, stdout, stderr)
		}
	}
	checkCmd := command.Declare(command.New("check",
		"Check the harness binding, .physa/harness.toml: say which level of the harness contract the repo meets and name every missing or unknown key, and the stall time, [run] stall. "+
			"It runs none of the bound commands.",
		[]string{"physa harness check [--json]"}, job(&checkJSON)),
		func(fs *pflag.FlagSet) { ideacli.JSON(fs, &checkJSON) })
	return command.Declare(command.New("harness",
		"Check the harness binding, the team's commands that bind Physa's harness contract. Bare, it checks.",
		[]string{"physa harness [--json]", "physa harness check [--json]"}, job(&groupJSON), checkCmd),
		func(fs *pflag.FlagSet) { ideacli.JSON(fs, &groupJSON) })
}

func check(env *ideacli.Env, asJSON bool, stdout, stderr io.Writer) int {
	root, err := env.Repo()
	if err != nil {
		return ideacli.Failed(stderr, "harness check", err)
	}
	b, err := binding.Load(filepath.Join(root, binding.Path))
	var bad *binding.Error
	if errors.As(err, &bad) {
		for _, p := range bad.Problems {
			fmt.Fprintf(stderr, "physa harness check: %s: %s\n", binding.Path, p)
		}
		return 1
	}
	if err != nil {
		return ideacli.Failed(stderr, "harness check", err)
	}
	level := b.Level()
	if asJSON {
		return ideacli.Written(stderr, "harness check", output.JSON(stdout, result{Level: level, Missing: []string{}}))
	}
	v := output.For(stdout, env.Proc.LookupEnv)
	v.Line(fmt.Sprintf("Level %d: %s", level, words[level]))
	if level >= 1 {
		v.Line(stallLine(b.Run.Stall))
	}
	v.Line("Level 3 is not yet supported.")
	return 0
}

// stallLine says how long a run may make no progress, and whether that is the
// default.
func stallLine(set time.Duration) string {
	if set == 0 {
		return fmt.Sprintf("Stalled after %s without progress (the default).", binding.DefaultStall)
	}
	return fmt.Sprintf("Stalled after %s without progress.", set)
}

// words says what each level means.
var words = [...]string{
	0: "no " + binding.Path + ", so work is by hand",
	1: "start and result are bound",
	2: "start, result and asks are bound",
}
