package client

// RunCreateIn is run.create's input.
type RunCreateIn struct {
	Repo    string `json:"repo" desc:"The repo, as an absolute path to it or to a directory inside it."`
	Pursuit string `json:"pursuit" desc:"The pursuit's slug."`
	Change  string `json:"change" desc:"The planned change the run works on."`
	Level   int    `json:"level" desc:"The run's level, 0 to 3."`
}

// RunResultIn is run.result's input.
type RunResultIn struct {
	Repo   string `json:"repo" desc:"The repo, as an absolute path to it or to a directory inside it."`
	Run    int64  `json:"run" desc:"The run's id."`
	Branch string `json:"branch" desc:"The branch the run's work is on."`
	Commit string `json:"commit" desc:"The full sha of the run's latest commit."`
	PR     string `json:"pr" desc:"The url of the run's pull request."`
}

// RunStateIn is run.state's input.
type RunStateIn struct {
	Repo       string `json:"repo" desc:"The repo, as an absolute path to it or to a directory inside it."`
	Run        int64  `json:"run" desc:"The run's id."`
	State      string `json:"state" desc:"working, blocked, done or error; only error ends the run."`
	Reason     string `json:"reason,omitempty" desc:"Why it ended in error; only with the state error."`
	StderrTail string `json:"stderr_tail,omitempty" desc:"The end of the harness's stderr, kept to its last 4096 bytes."`
}

// RunOutcomeIn is run.outcome's input.
type RunOutcomeIn struct {
	Repo      string `json:"repo" desc:"The repo, as an absolute path to it or to a directory inside it."`
	Run       int64  `json:"run" desc:"The run's id."`
	Item      int    `json:"item" desc:"The acceptance item's place in the change's list, from 1."`
	Verdict   string `json:"verdict" desc:"passed, failed or judged."`
	Commit    string `json:"commit" desc:"The full sha the verdict is for."`
	VouchedBy string `json:"vouched_by" desc:"Who vouches for the verdict; required."`
}

// RunAskIn is run.ask's input.
type RunAskIn struct {
	Repo     string `json:"repo" desc:"The repo, as an absolute path to it or to a directory inside it."`
	Run      int64  `json:"run" desc:"The run's id."`
	Question string `json:"question" desc:"What the harness asks."`
}

// RunCallIn is run.call's input.
type RunCallIn struct {
	Repo   string `json:"repo" desc:"The repo, as an absolute path to it or to a directory inside it."`
	Run    int64  `json:"run" desc:"The run's id."`
	Choice string `json:"choice" desc:"The call the harness made."`
	Reason string `json:"reason" desc:"Why it made it."`
}

// RunFindingIn is run.finding's input.
type RunFindingIn struct {
	Repo  string `json:"repo" desc:"The repo, as an absolute path to it or to a directory inside it."`
	Run   int64  `json:"run" desc:"The run's id."`
	Check string `json:"check" desc:"The check that found it."`
	Level string `json:"level" desc:"The finding's level."`
	Text  string `json:"text" desc:"What was found."`
}

// RunOut is a run.
type RunOut struct {
	ID           int64  `json:"id" desc:"The run's id."`
	Pursuit      string `json:"pursuit" desc:"The pursuit's slug."`
	Change       string `json:"change" desc:"The planned change."`
	PlanRevision int    `json:"plan_revision" desc:"The plan's revision it was created from."`
	Level        int    `json:"level" desc:"The run's level, 0 to 3."`
	State        string `json:"state" desc:"The last state reported: working, blocked, done or error. It doesn't say whether the run is over; ended does."`
	Branch       string `json:"branch,omitempty" desc:"The branch of its work."`
	Commit       string `json:"commit,omitempty" desc:"The sha of its latest result."`
	PR           string `json:"pr,omitempty" desc:"The url of its pull request."`
	EndReason    string `json:"end_reason,omitempty" desc:"Why it ended in error, when given."`
	StderrTail   string `json:"stderr_tail,omitempty" desc:"The end of the harness's stderr."`
	Started      string `json:"started" desc:"When it started, RFC 3339 in UTC."`
	Ended        string `json:"ended,omitempty" desc:"When it ended, RFC 3339 in UTC; set by a result or an error, and left out until then."`
}

// RunReportOut is one thing a harness reported on a run.
type RunReportOut struct {
	ID     int64  `json:"id" desc:"The report's id."`
	Stale  bool   `json:"stale" desc:"True for an outcome whose commit is not the run's latest result's."`
	SaidBy string `json:"said_by,omitempty" desc:"harness, on a finding: the harness's word, never Physa's."`
}
