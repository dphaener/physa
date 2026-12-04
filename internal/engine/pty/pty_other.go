//go:build !(linux || darwin)

package pty

import (
	"errors"
	"time"
)

// errUnsupported is what every call gives where no terminal can be made.
var errUnsupported = errors.New("a pty is supported on Linux and macOS only")

// Start refuses: Physa makes a terminal only on Linux and macOS.
func Start(o Options) (*Process, error) { return nil, errUnsupported }

// Wait refuses: no process can have been started here.
func (p *Process) Wait() (int, error) { return -1, errUnsupported }

// End does nothing: no process can have been started here.
func (p *Process) End(grace time.Duration) {}
