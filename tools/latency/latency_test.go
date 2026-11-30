package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runOn(t *testing.T, input string) (code int, out, errOut string) {
	t.Helper()
	var o, e bytes.Buffer
	code = run(nil, strings.NewReader(input), &o, &e)
	return code, o.String(), e.String()
}

func runFile(t *testing.T, name string) (code int, out, errOut string) {
	t.Helper()
	var o, e bytes.Buffer
	code = run([]string{filepath.Join("testdata", name)}, nil, &o, &e)
	return code, o.String(), e.String()
}

// lines makes result lines for one benchmark name, one per sample in ms.
func lines(name string, ms ...float64) string {
	var b strings.Builder
	for _, m := range ms {
		fmt.Fprintf(&b, "%s\t10\t%.0f ns/op\n", name, m*1e6)
	}
	return b.String()
}

// allCases gives every budgeted case seven samples at ms, except the one
// replaced by override.
func allCases(ms float64, override string) string {
	var b strings.Builder
	for _, bu := range budgets {
		if bu.name == override {
			continue
		}
		b.WriteString(lines(bu.name+"-4", ms, ms, ms, ms, ms, ms, ms))
	}
	return b.String()
}

func TestUnderPasses(t *testing.T) {
	code, out, errOut := runFile(t, "under.txt")
	if code != 0 {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if n := strings.Count(out, "budget 50ms"); n != 5 {
		t.Errorf("%d budget lines, want 5: %q", n, out)
	}
	if !strings.Contains(out, "latency: ok (5 cases)") {
		t.Errorf("no ok line: %q", out)
	}
}

func TestOverFails(t *testing.T) {
	code, out, _ := runFile(t, "over.txt")
	if code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if !strings.Contains(out, "BenchmarkSlice/all: median 61ms of 7 runs, over its budget of 50ms") {
		t.Errorf("over case not named: %q", out)
	}
	if n := strings.Count(out, "budget 50ms"); n != 4 {
		t.Errorf("%d holding lines, want 4: %q", n, out)
	}
}

func TestMissingFails(t *testing.T) {
	code, out, errOut := runFile(t, "missing.txt")
	if code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if !strings.Contains(out, "BenchmarkSlice/ten_entries: no result, budget 50ms") {
		t.Errorf("missing case not reported: %q", out)
	}
	if !strings.Contains(errOut, "latency: 1 of 5 cases failed") {
		t.Errorf("stderr %q", errOut)
	}
}

func TestExactlyBudgetFails(t *testing.T) {
	input := allCases(10, "BenchmarkIndex") + lines("BenchmarkIndex-4", 50, 50, 50)
	code, out, _ := runOn(t, input)
	if code != 1 || !strings.Contains(out, "BenchmarkIndex: median 50ms of 3 runs, over its budget of 50ms") {
		t.Errorf("exit %d, out %q", code, out)
	}
}

func TestEvenCountTakesUpperMiddle(t *testing.T) {
	input := allCases(10, "BenchmarkIndex") + lines("BenchmarkIndex-4", 1, 2, 51, 52)
	code, out, _ := runOn(t, input)
	if code != 1 || !strings.Contains(out, "BenchmarkIndex: median 51ms of 4 runs, over") {
		t.Errorf("exit %d, out %q", code, out)
	}
}

func TestNameWithoutProcessorSuffix(t *testing.T) {
	input := allCases(10, "BenchmarkIndex") + lines("BenchmarkIndex", 9, 9, 9)
	code, out, errOut := runOn(t, input)
	if code != 0 {
		t.Fatalf("exit %d, out %q, err %q", code, out, errOut)
	}
}

func TestUnbudgetedNameFails(t *testing.T) {
	input := allCases(10, "") + lines("BenchmarkOther-4", 1, 1, 1)
	code, out, errOut := runOn(t, input)
	if code != 1 || !strings.Contains(out, "BenchmarkOther: no budget in tools/latency") {
		t.Errorf("exit %d, out %q", code, out)
	}
	if !strings.Contains(errOut, "latency: 1 of 6 cases failed") {
		t.Errorf("stderr %q", errOut)
	}
}

func TestUnreadableFileIsUsageError(t *testing.T) {
	var o, e bytes.Buffer
	if code := run([]string{filepath.Join(t.TempDir(), "nope")}, nil, &o, &e); code != 2 {
		t.Errorf("exit %d, want 2", code)
	}
	if !strings.Contains(e.String(), "cannot read") {
		t.Errorf("stderr %q", e.String())
	}
}

func TestTooManyArguments(t *testing.T) {
	var o, e bytes.Buffer
	if code := run([]string{"a", "b"}, nil, &o, &e); code != 2 {
		t.Errorf("exit %d, want 2", code)
	}
}

func TestReadsStdinAndIgnoresOtherLines(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "under.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if code, out, _ := runOn(t, string(data)); code != 0 {
		t.Errorf("exit %d, out %q", code, out)
	}
}
