package needsapi

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/dphaener/physa/client"
	"github.com/dphaener/physa/client/run"
	"github.com/dphaener/physa/internal/state/needsyou/list"
	"github.com/dphaener/physa/internal/state/work"
)

func TestItemsConvertsEachItem(t *testing.T) {
	t.Parallel()
	got, err := json.Marshal(items(nil))
	if err != nil || string(got) != `{"items":[]}` {
		t.Fatalf("no items = %s, %v; want an empty list", got, err)
	}
	at := time.Date(2026, 11, 22, 11, 30, 0, 0, time.FixedZone("x", 3600))
	out := items([]list.Item{
		{ID: "7", Kind: "ask", Person: "ann", Pursuit: "p", Change: "c", Text: "Hide warnings?", HowTo: "physa run answer 3 <text>", Run: 1, Ask: 3, At: at},
		{ID: "call-2", Kind: "call", Person: "ann", Pursuit: "p", Change: "c", Text: "yes: why", MadeBy: "the harness of run 1, on behalf of ann", Run: 1, At: at},
	})
	want := []client.NeedsYouItem{
		{Kind: "ask", Person: "ann", Pursuit: "p", Change: "c", Run: 1, Ask: 3, Text: "Hide warnings?", HowTo: "physa run answer 3 <text>", At: "2026-11-22T10:30:00Z"},
		{Kind: "call", Person: "ann", Pursuit: "p", Change: "c", Run: 1, Text: "yes: why", MadeBy: "the harness of run 1, on behalf of ann", At: "2026-11-22T10:30:00Z"},
	}
	if len(out.Items) != len(want) {
		t.Fatalf("items = %+v", out.Items)
	}
	for i := range want {
		if out.Items[i] != want[i] {
			t.Errorf("item %d = %+v, want %+v", i, out.Items[i], want[i])
		}
	}
}

// strict decodes s into v, refusing a field v does not have.
func strict(s string, v any) error {
	d := json.NewDecoder(bytes.NewReader([]byte(s)))
	d.DisallowUnknownFields()
	return d.Decode(v)
}

func TestMethodsDescribeThemselves(t *testing.T) {
	t.Parallel()
	where := func(context.Context, string) (work.Submitter, string, error) { return nil, "", nil }
	ms := Methods(where, func(context.Context, string) string { return "" }, func(err error) error { return err })
	if len(ms) != 2 || ms[0].Name != "run.answer" || ms[1].Name != "needs_you.list" {
		t.Fatalf("methods = %+v", ms)
	}
	examples := map[string][2]any{
		"run.answer":     {&run.AnswerIn{}, &run.AnswerOut{}},
		"needs_you.list": {&client.NeedsYouIn{}, &client.NeedsYouOut{}},
	}
	for _, m := range ms {
		if m.Summary == "" || len(m.Notes) == 0 || m.Input.Properties["repo"] == nil {
			t.Errorf("%s = %+v", m.Name, m)
		}
		if err := strict(m.RequestExample, examples[m.Name][0]); err != nil {
			t.Errorf("%s: request example: %v", m.Name, err)
		}
		if err := strict(m.ResponseExample, examples[m.Name][1]); err != nil {
			t.Errorf("%s: response example: %v", m.Name, err)
		}
	}
	notes := strings.Join(ms[0].Notes, " ")
	for _, want := range []string{"Physa never answers for a person", "with who answered and when", "answer-<ask>.json in the run's directory", "The bound asks command is not run", "by is the person's name"} {
		if !strings.Contains(notes, want) {
			t.Errorf("run.answer's notes lack %q", want)
		}
	}
	if notes := strings.Join(ms[1].Notes, " "); !strings.Contains(notes, "labelled with who made them") || !strings.Contains(notes, "this repo's store") {
		t.Errorf("needs_you.list's notes = %s", notes)
	}
}
