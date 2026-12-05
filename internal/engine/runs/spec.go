package runs

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/dphaener/physa/internal/mapslice"
	"github.com/dphaener/physa/internal/plan"
)

// specIn is what a run's spec file says: the pursuit, the change and the
// text of the map's slice for the change's capability.
type specIn struct {
	pursuit string
	change  plan.Change
	slice   string
}

// writeSpec writes dir/spec.md, mode 0600, making dir with mode 0700, and
// returns the file's absolute path. The slice goes last, since it has
// headings of its own.
func writeSpec(dir string, in specIn) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("make the run directory: %w", err)
	}
	path, err := filepath.Abs(filepath.Join(dir, "spec.md"))
	if err != nil {
		return "", fmt.Errorf("find the spec file: %w", err)
	}
	var b strings.Builder
	c := in.change
	fmt.Fprintf(&b, "# %s/%s\n\n## What\n\n%s\n\n## Acceptance\n\n", in.pursuit, c.Name, c.What)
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
	fmt.Fprintf(&b, "\n## Capability\n\n%s\n\n## Slice\n\n%s", c.Capability, in.slice)
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		return "", fmt.Errorf("write the spec file: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return "", fmt.Errorf("write the spec file: %w", err)
	}
	return path, nil
}

// sliceText returns what physa map slice <capability> prints for the map in
// root. It records no slice record.
func sliceText(ctx context.Context, root, capability string) (string, error) {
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
