package run

// ShowIn is run.show's input.
type ShowIn struct {
	Repo string `json:"repo" desc:"The repo, as an absolute path to it or to a directory inside it."`
	Run  int64  `json:"run" desc:"The run's id."`
}

// ShowOut is a run with its acceptance items, its reports, what its record lacks and whether its change is ready.
type ShowOut struct {
	Run        Out          `json:"run" desc:"The run."`
	Acceptance []ItemOut    `json:"acceptance" desc:"The change's acceptance items, in the plan's order, each with its outcome or missing."`
	Outcomes   []OutcomeOut `json:"outcomes" desc:"Every outcome reported, oldest first."`
	Asks       []AskOut     `json:"asks" desc:"Every ask reported, oldest first."`
	Calls      []CallOut    `json:"calls" desc:"Every call reported, oldest first."`
	Findings   []FindingOut `json:"findings" desc:"Every finding reported, oldest first."`
	Lacks      LacksOut     `json:"lacks" desc:"What the run's record still lacks."`
	Verdict    VerdictOut   `json:"verdict" desc:"Whether the run's change is ready, decided from structure alone, and what holds it."`
}

// ItemOut is one acceptance item of the run's change.
type ItemOut struct {
	Item      int    `json:"item" desc:"The item's place in the change's list, from 1."`
	Text      string `json:"text" desc:"The item's text. The items are those of the plan revision the run recorded."`
	Outcome   string `json:"outcome" desc:"passed, failed, judged or missing. Once the run has a result it is the newest outcome reported for that result's commit, and an item with outcomes only for other commits is missing; before any result it is the newest outcome reported."`
	Commit    string `json:"commit,omitempty" desc:"The sha the outcome is for; left out when the outcome is missing."`
	VouchedBy string `json:"vouched_by,omitempty" desc:"Who vouches for the outcome; left out when the outcome is missing."`
}

// OutcomeOut is one outcome reported on the run.
type OutcomeOut struct {
	ID        int64  `json:"id" desc:"The report's id."`
	Item      int    `json:"item" desc:"The acceptance item's place in the change's list, from 1."`
	Verdict   string `json:"verdict" desc:"passed, failed or judged."`
	Commit    string `json:"commit" desc:"The full sha the verdict is for."`
	VouchedBy string `json:"vouched_by" desc:"Who vouches for the verdict."`
	Stale     bool   `json:"stale" desc:"True when its commit is not the run's latest result's."`
	At        string `json:"at" desc:"When it was reported, RFC 3339 in UTC."`
}

// AskOut is one ask reported on the run.
type AskOut struct {
	ID         int64  `json:"id" desc:"The report's id."`
	Question   string `json:"question" desc:"What the harness asked."`
	At         string `json:"at" desc:"When it was reported, RFC 3339 in UTC."`
	Answer     string `json:"answer,omitempty" desc:"A person's answer; left out while unanswered."`
	AnsweredBy string `json:"answered_by,omitempty" desc:"Who answered; left out while unanswered."`
	AnsweredAt string `json:"answered_at,omitempty" desc:"When it was answered, RFC 3339 in UTC; left out while unanswered."`
}

// CallOut is one call reported on the run.
type CallOut struct {
	ID     int64  `json:"id" desc:"The report's id."`
	Choice string `json:"choice" desc:"The call the harness made."`
	Reason string `json:"reason" desc:"Why it made it."`
	At     string `json:"at" desc:"When it was reported, RFC 3339 in UTC."`
}

// FindingOut is one finding reported on the run.
type FindingOut struct {
	ID     int64  `json:"id" desc:"The report's id."`
	Check  string `json:"check" desc:"The check that found it."`
	Level  string `json:"level" desc:"The finding's level."`
	Text   string `json:"text" desc:"What was found."`
	SaidBy string `json:"said_by" desc:"harness: the harness's word, never Physa's."`
	At     string `json:"at" desc:"When it was reported, RFC 3339 in UTC."`
}

// LacksOut is what a run's record still lacks.
type LacksOut struct {
	Result bool  `json:"result" desc:"True when the run has no result: its branch, commit and pull request."`
	Items  []int `json:"items" desc:"The acceptance items whose outcome is missing."`
}

// VerdictOut is whether a run's change is ready, from structure alone: its
// result's commit is on the PR's branch with the change's Change: trailer,
// and every acceptance item has an outcome for that commit that names who
// vouched.
type VerdictOut struct {
	Verdict string      `json:"verdict" desc:"ready, held, or none for a run that ended in error or was stopped."`
	Commit  string      `json:"commit,omitempty" desc:"The sha of the latest result the verdict is for; left out when the run has no result or the verdict is none."`
	Reasons []ReasonOut `json:"reasons" desc:"What holds the change, in a fixed order: the result, then the commit's facts, then each acceptance item in the plan's order. Empty when ready or none."`
}

// ReasonOut is one thing that holds a run's change.
type ReasonOut struct {
	Kind string `json:"kind" desc:"no-result, not-on-branch, no-trailer, missing, stale, no-voucher, or undecided while the verdict for the latest result is not decided yet."`
	Item int    `json:"item,omitempty" desc:"The acceptance item's place in the change's list, from 1; left out when the reason is not about an item."`
	Text string `json:"text" desc:"One line naming the item or the fact."`
}
