package spec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dphaener/physa/internal/mapfolder"
	"github.com/dphaener/physa/internal/mapslice"
	"github.com/dphaener/physa/internal/plan"
	"github.com/dphaener/physa/internal/signal"
	"github.com/dphaener/physa/internal/state"
	stateplan "github.com/dphaener/physa/internal/state/plan"
	staterun "github.com/dphaener/physa/internal/state/run"
	"github.com/dphaener/physa/internal/state/work"
	"github.com/dphaener/physa/internal/store"
)

func lineIndex(t *testing.T, lines []string, want string) int {
	t.Helper()
	at := -1
	for i, l := range lines {
		if l == want {
			if at >= 0 {
				t.Errorf("heading %q appears twice", want)
			}
			at = i
		}
	}
	if at < 0 {
		t.Fatalf("heading %q missing", want)
	}
	return at
}

func TestWrite(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "runs", "4")
	slice := "# alpha\n\n## What\n\nthe slice's own heading\n"
	path, err := Write(dir, In{Pursuit: "pur", Slice: slice, Change: plan.Change{
		Name: "chg", Capability: "alpha", What: "Do the thing.",
		Acceptance: []string{"first", "second"}, MustNot: []string{"break it", "skip it"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(path) || path != filepath.Join(dir, "spec.md") {
		t.Errorf("path = %q", path)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	lines := strings.Split(text, "\n")
	if lines[0] != "# pur/chg" {
		t.Errorf("first line = %q", lines[0])
	}
	at := -1
	// the five headings, each once as a whole line, in order, before the slice's text
	sliceAt := strings.Index(text, slice)
	if sliceAt < 0 {
		t.Fatal("the slice's text is missing")
	}
	head := strings.Split(text[:sliceAt], "\n")
	for _, h := range []string{"## What", "## Acceptance", "## Must not", "## Capability", "## Slice"} {
		i := lineIndex(t, head, h)
		if i <= at {
			t.Errorf("heading %q is out of order", h)
		}
		at = i
	}
	for _, want := range []string{"Do the thing.", "1. first\n2. second\n", "- break it\n- skip it\n", "\nalpha\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("spec lacks %q:\n%s", want, text)
		}
	}
	if !strings.HasSuffix(text, slice) {
		t.Error("the slice is not last")
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("file mode = %v", fi.Mode().Perm())
	}
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
		t.Errorf("dir mode = %v", fi.Mode().Perm())
	}
}

func TestWriteNoMustNot(t *testing.T) {
	path, err := Write(t.TempDir(), In{Pursuit: "p", Slice: "s", Change: plan.Change{Name: "c", Capability: "a", What: "w"}})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "## Must not\n\nNone.\n") {
		t.Errorf("no must not should give None.:\n%s", b)
	}
}

// put writes text at rel under root.
func put(t *testing.T, root, rel, text string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// putFolder writes one capability or the product, given as a single text, as
// the folder the map reads.
func putFolder(t *testing.T, root, dir, text string) {
	t.Helper()
	f, err := mapfolder.Split(text)
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range f.Files {
		put(t, root, dir+"/"+name, body)
	}
}

// smallMap writes a map the check accepts, with one capability, alpha. It is
// the smallest map of internal/mapslice's tests, with alpha for x.
func smallMap(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	put(t, root, ".physa/README.md", "# Map\n\nRead the product first.\n")
	put(t, root, ".physa/glossary.md", "# Glossary\n\n**Map**: The product's knowledge.\n")
	putFolder(t, root, ".physa/product", "---\npromise: Teams ship.\n---\n\n# Mini\n\n## Rules\n\n### Never log emails\n`no-emails` · #1\nNever log customer emails.\nBecause: customers trust us.\n")
	putFolder(t, root, ".physa/capabilities/alpha", "---\npromise: Alpha works.\nstewards: [dana]\n---\n\n# Alpha\n\n## Rules\n\n### Keep it short\n`alpha-short` · #2 1a2b3c4\nKeep it short.\nBecause: it reads fast.\n")
	return root
}

func TestSlice(t *testing.T) {
	root := smallMap(t)
	got, err := Slice(context.Background(), root, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	m, err := mapslice.Read(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	var want bytes.Buffer
	if err := mapslice.Write(&want, m, mapslice.Flags{Req: mapslice.Request{Capabilities: []string{"alpha"}}}); err != nil {
		t.Fatal(err)
	}
	if got != want.String() || !strings.Contains(got, "Keep it short.") {
		t.Errorf("Slice = %q, want %q", got, want.String())
	}
}

func TestSliceUnknownCapability(t *testing.T) {
	_, err := Slice(context.Background(), smallMap(t), "nosuch")
	if err == nil || !strings.Contains(err.Error(), "nosuch") {
		t.Errorf("err = %v, want one naming nosuch", err)
	}
}

func TestSliceUnreadableMap(t *testing.T) {
	_, err := Slice(context.Background(), t.TempDir(), "alpha")
	if err == nil || !strings.Contains(err.Error(), "alpha") {
		t.Errorf("err = %v, want one naming the capability", err)
	}
}

// openState opens a scratch store in the test's temp dir with the pursuit
// "quiet", as internal/state/run's tests make it, on a fixed clock.
func openState(t *testing.T) *state.State {
	t.Helper()
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "repo", ".git", "physa")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	now := time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC)
	s, err := state.Open(st, state.Options{Now: func() time.Time { return now }, StoreDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close(ctx) })
	sig := signal.Signal{Claim: "People get fewer pings.", For: "pings fall", Against: "pings stay", Window: "2026-12-15", Resolver: "ana"}
	if _, err := work.AddIdea(ctx, s, work.IdeaIn{Text: "quiet", Slug: "quiet", Person: "ana"}); err != nil {
		t.Fatal(err)
	}
	if _, err := work.StartPursuit(ctx, s, work.PursueIn{Slug: "quiet", Signal: sig, Person: "ana"}); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestOfIsTheRecordedRevision(t *testing.T) {
	ctx := context.Background()
	s := openState(t)
	recorded := plan.Change{Name: "flag", Capability: "ideas", What: "Do flag.", Acceptance: []string{"it works", "failure case: it refuses", "it is documented"}}
	if _, err := stateplan.Set(ctx, s, stateplan.SetIn{Pursuit: "quiet", Person: "ana", Plan: plan.Plan{Changes: []plan.Change{recorded}}}); err != nil {
		t.Fatal(err)
	}
	r, err := staterun.Create(ctx, s, staterun.CreateIn{Pursuit: "quiet", Change: "flag", Level: 1})
	if err != nil {
		t.Fatal(err)
	}
	p := plan.Plan{Changes: []plan.Change{{Name: "flag", Capability: "ideas", What: "Do flag, reworded.", Acceptance: []string{"it works now"}, MustNot: []string{"break docs"}}}}
	if _, err := stateplan.Set(ctx, s, stateplan.SetIn{Pursuit: "quiet", Reason: "reworded", Person: "ana", Plan: p}); err != nil {
		t.Fatal(err)
	}
	got, err := Of(ctx, s, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Run != r || fmt.Sprintf("%+v", got.Change) != fmt.Sprintf("%+v", recorded) {
		t.Fatalf("Of = %+v, want run %+v and the recorded %+v", got, r, recorded)
	}
	if _, err := Of(ctx, s, 999); !errors.Is(err, staterun.ErrUnknownRun) {
		t.Fatalf("Of an unknown run = %v, want %v", err, staterun.ErrUnknownRun)
	}
	t.Logf("run %d at revision %d: %+v", r.ID, r.PlanRevision, got.Change)
}
