package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite testdata/cli.golden")

// goldenLines are the command lines pinned by the golden file: help at every
// depth, and bad lines whose outcome is settled before any I/O.
var goldenLines = []string{
	"",
	"bogus",
	"bogus list",
	"--help",
	"help",
	"help extra",
	"version extra",
	"sync",

	"check --help",
	"check map --help",
	"check changes --help",
	"map --help",
	"map index --help",
	"map slice --help",
	"map changes --help",
	"map records --help",
	"map fmt --help",
	"map learn --help",
	"map hooks --help",
	"init --help",
	"idea --help",
	"idea add --help",
	"idea list --help",
	"idea show --help",
	"pursue --help",
	"pursuit --help",
	"pursuit list --help",
	"pursuit show --help",
	"pursuit stop --help",
	"pursuit plan --help",
	"pursuit plan set --help",
	"pursuit plan show --help",
	"pursuit work --help",
	"pursuit drive --help",
	"evidence --help",
	"harness --help",
	"harness check --help",
	"run --help",
	"run start --help",
	"run stop --help",
	"run state --help",
	"run ask --help",
	"run call --help",
	"run finding --help",
	"run outcome --help",
	"run show --help",
	"run answer --help",
	"needs-you --help",
	"skill --help",
	"skill setup --help",
	"skill status --help",
	"skill show --help",
	"skill remove --help",
	"skill setup extra",
	"skill show extra",
	"skill session --help",
	"skill session extra",
	"engine --help",
	"engine run --help",
	"engine start --help",
	"engine status --help",
	"engine stop --help",
	"api --help",
	"api list --help",
	"api describe --help",
	"api call --help",
	"sync --help",
	"version --help",
	"help --help",

	"map slice x --help",
	"map --help index",
	"engine status -h",
	"map -h",
	"pursuit plan",
	"pursuit plan bogus",

	"check a b",
	"check map a b",
	"map index a b",
	"map records --bogus",
	"map fmt a b",
	"map hooks extra",
	"init --bogus",
	"idea list extra",
	"evidence --bogus",
	"engine status extra",
	"engine --bogus",
	"engine status -j",
	"engine start --dir /x",
	"api describe",
	"api call m {} more",
	"pursuit work a/b/c",
	"pursuit list --bogus",
	"pursuit drive --bogus",

	// Bad flags and --help beside them: these stay bad (or help) when the
	// flags move onto Cobra.
	"map records --bogus --help",
	"idea add x --slug --help",
	"idea add -h",
	"idea add x --slug=",
	"check --json",
	"check map --json",
	"map index --json",
	"map hooks --json",
	"map slice --with bogus x",
	"map slice --format xml x",
	"map slice --entry",
	"map slice --entry a --with all",
	"map slice x --entry a",
	"map learn --appetite 0",
	"map learn --push",
	"map learn --signals --write",
	"init --push",
	"init --max-prs 0",
	"init --since yesterday",
	"init --only a",
	"init --propose",
	"init --areas --write",
	"init --cap 120%",
	"init --place --cap 5usd",
	"pursuit show --json=maybe",
	"pursuit list --json=maybe",
	"evidence --limit 0",
	"evidence --limit x",
	"evidence extra",
	"harness --bogus",
	"harness check extra",
	"run start",
	"run stop",
	"run state",
	"run ask",
	"run call",
	"run finding",
	"run outcome",
	"run show",
	"run show 1 2",
	"run answer",
	"run answer 1",
	"needs-you extra",
	"run --bogus",
	"engine run --idle 0",
	"engine run --idle x",
	"engine status --json=maybe",
	"api call m -1",
	"api describe --bogus x",
	"version --bogus",
	"--bogus",
}

// renderGolden runs every golden line on d and renders the results as blocks.
func renderGolden(d deps) string {
	var out strings.Builder
	for _, line := range goldenLines {
		args := strings.Fields(line)
		var stdout, stderr bytes.Buffer
		code := run(context.Background(), d, args, &stdout, &stderr)
		fmt.Fprintf(&out, "$ physa %s\nexit %d\n--- stdout\n%s--- stderr\n%s\n", line, code, stdout.String(), stderr.String())
	}
	return out.String()
}

func TestCommandLineGolden(t *testing.T) {
	t.Parallel()
	const path = "testdata/cli.golden"
	got := renderGolden(depsIn(t, t.TempDir()))
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("command line differs from %s (run with -update to rewrite):\n%s", path, firstDiff(string(want), got))
	}
}

// firstDiff shows the first differing line of want and got.
func firstDiff(want, got string) string {
	w, g := strings.Split(want, "\n"), strings.Split(got, "\n")
	for i := 0; i < len(w) || i < len(g); i++ {
		var a, b string
		if i < len(w) {
			a = w[i]
		}
		if i < len(g) {
			b = g[i]
		}
		if a != b {
			return fmt.Sprintf("line %d:\n  want %q\n  got  %q", i+1, a, b)
		}
	}
	return "no difference"
}
