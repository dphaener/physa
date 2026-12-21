// Package needscli is the needs-you command: it prints everything open in
// Needs you for this repo, as the engine's needs_you.list replies, newest
// first: each item with its kind, the person it waits on, its pursuit, change
// and run, its text and when it was raised, an ask with its number and the
// line that answers it, and a call with who made it. It is a read: it records
// nothing and is open inside an agent's session.
package needscli

import (
	"context"
	"io"
	"strconv"
	"strings"
	"unicode"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/dphaener/physa/client"
	"github.com/dphaener/physa/internal/command"
	"github.com/dphaener/physa/internal/ideacli"
	"github.com/dphaener/physa/internal/output"
)

const usage = "physa needs-you [--json]"

// Command returns physa needs-you on env.
func Command(env *ideacli.Env) *cobra.Command {
	var asJSON bool
	return command.Declare(command.New("needs-you",
		"Show everything open in Needs you for this repo, newest first: asks waiting for an answer, stalled runs, runs ended in error, "+
			"changes abandoned at a closed PR, appetite notices and circuit breakers, each with the person it waits on, and the calls "+
			"of runs that have not ended, with who made them. An ask shows its number and how to answer it. Agents may read it.",
		[]string{usage}, func(_ context.Context, args []string, stdout, stderr io.Writer) int {
			if len(args) > 0 {
				return command.BadUsage
			}
			return list(env, asJSON, stdout, stderr)
		}), func(fs *pflag.FlagSet) { ideacli.JSON(fs, &asJSON) })
}

// list calls needs_you.list for the repo and prints the reply: as JSON, or
// as one block per item.
func list(env *ideacli.Env, asJSON bool, stdout, stderr io.Writer) int {
	const name = "needs-you"
	repo, err := env.Repo()
	if err != nil {
		return ideacli.Failed(stderr, name, err)
	}
	var out client.NeedsYouOut
	if err := env.Call("needs_you.list", client.NeedsYouIn{Repo: repo}, &out); err != nil {
		return ideacli.Failed(stderr, name, err)
	}
	if asJSON {
		return ideacli.Written(stderr, name, output.JSON(stdout, out))
	}
	show(env.View(stdout), out.Items)
	return 0
}

// titles names each kind of item as a person reads it.
var titles = map[string]string{
	"ask": "An ask", "stall": "A stalled run", "error": "A run ended in error", "call": "A call",
	"abandoned": "A change abandoned at a closed PR", "appetite": "An appetite notice", "breaker": "A circuit breaker",
}

// show prints the items, one block each, or that nothing needs anyone.
func show(v *ideacli.View, items []client.NeedsYouItem) {
	if len(items) == 0 {
		v.Line("Nothing needs you.")
		return
	}
	for i, it := range items {
		if i > 0 {
			v.Line("")
		}
		title, ok := titles[it.Kind]
		if !ok {
			title = oneLine(it.Kind)
		}
		v.Title(title)
		v.Fields(fields(it)...)
	}
}

// fields are an item's lines, leaving out what it does not name. Text a
// harness wrote stays on its one line.
func fields(it client.NeedsYouItem) [][2]string {
	who := "waits on"
	if it.Kind == "call" {
		who = "on behalf of"
	}
	pairs := [][2]string{{who, oneLine(it.Person)}, {"pursuit", oneLine(it.Pursuit)}}
	if it.Change != "" {
		pairs = append(pairs, [2]string{"change", oneLine(it.Change)})
	}
	if it.Run != 0 {
		pairs = append(pairs, [2]string{"run", strconv.FormatInt(it.Run, 10)})
	}
	if it.Ask != 0 {
		pairs = append(pairs, [2]string{"ask", strconv.FormatInt(it.Ask, 10)})
	}
	if it.MadeBy != "" {
		pairs = append(pairs, [2]string{"made by", oneLine(it.MadeBy)})
	}
	pairs = append(pairs, [2]string{"text", oneLine(it.Text)}, [2]string{"raised", ideacli.When(it.At)})
	if it.HowTo != "" {
		how := "to act"
		switch it.Kind {
		case "ask":
			how = "answer with"
		case "stall":
			how = "stop it with"
		}
		pairs = append(pairs, [2]string{how, oneLine(it.HowTo)})
	}
	return pairs
}

// oneLine shows s with every character that is not printable escaped as Go
// writes it (a newline as \n, an escape as \x1b), so text a harness wrote
// stays on its one line and can't pass for another item or style the
// terminal. It is runcli's rule for a harness's text, kept here because
// runcli imports this package.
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
