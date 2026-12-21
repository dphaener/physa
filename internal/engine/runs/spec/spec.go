// Package spec writes a run's spec file: the pursuit, the change and the
// text of the map's slice for the change's capability, which the run's
// process reads to know what to build. It also reads the run's change from
// the store's state, as the plan revision the run recorded has it, writing
// nothing there. It writes that one file and nothing else.
package spec

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/dphaener/physa/internal/mapslice"
	"github.com/dphaener/physa/internal/plan"
	"github.com/dphaener/physa/internal/state"
	staterun "github.com/dphaener/physa/internal/state/run"
	"github.com/dphaener/physa/internal/state/work"
)

// Run is a run and its change as the plan revision the run recorded has it:
// what the run's spec file is written from.
type Run struct {
	Run    staterun.Run
	Change plan.Change
}

// Of returns the run and its change from the plan revision the run
// recorded, never the current one. An unknown run is refused; a revision or
// change that can't be found is an error.
func Of(ctx context.Context, s work.Submitter, id int64) (Run, error) {
	var out Run
	err := s.Submit(ctx, func(tx *state.Tx) error {
		r, err := staterun.Lookup(tx, id)
		if err != nil {
			return err
		}
		c, err := staterun.Recorded(tx, r)
		out = Run{Run: r, Change: c}
		return err
	})
	if err != nil {
		return Run{}, err
	}
	return out, nil
}

// In is what a run's spec file says: the pursuit, the change and the text of
// the map's slice for the change's capability.
type In struct {
	Pursuit string
	Change  plan.Change
	Slice   string
}

// Write writes dir/spec.md, mode 0600, making dir with mode 0700, and returns
// the file's absolute path. The slice goes last, since it has headings of its
// own.
func Write(dir string, in In) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("make the run directory: %w", err)
	}
	path, err := filepath.Abs(filepath.Join(dir, "spec.md"))
	if err != nil {
		return "", fmt.Errorf("find the spec file: %w", err)
	}
	var b strings.Builder
	c := in.Change
	fmt.Fprintf(&b, "# %s/%s\n\n## What\n\n%s\n\n## Acceptance\n\n", in.Pursuit, c.Name, c.What)
	for i, a := range c.Acceptance {
		fmt.Fprintf(&b, "%d. %s\n", i+1, a)
	}
	b.WriteString("\n## Must not\n\n")
	if len(c.MustNot) == 0 {
		b.WriteString("None.\n")
	}
	for _, m := range c.MustNot {
		fmt.Fprintf(&b, "- %s\n", m)
	}
	fmt.Fprintf(&b, "\n## Capability\n\n%s\n\n## Slice\n\n%s", c.Capability, in.Slice)
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		return "", fmt.Errorf("write the spec file: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return "", fmt.Errorf("write the spec file: %w", err)
	}
	return path, nil
}

// Slice returns what physa map slice <capability> prints for the map in
// root. It records no slice record.
func Slice(ctx context.Context, root, capability string) (string, error) {
	m, err := mapslice.Read(ctx, root)
	if err != nil {
		return "", fmt.Errorf("read the map for the slice of %q: %w", capability, err)
	}
	var out bytes.Buffer
	f := mapslice.Flags{Req: mapslice.Request{Capabilities: []string{capability}}}
	if err := mapslice.Write(&out, m, f); err != nil {
		return "", fmt.Errorf("slice of %q: %w", capability, err)
	}
	return out.String(), nil
}
