package runout

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/dphaener/physa/client/run"
	"github.com/dphaener/physa/internal/state/gate"
	"github.com/dphaener/physa/internal/state/needsyou"
	staterun "github.com/dphaener/physa/internal/state/run"
)

var at = time.Date(2026, 11, 22, 11, 0, 0, 0, time.FixedZone("x", 3600))

func TestRunLeavesOutTheEndUntilItEnds(t *testing.T) {
	t.Parallel()
	o := Run(staterun.Run{ID: 1, Pursuit: "p", Change: "c", State: "working", Started: at})
	if o.Started != "2026-11-22T10:00:00Z" || o.Ended != "" {
		t.Errorf("Run = %+v", o)
	}
}

func TestShowListsAreNeverNil(t *testing.T) {
	t.Parallel()
	got, err := json.Marshal(Show(staterun.Detail{Run: staterun.Run{ID: 1, Started: at}}, gate.View{Verdict: "held"}))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"run":{"id":1,"pursuit":"","change":"","plan_revision":0,"level":0,"state":"","started":"2026-11-22T10:00:00Z"},"acceptance":[],"outcomes":[],"asks":[],"calls":[],"findings":[],` +
		`"lacks":{"result":true,"items":[]},"verdict":{"verdict":"held","reasons":[]}}`
	if string(got) != want {
		t.Errorf("Show = %s\nwant %s", got, want)
	}
}

func TestShowCarriesAnAsksAnswer(t *testing.T) {
	t.Parallel()
	d := staterun.Detail{Run: staterun.Run{ID: 1}, Asks: []staterun.AskRecord{
		{ID: 2, Question: "Hide warnings?", At: at},
		{ID: 3, Question: "Which name?", At: at, Answer: "quiet", AnsweredBy: "ann", AnsweredAt: at.Add(time.Minute)},
	}}
	asks := Show(d, gate.View{}).Asks
	want := []run.AskOut{
		{ID: 2, Question: "Hide warnings?", At: "2026-11-22T10:00:00Z"},
		{ID: 3, Question: "Which name?", At: "2026-11-22T10:00:00Z", Answer: "quiet", AnsweredBy: "ann", AnsweredAt: "2026-11-22T10:01:00Z"},
	}
	if len(asks) != 2 || asks[0] != want[0] || asks[1] != want[1] {
		t.Errorf("asks = %+v, want %+v", asks, want)
	}
}

func TestAskedSaysWhetherItWaits(t *testing.T) {
	t.Parallel()
	r := staterun.Report{ID: 4, Run: 1, Kind: "ask"}
	if o := Asked(needsyou.Asked{Report: r, Waits: true}); o != (run.ReportOut{ID: 4, Waits: true}) {
		t.Errorf("a waiting ask = %+v", o)
	}
	if o := Asked(needsyou.Asked{Report: r}); o != (run.ReportOut{ID: 4}) {
		t.Errorf("an ask on an ended run = %+v", o)
	}
	if o := Report(staterun.Report{ID: 5, SaidBy: "harness"}); o != (run.ReportOut{ID: 5, SaidBy: "harness"}) {
		t.Errorf("a finding = %+v", o)
	}
}

func TestAnswerCarriesWhoWhenAndTheRunsState(t *testing.T) {
	t.Parallel()
	a := needsyou.Answered{Run: staterun.Run{ID: 1, State: "working"}, Ask: 3, Asked: "Which name?", Answer: "quiet", By: "ann", At: at, File: "/s/runs/1/answer-3.json"}
	want := run.AnswerOut{Run: 1, Ask: 3, Answer: "quiet", AnsweredBy: "ann", AnsweredAt: "2026-11-22T10:00:00Z", State: "working"}
	if o := Answer(a); o != want {
		t.Errorf("Answer = %+v, want %+v", o, want)
	}
}
