package mapped

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dphaener/physa/internal/initbranch"
	"github.com/dphaener/physa/internal/vcs"
)

// noDefault is a writer whose repo has no default branch to be found.
type noDefault struct{ vcs.Writer }

func (noDefault) DefaultBranch(context.Context) (string, error) {
	return "", errors.New("the default branch cannot be found")
}

// opener opens noDefault, recording each directory it was asked for.
func opener(asked *[]string) func(context.Context, string) (vcs.Writer, error) {
	return func(_ context.Context, dir string) (vcs.Writer, error) {
		*asked = append(*asked, dir)
		return noDefault{}, nil
	}
}

func TestRefuseChecksTheWorkingTreeAtDir(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	p := filepath.Join(dir, ".physa", "product", "index.md")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("# P\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var asked []string
	err := Refuse(t.Context(), dir, opener(&asked))
	if err == nil || !strings.Contains(err.Error(), "(.physa/product/index.md in the working tree)") {
		t.Errorf("err %v", err)
	}
	if !errors.Is(err, initbranch.ErrMapped) {
		t.Errorf("err %v does not wrap ErrMapped", err)
	}
	const want = "the repo already has a map (.physa/product/index.md in the working tree); init only starts a map, and learning keeps an existing one current: run physa map learn"
	if err != nil && err.Error() != want {
		t.Errorf("err %q, want %q", err, want)
	}
	if len(asked) != 1 || asked[0] != dir {
		t.Errorf("opened %v, want [%s]", asked, dir)
	}
	if off := DiscoveryOff(t.Context(), dir, opener(&asked)); off != "discovery not started: the repo has a map" {
		t.Errorf("off %q", off)
	}
}

func TestRefuseLetsAnUnmappedWorkingTreeStart(t *testing.T) {
	t.Parallel()
	var asked []string
	if err := Refuse(t.Context(), t.TempDir(), opener(&asked)); err != nil {
		t.Errorf("err %v", err)
	}
}

// reworded is a refusal whose text shares no words with the sentinel's.
type reworded struct{}

func (reworded) Error() string { return "a map lives here" }
func (reworded) Unwrap() error { return initbranch.ErrMapped }

// openFailing is an open that fails with err.
func openFailing(err error) func(context.Context, string) (vcs.Writer, error) {
	return func(context.Context, string) (vcs.Writer, error) { return nil, err }
}

func TestDiscoveryOffMatchesARewordedRefusal(t *testing.T) {
	t.Parallel()
	// The old match searched the text for "already has a map" and would
	// have missed this refusal; the sentinel finds it however it is worded.
	off := DiscoveryOff(t.Context(), t.TempDir(), openFailing(reworded{}))
	if off != "discovery not started: the repo has a map" {
		t.Errorf("off %q", off)
	}
}

func TestDiscoveryOffReportsAnUnrelatedError(t *testing.T) {
	t.Parallel()
	off := DiscoveryOff(t.Context(), t.TempDir(), openFailing(errors.New("disk gone")))
	if off != "discovery not started: could not tell whether the repo has a map: disk gone" {
		t.Errorf("off %q", off)
	}
}
