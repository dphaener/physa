//go:build !(linux || darwin)

package bound

import (
	"context"
	"errors"
)

// Run refuses: a harness binding's commands run on Linux and macOS only.
func Run(context.Context, Command) Outcome {
	return Outcome{Err: errors.New("a harness binding's commands run on Linux and macOS only")}
}
