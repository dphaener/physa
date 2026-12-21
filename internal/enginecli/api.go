package enginecli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"

	"github.com/spf13/cobra"

	"github.com/dphaener/physa/internal/agentenv"
	"github.com/dphaener/physa/internal/api"
	"github.com/dphaener/physa/internal/command"
	"github.com/dphaener/physa/internal/output"
	"github.com/dphaener/physa/internal/workapi"
)

func (g group) apiCommand() *cobra.Command {
	return build("api",
		"Call the engine's API by name, for debugging: a bare api lists its methods. "+
			"Each command starts the engine when it is not running.",
		[]string{
			"physa api [--json]",
			"physa api list [--json]",
			"physa api describe <method> [--json]",
			"physa api call <method> [<json>|-]",
		},
		g.apiList, []string{"json"},
		leaf("list", "physa api list [--json]",
			"List the API's methods with their summaries.", g.apiList, "json"),
		leaf("describe", "physa api describe <method> [--json]",
			"Describe one method: its summary, the schemas of its input and output, examples and notes.", g.apiDescribe, "json"),
		leaf("call", "physa api call <method> [<json>|-]",
			"Call a method with JSON params (- reads them from stdin; none means {}) and print its result as JSON.", g.apiCall))
}

func (g group) apiList(f *flags, args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		return command.BadUsage
	}
	var methods []api.MethodSummary
	if err := g.call(0, "api.list", nil, &methods); err != nil {
		return failed(stderr, "api list", err)
	}
	if f.json {
		return written(stderr, "api list", output.JSON(stdout, methods))
	}
	rows := make([][]string, 0, len(methods))
	for _, m := range methods {
		rows = append(rows, []string{m.Name, m.Summary})
	}
	g.printer(stdout).Table([]string{"Method", "Summary"}, rows)
	return 0
}

// apiDescribe prints a method's description: its summary, name, schemas,
// examples and notes, in that order.
func (g group) apiDescribe(f *flags, args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		return command.BadUsage
	}
	var d api.Description
	if err := g.call(0, "api.describe", api.DescribeInput{Name: args[0]}, &d); err != nil {
		return failed(stderr, "api describe", err)
	}
	if f.json {
		return written(stderr, "api describe", output.JSON(stdout, d))
	}
	// A schema always marshals: it holds only strings, bools and schemas.
	in, _ := json.Marshal(d.Input)
	out, _ := json.Marshal(d.Output)
	p := g.printer(stdout)
	p.Heading(d.Summary)
	p.Line("")
	p.Line("Method: " + d.Name)
	for _, sec := range [][2]string{
		{"Input schema:", string(in)},
		{"Output schema:", string(out)},
		{"Request example:", d.RequestExample},
		{"Response example:", d.ResponseExample},
	} {
		p.Line("\n" + sec[0])
		var b bytes.Buffer
		if json.Indent(&b, []byte(sec[1]), "  ", "  ") != nil {
			b.Reset()
			b.WriteString(sec[1]) // not JSON: kept as it is
		}
		p.Line("  " + b.String())
	}
	if len(d.Notes) > 0 {
		p.Line("\nNotes:")
		for _, n := range d.Notes {
			p.Line("- " + n)
		}
	}
	return 0
}

// apiCall calls a method with the params given, read from stdin for "-",
// and prints the result as JSON. A method only a person may call is refused
// in an agent's session and inside a run (PHYSA_RUN set), whose environment
// the engine strips of the agent's markers.
func (g group) apiCall(_ *flags, args []string, stdout, stderr io.Writer) int {
	if len(args) < 1 || len(args) > 2 {
		return command.BadUsage
	}
	if agent, in := agentenv.Detect(g.getenv); in && workapi.PersonOnly(args[0]) {
		return failed(stderr, "api call", errors.New(workapi.Refusal(args[0], agent)))
	}
	if g.getenv("PHYSA_RUN") != "" && workapi.PersonOnly(args[0]) {
		return failed(stderr, "api call", errors.New("A run cannot act as a person: physa is running inside run "+g.getenv("PHYSA_RUN")+"; a person calls "+args[0]+" from their own terminal."))
	}
	params := []byte("{}")
	if len(args) == 2 && args[1] == "-" {
		b, err := io.ReadAll(g.stdin)
		if err != nil {
			return failed(stderr, "api call", err)
		}
		params = b
	} else if len(args) == 2 {
		params = []byte(args[1])
	}
	if !json.Valid(params) {
		return failed(stderr, "api call", errors.New("the params are not valid JSON"))
	}
	var result json.RawMessage
	if err := g.call(0, args[0], json.RawMessage(params), &result); err != nil {
		return failed(stderr, "api call", err)
	}
	return written(stderr, "api call", output.JSON(stdout, result))
}
