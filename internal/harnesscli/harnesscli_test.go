//go:build linux || darwin

package harnesscli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dphaener/physa/internal/command"
	"github.com/dphaener/physa/internal/proc"
)

// repoWith makes a git repo in a temp directory, with the binding file's
// text when it is not empty.
func repoWith(t *testing.T, file string) string {
	t.Helper()
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	if file != "" {
		if err := os.MkdirAll(filepath.Join(dir, ".physa"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".physa", "harness.toml"), []byte(file), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// run executes the harness command with args in the working directory wd.
func run(t *testing.T, wd string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errb bytes.Buffer
	st := proc.State{Dir: wd, Wd: wd, Env: []string{"NO_COLOR=1"}}
	code = command.Execute(context.Background(), Command(st), args, &out, &errb)
	return code, out.String(), errb.String()
}

const level1 = "[run]\nstart = \"s\"\nresult = \"r\"\n"
const level2 = level1 + "[report]\nasks = \"a\"\n"

func TestCheckLevels(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		file  string
		level int
		words string
	}{
		{"no file", "", 0, "Level 0: no .physa/harness.toml"},
		{"start and result", level1, 1, "Level 1: start and result are bound"},
		{"asks as well", level2, 2, "Level 2: start, result and asks are bound"},
		{"start without {change}", "[run]\nstart = \"make go\"\nresult = \"make done\"\n", 1, "Level 1"},
	}
	for _, tc := range tests {
		for _, sub := range [][]string{{"check"}, {}} {
			t.Run(tc.name+" text "+strings.Join(sub, ""), func(t *testing.T) {
				t.Parallel()
				code, stdout, stderr := run(t, repoWith(t, tc.file), sub...)
				if code != 0 || stderr != "" {
					t.Fatalf("exit %d, stderr %q; want 0 and nothing", code, stderr)
				}
				lines := strings.Split(strings.TrimSpace(stdout), "\n")
				if !strings.HasPrefix(lines[0], tc.words) {
					t.Errorf("first line %q does not start %q", lines[0], tc.words)
				}
				if last := lines[len(lines)-1]; !strings.Contains(last, "Level 3 is not yet supported") {
					t.Errorf("last line %q does not say level 3 is not yet supported", last)
				}
			})
			t.Run(tc.name+" json "+strings.Join(sub, ""), func(t *testing.T) {
				t.Parallel()
				code, stdout, stderr := run(t, repoWith(t, tc.file), append(sub, "--json")...)
				if code != 0 || stderr != "" {
					t.Fatalf("exit %d, stderr %q; want 0 and nothing", code, stderr)
				}
				var got map[string]json.RawMessage
				if err := json.Unmarshal([]byte(stdout), &got); err != nil {
					t.Fatalf("stdout %q is not JSON: %v", stdout, err)
				}
				if len(got) != 2 || string(got["missing"]) != "[]" || string(got["level"]) != string('0'+rune(tc.level)) {
					t.Errorf("JSON %q, want exactly level %d and missing []", stdout, tc.level)
				}
			})
		}
	}
}

func TestCheckFromSubdirectory(t *testing.T) {
	t.Parallel()
	repo := repoWith(t, level2)
	sub := filepath.Join(repo, "a", "b")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	code, stdout, _ := run(t, sub, "check", "--json")
	if code != 0 || !strings.Contains(stdout, `"level": 2`) {
		t.Errorf("from a subdirectory: exit %d, stdout %q; want 0 and level 2", code, stdout)
	}
}

func TestCheckNotTOMLNamesLine(t *testing.T) {
	t.Parallel()
	code, stdout, stderr := run(t, repoWith(t, "[run]\nstart = \"s\"\nresult = \"r\"\n[run\n"), "check")
	if code == 0 || stdout != "" || !strings.Contains(stderr, "line 4") {
		t.Errorf("not TOML: exit %d, stdout %q, stderr %q; want non-zero, no stdout, line 4", code, stdout, stderr)
	}
}

func TestCheckProblemsExitOne(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"check"}, {"check", "--json"}, {"--json"}} {
		code, stdout, stderr := run(t, repoWith(t, "[run]\nstart = \"s\"\n[reprt]\nasks = \"a\"\n"), args...)
		if code != 1 || stdout != "" {
			t.Errorf("%v: exit %d, stdout %q; want 1 and no stdout", args, code, stdout)
		}
		for _, want := range []string{"physa harness check: .physa/harness.toml: ", "unknown key reprt", "missing key run.result"} {
			if !strings.Contains(stderr, want) {
				t.Errorf("%v: stderr %q lacks %q", args, stderr, want)
			}
		}
	}
}

func TestCheckCannotRead(t *testing.T) {
	t.Parallel()
	t.Run("outside a repo", func(t *testing.T) {
		t.Parallel()
		code, stdout, stderr := run(t, t.TempDir(), "check")
		if code != 2 || stdout != "" || stderr == "" {
			t.Errorf("exit %d, stdout %q, stderr %q; want 2, no stdout and a message", code, stdout, stderr)
		}
	})
	t.Run("directory in place of the file", func(t *testing.T) {
		t.Parallel()
		repo := repoWith(t, "")
		if err := os.MkdirAll(filepath.Join(repo, ".physa", "harness.toml"), 0o755); err != nil {
			t.Fatal(err)
		}
		code, stdout, stderr := run(t, repo, "check", "--json")
		if code != 2 || stdout != "" || stderr == "" {
			t.Errorf("exit %d, stdout %q, stderr %q; want 2, no stdout and a message", code, stdout, stderr)
		}
	})
}

func TestBadUsage(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"check", "extra"}, {"extra"}, {"--bogus"}, {"check", "--bogus"}} {
		if code, _, _ := run(t, repoWith(t, level1), args...); code != 2 {
			t.Errorf("%v: exit %d, want 2", args, code)
		}
	}
}

func TestCheckRunsNoBoundCommand(t *testing.T) {
	t.Parallel()
	made := t.TempDir()
	keys := map[string][]string{"run": {"start", "result", "stop"}, "report": {"asks", "outcome", "state"}}
	var file strings.Builder
	var files []string
	for _, table := range []string{"run", "report"} {
		file.WriteString("[" + table + "]\n")
		for _, k := range keys[table] {
			f := filepath.Join(made, "ran-"+k)
			files = append(files, f)
			file.WriteString(k + " = \"touch " + f + "\"\n")
		}
	}
	for _, args := range [][]string{{"check"}, {"check", "--json"}} {
		if code, _, stderr := run(t, repoWith(t, file.String()), args...); code != 0 {
			t.Fatalf("%v: exit %d: %s", args, code, stderr)
		}
	}
	for _, f := range files {
		if _, err := os.Stat(f); err == nil {
			t.Errorf("%s exists: a bound command ran", f)
		}
	}
}

func TestCheckPrintsTheStallTime(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, file, line string
	}{
		{"set", level1 + "stall = \"45m\"\n", "Stalled after 45m0s without progress.\n"},
		{"the default", level1, "Stalled after 30m0s without progress (the default).\n"},
		{"no binding", "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			code, stdout, stderr := run(t, repoWith(t, tc.file))
			if code != 0 || stderr != "" {
				t.Fatalf("exit %d, stderr %q; want 0 and nothing", code, stderr)
			}
			lines := strings.Split(strings.TrimSpace(stdout), "\n")
			if tc.line == "" {
				if strings.Contains(stdout, "Stalled") {
					t.Errorf("stdout %q names a stall time at level 0", stdout)
				}
			} else if len(lines) < 2 || lines[1]+"\n" != tc.line {
				t.Errorf("stdout %q, want its second line %q", stdout, tc.line)
			}
		})
	}
}

func TestCheckNamesABadStall(t *testing.T) {
	t.Parallel()
	for _, value := range []string{`"0s"`, `"soon"`, `30`} {
		code, stdout, stderr := run(t, repoWith(t, level1+"stall = "+value+"\n"))
		if code != 1 || stdout != "" || !strings.Contains(stderr, "line 4: run.stall") {
			t.Errorf("stall = %s: exit %d, stdout %q, stderr %q; want 1, nothing and a line naming run.stall", value, code, stdout, stderr)
		}
	}
	_, _, stderr := run(t, repoWith(t, level1+"stall = \"0s\"\n"))
	if !strings.Contains(stderr, "not a time above zero") {
		t.Errorf("stderr %q does not say the time is not above zero", stderr)
	}
}

func TestCheckJSONKeepsItsShape(t *testing.T) {
	t.Parallel()
	code, stdout, stderr := run(t, repoWith(t, level1+"stall = \"45m\"\n"), "check", "--json")
	if code != 0 || stderr != "" {
		t.Fatalf("exit %d, stderr %q; want 0 and nothing", code, stderr)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("stdout %q is not JSON: %v", stdout, err)
	}
	if len(got) != 2 || string(got["level"]) != "1" || string(got["missing"]) != "[]" {
		t.Errorf("JSON %q, want exactly level 1 and missing []", stdout)
	}
}
