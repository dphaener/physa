package sessionhook

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// launcher is the one executable a fake physa runs, written once in TestMain
// before any test runs. It runs the script beside the path it was called by,
// $(dirname "$0")/run.sh, with sh. A test writes that script as plain data
// and links its physa to launcher, so no test writes a file that is then
// executed. Writing one and running it while parallel tests fork fails now
// and then with "text file busy" (ETXTBSY, golang/go#22315): a child forked
// meanwhile holds the write handle until it execs.
var launcher string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "physa-fake")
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

// fakePhysa writes script as bin/run.sh and links bin/physa to the launcher.
func fakePhysa(t *testing.T, bin, script string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(bin, "run.sh"), []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(launcher, filepath.Join(bin, "physa")); err != nil {
		t.Fatal(err)
	}
}
