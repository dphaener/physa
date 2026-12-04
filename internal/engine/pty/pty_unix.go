//go:build linux || darwin

package pty

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"
	"unsafe"
)

// Start starts o.Command in a new terminal and returns once the process is
// running. The process leads its own session and process group, with the
// terminal as its standard input, output and error and as its controlling
// terminal. The caller must call Wait once and Close once.
func Start(o Options) (*Process, error) {
	master, name, err := openMaster()
	if err != nil {
		return nil, err
	}
	cols, rows := o.size()
	if err := setSize(master, cols, rows); err != nil {
		return nil, errors.Join(err, master.Close())
	}
	tty, err := openFile(name, syscall.O_RDWR|syscall.O_NOCTTY|syscall.O_CLOEXEC)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("opening the terminal %s: %w", name, err), master.Close())
	}
	env := o.Env
	if env == nil {
		env = []string{} // exec.Cmd would take nil as the engine's own
	}
	cmd := &exec.Cmd{
		Path:   "/bin/sh",
		Args:   []string{"/bin/sh", "-c", o.Command},
		Dir:    o.Dir,
		Env:    env,
		Stdin:  tty,
		Stdout: tty,
		Stderr: tty,
		// Ctty is the child's descriptor 0, its standard input: the terminal.
		SysProcAttr: &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0},
	}
	err = cmd.Start()
	// The child holds its own copies; the parent's would keep the terminal
	// open after the child exits, and Output would never reach io.EOF.
	closeErr := tty.Close()
	if err != nil {
		return nil, errors.Join(fmt.Errorf("starting %q in a terminal: %w", o.Command, err), master.Close())
	}
	if closeErr != nil {
		return nil, errors.Join(fmt.Errorf("closing the parent's copy of %s: %w", name, closeErr), endNow(cmd), master.Close())
	}
	return &Process{master: master, cmd: cmd, exited: make(chan struct{})}, nil
}

// endNow kills and reaps a process Start cannot hand to its caller.
func endNow(cmd *exec.Cmd) error {
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) // ESRCH: the group is gone already
	var exit *exec.ExitError
	if err := cmd.Wait(); err != nil && !errors.As(err, &exit) {
		return fmt.Errorf("reaping pid %d: %w", cmd.Process.Pid, err)
	}
	return nil
}

// Wait waits for the process to exit and returns its exit code: the code it
// exited with, or 128 plus the signal's number when a signal ended it, as a
// shell reports it. The error is for a wait that failed, not for a non-zero
// code. Wait may be called once; a second call returns an error at once.
func (p *Process) Wait() (int, error) {
	if !p.waited.CompareAndSwap(false, true) {
		return -1, fmt.Errorf("waiting for pid %d: Wait was already called", p.Pid())
	}
	err := p.cmd.Wait()
	close(p.exited)
	ps := p.cmd.ProcessState
	if ps == nil {
		return -1, fmt.Errorf("waiting for pid %d: %w", p.Pid(), err)
	}
	if ws, ok := ps.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal()), nil
	}
	return ps.ExitCode(), nil
}

// End ends the process group: it sends SIGHUP and SIGTERM to the group,
// then SIGKILL to the group if the process has not exited when grace has
// passed. It returns as soon as Wait has seen the process exit, or right
// after the SIGKILL; it does not reap the process, which is Wait's job. If
// no goroutine is in Wait, End cannot see the exit and sends SIGKILL after
// grace.
//
// The group's id is the process's pid. Once the process has been reaped
// and every member of its group has exited, that id may be reused; End
// called then may signal a stranger's group, so callers end a process
// before, or while, they wait for it.
func (p *Process) End(grace time.Duration) {
	group := -p.Pid()
	// ESRCH means the group has no member left: nothing to end.
	_ = syscall.Kill(group, syscall.SIGHUP)
	_ = syscall.Kill(group, syscall.SIGTERM)
	t := time.NewTimer(grace)
	defer t.Stop()
	select {
	case <-p.exited:
		return
	case <-t.C:
	}
	_ = syscall.Kill(group, syscall.SIGKILL)
}

// winsize is the kernel's struct winsize, the same on Linux and macOS.
type winsize struct {
	Row, Col, Xpixel, Ypixel uint16
}

// setSize sets the terminal's size on its master side.
func setSize(master *os.File, cols, rows uint16) error {
	ws := winsize{Row: rows, Col: cols}
	if err := control(master, syscall.TIOCSWINSZ, unsafe.Pointer(&ws)); err != nil {
		return fmt.Errorf("setting the terminal's size to %d by %d: %w", cols, rows, err)
	}
	return nil
}

// openFile opens path with flags and wraps it in a blocking *os.File, which
// the runtime does not poll.
func openFile(path string, flags int) (*os.File, error) {
	fd, err := syscall.Open(path, flags, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), path), nil
}

// control runs the ioctl req on f's descriptor with argument arg, without
// changing whether f blocks.
func control(f *os.File, req uintptr, arg unsafe.Pointer) error {
	rc, err := f.SyscallConn()
	if err != nil {
		return err
	}
	var errno syscall.Errno
	if err := rc.Control(func(fd uintptr) {
		// The pointer becomes a uintptr in the call itself, as unsafe's
		// rules for syscall.Syscall require.
		_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(arg))
	}); err != nil {
		return err
	}
	if errno != 0 {
		return errno
	}
	return nil
}

// closeWith closes f after a failure and returns err, with Close's own
// error joined to it.
func closeWith(f *os.File, err error) error {
	if cerr := f.Close(); cerr != nil {
		return fmt.Errorf("%w (and closing %s: %w)", err, f.Name(), cerr)
	}
	return err
}
