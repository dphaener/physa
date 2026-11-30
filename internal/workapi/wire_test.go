//go:build linux || darwin

package workapi

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/dphaener/physa/internal/api"
	"github.com/dphaener/physa/internal/plan"
	stateplan "github.com/dphaener/physa/internal/state/plan"
)

// golden reads a golden file from testdata, ignoring a trailing newline.
func golden(t *testing.T, name string) []byte {
	t.Helper()
	want, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatalf("golden %s: %v", name, err)
	}
	return bytes.TrimSpace(want)
}

func TestPlanOutJSONUnchanged(t *testing.T) {
	d := stateplan.Detail{
		Pursuit: "try-a-quiet-mode", N: 2, Replans: 1, Reason: "The first plan missed the flag.", Person: "ann",
		At: time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC),
		Changes: []plan.Change{
			{Name: "quiet-flag", Capability: "cli", What: "Add --quiet.", Acceptance: []string{"failure case: an unknown flag exits 2", "it prints nothing"}, MustNot: []string{"change the exit codes"}, After: []string{"parse-flags"}},
			{Name: "parse-flags", Capability: "cli", What: "Parse the flags."},
		},
		History: []stateplan.Revision{
			{N: 1, Person: "ann", At: time.Date(2026, 11, 21, 9, 30, 0, 0, time.UTC), Changes: []string{"parse-flags"}},
			{N: 2, Reason: "The first plan missed the flag.", Person: "ann", At: time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC), Changes: []string{"quiet-flag", "parse-flags"}},
		},
	}
	got, err := json.Marshal(planOut(d))
	if err != nil {
		t.Fatal(err)
	}
	if want := golden(t, "plan_out.golden.json"); !bytes.Equal(got, want) {
		t.Errorf("planOut JSON changed\n got: %s\nwant: %s", got, want)
	}
}

func TestPlanDescribeUnchanged(t *testing.T) {
	e := newEnv(t)
	type schemas struct {
		Input, Output any
	}
	got := map[string]schemas{}
	for _, m := range []string{"plan.set", "plan.show"} {
		var d api.Description
		if err := e.c.Call(context.Background(), "api.describe", api.DescribeInput{Name: m}, &d); err != nil {
			t.Fatalf("describe %s: %v", m, err)
		}
		got[m] = schemas{d.Input, d.Output}
	}
	b, err := json.MarshalIndent(got, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	if want := golden(t, "plan_describe.golden.json"); !bytes.Equal(b, want) {
		t.Errorf("describe schemas changed\n got: %s\nwant: %s", b, want)
	}
}

func TestChangeOutMatchesPlanChange(t *testing.T) {
	cases := map[string]plan.Change{
		"full":  {Name: "a", Capability: "cli", What: "Do a.", Acceptance: []string{"failure case: x"}, MustNot: []string{"y"}, After: []string{"b"}},
		"nil":   {Name: "b", Capability: "cli", What: "Do b."},
		"empty": {Name: "c", Capability: "cli", What: "Do c.", Acceptance: []string{}, MustNot: []string{}, After: []string{}},
	}
	for name, c := range cases {
		want, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		got, err := json.Marshal(changesOut([]plan.Change{c})[0])
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s: ChangeOut JSON\n got: %s\nwant: %s", name, got, want)
		}
	}
	got, err := json.Marshal(changesOut(nil))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "[]" {
		t.Errorf("no changes marshal to %s, want []", got)
	}
}
