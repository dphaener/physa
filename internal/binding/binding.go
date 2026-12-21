// Package binding reads a repo's harness binding, the file .physa/harness.toml
// that binds Physa's harness contract to the team's own commands, and says
// which level of the contract the repo meets: 0 with no binding, 1 with start
// and result, 2 with asks as well. It keeps every command exactly as written
// and never runs, parses or expands one. Beside the commands, [run] stall is a
// time, how long a run may make no progress, read as a Go duration. A binding that is not valid comes
// back as an Error naming every missing, unknown or wrongly typed key, with
// its line where the file has one.
package binding

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
)

// DefaultStall is the time a run may make no progress before it is stalled,
// for a binding that sets none. 03 §7.2 and the engine decision
// stalls-need-you say 15 minutes; plan revision 5 of engine-runs-work sets 30,
// for the owner to check.
const DefaultStall = 30 * time.Minute

// Path is where a repo keeps its harness binding, relative to the repo's root.
const Path = ".physa/harness.toml"

// Binding is a harness binding: the team's command line for each verb of the
// harness contract, each exactly as written, or empty where none is bound.
type Binding struct {
	Run    Run
	Report Report
}

// Run holds the commands Physa calls to start a run, find where it ended up
// and stop it, and how long one may make no progress.
type Run struct {
	Start  string
	Result string
	Stop   string
	// Stall is the time a run may make no progress before it is stalled, from
	// the key stall, a string like "30m". It is 0 when the file has none; the
	// engine then uses DefaultStall. It is not a command.
	Stall time.Duration
}

// Report holds the commands a harness reports through: its asks, its outcomes
// and its state.
type Report struct {
	Asks    string
	Outcome string
	State   string
}

// Load reads the binding in the file at path. A file that does not exist is no
// binding: the zero Binding, level 0, and no error. A file that cannot be read
// is an ordinary error. A file that is read but is not a valid binding is an
// *Error naming every problem.
func Load(path string) (Binding, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Binding{}, nil
	}
	if err != nil {
		return Binding{}, fmt.Errorf("read the harness binding %s: %w", path, err)
	}
	b, problems, err := parse(data)
	if err != nil {
		return Binding{}, fmt.Errorf("read the harness binding %s: %w", path, err)
	}
	if len(problems) > 0 {
		return Binding{}, &Error{Problems: problems}
	}
	return b, nil
}

// Level is the level the binding meets: 0 with no binding, 1 with start and
// result, 2 with asks as well. There are no keys for level 3 yet.
func (b Binding) Level() int {
	switch {
	case !bound(b.Run.Start) || !bound(b.Run.Result):
		return 0
	case bound(b.Report.Asks):
		return 2
	default:
		return 1
	}
}

// bound reports whether a command is bound: an empty or blank one is not.
func bound(command string) bool {
	return strings.TrimSpace(command) != ""
}

// parse reads a binding from the file's bytes. It returns the binding, the
// problems in file order with missing keys last, and an error only when the
// library fails in a way that is none of those problems.
//
// The library matches struct fields whatever their case, so nothing is decoded
// into the Binding. A decode into a map keeps every key as spelled, and it
// alone decides what is wrong. The library is asked again only for lines.
func parse(data []byte) (Binding, []Problem, error) {
	var doc map[string]any
	if err := toml.Unmarshal(data, &doc); err != nil {
		var de *toml.DecodeError
		if !errors.As(err, &de) {
			return Binding{}, nil, err
		}
		line, _ := de.Position()
		return Binding{}, []Problem{{Kind: NotTOML, Line: line, Detail: de.Error()}}, nil
	}
	tops, err := unmatched(data, &struct{}{})
	if err != nil {
		return Binding{}, nil, err
	}
	var b Binding
	tables := map[string]map[string]*string{
		"run":    {"start": &b.Run.Start, "result": &b.Run.Result, "stop": &b.Run.Stop},
		"report": {"asks": &b.Report.Asks, "outcome": &b.Report.Outcome, "state": &b.Report.State},
	}
	var problems []Problem
	untyped := map[string]bool{}
	add := func(kind Kind, at place, detail string, key ...string) {
		name := dotted(key)
		untyped[name] = kind == WrongType
		problems = append(problems, Problem{Kind: kind, Key: name, Line: at.line, Detail: detail, column: at.column})
	}
	topPlaces := map[string]place{}
	for _, e := range tops {
		if k := e.Key(); len(k) > 0 {
			keep(topPlaces, k[0], e)
		}
	}
	for name, value := range doc {
		commands, ok := tables[name]
		if !ok {
			add(Unknown, topPlaces[name], "", name)
			continue
		}
		table, ok := value.(map[string]any)
		if !ok {
			add(WrongType, topPlaces[name], "a table", name)
			continue
		}
		places, err := placesIn(data, doc, name, table, tops)
		if err != nil {
			return Binding{}, nil, err
		}
		for key, value := range table {
			command, ok := commands[key]
			if name == "run" && key == "stall" {
				stall(&b.Run, value, add, places[key])
			} else if !ok {
				add(Unknown, places[key], "", name, key)
			} else if *command, ok = value.(string); !ok {
				add(WrongType, places[key], "a string", name, key)
			}
		}
	}
	sort.Slice(problems, func(i, j int) bool {
		p, q := problems[i], problems[j]
		if p.Line != q.Line {
			return p.Line < q.Line
		}
		if p.column != q.column {
			return p.column < q.column
		}
		return p.Key < q.Key
	})
	// A command of the wrong type, or in a run that is not a table, is there
	// to be fixed, not missing.
	if !bound(b.Run.Start) && !untyped["run"] && !untyped["run.start"] {
		problems = append(problems, Problem{Kind: Missing, Key: "run.start"})
	}
	if !bound(b.Run.Result) && !untyped["run"] && !untyped["run.result"] {
		problems = append(problems, Problem{Kind: Missing, Key: "run.result"})
	}
	return b, problems, nil
}

// stall reads the value of [run] stall into r: a string holding a Go duration
// above zero. Anything else is a problem, added through add at the key's place.
func stall(r *Run, value any, add func(Kind, place, string, ...string), at place) {
	text, ok := value.(string)
	if !ok {
		add(WrongType, at, "a string", "run", "stall")
		return
	}
	d, err := time.ParseDuration(text)
	switch {
	case err != nil:
		add(BadDuration, at, fmt.Sprintf("%q is not a time: write it like \"30m\"", text), "run", "stall")
	case d <= 0:
		add(BadDuration, at, fmt.Sprintf("%q is not a time above zero: write it like \"30m\"", text), "run", "stall")
	default:
		r.Stall = d
	}
}
