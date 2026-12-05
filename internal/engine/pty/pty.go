// Package pty starts a command in a pseudo-terminal the engine owns and ends
// the command's process group. The command leads its own session with the
// terminal as its controlling terminal, so an agent's program in it behaves
// as it would in a person's terminal; the engine reads what it writes and
// types into it. It works on Linux and macOS; elsewhere Start refuses.
//
// It parses nothing it reads: what a terminal's output means is another
// package's concern.
package pty

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"sync/atomic"
	"syscall"
)

// The terminal's size when Options leaves it unset.
const (
	DefaultCols = 120
	DefaultRows = 40
)

// Options says what to start and in what terminal.
type Options struct {
	// Command is the command line, run as /bin/sh -c Command.
	Command string
	// Dir is the directory the command starts in; empty means the engine's.
	Dir string
	// Env is the command's whole environment, as KEY=value lines. Nothing
	// is taken from the engine's own: nil means an empty environment.
	Env []string
	// Cols and Rows are the terminal's size; 0 means DefaultCols and
	// DefaultRows.
	Cols, Rows uint16
}

// Process is a command running in a terminal the engine owns.
//
// Who waits: exactly one caller calls Wait, which reaps the process and
// then closes exited. End signals the process group and watches exited, so
// End is meant to be called while another goroutine is blocked in Wait (or
// before Wait is called); it never reaps the process itself.
type Process struct {
	master *os.File
	cmd    *exec.Cmd
	exited chan struct{} // closed by Wait once the process has been reaped
	waited atomic.Bool   // set by the first call to Wait
}

// Output reads what the process writes to its terminal. It returns io.EOF
// once the process side of the terminal is closed: the command and every
// process that inherited the terminal have exited or closed it. After
// Close it returns an error.
func (p *Process) Output() io.Reader { return output{p.master} }

// Write writes to the terminal as if typed on its keyboard: the command
// reads it on its standard input.
func (p *Process) Write(b []byte) (int, error) { return p.master.Write(b) }

// Pid is the command's process id. The command leads its own session and
// process group, so it is also the group's id.
func (p *Process) Pid() int { return p.cmd.Process.Pid }

// Close closes the engine's side of the terminal. A Read of Output that is
// blocked returns, and the processes still holding the terminal see it hang
// up. Close does not end or wait for the process.
func (p *Process) Close() error { return p.master.Close() }

// output maps the error a read of the terminal gives once its process side
// is closed to io.EOF: Linux returns EIO there.
type output struct{ f *os.File }

func (o output) Read(b []byte) (int, error) {
	n, err := o.f.Read(b)
	if errors.Is(err, syscall.EIO) {
		err = io.EOF
	}
	return n, err
}

// size gives the terminal size o asks for, with the defaults filled in.
func (o Options) size() (cols, rows uint16) {
	cols, rows = o.Cols, o.Rows
	if cols == 0 {
		cols = DefaultCols
	}
	if rows == 0 {
		rows = DefaultRows
	}
	return cols, rows
}
