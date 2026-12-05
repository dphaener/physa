// Package bound runs a harness binding's commands: one command line, as a
// subprocess of the engine with a deadline, its output captured. The command
// runs in a process group of its own, and the whole group is killed at the
// deadline or when the caller's context ends, so nothing the command started
// can make the engine wait past it. It works on Linux and macOS; elsewhere
// Run refuses.
//
// It also says what goes into a bound command: Fill fills a line's
// placeholders and Environ builds the environment a run's commands get, for
// the start command, which runs in the engine's pty, as for the ones Run
// runs. And it reads what a result command printed: Outcome.Result.
package bound

import (
	"bytes"
	"encoding/json"
	"fmt"
	"time"
)

// MaxStdout is how many bytes of a command's standard output are kept: its
// start.
const MaxStdout = 64 << 10

// waitDelay is how long Run waits, once the command has exited or been
// killed, for a process that still holds its output to close it.
const waitDelay = time.Second

// Command is one bound command line to run.
type Command struct {
	// Line is the command line, run as /bin/sh -c Line.
	Line string
	// Dir is the directory the command runs in.
	Dir string
	// Env is the command's whole environment, as KEY=value lines; nothing is
	// taken from the engine's own.
	Env []string
	// Timeout is the command's deadline, from its start.
	Timeout time.Duration
	// Tail is how many bytes of the command's standard error are kept: its
	// end.
	Tail int
}

// Outcome is how a command ended. Err is set when it could not be run at
// all. Cut is set when it was killed, at its deadline or because the
// caller's context ended; Code then means nothing.
type Outcome struct {
	Code   int
	Stdout []byte
	Stderr string
	Cut    bool
	Err    error
}

// head keeps the first max bytes written to it and takes the rest.
type head struct {
	max int
	b   []byte
}

func (h *head) Write(p []byte) (int, error) {
	h.b = append(h.b, p[:min(len(p), h.max-len(h.b))]...)
	return len(p), nil
}

// tail keeps the last max bytes written to it.
type tail struct {
	max int
	b   []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if over := len(t.b) - t.max; over > 0 {
		t.b = append(t.b[:0], t.b[over:]...)
	}
	return len(p), nil
}

// Result is what a bound result command printed: where a run's work ended
// up.
type Result struct {
	Branch string `json:"branch"`
	Commit string `json:"commit"`
	PR     string `json:"pr"`
}

// Result reads a result command's outcome: the result it printed, or the
// reason it printed none: it was cut at its deadline, could not be run,
// exited with a code other than 0, or its standard output is not one JSON
// object. Keys it does not know are ignored. Whether the branch, commit and
// pr are acceptable is the store's to say.
func (o Outcome) Result() (Result, string) {
	var r Result
	body := bytes.TrimSpace(o.Stdout)
	switch {
	case o.Cut:
		return r, "the result command timed out"
	case o.Err != nil:
		return r, "the result command could not be run: " + o.Err.Error()
	case o.Code != 0:
		return r, fmt.Sprintf("the result command exited with code %d", o.Code)
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return Result{}, "the result is not a JSON object: " + err.Error()
	} else if body[0] != '{' {
		return Result{}, "the result is not a JSON object: it is " + string(body[:min(len(body), 20)])
	}
	return r, ""
}
