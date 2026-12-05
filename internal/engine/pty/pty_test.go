//go:build linux || darwin

package pty

import (
	"bytes"
	"errors"
	"io"
	"os"
	"regexp"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// deadline bounds every wait in these tests; reaching it is a failure, never
// a measurement.
const deadline = 20 * time.Second

// waitResult is what Wait returned.
type waitResult struct {
	code int
	err  error
}

// term is a started process with a goroutine draining its output and one
// blocked in Wait, as the engine's supervisor runs it.
type term struct {
	t      *testing.T
	p      *Process
	chunks chan []byte // closed when Output reaches its end
	seen   []byte
	done   chan waitResult // one value, sent when Wait returns
}

// start starts command in a terminal of the given size, with the test's
// environment, and ends, reaps and closes it when the test ends.
func start(t *testing.T, command string, cols, rows uint16) *term {
	t.Helper()
	p, err := Start(Options{Command: command, Dir: t.TempDir(), Env: os.Environ(), Cols: cols, Rows: rows})
	if err != nil {
		t.Fatalf("Start(%q): %v", command, err)
	}
	tm := &term{t: t, p: p, chunks: make(chan []byte), done: make(chan waitResult, 1)}
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		defer close(tm.chunks)
		out := p.Output()
		for {
			b := make([]byte, 4096)
			n, err := out.Read(b)
			if n > 0 {
				tm.chunks <- b[:n]
			}
			if err != nil {
				if !errors.Is(err, io.EOF) && !errors.Is(err, os.ErrClosed) {
					t.Errorf("reading the output of %q: %v", command, err)
				}
				return
			}
		}
	}()
	go func() {
		code, err := p.Wait()
		tm.done <- waitResult{code, err}
	}()
	t.Cleanup(func() {
		select {
		case <-p.exited:
		default:
			p.End(time.Millisecond)
		}
		tm.wait()
		if err := p.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
		for range tm.chunks { // unblock the reader, then wait for it
		}
		<-readDone
	})
	return tm
}

// expect reads output until it holds want, and fails the test if the
// output ends or the deadline passes first.
func (tm *term) expect(want string) {
	tm.t.Helper()
	timer := time.NewTimer(deadline)
	defer timer.Stop()
	for !bytes.Contains(tm.seen, []byte(want)) {
		select {
		case b, ok := <-tm.chunks:
			if !ok {
				tm.t.Fatalf("output ended without %q; it was %q", want, tm.seen)
			}
			tm.seen = append(tm.seen, b...)
		case <-timer.C:
			tm.t.Fatalf("no %q in the output after %s; it was %q", want, deadline, tm.seen)
		}
	}
}

// rest reads output to its end and returns all of it.
func (tm *term) rest() string {
	tm.t.Helper()
	timer := time.NewTimer(deadline)
	defer timer.Stop()
	for {
		select {
		case b, ok := <-tm.chunks:
			if !ok {
				return string(tm.seen)
			}
			tm.seen = append(tm.seen, b...)
		case <-timer.C:
			tm.t.Fatalf("output did not end after %s; it was %q", deadline, tm.seen)
		}
	}
}

// wait returns what Wait returned, once; later calls return the same.
func (tm *term) wait() waitResult {
	tm.t.Helper()
	select {
	case r := <-tm.done:
		tm.done <- r
		return r
	case <-time.After(deadline):
		tm.t.Fatalf("Wait did not return after %s", deadline)
		return waitResult{}
	}
}

// number finds name=<digits> in the output so far.
func (tm *term) number(name string) int {
	tm.t.Helper()
	m := regexp.MustCompile(name + `=(\d+)`).FindSubmatch(tm.seen)
	if m == nil {
		tm.t.Fatalf("no %s=<number> in the output %q", name, tm.seen)
	}
	n, err := strconv.Atoi(string(m[1]))
	if err != nil {
		tm.t.Fatalf("%s=%s: %v", name, m[1], err)
	}
	return n
}

// gone waits until no process has the given pid.
func gone(t *testing.T, pid int) {
	t.Helper()
	end := time.Now().Add(deadline)
	for {
		err := syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("pid %d still exists after %s (kill 0: %v)", pid, deadline, err)
		}
		time.Sleep(10 * time.Millisecond) // a brief pause between tries, as runcli's polls do
	}
}

// getsid is getsid(2), which the syscall package does not wrap on Linux.
func getsid(pid int) (int, error) {
	sid, _, errno := syscall.RawSyscall(syscall.SYS_GETSID, uintptr(pid), 0, 0)
	if errno != 0 {
		return -1, errno
	}
	return int(sid), nil
}

func TestStartOutput(t *testing.T) {
	tm := start(t, "echo hello from the terminal", 0, 0)
	if out := tm.rest(); !bytes.Contains([]byte(out), []byte("hello from the terminal")) {
		t.Errorf("output %q, want it to hold %q", out, "hello from the terminal")
	}
	if r := tm.wait(); r.code != 0 || r.err != nil {
		t.Errorf("Wait() = %d, %v; want 0, nil", r.code, r.err)
	}
}

func TestWindowSize(t *testing.T) {
	for _, c := range []struct {
		name       string
		cols, rows uint16
		want       string
	}{
		{"default", 0, 0, "size=40 120"},
		{"given", 80, 24, "size=24 80"},
	} {
		t.Run(c.name, func(t *testing.T) {
			tm := start(t, `echo "tty=$(tty)"; echo "size=$(stty size)"`, c.cols, c.rows)
			out := tm.rest()
			if !regexp.MustCompile(`tty=/dev/\S+`).MatchString(out) {
				t.Errorf("Options{Cols: %d, Rows: %d}: output %q has no tty=/dev/ path", c.cols, c.rows, out)
			}
			if !bytes.Contains([]byte(out), []byte(c.want)) {
				t.Errorf("Options{Cols: %d, Rows: %d}: output %q, want it to hold %q", c.cols, c.rows, out, c.want)
			}
		})
	}
}

func TestSessionLeader(t *testing.T) {
	// /dev/tty opens only for a process with a controlling terminal.
	tm := start(t, `exec 3</dev/tty && echo ctty=1; echo ready; read x`, 0, 0)
	tm.expect("ready")
	pid := tm.p.Pid()
	if sid, err := getsid(pid); err != nil || sid != pid {
		t.Errorf("Getsid(%d) = %d, %v; want %d, nil: the command should lead its session", pid, sid, err, pid)
	}
	if pgid, err := syscall.Getpgid(pid); err != nil || pgid != pid {
		t.Errorf("Getpgid(%d) = %d, %v; want %d, nil: the command should lead its process group", pid, pgid, err, pid)
	}
	if !bytes.Contains(tm.seen, []byte("ctty=1")) {
		t.Errorf("output %q: the terminal is not the command's controlling terminal", tm.seen)
	}
	if _, err := tm.p.Write([]byte("\n")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if r := tm.wait(); r.code != 0 || r.err != nil {
		t.Errorf("Wait() = %d, %v; want 0, nil", r.code, r.err)
	}
}

func TestWrite(t *testing.T) {
	tm := start(t, `echo ready; read line; echo "got:$line"`, 0, 0)
	tm.expect("ready")
	if _, err := tm.p.Write([]byte("typed words\n")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	tm.expect("got:typed words")
	if r := tm.wait(); r.code != 0 || r.err != nil {
		t.Errorf("Wait() = %d, %v; want 0, nil", r.code, r.err)
	}
}

func TestWaitExitCode(t *testing.T) {
	tm := start(t, "exit 3", 0, 0)
	if r := tm.wait(); r.code != 3 || r.err != nil {
		t.Errorf("Wait() = %d, %v; want 3, nil", r.code, r.err)
	}
	if code, err := tm.p.Wait(); err == nil {
		t.Errorf("a second Wait() = %d, nil; want an error", code)
	}
}

func TestEndWaiting(t *testing.T) {
	tm := start(t, `sleep 1000 & echo child=$!; echo ready; read x`, 0, 0)
	tm.expect("ready")
	child := tm.number("child")
	// A grace this long is never reached: End returns when Wait sees the
	// exit that SIGHUP causes.
	tm.p.End(time.Hour)
	if r := tm.wait(); r.code != 128+int(syscall.SIGHUP) || r.err != nil {
		t.Errorf("Wait() after End = %d, %v; want %d, nil (ended by SIGHUP)", r.code, r.err, 128+int(syscall.SIGHUP))
	}
	gone(t, child)
}

func TestEndIgnoredKill(t *testing.T) {
	// The shell and its child ignore HUP and TERM; only SIGKILL ends them.
	tm := start(t, `trap '' HUP TERM; sleep 1000 & echo child=$!; echo ready; wait`, 0, 0)
	tm.expect("ready")
	child := tm.number("child")
	tm.p.End(5 * time.Millisecond)
	if r := tm.wait(); r.code != 128+int(syscall.SIGKILL) || r.err != nil {
		t.Errorf("Wait() after End = %d, %v; want %d, nil (ended by SIGKILL)", r.code, r.err, 128+int(syscall.SIGKILL))
	}
	gone(t, child)
}

func TestEmptyEnv(t *testing.T) {
	p, err := Start(Options{Command: `echo "home=[$HOME]"`, Dir: t.TempDir()})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() {
		if err := p.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()
	out, err := io.ReadAll(p.Output())
	if err != nil {
		t.Errorf("reading the output: %v", err)
	}
	if !bytes.Contains(out, []byte("home=[]")) {
		t.Errorf("output %q with a nil Env, want home=[]: nothing is taken from the engine's environment", out)
	}
	if code, err := p.Wait(); code != 0 || err != nil {
		t.Errorf("Wait() = %d, %v; want 0, nil", code, err)
	}
}
