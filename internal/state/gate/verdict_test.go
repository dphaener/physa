package gate

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

const (
	shaOld    = "1111111111111111111111111111111111111111"
	shaNew    = "2222222222222222222222222222222222222222"
	theChange = "engine-runs-work/structure-gate"
	theBranch = "feat/structure-gate"
)

// facts are the commit's facts when everything holds.
func facts() Facts {
	return Facts{
		Found:    true,
		Refs:     BranchRefs(theBranch),
		Resolved: true,
		OnBranch: true,
		Changes:  []string{theChange},
	}
}

// complete is a record that lacks nothing: a result, the commit's facts,
// and an outcome for every acceptance item for the result's commit.
func complete() Input {
	return Input{
		Items: []int{1, 2, 3},
		Outcomes: []Outcome{
			{Item: 1, Verdict: "passed", Commit: shaNew, VouchedBy: "checker"},
			{Item: 2, Verdict: "passed", Commit: shaNew, VouchedBy: "checker"},
			{Item: 3, Verdict: "judged", Commit: shaNew, VouchedBy: "reviewer"},
		},
		Commit: shaNew,
		Branch: theBranch,
		Change: theChange,
		Facts:  facts(),
	}
}

func with(f func(*Input)) Input {
	in := complete()
	f(&in)
	return in
}

// want is a reason's kind and item, and the words its text must carry.
type want struct {
	kind  string
	item  int
	names []string
}

func TestVerdict(t *testing.T) {
	short := shaNew[:12]
	cases := []struct {
		name    string
		in      Input
		verdict string
		reasons []want
	}{
		{"complete record is ready", complete(), Ready, nil},
		{"missing outcome holds", with(func(in *Input) {
			in.Outcomes = in.Outcomes[:2]
		}), Held, []want{{Missing, 3, []string{"acceptance item 3"}}}},
		{"stale outcome holds", with(func(in *Input) {
			in.Outcomes[1].Commit = shaOld
		}), Held, []want{{Stale, 2, []string{"acceptance item 2", shaOld[:12], short}}}},
		{"outcome with no voucher holds", with(func(in *Input) {
			in.Outcomes[0].VouchedBy = "  "
		}), Held, []want{{NoVoucher, 1, []string{"acceptance item 1", short, "vouched"}}}},
		{"commit without the trailer holds", with(func(in *Input) {
			in.Facts.Changes = nil
		}), Held, []want{{NoTrailer, 0, []string{short, "Change:"}}}},
		{"trailer naming another change holds", with(func(in *Input) {
			in.Facts.Changes = []string{"engine-runs-work/start-run"}
		}), Held, []want{{NoTrailer, 0, []string{short, "engine-runs-work/start-run", theChange}}}},
		{"commit not on the branch holds", with(func(in *Input) {
			in.Facts.OnBranch = false
		}), Held, []want{{NotOnBranch, 0, []string{short, theBranch}}}},
		{"commit not in the repository holds", with(func(in *Input) {
			in.Facts = Facts{Refs: BranchRefs(theBranch)}
		}), Held, []want{{NotOnBranch, 0, []string{short, "not in this repository"}}}},
		{"branch that resolves nowhere holds naming both refs", with(func(in *Input) {
			in.Facts.Resolved, in.Facts.OnBranch = false, false
		}), Held, []want{{NotOnBranch, 0, []string{
			"refs/heads/" + theBranch, "refs/remotes/origin/" + theBranch,
		}}}},
		{"no result and no outcomes holds", with(func(in *Input) {
			in.Commit, in.Branch, in.Facts, in.Outcomes = "", "", Facts{}, nil
		}), Held, []want{
			{NoResult, 0, []string{"no result"}},
			{Missing, 1, []string{"acceptance item 1"}},
			{Missing, 2, []string{"acceptance item 2"}},
			{Missing, 3, []string{"acceptance item 3"}},
		}},
		{"no result with outcomes holds, outcomes not counted", with(func(in *Input) {
			in.Commit, in.Branch, in.Facts = "", "", Facts{}
		}), Held, []want{
			{NoResult, 0, []string{"no result"}},
			{Missing, 1, []string{"acceptance item 1", "no result"}},
			{Missing, 2, []string{"acceptance item 2", "no result"}},
			{Missing, 3, []string{"acceptance item 3", "no result"}},
		}},
		{"outcomes before the result count when it arrives with the same commit", complete(), Ready, nil},
		{"outcomes before the result are stale when it arrives with another", with(func(in *Input) {
			for i := range in.Outcomes {
				in.Outcomes[i].Commit = shaOld
			}
		}), Held, []want{
			{Stale, 1, []string{"acceptance item 1", shaOld[:12]}},
			{Stale, 2, []string{"acceptance item 2", shaOld[:12]}},
			{Stale, 3, []string{"acceptance item 3", shaOld[:12]}},
		}},
		{"older outcome and one for the latest result's commit is ready", with(func(in *Input) {
			in.Outcomes = append([]Outcome{{Item: 2, Verdict: "failed", Commit: shaOld, VouchedBy: "checker"}}, in.Outcomes...)
		}), Ready, nil},
		{"outcome for the latest result's commit then an older one is ready", with(func(in *Input) {
			in.Outcomes = append(in.Outcomes, Outcome{Item: 2, Verdict: "passed", Commit: shaOld, VouchedBy: "checker"})
		}), Ready, nil},
		{"failed outcome leaves the change ready", with(func(in *Input) {
			in.Outcomes[0].Verdict = "failed"
		}), Ready, nil},
		{"judged outcome leaves the change ready", with(func(in *Input) {
			in.Outcomes[0].Verdict = "judged"
		}), Ready, nil},
		{"one vouched outcome for the commit beside an unvouched one is ready", with(func(in *Input) {
			in.Outcomes = append([]Outcome{{Item: 1, Verdict: "passed", Commit: shaNew}}, in.Outcomes...)
		}), Ready, nil},
		{"outcome for an item outside the recorded revision holds nothing", with(func(in *Input) {
			in.Outcomes = append(in.Outcomes, Outcome{Item: 9, Verdict: "passed", Commit: shaOld})
		}), Ready, nil},
		{"several things wrong come out in the fixed order", with(func(in *Input) {
			in.Items = []int{3, 1, 2, 4}
			in.Facts.OnBranch = false
			in.Facts.Changes = nil
			in.Outcomes = []Outcome{
				{Item: 1, Verdict: "passed", Commit: shaOld, VouchedBy: "checker"},
				{Item: 2, Verdict: "failed", Commit: shaNew},
				{Item: 4, Verdict: "passed", Commit: shaNew, VouchedBy: "checker"},
			}
		}), Held, []want{
			{NotOnBranch, 0, []string{short, theBranch}},
			{NoTrailer, 0, []string{short}},
			{Missing, 3, []string{"acceptance item 3"}},
			{Stale, 1, []string{"acceptance item 1"}},
			{NoVoucher, 2, []string{"acceptance item 2"}},
		}},
		{"no acceptance items is ready when the facts hold", with(func(in *Input) {
			in.Items, in.Outcomes = nil, nil
		}), Ready, nil},
		{"no acceptance items still holds on the facts", with(func(in *Input) {
			in.Items, in.Outcomes = nil, nil
			in.Facts.Changes = nil
		}), Held, []want{{NoTrailer, 0, []string{short}}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Decide(c.in)
			t.Logf("verdict %s, reasons %s", got.Verdict, reasonsText(got.Reasons))
			if got.Verdict != c.verdict {
				t.Errorf("verdict = %q, want %q", got.Verdict, c.verdict)
			}
			if got.Reasons == nil {
				t.Errorf("reasons are nil, want a list")
			}
			var kinds, wantKinds []string
			for _, r := range got.Reasons {
				kinds = append(kinds, r.Kind+"/"+strconv.Itoa(r.Item))
			}
			for _, w := range c.reasons {
				wantKinds = append(wantKinds, w.kind+"/"+strconv.Itoa(w.item))
			}
			if !reflect.DeepEqual(kinds, wantKinds) {
				t.Fatalf("reasons = %v, want %v", kinds, wantKinds)
			}
			for i, r := range got.Reasons {
				for _, n := range c.reasons[i].names {
					if !strings.Contains(r.Text, n) {
						t.Errorf("reason %d text %q does not name %q", i, r.Text, n)
					}
				}
				if strings.Contains(strings.ToLower(r.Text), "current") {
					t.Errorf("reason %d text %q says current", i, r.Text)
				}
				if r.Text == "" || strings.ContainsAny(r.Text, "\n\r") {
					t.Errorf("reason %d text %q is not one line", i, r.Text)
				}
			}
		})
	}
}

func TestVerdictBranchRefsWhenFactsNameNone(t *testing.T) {
	in := with(func(in *Input) { in.Facts = Facts{Found: true, Changes: []string{theChange}} })
	got := Decide(in)
	if len(got.Reasons) != 1 || got.Reasons[0].Kind != NotOnBranch {
		t.Fatalf("reasons = %+v, want one not-on-branch", got.Reasons)
	}
	for _, ref := range BranchRefs(theBranch) {
		if !strings.Contains(got.Reasons[0].Text, ref) {
			t.Errorf("text %q does not name %q", got.Reasons[0].Text, ref)
		}
	}
}

func TestVerdictBranchRefsOrder(t *testing.T) {
	got := BranchRefs("b")
	want := []string{"refs/heads/b", "refs/remotes/origin/b"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("BranchRefs = %v, want %v", got, want)
	}
}

func TestVerdictDoesNotChangeItsInput(t *testing.T) {
	in := with(func(in *Input) { in.Outcomes[0].Commit = shaOld })
	before, _ := json.Marshal(in)
	Decide(in)
	after, _ := json.Marshal(in)
	if string(before) != string(after) {
		t.Errorf("input changed:\n%s\n%s", before, after)
	}
}

func TestVerdictJSON(t *testing.T) {
	ready, err := json.Marshal(Decide(complete()))
	if err != nil {
		t.Fatal(err)
	}
	if string(ready) != `{"verdict":"ready","reasons":[]}` {
		t.Errorf("ready = %s", ready)
	}
	held, err := json.Marshal(Decide(with(func(in *Input) { in.Facts.Changes = nil; in.Outcomes = in.Outcomes[:2] })))
	if err != nil {
		t.Fatal(err)
	}
	var back Verdict
	if err := json.Unmarshal(held, &back); err != nil {
		t.Fatal(err)
	}
	if back.Verdict != Held || len(back.Reasons) != 2 || back.Reasons[1].Item != 3 || back.Reasons[0].Item != 0 {
		t.Errorf("held round trip = %+v from %s", back, held)
	}
	if strings.Contains(string(held), `"item":0`) {
		t.Errorf("a reason not about an item carries item 0: %s", held)
	}
}

func TestVerdictWordsAreDistinct(t *testing.T) {
	seen := map[string]bool{}
	for _, w := range []string{Ready, Held, None, NoResult, NotOnBranch, NoTrailer, Missing, Stale, NoVoucher, Undecided} {
		if w == "" || seen[w] {
			t.Errorf("word %q is empty or repeated", w)
		}
		seen[w] = true
	}
}

func reasonsText(rs []Reason) string {
	var b strings.Builder
	for _, r := range rs {
		b.WriteString("[" + r.Kind + " " + strconv.Itoa(r.Item) + ": " + r.Text + "] ")
	}
	return b.String()
}
