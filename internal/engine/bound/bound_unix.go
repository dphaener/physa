//go:build linux || darwin

package bound

import (
	"context"
	"errors"
	"os/exec"
	"syscall"
)

// Run runs c and waits for it. At c.Timeout, or when ctx ends, it kills the
// command's whole process group and returns an Outcome with Cut set. A
// process the command left behind holding its output delays Run by at most a
// second: the output is then closed and what was read is returned.
func Run(ctx context.Context, c Command) Outcome {
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	stdout, stderr := &head{max: MaxStdout}, &tail{max: c.Tail}
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", c.Line)
	cmd.Dir, cmd.Env = c.Dir, append([]string{}, c.Env...) // never nil: exec would take nil as the engine's own
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// The command leads its own group, so the group's id is its pid.
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = waitDelay
	err := cmd.Run()
	out := Outcome{Stdout: stdout.b, Stderr: string(stderr.b)}
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil && err != nil:
		out.Cut = true
	case err == nil, errors.Is(err, exec.ErrWaitDelay):
		out.Code = cmd.ProcessState.ExitCode()
	case errors.As(err, &exit):
		out.Code = exit.ExitCode()
	default:
		out.Err = err
	}
	return out
}
