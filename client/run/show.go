package run

// ShowIn is run.show's input.
type ShowIn struct {
	Repo string `json:"repo" desc:"The repo, as an absolute path to it or to a directory inside it."`
	Run  int64  `json:"run" desc:"The run's id."`
}

// ShowOut is a run with its acceptance items, its reports and what its record lacks.
type ShowOut struct {
	Run        Out          `json:"run" desc:"The run."`
	Acceptance []ItemOut    `json:"acceptance" desc:"The change's acceptance items, in the plan's order, each with its outcome or missing."`
	Outcomes   []OutcomeOut `json:"outcomes" desc:"Every outcome reported, oldest first."`
	Asks       []AskOut     `json:"asks" desc:"Every ask reported, oldest first."`
	Calls      []CallOut    `json:"calls" desc:"Every call reported, oldest first."`
	Findings   []FindingOut `json:"findings" desc:"Every finding reported, oldest first."`
	Lacks      LacksOut     `json:"lacks" desc:"What the run's record still lacks."`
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
	ID       int64  `json:"id" desc:"The report's id."`
	Question string `json:"question" desc:"What the harness asked."`
	At       string `json:"at" desc:"When it was reported, RFC 3339 in UTC."`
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
