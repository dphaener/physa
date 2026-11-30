package claude

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// launcher is the one executable the fake agents run, written once in
// TestMain before any test runs. It runs the script beside the path it was
// called by, $(dirname "$0")/run.sh, with sh. A test writes that script as
// plain data and links its claude to launcher, so no test writes a file that
// is then executed. Writing one and running it while parallel tests fork
// fails now and then with "text file busy" (ETXTBSY, golang/go#22315): a
// child forked meanwhile holds the write handle until it execs.
var launcher string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "claude-fake")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	launcher = filepath.Join(dir, "launcher")
	if err := os.WriteFile(launcher, []byte("#!/bin/sh\nexec /bin/sh \"$(dirname \"$0\")/run.sh\" \"$@\"\n"), 0o755); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// fakeCommand writes script as dir/run.sh and links dir/claude to the
// launcher, and returns dir/claude for an Adapter's Command.
func fakeCommand(t *testing.T, dir, script string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "run.sh"), []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := filepath.Join(dir, "claude")
	if err := os.Symlink(launcher, cmd); err != nil {
		t.Fatal(err)
	}
	return cmd
}
