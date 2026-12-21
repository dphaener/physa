package run

// CreateIn is run.create's input.
type CreateIn struct {
	Repo    string `json:"repo" desc:"The repo, as an absolute path to it or to a directory inside it."`
	Pursuit string `json:"pursuit" desc:"The pursuit's slug."`
	Change  string `json:"change" desc:"The planned change the run works on."`
	Level   int    `json:"level" desc:"The run's level, 0 to 3."`
}

// StartIn is run.start's input.
type StartIn struct {
	Repo    string `json:"repo" desc:"The repo, as an absolute path to it or to a directory inside it."`
	Pursuit string `json:"pursuit" desc:"The pursuit's slug."`
	Change  string `json:"change" desc:"The planned change the run works on."`
}

// StopIn is run.stop's input.
type StopIn struct {
	Repo string `json:"repo" desc:"The repo, as an absolute path to it or to a directory inside it."`
	Run  int64  `json:"run" desc:"The run's id."`
	By   string `json:"by,omitempty" desc:"Who stops the run; left out, the person's name."`
}

// ResultIn is run.result's input.
type ResultIn struct {
	Repo   string `json:"repo" desc:"The repo, as an absolute path to it or to a directory inside it."`
	Run    int64  `json:"run" desc:"The run's id."`
	Branch string `json:"branch" desc:"The branch the run's work is on."`
	Commit string `json:"commit" desc:"The full sha of the run's latest commit."`
	PR     string `json:"pr" desc:"The url of the run's pull request."`
}

// StateIn is run.state's input.
type StateIn struct {
	Repo       string `json:"repo" desc:"The repo, as an absolute path to it or to a directory inside it."`
	Run        int64  `json:"run" desc:"The run's id."`
	State      string `json:"state" desc:"working, blocked, done or error; only error ends the run."`
	Reason     string `json:"reason,omitempty" desc:"Why it ended in error; only with the state error."`
	StderrTail string `json:"stderr_tail,omitempty" desc:"The end of the harness's stderr, kept to its last 4096 bytes."`
}

// OutcomeIn is run.outcome's input.
type OutcomeIn struct {
	Repo      string `json:"repo" desc:"The repo, as an absolute path to it or to a directory inside it."`
	Run       int64  `json:"run" desc:"The run's id."`
	Item      int    `json:"item" desc:"The acceptance item's place in the change's list, from 1."`
	Verdict   string `json:"verdict" desc:"passed, failed or judged."`
	Commit    string `json:"commit" desc:"The full sha the verdict is for."`
	VouchedBy string `json:"vouched_by" desc:"Who vouches for the verdict; required."`
}

// AskIn is run.ask's input.
type AskIn struct {
	Repo     string `json:"repo" desc:"The repo, as an absolute path to it or to a directory inside it."`
	Run      int64  `json:"run" desc:"The run's id."`
	Question string `json:"question" desc:"What the harness asks."`
}

// CallIn is run.call's input.
type CallIn struct {
	Repo   string `json:"repo" desc:"The repo, as an absolute path to it or to a directory inside it."`
	Run    int64  `json:"run" desc:"The run's id."`
	Choice string `json:"choice" desc:"The call the harness made."`
	Reason string `json:"reason" desc:"Why it made it."`
}

// FindingIn is run.finding's input.
type FindingIn struct {
	Repo  string `json:"repo" desc:"The repo, as an absolute path to it or to a directory inside it."`
	Run   int64  `json:"run" desc:"The run's id."`
	Check string `json:"check" desc:"The check that found it."`
	Level string `json:"level" desc:"The finding's level."`
	Text  string `json:"text" desc:"What was found."`
}

// Out is a run.
type Out struct {
	ID           int64  `json:"id" desc:"The run's id."`
	Pursuit      string `json:"pursuit" desc:"The pursuit's slug."`
	Change       string `json:"change" desc:"The planned change."`
	PlanRevision int    `json:"plan_revision" desc:"The plan's revision it was created from."`
	Level        int    `json:"level" desc:"The run's level, 0 to 3."`
	State        string `json:"state" desc:"The last state reported: working, blocked, done, error or stopped. It doesn't say whether the run is over; ended does."`
	Branch       string `json:"branch,omitempty" desc:"The branch of its work."`
	Commit       string `json:"commit,omitempty" desc:"The sha of its latest result."`
	PR           string `json:"pr,omitempty" desc:"The url of its pull request."`
	EndReason    string `json:"end_reason,omitempty" desc:"Why it ended in error, or who stopped it, when given."`
	StderrTail   string `json:"stderr_tail,omitempty" desc:"The end of the harness's stderr."`
	Started      string `json:"started" desc:"When it started, RFC 3339 in UTC."`
	Ended        string `json:"ended,omitempty" desc:"When it ended, RFC 3339 in UTC; set by a result, an error or a stop, and left out until then."`
}

// ReportOut is one thing a harness reported on a run.
type ReportOut struct {
	ID     int64  `json:"id" desc:"The report's id."`
	Stale  bool   `json:"stale" desc:"True for an outcome whose commit is not the run's latest result's."`
	SaidBy string `json:"said_by,omitempty" desc:"harness, on a finding: the harness's word, never Physa's."`
	Waits  bool   `json:"waits,omitempty" desc:"True on an ask that waits in Needs you: the run had not ended, so it is blocked until a person answers with run.answer. Left out on an ask of an ended run, which waits for nobody."`
}

// AnswerIn is run.answer's input: a person's answer to an ask.
type AnswerIn struct {
	Repo   string `json:"repo" desc:"The repo, as an absolute path to it or to a directory inside it."`
	Ask    int64  `json:"ask" desc:"The ask's id, as run.ask replied it."`
	Answer string `json:"answer" desc:"The person's answer."`
	By     string `json:"by,omitempty" desc:"The person who answers; never an agent and never a run. Left out, the engine names the person running Physa on its machine, as the CLI does."`
}

// AnswerOut is a stored answer to an ask.
type AnswerOut struct {
	Run        int64  `json:"run" desc:"The id of the run that asked."`
	Ask        int64  `json:"ask" desc:"The ask's id."`
	Answer     string `json:"answer" desc:"The answer, as stored."`
	AnsweredBy string `json:"answered_by" desc:"The person who answered."`
	AnsweredAt string `json:"answered_at" desc:"When, RFC 3339 in UTC."`
	State      string `json:"state" desc:"The run's state after the answer: blocked while another ask is open, else the state the harness last reported, working when it reported none."`
}
