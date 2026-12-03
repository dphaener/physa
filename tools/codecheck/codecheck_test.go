package main

import (
	"bytes"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func rules(vs []Violation) []string {
	var out []string
	for _, v := range vs {
		out = append(out, v.Dir+" "+v.Rule)
	}
	return out
}

func mustCheck(t *testing.T, root string) []Violation {
	t.Helper()
	vs, err := check(root)
	if err != nil {
		t.Fatalf("check(%s): %v", root, err)
	}
	return vs
}

func TestGoodFixtureHasNoViolations(t *testing.T) {
	if vs := mustCheck(t, "testdata/good"); len(vs) != 0 {
		t.Fatalf("want none, got %v", rules(vs))
	}
}

func TestBadImport(t *testing.T) {
	vs := mustCheck(t, "testdata/badimport")
	if got := rules(vs); len(got) != 1 || got[0] != "internal/core no-plugin-imports" {
		t.Fatalf("got %v", got)
	}
	if m := vs[0].Message; !strings.Contains(m, "core.go") || !strings.Contains(m, "example.com/badimport/plugins/p") {
		t.Errorf("message should name file and import: %q", m)
	}
}

func TestBadImportFromTestFile(t *testing.T) {
	vs := mustCheck(t, "testdata/badimporttest")
	if got := rules(vs); len(got) != 1 || got[0] != "internal/core no-plugin-imports" {
		t.Fatalf("got %v", got)
	}
	if !strings.Contains(vs[0].Message, "core_test.go") {
		t.Errorf("message should name the test file: %q", vs[0].Message)
	}
}

func TestNoDoc(t *testing.T) {
	got := rules(mustCheck(t, "testdata/nodoc"))
	want := []string{"internal/nodoc package-doc", "internal/wrongdoc package-doc"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v want %v", got, want)
	}
}

func writeModule(t *testing.T, lines int, blank int) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "big")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/big\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	b.WriteString("// Package big is large.\npackage big\n") // 2 lines
	for i := 0; i < lines-2; i++ {
		fmt.Fprintf(&b, "var v%d = %d\n", i, i)
	}
	b.WriteString(strings.Repeat("\n", blank))
	if err := os.WriteFile(filepath.Join(dir, "big.go"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	// test files do not count toward the budget
	test := "package big\n" + strings.Repeat("var y = 1\n", 50)
	if err := os.WriteFile(filepath.Join(dir, "big_test.go"), []byte(test), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestOverBudget(t *testing.T) {
	got := rules(mustCheck(t, writeModule(t, sizeBudget+1, 0)))
	if len(got) != 1 || got[0] != "big size-budget" {
		t.Fatalf("got %v", got)
	}
}

func TestAtBudgetAndBlankLinesIgnored(t *testing.T) {
	if vs := mustCheck(t, writeModule(t, sizeBudget, 200)); len(vs) != 0 {
		t.Fatalf("got %v", rules(vs))
	}
}

func TestRunExitCodes(t *testing.T) {
	cases := []struct {
		root string
		code int
		out  string
		err  string
	}{
		{"testdata/good", 0, "codecheck: ok (3 packages)", ""},
		{"testdata/badimport", 1, "", "internal/core: no-plugin-imports: "},
		{t.TempDir(), 2, "", "codecheck:"},
	}
	for _, c := range cases {
		var o, e bytes.Buffer
		if code := run([]string{c.root}, &o, &e); code != c.code {
			t.Errorf("%s: code %d want %d", c.root, code, c.code)
		}
		if !strings.Contains(o.String(), c.out) || !strings.Contains(e.String(), c.err) {
			t.Errorf("%s: out=%q err=%q", c.root, o.String(), e.String())
		}
	}
	var o, e bytes.Buffer
	if code := run([]string{"a", "b"}, &o, &e); code != 2 {
		t.Errorf("two args: code %d want 2", code)
	}
}

func TestRealRepoPasses(t *testing.T) {
	if vs := mustCheck(t, "../.."); len(vs) != 0 {
		t.Fatalf("repo violates: %v", rules(vs))
	}
}

func TestGitOutsideAdapter(t *testing.T) {
	vs := mustCheck(t, "testdata/gitexec")
	if got := rules(vs); len(got) != 2 || got[0] != "internal/runner git-adapter-only" || got[1] != "internal/runner git-adapter-only" {
		t.Fatalf("got %v", got)
	}
	for _, v := range vs {
		if !strings.Contains(v.Message, "runner.go:") || strings.Contains(v.Message, "_test.go") {
			t.Errorf("message should name the non-test file: %q", v.Message)
		}
	}
}

func TestPackageBudget(t *testing.T) {
	root := writeModule(t, 50, 0)
	vs, _, err := scan(root, map[string]int{"big": 20})
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if got := rules(vs); len(got) != 1 || got[0] != "big size-budget" {
		t.Fatalf("got %v", got)
	}
	if m := vs[0].Message; !strings.Contains(m, "50 non-blank lines") || !strings.Contains(m, "budget is 20") {
		t.Errorf("message should name lines and budget: %q", m)
	}
	t.Logf("reported: %s: %s: %s", vs[0].Dir, vs[0].Rule, vs[0].Message)
	if vs, _, err := scan(root, map[string]int{"big": 50}); err != nil || len(vs) != 0 {
		t.Fatalf("at its package budget: err=%v got %v", err, rules(vs))
	}
	if vs, _, err := scan(root, map[string]int{"big": sizeBudget + 100}); err != nil || len(vs) != 0 {
		t.Fatalf("a package budget above the global one must not raise it: err=%v got %v", err, rules(vs))
	}
	if vs, _, err := scan(root, map[string]int{"big": 0}); err != nil || len(vs) != 1 {
		t.Fatalf("zero budget: err=%v got %v", err, rules(vs))
	}
	if vs, _, err := scan(root, map[string]int{"other": 1}); err != nil || len(vs) != 0 {
		t.Fatalf("an entry for another package must not apply: err=%v got %v", err, rules(vs))
	}
}

func TestEngineTablesWriterFlagged(t *testing.T) {
	vs := mustCheck(t, "testdata/tablewriter")
	if got := rules(vs); len(got) != 2 || got[0] != "internal/other engine-tables-writer" || got[1] != "internal/other engine-tables-writer" {
		t.Fatalf("got %v", got)
	}
	for i, want := range []string{"other.go:7: writes the engine's table ideas", "other.go:8: writes the engine's table events"} {
		if !strings.Contains(vs[i].Message, want) || !strings.Contains(vs[i].Message, "03 §5.1") {
			t.Errorf("violation %d: want %q in %q", i, want, vs[i].Message)
		}
		t.Logf("reported: %s: %s: %s", vs[i].Dir, vs[i].Rule, vs[i].Message)
	}
}

func TestEngineTablesWriterFlagsSpends(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "internal", "other")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		filepath.Join(root, "go.mod"): "module example.com/spends\n",
		filepath.Join(dir, "other.go"): "// Package other writes a table only internal/state may.\npackage other\n\n" +
			"// Add inserts.\nvar Add = \"INSERT INTO spends (pursuit_id) VALUES (?)\"\n",
	}
	for p, body := range files {
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	vs := mustCheck(t, root)
	if got := rules(vs); len(got) != 1 || got[0] != "internal/other engine-tables-writer" || !strings.Contains(vs[0].Message, "writes the engine's table spends") {
		t.Fatalf("got %v %v", got, vs)
	}
}

// moduleWith writes a module holding files, by path relative to its root,
// and returns the root.
func moduleWith(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	files["go.mod"] = "module example.com/tables\n"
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

// runTableWrites holds every shape of write to table, one per line from
// line 6 of the file it makes.
func runTableWrites(pkg, table string) string {
	return "// Package " + pkg + " writes a run table.\npackage " + pkg + "\n\n// Writes hold each shape.\nvar Writes = []string{\n" +
		"\t\"INSERT INTO " + table + " (id) VALUES (?)\",\n" +
		"\t\"REPLACE INTO " + table + " (id) VALUES (?)\",\n" +
		"\t\"UPDATE " + table + " SET id = ?\",\n" +
		"\t\"DELETE FROM " + table + " WHERE id = ?\",\n}\n"
}

var runTables = []string{"runs", "run_outcomes", "run_asks", "run_calls", "run_findings"}

func TestEngineTablesWriterFlagsRunTables(t *testing.T) {
	for _, table := range runTables {
		t.Run(table, func(t *testing.T) {
			vs := mustCheck(t, moduleWith(t, map[string]string{"internal/other/other.go": runTableWrites("other", table)}))
			if len(vs) != 4 {
				t.Fatalf("writes to %s: got %d violations %v, want 4", table, len(vs), vs)
			}
			for i, v := range vs {
				want := fmt.Sprintf("other.go:%d: writes the engine's table %s; only internal/state writes it (03 §5.1)", 6+i, table)
				if v.Dir != "internal/other" || v.Rule != ruleTables || v.Message != want {
					t.Errorf("writes to %s: violation %d is %+v, want %q in internal/other", table, i, v, want)
				}
			}
		})
	}
}

func TestEngineTablesWriterAllowsRunTables(t *testing.T) {
	for _, table := range runTables {
		t.Run(table, func(t *testing.T) {
			vs := mustCheck(t, moduleWith(t, map[string]string{
				"internal/state/run/run.go": runTableWrites("run", table),
				"internal/other/other.go": "// Package other reads the run tables and writes look-alikes.\npackage other\n\n" +
					"// UPDATE " + table + " SET id = 1 in a comment is not a write.\n\n" +
					"// Queries hold a read, prose and writes to look-alike tables.\nvar Queries = []string{\n" +
					"\t\"SELECT id FROM " + table + " WHERE id = ?\",\n" +
					"\t\"update " + table + " for the pursuit\",\n" +
					"\t\"delete from " + table + " what has expired\",\n" +
					"\t\"INSERT INTO gather_" + table + " (id) VALUES (?)\",\n" +
					"\t\"INSERT INTO " + table + "_old (id) VALUES (?)\",\n}\n",
				"internal/other/other_test.go": "package other\n\nvar testWrite = \"INSERT INTO " + table + " (id) VALUES (?)\"\n",
			}))
			if len(vs) != 0 {
				t.Errorf("allowed uses of %s: got %v, want none", table, vs)
			}
		})
	}
}

func TestEngineTablesWriterFlagsEvidence(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "internal", "other")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		filepath.Join(root, "go.mod"): "module example.com/evidence\n",
		filepath.Join(dir, "other.go"): "// Package other writes a table only internal/state may.\npackage other\n\n" +
			"// Add inserts.\nvar Add = \"INSERT INTO evidence (kind) VALUES (?)\"\n\n" +
			"// Poll updates.\nvar Poll = \"UPDATE evidence_polls SET vcs_commit = ?\"\n",
	}
	for p, body := range files {
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	vs := mustCheck(t, root)
	if got := rules(vs); len(got) != 2 || !strings.Contains(vs[0].Message, "writes the engine's table evidence") || !strings.Contains(vs[1].Message, "writes the engine's table evidence_polls") {
		t.Fatalf("got %v %v", got, vs)
	}
}

func TestEngineTablesWriterAllowed(t *testing.T) {
	if vs := mustCheck(t, "testdata/tablewriterok"); len(vs) != 0 {
		t.Fatalf("got %v", vs)
	}
}

func TestStateBudget(t *testing.T) {
	if got := packageBudgets["internal/state"]; got != 700 {
		t.Errorf("internal/state budget = %d, want 700", got)
	}
	if got := packageBudgets["internal/repos"]; got != 350 {
		t.Errorf("internal/repos budget = %d, want 350", got)
	}
}

func TestClientBudgets(t *testing.T) {
	if got := packageBudgets["client"]; got != 500 {
		t.Errorf("client budget = %d, want 500", got)
	}
	if got := packageBudgets["client/run"]; got != 300 {
		t.Errorf("client/run budget = %d, want 300", got)
	}
}

// TestClientRunIsPublic checks that scan holds client/run to the public
// rule and to its own budget.
func TestClientRunIsPublic(t *testing.T) {
	root := moduleWith(t, map[string]string{
		"internal/inner/inner.go": "// Package inner is internal.\npackage inner\n\n// T is internal.\ntype T struct{}\n",
		"client/run/run.go":       "// Package run is public.\npackage run\n\nimport \"example.com/tables/internal/inner\"\n\n// Out shows inner.T.\ntype Out struct{ T inner.T }\n",
	})
	vs, _, err := scan(root, map[string]int{"client/run": 3})
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if got, want := strings.Join(rules(vs), ","), "client/run public-surface,client/run size-budget"; got != want {
		t.Fatalf("got %v want %v", got, want)
	}
	for _, v := range vs {
		t.Logf("reported: %s: %s: %s", v.Dir, v.Rule, v.Message)
	}
}

func TestMapBelowEngine(t *testing.T) {
	vs := mustCheck(t, "testdata/mapengine")
	got := rules(vs)
	want := []string{"internal/mapfile map-below-engine", "internal/vcs map-below-engine"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v want %v", got, want)
	}
	for i, file := range []string{"mapfile.go imports example.com/mapengine/internal/engine", "vcs_test.go imports example.com/mapengine/internal/state/work"} {
		if !strings.Contains(vs[i].Message, file) {
			t.Errorf("violation %d: want %q in %q", i, file, vs[i].Message)
		}
	}
	t.Logf("reported: %s: %s: %s", vs[0].Dir, vs[0].Rule, vs[0].Message)
}

func TestFreshContextOnMapSide(t *testing.T) {
	vs := mustCheck(t, "testdata/freshctx")
	var got []string
	for _, v := range vs {
		got = append(got, v.Dir+" "+v.Rule+" "+v.Message)
	}
	want := []string{
		"internal/runner context-from-command runner.go:10 makes a fresh context; take the command's ctx instead",
		"internal/runner context-from-command runner.go:13 makes a fresh context; take the command's ctx instead",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestTestSwapReportsSwappedPackageVariables(t *testing.T) {
	vs := mustCheck(t, "testdata/testswap")
	var got []string
	for _, v := range vs {
		got = append(got, v.Dir+" "+v.Rule+" "+v.Message)
	}
	want := []string{
		"internal/config tests-inject-fakes config_test.go:10 assigns package variable Table; pass the fake in instead",
		"internal/config tests-inject-fakes config_test.go:15 assigns package variable hook; pass the fake in instead",
		"internal/config tests-inject-fakes config_test.go:6 assigns package variable Mode; pass the fake in instead",
		"internal/other tests-inject-fakes other_test.go:10 assigns package variable cfg.Mode; pass the fake in instead",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestRemovedPackages(t *testing.T) {
	vs := mustCheck(t, "testdata/removedpackages")
	got := rules(vs)
	want := []string{"internal/importer removed-packages"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v want %v", got, want)
	}
	for _, s := range []string{"importer.go imports example.com/removedpackages/internal/mapping", "removed by code-first init (design 15 §10.1)"} {
		if !strings.Contains(vs[0].Message, s) {
			t.Errorf("want %q in %q", s, vs[0].Message)
		}
	}
	t.Logf("reported: %s: %s: %s", vs[0].Dir, vs[0].Rule, vs[0].Message)
}

func TestRemovedPackageReturning(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"go.mod":                              "module example.com/back\n",
		"internal/coverage/coverage.go":       "// Package coverage is back.\npackage coverage\n",
		"internal/mapping/mapping.go":         "// Package mapping is back.\npackage mapping\n",
		"internal/mapping/shareview/share.go": "// Package shareview is back.\npackage shareview\n",
		"internal/user/user_test.go":          "package user\n\nimport _ \"example.com/back/internal/mapping\"\n",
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
	got := rules(mustCheck(t, root))
	want := []string{
		"internal/coverage removed-packages",
		"internal/mapping removed-packages",
		"internal/mapping/shareview removed-packages",
		"internal/user removed-packages",
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestProcessReadsReportedInInternal(t *testing.T) {
	vs := mustCheck(t, "testdata/procread")
	var got []string
	for _, v := range vs {
		got = append(got, v.Dir+" "+v.Rule+" "+v.Message)
	}
	const tail = "; take it from the command's process state instead"
	want := []string{
		"internal/reader process-from-command reader.go:16 calls os.Getwd" + tail,
		"internal/reader process-from-command reader.go:17 calls os.Environ" + tail,
		"internal/reader process-from-command reader.go:17 calls os.Getenv" + tail,
		"internal/reader process-from-command reader.go:22 calls os.LookupEnv" + tail,
		"internal/reader process-from-command reader.go:27 calls os.UserHomeDir" + tail,
		"internal/reader process-from-command reader.go:28 calls os.UserConfigDir" + tail,
		"internal/reader process-from-command reader.go:29 calls os.UserCacheDir" + tail,
		"internal/reader process-from-command reader.go:30 calls os.ExpandEnv" + tail,
		"internal/reader process-from-command reader.go:46 calls os.Getenv" + tail,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestProcessAllowlistSkipsOnlyTheListedCall(t *testing.T) {
	src := "package p\n\nimport \"os\"\n\nfunc a() string { return os.Getenv(\"A\") }\n\nfunc b() string { return os.Getenv(\"B\") + os.Getenv(\"C\") }\n\nfunc c() (string, error) { return os.Getwd() }\n"
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "p.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	allow := map[string]string{"internal/p/p.go os.Getenv": "test: an allowed read"}
	vs := procViolations("internal/p", "p.go", f, fset, allow)
	if len(vs) != 1 || !strings.Contains(vs[0].Message, "p.go:9 calls os.Getwd") {
		t.Fatalf("want only the Getwd call reported, got %v", vs)
	}
	if got := procViolations("internal/p", "p.go", f, fset, nil); len(got) != 4 {
		t.Fatalf("with no allowlist want 4 reports, got %v", got)
	}
}

func TestProcessAllowlistReasonsAreLasting(t *testing.T) {
	for k, reason := range procAllowlist {
		if strings.TrimSpace(reason) == "" || strings.HasPrefix(reason, "temporary:") {
			t.Errorf("%s: reason %q must say why the read stays, and not be temporary", k, reason)
		}
	}
}

func TestRepoFixtureReportsNarrowConsumers(t *testing.T) {
	vs := mustCheck(t, "testdata/repouse")
	want := []string{
		"internal/aliased consumer-interfaces",
		"internal/embed consumer-interfaces",
		"internal/forward consumer-interfaces",
		"internal/keyed consumer-interfaces",
		"internal/oneparam consumer-interfaces",
		"internal/passsmall consumer-interfaces",
		"internal/reused consumer-interfaces",
		"internal/twofield consumer-interfaces",
		"internal/untold consumer-interfaces",
	}
	if got := rules(vs); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	const tail = "; declare an interface of those methods in this package and take that instead"
	msgs := map[string]string{
		"internal/aliased":   "aliased.go:7 takes vcs.Repo and uses 1 of its 6 methods (HasChange)" + tail,
		"internal/embed":     "embed.go:8 takes vcs.Repo and uses 0 of its 6 methods" + tail + "; the rule cannot tell what embed.go:8 does with it, and counts nothing there",
		"internal/forward":   "forward.go:12 takes vcs.Repo and uses 2 of its 6 methods (HasChange, Partial)" + tail,
		"internal/keyed":     "keyed.go:10 takes vcs.Repo and uses 2 of its 6 methods (HasChange, Partial)" + tail,
		"internal/oneparam":  "oneparam.go:7 takes vcs.Repo and uses 1 of its 6 methods (Partial)" + tail,
		"internal/passsmall": "passsmall.go:10 takes vcs.Repo and uses 2 of its 6 methods (HasChange, Partial)" + tail,
		"internal/reused":    "reused.go:13 takes vcs.Repo and uses 3 of its 6 methods (Changes, Files, Latest)" + tail,
		"internal/twofield":  "twofield.go:8 takes vcs.Repo and uses 2 of its 6 methods (HasChange, Partial)" + tail,
		"internal/untold":    "untold.go:10 takes vcs.Repo and uses 0 of its 6 methods" + tail + "; the rule cannot tell what untold.go:11 does with it, and counts nothing there",
	}
	for _, v := range vs {
		if v.Message != msgs[v.Dir] {
			t.Errorf("%s:\n got %q\nwant %q", v.Dir, v.Message, msgs[v.Dir])
		}
	}
}

func TestPublicFixtureReportsInternalField(t *testing.T) {
	found := false
	for _, v := range mustCheck(t, "testdata/publicapi") {
		if v.Dir != "client" || v.Rule != "public-surface" {
			continue
		}
		t.Logf("%s: %s: %s", v.Dir, v.Rule, v.Message)
		if strings.Contains(v.Message, "PlanOut.Changes") && strings.Contains(v.Message, "inner.T") {
			found = true
		}
	}
	if !found {
		t.Fatal("the exported field of an internal type is not reported")
	}
}

func TestRepoOneMethodConsumerNamesFileLineAndMethod(t *testing.T) {
	for _, v := range mustCheck(t, "testdata/repouse") {
		if v.Dir != "internal/oneparam" {
			continue
		}
		for _, s := range []string{"oneparam.go:7", "1 of its 6 methods", "(Partial)", "declare an interface"} {
			if !strings.Contains(v.Message, s) {
				t.Errorf("want %q in %q", s, v.Message)
			}
		}
		t.Logf("reported: %s: %s: %s", v.Dir, v.Rule, v.Message)
		return
	}
	t.Fatal("the package that takes vcs.Repo for one method is not reported")
}

func TestRepoAllowlistReasonsAreLasting(t *testing.T) {
	for dir, reason := range repoAllowlist {
		if strings.TrimSpace(reason) == "" || strings.HasPrefix(reason, "temporary:") {
			t.Errorf("%s: reason %q must say why the package keeps vcs.Repo, and not be temporary", dir, reason)
		}
	}
}
