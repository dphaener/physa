package repouse

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// module lists the Go files of each package under root, as codecheck's scan
// hands them to Check.
func module(t *testing.T, root string) map[string][]string {
	t.Helper()
	files := map[string][]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") {
			return err
		}
		rel, err := filepath.Rel(root, filepath.Dir(p))
		files[filepath.ToSlash(rel)] = append(files[filepath.ToSlash(rel)], d.Name())
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func dirs(fs []Finding) string {
	var out []string
	for _, f := range fs {
		out = append(out, f.Dir)
	}
	return strings.Join(out, " ")
}

const fixture = "../testdata/repouse"

const reported = "internal/aliased internal/embed internal/forward internal/keyed internal/oneparam internal/passsmall internal/reused internal/twofield internal/untold"

func TestRepoFixtureFindings(t *testing.T) {
	got, err := Check(fixture, "example.com/repouse", module(t, fixture), nil)
	if err != nil {
		t.Fatal(err)
	}
	if dirs(got) != reported {
		t.Fatalf("got  %s\nwant %s", dirs(got), reported)
	}
}

func TestAllowlistSkipsOnlyTheNamedPackage(t *testing.T) {
	allow := map[string]string{"internal/oneparam": "test: a package that may stay"}
	got, err := Check(fixture, "example.com/repouse", module(t, fixture), allow)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(reported, "internal/oneparam ", "", 1)
	if dirs(got) != want {
		t.Fatalf("got  %s\nwant %s", dirs(got), want)
	}
}

// write makes a module example.com/m under a temp dir from files, each a
// path and its source, with the port at internal/vcs.
func write(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	files["internal/vcs/vcs.go"] = "// Package vcs is the port.\npackage vcs\n\ntype Repo interface {\n\tA()\n\tB()\n\tC()\n\tD()\n\tE()\n}\n\nfunc Whole(r Repo) { r.A() }\n"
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

func TestRepoCountsByHowTheValueIsUsed(t *testing.T) {
	const head = "package p\n\nimport \"example.com/m/internal/vcs\"\n\n"
	cases := []struct {
		name, src, want string // want is the start of the message, "" for no finding
	}{
		{"a result is not a take", "func open() vcs.Repo { return nil }\nfunc use() { open().A() }\n", ""},
		{"a literal's result is not a take", "var open = func() (vcs.Repo, error) { return nil, nil }\n", ""},
		{"a test file is not read", "", ""},
		{"four methods", "func f(r vcs.Repo) { r.A(); r.B(); r.C(); r.D() }\n", ""},
		{"three methods", "func f(r vcs.Repo) { r.A(); r.B(); r.C() }\n", "p.go:5 takes vcs.Repo and uses 3 of its 5 methods (A, B, C);"},
		{"a closure", "func f(r vcs.Repo) { go func() { r.A(); r.B() }(); r.C(); r.D() }\n", ""},
		{"the port's own package takes it whole", "func f(r vcs.Repo) { vcs.Whole(r) }\n", ""},
		{"an opener parameter", "func f(open func() (vcs.Repo, error)) { r, _ := open(); r.A() }\n", "p.go:5 takes vcs.Repo and uses 1 of its 5 methods (A);"},
		{"an opener field", "type s struct{ open func() (vcs.Repo, error) }\nfunc (x s) f() { r, err := x.open(); _ = err; r.A(); r.B() }\n", "p.go:5 takes vcs.Repo and uses 2 of its 5 methods (A, B);"},
		{"the package's own opener", "func open() (vcs.Repo, error) { return nil, nil }\nfunc f(r vcs.Repo) { r.A() }\nfunc g() { r, _ := open(); r.B(); r.C(); r.D() }\n", ""},
		{"a variable", "func f() { var r vcs.Repo; r.A() }\n", "p.go:5 takes vcs.Repo and uses 1 of its 5 methods (A);"},
		{"a name bound from a bound name", "func f(r vcs.Repo) { q := r; q.A(); q.B(); q.C(); q.D() }\n", ""},
		{"a type assertion counts nothing", "func f(r vcs.Repo) { _, _ = r.(interface{ Z() }) }\n", "p.go:5 takes vcs.Repo and uses 0 of its 5 methods; declare an interface of those methods in this package and take that instead"},
		{"the package's own interface", "type two interface { A(); B(); Z() }\nfunc g(t two) {}\nfunc f(r vcs.Repo) { g(r) }\n", "p.go:7 takes vcs.Repo and uses 2 of its 5 methods (A, B);"},
		{"a conversion", "type two interface { A(); B() }\nfunc f(r vcs.Repo) two { return two(r) }\n", "p.go:6 takes vcs.Repo and uses 2 of its 5 methods (A, B);"},
		{"returned as another interface", "type one interface { E() }\nfunc f(r vcs.Repo) one { return r }\n", "p.go:6 takes vcs.Repo and uses 1 of its 5 methods (E);"},
		{"an interface that embeds the port", "type more interface { vcs.Repo; Z() }\nfunc g(m more) {}\nfunc f(r vcs.Repo) { g(r) }\n", ""},
		{"a variadic parameter", "type one interface { A() }\nfunc g(n int, rs ...one) {}\nfunc f(r vcs.Repo) { g(1, r, r) }\n", "p.go:7 takes vcs.Repo and uses 1 of its 5 methods (A);"},
		{"a function it cannot find", "func f(r vcs.Repo) { println(r) }\n", "p.go:5 takes vcs.Repo and uses 0 of its 5 methods; declare an interface of those methods in this package and take that instead; the rule cannot tell what p.go:5 does"},
		{"an unkeyed literal", "type h struct{ r vcs.Repo }\nfunc f(r vcs.Repo) h { return h{r} }\n", "p.go:5 takes vcs.Repo and uses 0 of its 5 methods; declare an interface of those methods in this package and take that instead; the rule cannot tell what p.go:6 does"},
		{"its own field set and read", "type h struct{ r vcs.Repo }\nfunc f(r vcs.Repo) { x := h{r: r}; x.r = r; x.r.A() }\n", "p.go:5 takes vcs.Repo and uses 1 of its 5 methods (A); declare an interface of those methods in this package and take that instead"},
	}
	for _, c := range cases {
		files := map[string]string{"internal/p/p.go": head + c.src}
		if c.src == "" {
			files = map[string]string{"internal/p/p.go": "package p\n", "internal/p/p_test.go": head + "func f(r vcs.Repo) { r.A() }\n"}
		}
		root := write(t, files)
		got, err := Check(root, "example.com/m", module(t, root), nil)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		switch {
		case c.want == "" && len(got) != 0:
			t.Errorf("%s: want no finding, got %q", c.name, got[0].Message)
		case c.want != "" && (len(got) != 1 || got[0].Dir != "internal/p" || !strings.HasPrefix(got[0].Message, c.want)):
			t.Errorf("%s:\n got %v\nwant %q", c.name, got, c.want)
		case c.want != "" && !strings.Contains(c.want, "cannot tell") && strings.Contains(got[0].Message, "cannot tell") && strings.HasSuffix(c.want, "instead"):
			t.Errorf("%s: a use the rule follows is reported as one it cannot tell: %q", c.name, got[0].Message)
		}
	}
}

func TestRepoHandedToAnotherPackage(t *testing.T) {
	root := write(t, map[string]string{
		"internal/small/small.go": "package small\n\ntype Repo interface {\n\tA()\n\tB()\n}\n\ntype Options struct{ Open func() (Repo, error) }\n",
		"internal/whole/whole.go": "package whole\n\nimport port \"example.com/m/internal/vcs\"\n\ntype Options struct{ Open func() (port.Repo, error) }\n\nfunc Use(r port.Repo) { r.A(); r.B(); r.C(); r.D() }\n",
		"internal/a/a.go":         "package a\n\nimport (\n\t\"example.com/m/internal/vcs\"\n\t\"example.com/m/internal/whole\"\n)\n\ntype S struct{ Open func() (vcs.Repo, error) }\n\nfunc (s S) f() whole.Options { return whole.Options{Open: s.Open} }\n",
		"internal/b/b.go":         "package b\n\nimport (\n\t\"example.com/m/internal/small\"\n\t\"example.com/m/internal/vcs\"\n)\n\nfunc f(r vcs.Repo) small.Options {\n\treturn small.Options{Open: func() (small.Repo, error) { return r, nil }}\n}\n",
		"internal/c/c.go":         "package c\n\nimport (\n\t\"example.com/m/internal/vcs\"\n\t\"example.com/m/internal/whole\"\n)\n\nfunc f(r vcs.Repo) whole.Options {\n\treturn whole.Options{Open: func() (vcs.Repo, error) { return r, nil }}\n}\n",
	})
	got, err := Check(root, "example.com/m", module(t, root), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Dir != "internal/b" || !strings.HasPrefix(got[0].Message, "b.go:8 takes vcs.Repo and uses 2 of its 5 methods (A, B);") {
		t.Fatalf("want only internal/b, for A and B, got %v", got)
	}
}

func TestRepoNoPortNoFindings(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "p.go"), []byte("package p\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := Check(root, "example.com/none", module(t, root), nil)
	if err != nil || len(got) != 0 {
		t.Fatalf("err=%v got %v", err, got)
	}
}
