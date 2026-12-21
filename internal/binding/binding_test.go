package binding

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// write puts content in a binding file in a fresh directory and returns its
// path.
func write(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "harness.toml")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// problemsOf loads content and returns the problems of its *Error, failing the
// test when the load gives none.
func problemsOf(t *testing.T, content string) []Problem {
	t.Helper()
	_, err := Load(write(t, content))
	var be *Error
	if !errors.As(err, &be) {
		t.Fatalf("Load(%q) error = %v, want an *Error", content, err)
	}
	t.Logf("Load(%q): %v", content, err)
	return be.Problems
}

// want is a problem as a test expects it: kind, key and line.
type want struct {
	kind Kind
	key  string
	line int
}

func checkProblems(t *testing.T, content string, got []Problem, wants []want) {
	t.Helper()
	if len(got) != len(wants) {
		t.Fatalf("Load(%q) problems = %+v, want %+v", content, got, wants)
	}
	for i, w := range wants {
		g := got[i]
		if g.Kind != w.kind || g.Key != w.key || g.Line != w.line {
			t.Errorf("Load(%q) problem %d = kind %d key %q line %d, want kind %d key %q line %d",
				content, i, g.Kind, g.Key, g.Line, w.kind, w.key, w.line)
		}
	}
}

// noGoTypes fails the test when what the problems say names a Go type.
func noGoTypes(t *testing.T, content string, problems []Problem) {
	t.Helper()
	msg := (&Error{Problems: problems}).Error()
	for _, goName := range []string{"struct", "main.", "binding.", "string field", "of type", "int64", "map["} {
		if strings.Contains(msg, goName) {
			t.Errorf("Load(%q) error = %q, holds the Go type name %q", content, msg, goName)
		}
	}
}

func TestLoadNoFileIsLevelZero(t *testing.T) {
	t.Parallel()
	b, err := Load(filepath.Join(t.TempDir(), "harness.toml"))
	if err != nil {
		t.Fatalf("Load(no file) error = %v, want nil", err)
	}
	if b != (Binding{}) || b.Level() != 0 {
		t.Errorf("Load(no file) = %+v at level %d, want the zero binding at level 0", b, b.Level())
	}
}

func TestLoadLevels(t *testing.T) {
	t.Parallel()
	const run = "[run]\nstart = \"s\"\nresult = \"r\"\n"
	cases := []struct {
		name    string
		content string
		level   int
	}{
		{"start and result", run, 1},
		{"start, result and stop", run + "stop = \"x\"\n", 1},
		{"report asks", run + "[report]\nasks = \"a\"\n", 2},
		{"report outcome alone", run + "[report]\noutcome = \"o\"\n", 1},
		{"report state alone", run + "[report]\nstate = \"st\"\n", 1},
		{"all six", run + "stop = \"x\"\n[report]\nasks = \"a\"\noutcome = \"o\"\nstate = \"st\"\n", 2},
		{"inline tables", "run = { start = \"s\", result = \"r\" }\nreport = { asks = \"a\" }\n", 2},
		{"dotted keys", "run.start = \"s\"\nrun.result = \"r\"\nreport.asks = \"a\"\n", 2},
		{"blank asks", run + "[report]\nasks = \"  \"\n", 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			b, err := Load(write(t, c.content))
			if err != nil {
				t.Fatalf("Load(%q) error = %v, want nil", c.content, err)
			}
			if got := b.Level(); got != c.level {
				t.Errorf("Load(%q).Level() = %d, want %d", c.content, got, c.level)
			}
		})
	}
}

func TestLoadKeepsCommandsAsWritten(t *testing.T) {
	t.Parallel()
	content := "[run]\n" +
		"start = \"claude --plugin-dir ~/code/dharness '/dharness:go --autonomous'\"\n" +
		"result = 'bin/physa-result {run} {other} {}  '\n" +
		"stop = \"kill  $(cat run.pid)\"\n" +
		"[report]\n" +
		"asks = '''bin/physa-inbox \\n {change}'''\n" +
		"outcome = \"bin/physa-outcomes --run={run}\"\n" +
		"state = \"  echo working\"\n"
	b, err := Load(write(t, content))
	if err != nil {
		t.Fatalf("Load(%q) error = %v, want nil", content, err)
	}
	wantB := Binding{
		Run: Run{
			Start:  "claude --plugin-dir ~/code/dharness '/dharness:go --autonomous'",
			Result: "bin/physa-result {run} {other} {}  ",
			Stop:   "kill  $(cat run.pid)",
		},
		Report: Report{
			Asks:    "bin/physa-inbox \\n {change}",
			Outcome: "bin/physa-outcomes --run={run}",
			State:   "  echo working",
		},
	}
	if b != wantB {
		t.Errorf("Load(%q) = %+v, want %+v", content, b, wantB)
	}
	if b.Level() != 2 {
		t.Errorf("Load(%q).Level() = %d, want 2", content, b.Level())
	}
}

func TestLoadStartWithoutChangeIsLevelOne(t *testing.T) {
	t.Parallel()
	content := "[run]\nstart = \"bin/start\"\nresult = \"bin/result\"\n"
	b, err := Load(write(t, content))
	if err != nil {
		t.Fatalf("Load(%q) error = %v, want nil", content, err)
	}
	if b.Run.Start != "bin/start" || b.Level() != 1 {
		t.Errorf("Load(%q) = start %q at level %d, want start %q at level 1", content, b.Run.Start, b.Level(), "bin/start")
	}
}

func TestLoadProblems(t *testing.T) {
	t.Parallel()
	const run = "[run]\nstart = \"s\"\nresult = \"r\"\n"
	cases := []struct {
		name    string
		content string
		wants   []want
	}{
		{"unknown key in run", run + "bogus = \"x\"\n", []want{{Unknown, "run.bogus", 4}}},
		{"missing result", "[run]\nstart = \"s\"\n", []want{{Missing, "run.result", 0}}},
		{"missing start", "[run]\nresult = \"r\"\n", []want{{Missing, "run.start", 0}}},
		{"empty file", "", []want{{Missing, "run.start", 0}, {Missing, "run.result", 0}}},
		{"empty start", "[run]\nstart = \"\"\nresult = \"r\"\n", []want{{Missing, "run.start", 0}}},
		{"blank result", "[run]\nstart = \"s\"\nresult = \" \t \"\n", []want{{Missing, "run.result", 0}}},
		{"unknown top-level key", "top = 1\n" + run, []want{{Unknown, "top", 1}}},
		{"unknown table listed once", run + "[reprt]\nasks = \"a\"\noutcome = \"o\"\n", []want{{Unknown, "reprt", 4}}},
		{"unknown table with a subtable listed once", run + "[other]\n[other.sub]\nx = 1\n",
			[]want{{Unknown, "other", 4}}},
		{"repeated key once", run + "[[roles]]\nname = \"a\"\n[[roles]]\nname = \"b\"\n", []want{{Unknown, "roles", 4}}},
		{"unknown and missing", "[run]\nstart = \"s\"\n[reprt]\nasks = \"a\"\n",
			[]want{{Unknown, "reprt", 3}, {Missing, "run.result", 0}}},
		{"unknown everywhere and missing", "top = 1\n[run]\nbogus = \"b\"\n[reprt]\nasks = \"a\"\n",
			[]want{{Unknown, "top", 1}, {Unknown, "run.bogus", 3}, {Unknown, "reprt", 4},
				{Missing, "run.start", 0}, {Missing, "run.result", 0}}},
		{"RUN beside run", run + "[RUN]\nstart = \"S\"\n", []want{{Unknown, "RUN", 4}}},
		{"RUN alone", "[RUN]\nstart = \"s\"\nresult = \"r\"\n",
			[]want{{Unknown, "RUN", 1}, {Missing, "run.start", 0}, {Missing, "run.result", 0}}},
		{"Report", run + "[Report]\nasks = \"a\"\n", []want{{Unknown, "Report", 4}}},
		{"Start alone", "[run]\nStart = \"s\"\nresult = \"r\"\n",
			[]want{{Unknown, "run.Start", 2}, {Missing, "run.start", 0}}},
		{"START after start", run + "START = \"S\"\n", []want{{Unknown, "run.START", 4}}},
		{"START before start", "[run]\nSTART = \"S\"\nstart = \"s\"\nresult = \"r\"\n", []want{{Unknown, "run.START", 2}}},
		{"RUN before run", "[RUN]\nstart = \"S\"\n" + run, []want{{Unknown, "RUN", 1}}},
		{"empty RUN", run + "[RUN]\n", []want{{Unknown, "RUN", 4}}},
		{"empty unknown table", run + "[reprt]\n", []want{{Unknown, "reprt", 4}}},
		{"repeated RUN", run + "[[RUN]]\nstart = \"S\"\n[[RUN]]\n", []want{{Unknown, "RUN", 4}}},
		{"START after start, CRLF", "[run]\r\nstart = \"s\"\r\nresult = \"r\"\r\nSTART = \"S\"\r\n",
			[]want{{Unknown, "run.START", 4}}},
		{"RUN after run, CRLF", "[run]\r\nstart = \"s\"\r\nresult = \"r\"\r\n[RUN]\r\nstart = \"S\"\r\n",
			[]want{{Unknown, "RUN", 4}}},
		{"dotted run.Start", "run.start = \"s\"\nrun.result = \"r\"\nrun.Start = \"S\"\n", []want{{Unknown, "run.Start", 3}}},
		{"dotted RUN.start", "run.start = \"s\"\nrun.result = \"r\"\nRUN.start = \"S\"\n", []want{{Unknown, "RUN", 3}}},
		{"quoted Start", run + "\"Start\" = \"S\"\n", []want{{Unknown, "run.Start", 4}}},
		{"one key with a dot in it", "\"run.start\" = \"S\"\n[run]\nresult = \"r\"\n",
			[]want{{Unknown, "\"run.start\"", 1}, {Missing, "run.start", 0}}},
		{"empty key", run + "\"\" = \"x\"\n", []want{{Unknown, "run.\"\"", 4}}},
		{"empty subtable", run + "[run.Env]\n", []want{{Unknown, "run.Env", 4}}},
		{"subtable", run + "[run.Env]\nA = \"1\"\n", []want{{Unknown, "run.Env", 4}}},
		{"subtable in a subtable", run + "[run.env.Deep]\nA = \"1\"\n[run.env.Deep.er]\n", []want{{Unknown, "run.env", 4}}},
		{"subtable Start before run", "[run.Start]\nx = 1\n" + run, []want{{Unknown, "run.Start", 1}}},
		{"unknown key in an inline run", "run = { start = \"s\", result = \"r\", strt = \"x\" }\n",
			[]want{{Unknown, "run.strt", 1}}},
		{"Start in an inline run", "run = { start = \"s\", result = \"r\", Start = \"S\" }\n",
			[]want{{Unknown, "run.Start", 1}}},
		{"only Start in an inline run", "run = { Start = \"S\", result = \"r\" }\n",
			[]want{{Unknown, "run.Start", 1}, {Missing, "run.start", 0}}},
		{"inline RUN", "RUN = { Start = \"S\" }\n" + run, []want{{Unknown, "RUN", 1}}},
		{"inline run and report", "run = { start = \"s\", result = \"r\" }\nreport = { start = \"x\", Asks = \"y\" }\n",
			[]want{{Unknown, "report.start", 2}, {Unknown, "report.Asks", 2}}},
		{"one name in inline tables and outside them",
			"strt = 1\nRUN = { strt = 2 }\nreport = { strt = 3 }\nrun = { start = \"s\", result = \"r\", strt = 4 }\n",
			[]want{{Unknown, "strt", 1}, {Unknown, "RUN", 2}, {Unknown, "report.strt", 3}, {Unknown, "run.strt", 4}}},
		{"run in an inline run", "\nrun = { start = \"s\", result = \"r\", run.x = 1 }\n", []want{{Unknown, "run.run", 2}}},
		{"run.x and x in an inline run", "run = { x = 1, run.x = 2 }\n",
			[]want{{Unknown, "run.x", 1}, {Unknown, "run.run", 1}, {Missing, "run.start", 0}, {Missing, "run.result", 0}}},
		{"inline table in run", run + "env = { Start = 5 }\n", []want{{Unknown, "run.env", 4}}},
		{"a wrong type in a key that differs only in case hides nothing", "RUN = 5\n[run]\nStart = 5\nresult = \"r\"\nstrt = \"x\"\n[reprt]\n",
			[]want{{Unknown, "RUN", 1}, {Unknown, "run.Start", 3}, {Unknown, "run.strt", 5}, {Unknown, "reprt", 6},
				{Missing, "run.start", 0}}},
		{"a wrong type hides nothing", "report = 5\n[run]\nstart = 5\nstrt = \"x\"\n[reprt]\n",
			[]want{{WrongType, "report", 1}, {WrongType, "run.start", 3}, {Unknown, "run.strt", 4}, {Unknown, "reprt", 5},
				{Missing, "run.result", 0}}},
		{"wrong type in an inline run", "run = { start = 5, result = \"r\" }\n", []want{{WrongType, "run.start", 1}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			checkProblems(t, c.content, problemsOf(t, c.content), c.wants)
		})
	}
}

func TestLoadErrorNamesUnknownAndMissing(t *testing.T) {
	t.Parallel()
	content := "[run]\nstart = \"s\"\n[reprt]\nasks = \"a\"\n"
	_, err := Load(write(t, content))
	if err == nil {
		t.Fatalf("Load(%q) error = nil, want one naming reprt and run.result", content)
	}
	for _, name := range []string{"line 3: unknown key reprt", "missing key run.result"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("Load(%q) error = %q, want it to hold %q", content, err, name)
		}
	}
}

func TestParseKeepsExactCaseValue(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		content string
		start   string
	}{
		{"START after start", "[run]\nstart = \"s\"\nresult = \"r\"\nSTART = \"S\"\n", "s"},
		{"START before start", "[run]\nSTART = \"S\"\nstart = \"s\"\nresult = \"r\"\n", "s"},
		{"Start beside start", "[run]\nstart = \"s\"\nStart = \"T\"\nresult = \"r\"\n", "s"},
		{"RUN after run", "[run]\nstart = \"s\"\nresult = \"r\"\n[RUN]\nstart = \"S\"\n", "s"},
		{"RUN before run", "[RUN]\nstart = \"S\"\n[run]\nstart = \"s\"\nresult = \"r\"\n", "s"},
		{"Start alone", "[run]\nStart = \"S\"\nresult = \"r\"\n", ""},
		{"inline Start beside start", "run = { start = \"s\", Start = \"S\", result = \"r\" }\n", "s"},
		{"dotted RUN.start after run.start", "run.start = \"s\"\nrun.result = \"r\"\nRUN.start = \"S\"\n", "s"},
		{"RUN after run, CRLF", "[run]\r\nstart = \"s\"\r\nresult = \"r\"\r\n[RUN]\r\nstart = \"S\"\r\n", "s"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			b, problems, err := parse([]byte(c.content))
			if err != nil {
				t.Fatalf("parse(%q) error = %v, want nil", c.content, err)
			}
			if len(problems) == 0 {
				t.Errorf("parse(%q) found no problems, want an unknown key", c.content)
			}
			if b.Run.Start != c.start || b.Run.Result != "r" {
				t.Errorf("parse(%q) kept start %q result %q, want start %q result %q",
					c.content, b.Run.Start, b.Run.Result, c.start, "r")
			}
		})
	}
}

func TestParseFillsValuesBesideUnknownKeys(t *testing.T) {
	t.Parallel()
	content := "[run]\nstart = \"s\"\nresult = \"r\"\nbogus = \"b\"\n[report]\nasks = \"a\"\n[reprt]\nstate = \"x\"\n"
	b, problems, err := parse([]byte(content))
	if err != nil {
		t.Fatalf("parse(%q) error = %v, want nil", content, err)
	}
	checkProblems(t, content, problems, []want{{Unknown, "run.bogus", 4}, {Unknown, "reprt", 7}})
	wantB := Binding{Run: Run{Start: "s", Result: "r"}, Report: Report{Asks: "a"}}
	if b != wantB {
		t.Errorf("parse(%q) = %+v, want %+v", content, b, wantB)
	}
}

func TestLoadWrongTypes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		content string
		key     string
		line    int
		must    string
	}{
		{"start is an integer", "[run]\nstart = 5\nresult = \"r\"\n", "run.start", 2, "a string"},
		{"start is a boolean", "[run]\nstart = true\nresult = \"r\"\n", "run.start", 2, "a string"},
		{"start is a float", "[run]\nstart = 1.5\nresult = \"r\"\n", "run.start", 2, "a string"},
		{"start is a date", "[run]\nstart = 1979-05-27\nresult = \"r\"\n", "run.start", 2, "a string"},
		{"start is an array", "[run]\nstart = [\"a\"]\nresult = \"r\"\n", "run.start", 2, "a string"},
		{"start is an inline table", "[run]\nstart = {a = \"b\"}\nresult = \"r\"\n", "run.start", 2, "a string"},
		{"asks is an integer", "[run]\nstart = \"s\"\nresult = \"r\"\n[report]\nasks = 5\n", "report.asks", 5, "a string"},
		{"start is a dotted key", "[run]\nstart.x = \"s\"\nresult = \"r\"\n", "run.start", 2, "a string"},
		{"start is a table", "[run.start]\n[run]\nresult = \"r\"\n", "run.start", 1, "a string"},
		{"run is an integer", "run = 5\n", "run", 1, "a table"},
		{"run is a string", "run = \"x\"\n", "run", 1, "a table"},
		{"run is an array of tables", "[[run]]\nstart = \"s\"\n", "run", 1, "a table"},
		{"report is an integer", "report = 5\n[run]\nstart = \"s\"\nresult = \"r\"\n", "report", 1, "a table"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got := problemsOf(t, c.content)
			checkProblems(t, c.content, got, []want{{WrongType, c.key, c.line}})
			if got[0].Detail != c.must {
				t.Errorf("Load(%q) says %s must be %q, want %q", c.content, c.key, got[0].Detail, c.must)
			}
			msg := (&Error{Problems: got}).Error()
			wantMsg := fmt.Sprintf("line %d: %s must be %s", c.line, c.key, c.must)
			if msg != wantMsg {
				t.Errorf("Load(%q) error = %q, want %q", c.content, msg, wantMsg)
			}
			noGoTypes(t, c.content, got)
		})
	}
}

func TestLoadCaseVariantWrongTypeIsUnknown(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		content string
		key     string
		line    int
	}{
		{"Start is an integer", "[run]\nStart = 5\nstart = \"s\"\nresult = \"r\"\n", "run.Start", 2},
		{"start in RUN is an integer", "[RUN]\nstart = 5\n[run]\nstart = \"s\"\nresult = \"r\"\n", "RUN", 1},
		{"RUN is an integer", "RUN = 5\n[run]\nstart = \"s\"\nresult = \"r\"\n", "RUN", 1},
		{"START after start is an integer", "[run]\nstart = \"s\"\nSTART = 5\nresult = \"r\"\n", "run.START", 3},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got := problemsOf(t, c.content)
			checkProblems(t, c.content, got, []want{{Unknown, c.key, c.line}})
			noGoTypes(t, c.content, got)
		})
	}
}

func TestLoadSyntaxErrors(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		content string
		line    int
	}{
		{"unterminated header, newline at EOF", "[run]\nstart = \"s\"\nresult = \"r\"\n[run\n", 4},
		{"unterminated header, no newline", "[run]\nstart = \"s\"\nresult = \"r\"\n[run", 4},
		{"unterminated header, mid-file", "[run\nstart = \"s\"\nresult = \"r\"\n", 1},
		{"unterminated header, two newlines at EOF", "[run]\nstart = \"s\"\n[run\n\n", 3},
		{"unterminated header, CRLF", "[run]\r\nstart = \"s\"\r\n[run\r\n", 3},
		{"key with no value, newline", "[run]\nstart =\n", 2},
		{"key with no value, mid-file", "[run]\nstart =\nresult = \"r\"\n", 2},
		{"key with no equals, newline", "[run]\nstart\n", 2},
		{"key with no equals, mid-file", "[run]\nstart\nresult = \"r\"\n", 2},
		{"unterminated string, newline", "[run]\nstart = \"s\n", 2},
		{"unterminated string, mid-file", "[run]\nstart = \"s\nresult = \"r\"\n", 2},
		{"unterminated array header, newline", "[run]\nstart = \"s\"\n[[run\n", 3},
		{"header missing a bracket, newline", "[run]\nstart = \"s\"\n[[run]\n", 3},
		{"empty header, newline", "[run]\n[]\n", 2},
		{"dotted header cut off, newline", "[run]\n[a.\n", 2},
		{"text after value, newline", "[run]\nstart = \"s\" x\n", 2},
		{"duplicate key, newline", "[run]\nstart = \"s\"\nstart = \"t\"\n", 3},
		{"CRLF, unterminated basic string", "[run]\r\nstart = \"s\r\nresult = \"r\"\r\n", 2},
		{"CRLF, unterminated literal string", "[run]\r\nstart = 's\r\nresult = \"r\"\r\n", 2},
		{"CRLF, unterminated basic string on line 1", "start = \"s\r\n", 1},
		{"bad escape in multi-line string, line 4", "[run]\nstart = \"\"\"\na\nb \\q\n\"\"\"\n", 4},
		{"string ending in a backslash, LF", "[run]\nstart = \"s\\\nresult = \"r\"\n", 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got := problemsOf(t, c.content)
			checkProblems(t, c.content, got, []want{{NotTOML, "", c.line}})
			if got[0].Detail == "" {
				t.Errorf("Load(%q) gave no syntax message", c.content)
			}
			noGoTypes(t, c.content, got)
		})
	}
}

func TestLoadDirectoryIsAnError(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "harness.toml")
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	checkUnreadable(t, path)
}

func TestLoadUnreadableFileIsAnError(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root reads a file with mode 0")
	}
	path := write(t, "[run]\nstart = \"s\"\nresult = \"r\"\n")
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	checkUnreadable(t, path)
}

func checkUnreadable(t *testing.T, path string) {
	t.Helper()
	b, err := Load(path)
	t.Logf("Load(%s): %v", path, err)
	if err == nil {
		t.Fatalf("Load(%s) = level %d with no error, want an error", path, b.Level())
	}
	var be *Error
	if errors.As(err, &be) || errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Load(%s) error = %v, want a read error, not a problem or no file", path, err)
	}
}

func TestLoadRunsNoCommand(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	names := []string{"start", "result", "stop", "asks", "outcome", "state"}
	cmd := func(name string) string {
		return "touch " + filepath.Join(dir, "ran-"+name) + " {change} {run}"
	}
	content := "[run]\nstart = \"" + cmd("start") + "\"\nresult = \"" + cmd("result") + "\"\nstop = \"" + cmd("stop") +
		"\"\n[report]\nasks = \"" + cmd("asks") + "\"\noutcome = \"" + cmd("outcome") + "\"\nstate = \"" + cmd("state") + "\"\n"
	b, err := Load(write(t, content))
	if err != nil {
		t.Fatalf("Load(%q) error = %v, want nil", content, err)
	}
	if b.Level() != 2 || b.Run.Start != cmd("start") || b.Report.State != cmd("state") {
		t.Errorf("Load(%q) = %+v at level %d, want every command as written at level 2", content, b, b.Level())
	}
	for _, name := range names {
		if _, err := os.Stat(filepath.Join(dir, "ran-"+name)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("after Load, ran-%s exists or cannot be checked (%v), want no command run", name, err)
		}
	}
}

func TestStallLoads(t *testing.T) {
	t.Parallel()
	const run = "[run]\nstart = \"s\"\nresult = \"r\"\n"
	for content, want := range map[string]time.Duration{run: 0, run + "stall = \"45m\"\n": 45 * time.Minute, run + "stall = \"45s\"\n": 45 * time.Second} {
		b, err := Load(write(t, content))
		if err != nil || b.Run.Stall != want || b.Level() != 1 {
			t.Errorf("Load(%q) = stall %v, level %d, error %v; want stall %v, level 1", content, b.Run.Stall, b.Level(), err, want)
		}
	}
	got := problemsOf(t, run+"stall = \"1m\"\nstal = \"1m\"\n")
	checkProblems(t, run, got, []want{{Unknown, "run.stal", 5}})
}

func TestStallProblems(t *testing.T) {
	t.Parallel()
	const run = "[run]\nstart = \"s\"\nresult = \"r\"\n"
	cases := []struct {
		name, value string
		kind        Kind
		says        string
	}{
		{"zero", `"0s"`, BadDuration, `"0s" is not a time above zero: write it like "30m"`},
		{"negative", `"-5m"`, BadDuration, `"-5m" is not a time above zero`},
		{"unreadable", `"soon"`, BadDuration, `"soon" is not a time: write it like "30m"`},
		{"a number", `30`, WrongType, "a string"},
	}
	for _, tc := range cases {
		content := run + "stall = " + tc.value + "\n"
		got := problemsOf(t, content)
		checkProblems(t, content, got, []want{{tc.kind, "run.stall", 4}})
		if !strings.Contains(got[0].Detail, tc.says) {
			t.Errorf("%s: detail %q does not hold %q", tc.name, got[0].Detail, tc.says)
		}
		if s := got[0].String(); !strings.HasPrefix(s, "line 4: run.stall") {
			t.Errorf("%s: String() = %q, want it to start with the line and key", tc.name, s)
		}
		noGoTypes(t, content, got)
	}
}
