package bound

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func TestFill(t *testing.T) {
	cases := []struct {
		name, line, change, run, want string
	}{
		{"both", "go {change} {run}", "p/c", "7", "go p/c 7"},
		{"twice", "{run}-{run}", "p/c", "12", "12-12"},
		{"none", "echo hi", "p/c", "1", "echo hi"},
		{"in single quotes", "claude '/go --autonomous {change}'", "my-pursuit/my_change.1", "3", "claude '/go --autonomous my-pursuit/my_change.1'"},
		{"space", "x {change}", "a b/c", "1", "x 'a b/c'"},
		{"quote", "x {change}", "a'b/c", "1", `x 'a'\''b/c'`},
		{"empty", "x {change}", "", "1", "x ''"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Fill(c.line, c.change, c.run); got != c.want {
				t.Errorf("fill = %q, want %q", got, c.want)
			}
		})
	}
}

func TestFillShellSeesValueUnchanged(t *testing.T) {
	for _, v := range []string{"p/c", "a b/c", "it's/x", "$HOME/x", "a;touch pwned/x", "a\"b`id`/c", "$(id)/c", "-n/c"} {
		t.Run(v, func(t *testing.T) {
			dir := t.TempDir()
			cmd := exec.Command("/bin/sh", "-c", Fill(`printf %s {change}`, v, "1"))
			cmd.Dir = dir
			got, err := cmd.Output()
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != v {
				t.Errorf("the shell saw %q, want %q", got, v)
			}
		})
	}
}

func TestEnvironRemovesMarkers(t *testing.T) {
	removed := []string{
		"CLAUDECODE", "CLAUDE_CODE_SESSION_ID", "CLAUDE_CODE_ENTRYPOINT",
		"CLAUDE_CODE_CHILD_SESSION", "CLAUDE_CODE_CHILD_NOTES_DIR",
		"CLAUDE_CODE_MESSAGING_SOCKET", "CLAUDE_CODE_MESSAGING_TOKEN",
		"CLAUDE_CODE_SESSION_ATTENDED", "CLAUDE_PID", "TERM_PROGRAM", "TERM_PROGRAM_VERSION",
	}
	base := []string{"PATH=/bin", "CLAUDE_CODE_USE_BEDROCK=1", "TERM=dumb",
		"PHYSA_RUN=9", "PHYSA_CHANGE=old/old", "PHYSA_SPEC=/old"}
	for _, n := range removed {
		base = append(base, n+"=x")
	}
	orig := slices.Clone(base)
	got := Environ(base, "4", "p/c", "/s/spec.md")
	if !slices.Equal(base, orig) {
		t.Error("environ changed the base slice")
	}
	count := map[string]int{}
	val := map[string]string{}
	for _, kv := range got {
		n, v, _ := strings.Cut(kv, "=")
		count[n]++
		val[n] = v
	}
	for _, n := range removed {
		if count[n] != 0 {
			t.Errorf("%s survived", n)
		}
	}
	want := map[string]string{"PATH": "/bin", "CLAUDE_CODE_USE_BEDROCK": "1", "TERM": "xterm-256color",
		"PHYSA_RUN": "4", "PHYSA_CHANGE": "p/c", "PHYSA_SPEC": "/s/spec.md"}
	for n, v := range want {
		if count[n] != 1 || val[n] != v {
			t.Errorf("%s: %d times, value %q; want once, %q", n, count[n], val[n], v)
		}
	}
	if len(got) != len(want) {
		t.Errorf("environ = %v, want %d variables", got, len(want))
	}
}

func TestEnvironNilBase(t *testing.T) {
	if got := Environ(nil, "1", "p/c", "/s"); len(got) != 4 {
		t.Errorf("Environ(nil) = %v, want the four added variables", got)
	}
}
