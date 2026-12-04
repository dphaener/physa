// Package run records runs and what a harness reports on them in the engine's
// store: a run of the team's harness on one planned change, its result, its
// state, and the outcomes, asks, calls and findings the harness reports. It
// also starts a run, writing with it the intent that starts its process and
// the timer that watches it, and stops one, in the state stopped that only the
// engine sets. Each write is one command in one transaction with its one
// event. Run records live only in the store and never enter the map.
package run

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dphaener/physa/internal/state"
	"github.com/dphaener/physa/internal/state/work"
)

// The kinds of Refusal this package adds to work's. Each is a *work.Refusal,
// so the API replies bad_request with its message.
var (
	ErrUnknownRun    = errors.New("unknown run")
	ErrUnknownChange = errors.New("unknown change")
	ErrBadLevel      = errors.New("bad level")
	ErrBadCommit     = errors.New("bad commit")
	ErrBadState      = errors.New("bad state")
	ErrBadVerdict    = errors.New("bad verdict")
	ErrBadItem       = errors.New("bad item")
	ErrNoVouch       = errors.New("no vouched-by")
	ErrMissing       = errors.New("missing field")
	ErrEnded         = errors.New("run ended")
	ErrBadReason     = errors.New("reason without an error")
)

func refuse(kind error, format string, args ...any) error {
	return &work.Refusal{Kind: kind, Msg: fmt.Sprintf(format, args...)}
}

// The states a harness reports. Only error ends the run; done and blocked are
// reports. Whether a run is over is its end time, never its state.
const (
	StateWorking = "working"
	StateBlocked = "blocked"
	StateDone    = "done"
	StateError   = "error"
)

// StateStopped is the state of a run a person stopped: only the engine sets
// it, through Stop, and it ends the run. A harness can't report it.
const StateStopped = "stopped"

// The kinds of report a harness makes on a run.
const (
	KindOutcome = "outcome"
	KindAsk     = "ask"
	KindCall    = "call"
	KindFinding = "finding"
)

// GateKind is the intent Result and Outcome write, so internal/state/gate decides the verdict again.
const GateKind = "run.gate"

// GatePayload is a gate intent's payload: the run, the store directory, and
// the run's commit, branch, pursuit and change as that transaction had them.
type GatePayload struct {
	Run     int64  `json:"run"`
	Store   string `json:"store"`
	Commit  string `json:"commit"`
	Branch  string `json:"branch"`
	Pursuit string `json:"pursuit"`
	Change  string `json:"change"`
}

// SaidByHarness is who said a finding: the harness, never Physa.
const SaidByHarness = "harness"

// TailMax is how many bytes of a harness's stderr a run keeps: its end.
const TailMax = 4096

var (
	shaPat   = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
	verdicts = map[string]bool{"passed": true, "failed": true, "judged": true}
	states   = map[string]bool{StateWorking: true, StateBlocked: true, StateDone: true, StateError: true}
)

// CreateIn starts a run on the pursuit's planned change, at a level 0 to 3.
type CreateIn struct {
	Pursuit, Change string
	Level           int
}

// ResultIn is where a run's work ended up: its branch, the full sha of its
// latest commit and its pull request. The first ends the run; a later one
// replaces it.
type ResultIn struct {
	Run                int64
	Branch, Commit, PR string
}

// StateIn is the run's state, with the end of the harness's stderr when given,
// and for an error its reason when given.
type StateIn struct {
	Run                       int64
	State, Reason, StderrTail string
}

// OutcomeIn is the harness's verdict on one acceptance item, by its place in
// the change's list from 1, for an exact commit, and who vouched for it.
type OutcomeIn struct {
	Run                        int64
	Item                       int
	Verdict, Commit, VouchedBy string
}

// AskIn is a question the harness needs a person to answer.
type AskIn struct {
	Run      int64
	Question string
}

// CallIn is a call the harness made on a person's behalf, and why.
type CallIn struct {
	Run            int64
	Choice, Reason string
}

// FindingIn is what one of the harness's checks said, at its level.
type FindingIn struct {
	Run                int64
	Check, Level, Text string
}

// Run is a run's record. PlanRevision is the plan's revision it was created
// from. Branch, Commit and PR are empty before a result, EndReason is an
// error's reason or who stopped the run ("stopped by <who>"), and the run is
// over exactly when Ended is not zero.
type Run struct {
	ID                                               int64
	Pursuit, Change                                  string
	PlanRevision, Level                              int
	State, Branch, Commit, PR, EndReason, StderrTail string
	Started, Ended                                   time.Time
}

// Report is one report stored on a run. Stale is set on an outcome whose
// commit is not the run's latest result's; SaidBy is "harness" on a finding.
type Report struct {
	ID, Run int64
	Kind    string
	Stale   bool
	SaidBy  string
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// parse reads a stored time; an empty one is the zero time.
func parse(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	return time.Parse(time.RFC3339, s)
}

// field is an input field a command needs, by its name in the API.
type field struct {
	name string
	v    *string
}

// need trims each field and refuses the first that is empty.
func need(fs ...field) error {
	for _, f := range fs {
		if *f.v = strings.TrimSpace(*f.v); *f.v == "" {
			return refuse(ErrMissing, "the %s is missing", f.name)
		}
	}
	return nil
}

func commit(sha string) (string, error) {
	sha = strings.TrimSpace(sha)
	if !shaPat.MatchString(sha) {
		return "", refuse(ErrBadCommit, "the commit %q is not a full sha: 40 or 64 lowercase hex digits", sha)
	}
	return sha, nil
}

// tail keeps the last TailMax bytes of s, starting on a whole character.
func tail(s string) string {
	if len(s) <= TailMax {
		return s
	}
	s = s[len(s)-TailMax:]
	for len(s) > 0 && !utf8.RuneStart(s[0]) {
		s = s[1:]
	}
	return s
}

// Lookup reads a run's record, or refuses naming the id. It runs in the
// caller's transaction, as an intent's Record or a timer's Fire does.
func Lookup(tx *state.Tx, id int64) (Run, error) {
	r := Run{ID: id}
	var started, ended string
	err := tx.QueryRow(`SELECT pu.slug, c.name, r.plan_revision, r.level, r.state, coalesce(r.branch, ''), coalesce(r.commit_sha, ''),
		coalesce(r.pr, ''), coalesce(r.end_reason, ''), coalesce(r.stderr_tail, ''), r.started_at, coalesce(r.ended_at, '')
		FROM runs r JOIN pursuits pu ON pu.id = r.pursuit_id JOIN changes c ON c.id = r.change_id WHERE r.id = ?`, id).
		Scan(&r.Pursuit, &r.Change, &r.PlanRevision, &r.Level, &r.State, &r.Branch, &r.Commit, &r.PR, &r.EndReason, &r.StderrTail, &started, &ended)
	if errors.Is(err, sql.ErrNoRows) {
		return r, refuse(ErrUnknownRun, "no run has the id %d", id)
	} else if err != nil {
		return r, err
	}
	if r.Started, err = parse(started); err != nil {
		return r, err
	}
	r.Ended, err = parse(ended)
	return r, err
}

// event appends the run's event: subject run, no person, data naming the
// pursuit, the change and the fields written.
func event(tx *state.Tx, kind string, r Run, fields map[string]any) error {
	data := map[string]any{"pursuit": r.Pursuit, "change": r.Change}
	for k, v := range fields {
		data[k] = v
	}
	return tx.Event(kind, "run", r.ID, "", data)
}

// ending says how an ended run ended, to follow "the run N": at its pull
// request, in error (with its reason when asked and there is one), or stopped
// by whom.
func ending(r Run, reason bool) string {
	switch {
	case r.State == StateStopped && r.EndReason != "":
		return "was " + r.EndReason
	case r.State == StateStopped:
		return "was stopped"
	case r.State == StateError && reason && r.EndReason != "":
		return "has ended in error: " + r.EndReason
	case r.State == StateError:
		return "has ended in error"
	}
	return "has ended at its pull request"
}

// Create starts a run on the pursuit's planned change in state working, with
// event run.created. It records the plan's current revision, read in the same
// transaction. An unknown pursuit, a change not in its plan and a level
// outside 0 to 3 are refused.
func Create(ctx context.Context, s work.Submitter, in CreateIn) (Run, error) {
	if err := level(in.Level); err != nil {
		return Run{}, err
	}
	var out Run
	err := s.Submit(ctx, func(tx *state.Tx) (err error) {
		out, err = create(tx, in)
		return err
	})
	return out, err
}

func level(n int) error {
	if n < 0 || n > 3 {
		return refuse(ErrBadLevel, "the level %d is not 0, 1, 2 or 3", n)
	}
	return nil
}

// create is Create's command, which Start shares: the run's row and its
// event run.created.
func create(tx *state.Tx, in CreateIn) (Run, error) {
	var pursuitID, changeID int64
	err := tx.QueryRow(`SELECT id FROM pursuits WHERE slug = ?`, in.Pursuit).Scan(&pursuitID)
	if errors.Is(err, sql.ErrNoRows) {
		return Run{}, refuse(work.ErrUnknownPursuit, "no pursuit has the slug %q", in.Pursuit)
	} else if err != nil {
		return Run{}, err
	}
	err = tx.QueryRow(`SELECT id FROM changes WHERE pursuit_id = ? AND name = ? AND planned = 1`, pursuitID, in.Change).Scan(&changeID)
	if errors.Is(err, sql.ErrNoRows) {
		return Run{}, refuse(ErrUnknownChange, "the pursuit %q has no planned change %q", in.Pursuit, in.Change)
	} else if err != nil {
		return Run{}, err
	}
	var revision int
	if err := tx.QueryRow(`SELECT max(r.n) FROM plan_revisions r JOIN plans p ON p.id = r.plan_id WHERE p.pursuit_id = ?`,
		pursuitID).Scan(&revision); err != nil {
		return Run{}, err
	}
	res, err := tx.Exec(`INSERT INTO runs (pursuit_id, change_id, plan_revision, level, state, started_at) VALUES (?, ?, ?, ?, ?, ?)`,
		pursuitID, changeID, revision, in.Level, StateWorking, stamp(tx.Now()))
	if err != nil {
		return Run{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Run{}, err
	}
	out, err := Lookup(tx, id)
	if err != nil {
		return Run{}, err
	}
	return out, event(tx, "run.created", out, map[string]any{"plan_revision": revision, "level": in.Level, "state": StateWorking})
}

// Result stores where the run's work ended up, with event run.result, and ends
// the run. A later result replaces the earlier one and keeps the end time. A
// result for a run that ended in error or was stopped is refused: a retry is a
// new run.
func Result(ctx context.Context, s work.Submitter, in ResultIn) (Run, error) {
	if err := need(field{"branch", &in.Branch}, field{"pr", &in.PR}); err != nil {
		return Run{}, err
	}
	sha, err := commit(in.Commit)
	if err != nil {
		return Run{}, err
	}
	var out Run
	err = s.Submit(ctx, func(tx *state.Tx) error {
		r, err := Lookup(tx, in.Run)
		if err != nil {
			return err
		}
		if !r.Ended.IsZero() && (r.State == StateError || r.State == StateStopped) {
			return refuse(ErrEnded, "the run %d %s; it takes no result: a retry is a new run", r.ID, ending(r, false))
		}
		if _, err := tx.Exec(`UPDATE runs SET branch = ?, commit_sha = ?, pr = ?, ended_at = coalesce(ended_at, ?) WHERE id = ?`,
			in.Branch, sha, in.PR, stamp(tx.Now()), r.ID); err != nil {
			return err
		}
		if out, err = Lookup(tx, r.ID); err != nil {
			return err
		}
		if err := event(tx, "run.result", out, map[string]any{"branch": in.Branch, "commit": sha, "pr": in.PR}); err != nil {
			return err
		}
		return gate(tx, out)
	})
	return out, err
}

// SetState stores the run's state, with event run.state. Only error ends the
// run, with its reason when given; any other state with a reason is refused,
// and so is stopped, which only Stop sets, and every state for an ended run.
// A stderr tail, when given, replaces the one kept, cut to its last TailMax
// bytes.
func SetState(ctx context.Context, s work.Submitter, in StateIn) (Run, error) {
	st := strings.TrimSpace(in.State)
	if !states[st] {
		return Run{}, refuse(ErrBadState, "the state %q is not working, blocked, done or error", in.State)
	}
	reason := strings.TrimSpace(in.Reason)
	if reason != "" && st != StateError {
		return Run{}, refuse(ErrBadReason, "a reason goes with the state error, not %q", st)
	}
	keep := tail(in.StderrTail)
	var out Run
	err := s.Submit(ctx, func(tx *state.Tx) error {
		r, err := Lookup(tx, in.Run)
		if err != nil {
			return err
		}
		if !r.Ended.IsZero() {
			return refuse(ErrEnded, "the run %d %s; it takes no further state", r.ID, ending(r, false))
		}
		var ended sql.NullString
		if st == StateError {
			ended = sql.NullString{String: stamp(tx.Now()), Valid: true}
		}
		fields := map[string]any{"state": st}
		q, args := `UPDATE runs SET state = ?, ended_at = ?`, []any{st, ended}
		if reason != "" {
			q, args = q+`, end_reason = ?`, append(args, reason)
			fields["reason"] = reason
		}
		if keep != "" {
			q, args = q+`, stderr_tail = ?`, append(args, keep)
			fields["stderr_tail"] = keep
		}
		if _, err := tx.Exec(q+` WHERE id = ?`, append(args, r.ID)...); err != nil {
			return err
		}
		if out, err = Lookup(tx, r.ID); err != nil {
			return err
		}
		return event(tx, "run.state", out, fields)
	})
	return out, err
}

// Outcome stores the harness's verdict on an acceptance item, with event
// run.outcome, and returns it with Stale worked out. It is stored even for a
// commit other than the run's latest result's, and on an ended run. A missing
// or blank vouched-by is refused.
func Outcome(ctx context.Context, s work.Submitter, in OutcomeIn) (Report, error) {
	if in.Item < 1 {
		return Report{}, refuse(ErrBadItem, "the item %d is not an acceptance item's place in the list, from 1", in.Item)
	}
	verdict := strings.TrimSpace(in.Verdict)
	if !verdicts[verdict] {
		return Report{}, refuse(ErrBadVerdict, "the verdict %q is not passed, failed or judged", in.Verdict)
	}
	sha, err := commit(in.Commit)
	if err != nil {
		return Report{}, err
	}
	who := strings.TrimSpace(in.VouchedBy)
	if who == "" {
		return Report{}, refuse(ErrNoVouch, "an outcome needs vouched_by: who vouches for the verdict")
	}
	return report(ctx, s, in.Run, KindOutcome, func(tx *state.Tx, r Run) (sql.Result, map[string]any, error) {
		res, err := tx.Exec(`INSERT INTO run_outcomes (run_id, item, verdict, commit_sha, vouched_by, at) VALUES (?, ?, ?, ?, ?, ?)`,
			r.ID, in.Item, verdict, sha, who, stamp(tx.Now()))
		return res, map[string]any{"item": in.Item, "verdict": verdict, "commit": sha, "vouched_by": who}, err
	}, func(r Run) Report { return Report{Stale: stale(r.Commit, sha)} })
}

// Ask stores a question the harness asks, with event run.ask.
func Ask(ctx context.Context, s work.Submitter, in AskIn) (Report, error) {
	if err := need(field{"question", &in.Question}); err != nil {
		return Report{}, err
	}
	return report(ctx, s, in.Run, KindAsk, func(tx *state.Tx, r Run) (sql.Result, map[string]any, error) {
		res, err := tx.Exec(`INSERT INTO run_asks (run_id, question, at) VALUES (?, ?, ?)`, r.ID, in.Question, stamp(tx.Now()))
		return res, map[string]any{"question": in.Question}, err
	}, nil)
}

// Call stores a call the harness made and why, with event run.call.
func Call(ctx context.Context, s work.Submitter, in CallIn) (Report, error) {
	if err := need(field{"choice", &in.Choice}, field{"reason", &in.Reason}); err != nil {
		return Report{}, err
	}
	return report(ctx, s, in.Run, KindCall, func(tx *state.Tx, r Run) (sql.Result, map[string]any, error) {
		res, err := tx.Exec(`INSERT INTO run_calls (run_id, choice, reason, at) VALUES (?, ?, ?, ?)`, r.ID, in.Choice, in.Reason, stamp(tx.Now()))
		return res, map[string]any{"choice": in.Choice, "reason": in.Reason}, err
	}, nil)
}

// Finding stores what a harness's check said, as the harness's word, with
// event run.finding.
func Finding(ctx context.Context, s work.Submitter, in FindingIn) (Report, error) {
	if err := need(field{"check", &in.Check}, field{"level", &in.Level}, field{"text", &in.Text}); err != nil {
		return Report{}, err
	}
	return report(ctx, s, in.Run, KindFinding, func(tx *state.Tx, r Run) (sql.Result, map[string]any, error) {
		res, err := tx.Exec(`INSERT INTO run_findings (run_id, check_name, level, text, said_by, at) VALUES (?, ?, ?, ?, ?, ?)`,
			r.ID, in.Check, in.Level, in.Text, SaidByHarness, stamp(tx.Now()))
		return res, map[string]any{"check": in.Check, "level": in.Level, "text": in.Text, "said_by": SaidByHarness}, err
	}, func(Run) Report { return Report{SaidBy: SaidByHarness} })
}

// report runs one report's command: it looks the run up, inserts the row and
// appends the event run.<kind>. base, when given, starts the reply.
func report(ctx context.Context, s work.Submitter, id int64, kind string,
	insert func(*state.Tx, Run) (sql.Result, map[string]any, error), base func(Run) Report) (Report, error) {
	var out Report
	err := s.Submit(ctx, func(tx *state.Tx) error {
		r, err := Lookup(tx, id)
		if err != nil {
			return err
		}
		res, fields, err := insert(tx, r)
		if err != nil {
			return err
		}
		if base != nil {
			out = base(r)
		}
		out.Run, out.Kind = r.ID, kind
		if out.ID, err = res.LastInsertId(); err != nil {
			return err
		}
		if err := event(tx, "run."+kind, r, fields); err != nil || kind != KindOutcome {
			return err
		}
		return gate(tx, r)
	})
	return out, err
}

// gate writes the run's gate intent, after the event of the write it follows.
func gate(tx *state.Tx, r Run) error {
	_, err := tx.Intent(GateKind, GatePayload{Run: r.ID, Store: tx.StoreDir(), Commit: r.Commit, Branch: r.Branch, Pursuit: r.Pursuit, Change: r.Change})
	return err
}

// stale reports whether an outcome for commit is stale on a run whose latest
// result is latest: there is a result and its commit differs.
func stale(latest, commit string) bool { return latest != "" && latest != commit }
