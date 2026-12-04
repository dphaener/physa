//go:build !(linux || darwin)

package runs

import "context"

// start starts nothing: a run's process needs a pty and process groups.
func (s *Supervisor) start(context.Context, *held) string {
	return resFailed + "runs are supported on Linux and macOS only"
}
