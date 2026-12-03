package publicapi

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const fixture = "../testdata/publicapi"

const (
	module   = "example.com/publicapi"
	innerPkg = module + "/internal/inner"
	oddPkg   = module + "/internal/oddname"
)

// goFiles lists the Go files of the package in dir under root, as
// codecheck's scan hands them to Check.
func goFiles(t *testing.T, root, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(dir)))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".go") {
			out = append(out, e.Name())
		}
	}
	return out
}

// shows is the message for an identifier that refers to an internal type.
func shows(at, ident, typ, pkg, via string) string {
	if via != "" {
		via = ", through " + via
	}
	return fmt.Sprintf("%s: %s refers to %s from %s, an internal package%s; give the package its own type and convert at its edge", at, ident, typ, pkg, via)
}

// untyped is the message for an exported variable or constant with no
// declared type whose value names an internal package.
func untyped(at, ident, name string) string {
	return fmt.Sprintf("%s: %s has no declared type and its value names %s from %s, an internal package; declare its type, one of the package's own", at, ident, name, innerPkg)
}

func fixtureFindings() []string {
	in := func(at, ident, typ string) string { return shows(at, ident, typ, innerPkg, "") }
	return []string{
		in("client.go:12", "PlanOut.Changes", "inner.T"),
		in("client.go:18", "PlanOut.First", "inner.T"),
		in("client.go:22", "Deep.Ptr", "inner.T"),
		in("client.go:23", "Deep.Arr", "inner.T"),
		in("client.go:24", "Deep.Map", "inner.T"),
		in("client.go:25", "Deep.Keyed", "inner.Kind"),
		in("client.go:26", "Deep.Ch", "inner.T"),
		in("client.go:27", "Deep.Fn", "inner.T"),
		in("client.go:28", "Deep.Boxed", "inner.Box"),
		in("client.go:29", "Deep.Wrapped", "inner.T"),
		in("client.go:30", "Deep.Nested", "inner.T"),
		in("client.go:40", "Constrained[V]", "inner.C"),
		in("client.go:43", "Pick[V]", "inner.C"),
		in("client.go:46", "Embeds.T", "inner.T"),
		in("client.go:49", "Defined", "inner.T"),
		in("client.go:52", "Alias", "inner.T"),
		in("client.go:55", "List", "inner.T"),
		in("client.go:59", "Source.Next", "inner.T"),
		in("client.go:60", "Source.Put", "inner.T"),
		in("client.go:65", "Wider.Iface", "inner.Iface"),
		in("client.go:68", "Make", "inner.Kind"),
		in("client.go:71", "Load", "inner.T"),
		in("client.go:74", "Default", "inner.T"),
		in("client.go:77", "Start", "inner.Kind"),
		in("client.go:81", "Low", "inner.Kind"),
		in("client.go:82", "High", "inner.Kind"),
		untyped("client.go:86", "Made", "inner.New"),
		untyped("client.go:89", "Copied", "inner.Value"),
		shows("client.go:92", "Wrapper.Hidden", "inner.Kind", innerPkg, "hidden.Get"),
		shows("client.go:92", "Wrapper.Hidden", "inner.T", innerPkg, "hidden.X"),
		shows("client.go:106", "Promotes.hidden", "inner.Kind", innerPkg, "hidden.Get"),
		shows("client.go:106", "Promotes.hidden", "inner.T", innerPkg, "hidden.X"),
		shows("client.go:109", "Open", "inner.Kind", innerPkg, "hidden.Get"),
		shows("client.go:109", "Open", "inner.T", innerPkg, "hidden.X"),
		shows("client.go:115", "All", "inner.T", innerPkg, "hiddenList"),
		shows("client.go:124", "Tree.Root", "inner.T", innerPkg, "node.Val"),
		shows("client.go:127", "Odd.Thing", "odd.Thing", oddPkg, ""),
		"dot.go:4: dot-imports " + innerPkg + ", an internal package, so its types read as the package's own; import it by name, give the package its own types and convert at its edge",
		shows("dot.go:9", "Renamed.V", "in.T", innerPkg, ""),
	}
}

func messages(t *testing.T, fs []Finding, dir string) []string {
	t.Helper()
	var out []string
	for _, f := range fs {
		if f.Dir != dir {
			t.Errorf("finding in %q, want %q: %s", f.Dir, dir, f.Message)
		}
		out = append(out, f.Message)
	}
	return out
}

func TestFixtureFindings(t *testing.T) {
	got, err := Check(fixture, module, "client", goFiles(t, fixture, "client"))
	if err != nil {
		t.Fatal(err)
	}
	msgs, want := messages(t, got, "client"), fixtureFindings()
	if !slices.Equal(msgs, want) {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(msgs, "\n"), strings.Join(want, "\n"))
	}
}

func TestReportsExportedFieldOfInternalType(t *testing.T) {
	got, err := Check(fixture, module, "client", goFiles(t, fixture, "client"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range got {
		if strings.Contains(f.Message, " PlanOut.Changes ") {
			t.Log(f.Dir + ": " + f.Message)
			for _, part := range []string{"client.go:12: ", "PlanOut.Changes", "inner.T", innerPkg} {
				if !strings.Contains(f.Message, part) {
					t.Errorf("finding %q does not name %q", f.Message, part)
				}
			}
			return
		}
	}
	t.Fatalf("no finding for PlanOut.Changes; got %d findings:\n%s", len(got), strings.Join(messages(t, got, "client"), "\n"))
}

// write makes a module under a temp dir from files, each a path and its
// source.
func write(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	if files["go.mod"] == "" {
		files["go.mod"] = "module " + module + "\n\ngo 1.26\n"
	}
	for name, body := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(fixture, filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestNotReported runs the rule on the fixture's files of cases it must not
// report, copied into a module of their own: an import used only inside
// bodies, unexported functions, fields and variables, an unreached
// unexported type, untyped values naming no internal package, and a test
// file.
func TestNotReported(t *testing.T) {
	quiet := []string{"quiet.go", "wire.go", "client_test.go"}
	files := map[string]string{"internal/inner/inner.go": read(t, "internal/inner/inner.go")}
	for _, name := range quiet {
		files["client/"+name] = read(t, "client/"+name)
	}
	root := write(t, files)
	got, err := Check(root, module, "client", quiet)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) > 0 {
		t.Fatalf("got %d findings, want none:\n%s", len(got), strings.Join(messages(t, got, "client"), "\n"))
	}
}

func TestBodyOnlyImportNotReported(t *testing.T) {
	got, err := Check(fixture, module, "client", goFiles(t, fixture, "client"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range got {
		if strings.HasPrefix(f.Message, "wire.go:") || strings.HasPrefix(f.Message, "quiet.go:") || strings.HasPrefix(f.Message, "client_test.go:") {
			t.Errorf("got %q, want no finding in wire.go, quiet.go or client_test.go", f.Message)
		}
	}
}

func TestOutsideInternalNotReported(t *testing.T) {
	root := write(t, map[string]string{
		"pub/pub.go":       "// Package pub is public.\npackage pub\n\ntype T struct{}\n",
		"client/client.go": "// Package client is public.\npackage client\n\nimport (\n\t\"time\"\n\n\t\"" + module + "/pub\"\n)\n\ntype Out struct {\n\tAt  time.Time\n\tPub pub.T\n}\n",
	})
	got, err := Check(root, module, "client", []string{"client.go"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) > 0 {
		t.Fatalf("got %d findings, want none:\n%s", len(got), strings.Join(messages(t, got, "client"), "\n"))
	}
}

func TestFileThatDoesNotParseIsAnError(t *testing.T) {
	root := write(t, map[string]string{
		"client/good.go":   "// Package client is public.\npackage client\n",
		"client/broken.go": "package client\n\ntype Out struct {\n",
	})
	got, err := Check(root, module, "client", []string{"good.go", "broken.go"})
	if err == nil {
		t.Fatalf("got no error and %d findings, want an error naming broken.go", len(got))
	}
	t.Log(err)
	if !strings.Contains(err.Error(), "broken.go") {
		t.Fatalf("got error %q, want one naming broken.go", err)
	}
}

// TestCheckPublicCoversClientAndBelow gives CheckPublic five packages that
// each show inner.T: client and client/run are public and reported, in that
// order; pub, clientele (a name that only starts with client) and the
// internal package itself are not.
func TestCheckPublicCoversClientAndBelow(t *testing.T) {
	shows := func(pkg string) string {
		return "// Package " + pkg + " shows inner.T.\npackage " + pkg + "\n\nimport \"" + innerPkg + "\"\n\n// Out shows it.\ntype Out struct{ T inner.T }\n"
	}
	root := write(t, map[string]string{
		"internal/inner/inner.go": read(t, "internal/inner/inner.go"),
		"client/c.go":             shows("client"),
		"client/run/r.go":         shows("run"),
		"pub/p.go":                shows("pub"),
		"clientele/x.go":          shows("clientele"),
	})
	files := map[string][]string{"internal/inner": {"inner.go"}, "client": {"c.go"}, "client/run": {"r.go"}, "pub": {"p.go"}, "clientele": {"x.go"}}
	got, err := CheckPublic(root, module, files)
	if err != nil {
		t.Fatal(err)
	}
	var dirs []string
	for _, f := range got {
		t.Logf("%s: %s", f.Dir, f.Message)
		dirs = append(dirs, f.Dir)
	}
	if want := []string{"client", "client/run"}; !slices.Equal(dirs, want) {
		t.Fatalf("findings in %v, want one each in %v", dirs, want)
	}
}
