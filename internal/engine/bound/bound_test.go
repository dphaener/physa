//go:build linux || darwin

package bound

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// deadline bounds every wait in these tests; reaching it is a failure, never
// a measurement.
const deadline = 20 * time.Second

func command(t *testing.T, line string) Command {
	t.Helper()
	return Command{Line: line, Dir: t.TempDir(), Env: []string{"PATH=" + os.Getenv("PATH"), "WORD=hello"}, Timeout: deadline, Tail: 8}
}

func TestRunCapturesOutputAndCode(t *testing.T) {
	c := command(t, `printf %s "$WORD"; pwd; echo 0123456789abcdef >&2; exit 3`)
	out := Run(context.Background(), c)
	if out.Err != nil || out.Cut || out.Code != 3 {
		t.Fatalf("outcome = %+v, want code 3", out)
	}
	if want := "hello" + c.Dir + "\n"; string(out.Stdout) != want {
		t.Errorf("stdout = %q, want %q", out.Stdout, want)
	}
	if out.Stderr != "9abcdef\n" {
		t.Errorf("stderr = %q, want its last 8 bytes", out.Stderr)
	}
}

func TestRunKeepsOnlyTheStartOfStdout(t *testing.T) {
	out := Run(context.Background(), command(t, `head -c 100000 /dev/zero | tr '\0' x`))
	if out.Code != 0 || len(out.Stdout) != MaxStdout {
		t.Fatalf("code %d, %d bytes of stdout, want 0 and %d", out.Code, len(out.Stdout), MaxStdout)
	}
}

func TestRunEmptyEnvironmentIsNotTheEngines(t *testing.T) {
	c := command(t, `echo "[$HOME]"`)
	c.Env = nil
	if out := Run(context.Background(), c); strings.TrimSpace(string(out.Stdout)) != "[]" {
		t.Fatalf("stdout = %q, want an unset HOME", out.Stdout)
	}
}

// gone waits until the process pid no longer exists.
func gone(t *testing.T, pidFile string) {
	t.Helper()
	b, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(deadline); syscall.Kill(pid, 0) != syscall.ESRCH; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("pid %d is still there", pid)
		}
	}
}

func TestRunTimeoutKillsTheWholeGroup(t *testing.T) {
	pid := filepath.Join(t.TempDir(), "child")
	c := command(t, `sleep 600 & echo $! > `+pid+`; echo ready; wait`)
	c.Timeout = 50 * time.Millisecond
	// The deadline may pass before the child's pid is written: try until one
	// attempt got that far, so the test never depends on how fast sh starts.
	for end := time.Now().Add(deadline); ; c.Timeout *= 2 {
		out := Run(context.Background(), c)
		if !out.Cut {
			t.Fatalf("outcome = %+v, want it cut at its deadline", out)
		}
		if strings.Contains(string(out.Stdout), "ready") {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the command never got as far as its child")
		}
	}
	gone(t, pid)
}

func TestRunCancelKillsTheCommand(t *testing.T) {
	dir := t.TempDir()
	pid, fifo := filepath.Join(dir, "pid"), filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan Outcome, 1)
	go func() { done <- Run(ctx, command(t, `echo $$ > `+pid+`; echo up > `+fifo+`; sleep 600`)) }()
	// Reading the fifo returns once the command has written its pid.
	if _, err := os.ReadFile(fifo); err != nil {
		t.Fatal(err)
	}
	cancel()
	if out := <-done; !out.Cut {
		t.Fatalf("outcome = %+v, want it cut by the cancel", out)
	}
	gone(t, pid)
}

func TestRunDoesNotWaitForAChildHoldingItsOutput(t *testing.T) {
	pid := filepath.Join(t.TempDir(), "child")
	out := Run(context.Background(), command(t, `sleep 600 & echo $! > `+pid+`; echo said`))
	if out.Err != nil || out.Cut || out.Code != 0 || string(out.Stdout) != "said\n" {
		t.Fatalf("outcome = %+v, want code 0 and the output", out)
	}
	b, err := os.ReadFile(pid)
	if err != nil {
		t.Fatal(err)
	}
	child, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(child, syscall.SIGKILL); err != nil {
		t.Fatalf("ending the child the command left: %v", err)
	}
	gone(t, pid)
}
