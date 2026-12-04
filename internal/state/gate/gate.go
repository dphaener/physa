package gate

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/dphaener/physa/internal/forge"
	"github.com/dphaener/physa/internal/history"
	"github.com/dphaener/physa/internal/state"
	staterun "github.com/dphaener/physa/internal/state/run"
	"github.com/dphaener/physa/internal/state/work"
	"github.com/dphaener/physa/internal/vcs"
	"github.com/dphaener/physa/internal/vcs/git"
)

// StatusKind is the intent that sends a stored verdict to the forge, and
// StatusContext the context of the commit status it sets there. A team that
// wants the hold requires that status in its branch protection.
const (
	StatusKind    = "run.status"
	StatusContext = "physa/record"
)

// What the commit status says when the record is complete, the forge's limit
// on a description, the trailer that names a commit's change, and what a
// reader sees while the latest result's verdict is not decided.
const (
	completeText  = "The record is complete."
	descMax       = 140
	changeKey     = "Change"
	undecidedText = "not decided yet for the latest result"
)

// Repo is what the gate reads from version control: the commit a ref names,
// whether one commit is part of another's history, and the newest commit
// carrying a trailer. vcs.Repo satisfies it.
type Repo interface {
	Resolve(ctx context.Context, ref string) (id string, ok bool)
	IsAncestor(ctx context.Context, a, b string) bool
	Trailer(ctx context.Context, ref, key string) (vcs.Change, bool, error)
}

// ReadFacts reads the commit's facts for a result's commit and branch: whether
// the commit is in the repository, whether it is on the branch (it is the tip
// of, or part of the history of, the local branch or origin's, whichever
// resolve), and the values of its own Change: trailer. It only reads what the
// repository already holds, and never fetches. A commit that is not there has
// no other facts.
func ReadFacts(ctx context.Context, repo Repo, commit, branch string) (Facts, error) {
	f := Facts{Refs: BranchRefs(branch), Changes: []string{}}
	if _, ok := repo.Resolve(ctx, commit); !ok {
		return f, ctx.Err()
	}
	f.Found = true
	for _, ref := range f.Refs {
		tip, ok := repo.Resolve(ctx, ref)
		if !ok {
			continue
		}
		f.Resolved = true
		f.OnBranch = f.OnBranch || repo.IsAncestor(ctx, commit, tip)
	}
	// Trailer gives the newest commit reachable that carries the key: the
	// trailer is the result's own only when that commit is the result's.
	c, ok, err := repo.Trailer(ctx, commit, changeKey)
	if err != nil {
		return f, fmt.Errorf("read the commit's trailers: %w", err)
	}
	if ok && c.ID == commit {
		f.Changes = history.Trailers(c.Message, changeKey)
	}
	return f, ctx.Err()
}

// read is a gate intent's result: the commit's facts, tagged with the commit
// and branch they were read for, so Record can tell facts for an older result
// from facts for the run's latest.
type read struct {
	Commit string `json:"commit"`
	Branch string `json:"branch"`
	Facts  Facts  `json:"facts"`
}

// statusIn is a status intent's payload: the store directory, the commit the
// status goes on, its state and its description.
type statusIn struct {
	Store       string `json:"store"`
	Commit      string `json:"commit"`
	State       string `json:"state"`
	Description string `json:"description"`
}

// Options returns the gate's two intent kinds, to pass in state.Options:
// run.gate, which internal/state/run writes with every result and outcome, and
// run.status, which the gate writes with every verdict it stores for a
// result. env is the environment git runs in. newForge gives the forge of a
// repo root; nil, a nil forge or a forge that sets no commit status means no
// status is sent.
func Options(env []string, newForge func(root string) forge.Forge) []state.IntentKind {
	return []state.IntentKind{{
		Name:   staterun.GateKind,
		Repeat: "The gate only reads version control, and its Record decides the verdict from the store's own latest state, so carrying it out twice stores the same verdict.",
		Check:  checkGate,
		Do:     func(ctx context.Context, in state.Intent) (string, error) { return doGate(ctx, in, env) },
		Record: recordGate,
	}, {
		Name:   StatusKind,
		Repeat: "Setting the same commit status twice leaves the same status on the commit.",
		Check:  checkStatus,
		Do:     func(ctx context.Context, in state.Intent) (string, error) { return doStatus(ctx, in, newForge) },
	}}
}

func checkGate(payload json.RawMessage) error {
	var p staterun.GatePayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return err
	}
	if p.Run <= 0 || p.Store == "" {
		return errors.New("a run's gate needs its run and the store directory")
	}
	return nil
}

func checkStatus(payload json.RawMessage) error {
	var p statusIn
	if err := json.Unmarshal(payload, &p); err != nil {
		return err
	}
	if p.Store == "" || p.Commit == "" || (p.State != forge.StateSuccess && p.State != forge.StatePending) {
		return errors.New("a commit status needs the store directory, a commit and the state success or pending")
	}
	return nil
}

// doGate is the gate intent's Do, run with no transaction open. The repo root
// is the store directory's grandparent (.git/physa, design 03 section 18).
// With no commit in the payload it reads nothing. A root that is not under
// version control holds no commit, which is a fact; any other failure of
// version control fails the intent, so it is tried again. Git runs in env.
func doGate(ctx context.Context, in state.Intent, env []string) (string, error) {
	var p staterun.GatePayload
	if err := json.Unmarshal(in.Payload, &p); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	out := read{Commit: p.Commit, Branch: p.Branch, Facts: Facts{Refs: BranchRefs(p.Branch), Changes: []string{}}}
	if p.Commit != "" {
		root := filepath.Dir(filepath.Dir(p.Store))
		repo, err := git.Open(ctx, root, env)
		switch {
		case errors.Is(err, vcs.ErrNotRepo):
		case err != nil:
			return "", fmt.Errorf("open the repo at %s: %w", root, err)
		default:
			if out.Facts, err = ReadFacts(ctx, repo, p.Commit, p.Branch); err != nil {
				return "", fmt.Errorf("read version control: %w", err)
			}
		}
	}
	body, err := json.Marshal(out)
	return string(body), err
}

// recordGate is the gate intent's Record, in the transaction of its
// intent.done. It decides from the run as that transaction has it, never from
// the payload: a run that ended in error or was stopped loses any stored
// verdict; facts read for a commit or branch that is no longer the run's
// latest result store nothing, since the later result wrote its own intent,
// which keeps an older decision from overwriting a newer one; otherwise the
// verdict is stored on the run with event run.verdict and, when the run has a
// result, the status intent is written.
func recordGate(tx *state.Tx, in state.Intent, result string) error {
	var p staterun.GatePayload
	var got read
	if err := json.Unmarshal(in.Payload, &p); err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(result), &got); err != nil {
		return err
	}
	r, err := staterun.Lookup(tx, p.Run)
	if err != nil {
		return err
	}
	if over(r) {
		return clearVerdict(tx, r)
	}
	if got.Commit != r.Commit || got.Branch != r.Branch {
		return nil
	}
	input, err := record(tx, r)
	if err != nil {
		return err
	}
	input.Facts = got.Facts
	v := Decide(input)
	if err := storeVerdict(tx, r, v); err != nil {
		return err
	}
	if r.Commit == "" {
		return nil
	}
	return writeStatus(tx, r.Commit, v)
}

// over reports whether the run ended in error or was stopped: such a run has
// no verdict.
func over(r staterun.Run) bool {
	return !r.Ended.IsZero() && (r.State == staterun.StateError || r.State == staterun.StateStopped)
}

// record reads what Decide needs from the store: the acceptance items of the
// run's recorded plan revision, the run's outcomes in the order stored, its
// latest result and the change's name. The facts are the caller's to add.
func record(tx *state.Tx, r staterun.Run) (Input, error) {
	in := Input{Items: []int{}, Outcomes: []Outcome{}, Commit: r.Commit, Branch: r.Branch, Change: r.Pursuit + "/" + r.Change}
	c, err := staterun.Recorded(tx, r)
	if err != nil {
		return in, err
	}
	for i := range c.Acceptance {
		in.Items = append(in.Items, i+1)
	}
	rows, err := tx.Query(`SELECT item, verdict, commit_sha, vouched_by FROM run_outcomes WHERE run_id = ? ORDER BY id`, r.ID)
	if err != nil {
		return in, err
	}
	defer rows.Close()
	for rows.Next() {
		var o Outcome
		if err := rows.Scan(&o.Item, &o.Verdict, &o.Commit, &o.VouchedBy); err != nil {
			return in, err
		}
		in.Outcomes = append(in.Outcomes, o)
	}
	return in, rows.Err()
}

// storeVerdict writes the verdict on the run, for the run's latest result's
// commit (NULL with no result), with event run.verdict.
func storeVerdict(tx *state.Tx, r staterun.Run, v Verdict) error {
	reasons, err := json.Marshal(v.Reasons)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE runs SET verdict = ?, verdict_commit = ?, verdict_reasons = ?, verdict_at = ? WHERE id = ?`,
		v.Verdict, sql.NullString{String: r.Commit, Valid: r.Commit != ""}, string(reasons), tx.Now().UTC().Format(time.RFC3339), r.ID); err != nil {
		return fmt.Errorf("store the verdict of run %d: %w", r.ID, err)
	}
	return tx.Event("run.verdict", "run", r.ID, "", map[string]any{
		"pursuit": r.Pursuit, "change": r.Change, "verdict": v.Verdict, "commit": r.Commit, "reasons": v.Reasons})
}

// clearVerdict removes the stored verdict of a run that ended in error or was
// stopped, with event run.verdict saying none. A run with none stored is left
// as it is, with no event.
func clearVerdict(tx *state.Tx, r staterun.Run) error {
	res, err := tx.Exec(`UPDATE runs SET verdict = NULL, verdict_commit = NULL, verdict_reasons = NULL, verdict_at = NULL WHERE id = ? AND verdict IS NOT NULL`, r.ID)
	if err != nil {
		return fmt.Errorf("clear the verdict of run %d: %w", r.ID, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	return tx.Event("run.verdict", "run", r.ID, "", map[string]any{
		"pursuit": r.Pursuit, "change": r.Change, "verdict": None, "commit": "", "reasons": []Reason{}})
}

// writeStatus writes the status intent for the verdict just stored: success
// when ready, pending with the first reason's text when held. A status still
// waiting to be sent for the same commit is ended first, in the same
// transaction: it says an older verdict, and tried again after this one it
// would leave the commit saying what is no longer true.
func writeStatus(tx *state.Tx, commit string, v Verdict) error {
	p := statusIn{Store: tx.StoreDir(), Commit: commit, State: forge.StateSuccess, Description: completeText}
	if v.Verdict != Ready {
		p.State, p.Description = forge.StatePending, "The record is not complete."
		if len(v.Reasons) > 0 {
			p.Description = cut(v.Reasons[0].Text, descMax)
		}
	}
	if err := endOlder(tx, p.Store, commit); err != nil {
		return fmt.Errorf("end the older status of commit %s: %w", short(commit), err)
	}
	_, err := tx.Intent(StatusKind, p)
	return err
}

// endOlder marks done the status intents of the store and commit still
// pending, each with its own intent.done event saying a later verdict
// replaced it, as every state change appends its event (03 section 5).
func endOlder(tx *state.Tx, store, commit string) error {
	rows, err := tx.Query(`SELECT id, attempts FROM intents
		WHERE kind = ? AND state = 'pending' AND json_extract(payload, '$.store') = ? AND json_extract(payload, '$.commit') = ? ORDER BY id`,
		StatusKind, store, commit)
	if err != nil {
		return err
	}
	type older struct{ id, attempts int64 }
	var ended []older
	for rows.Next() {
		var o older
		if err := rows.Scan(&o.id, &o.attempts); err != nil {
			return errors.Join(err, rows.Close())
		}
		ended = append(ended, o)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, o := range ended {
		if _, err := tx.Exec(`UPDATE intents SET state = 'done', result = ?, done_at = ? WHERE id = ?`,
			replacedText, tx.Now().UTC().Format(intentStamp), o.id); err != nil {
			return err
		}
		if err := tx.Event("intent.done", "intent", o.id, "", map[string]any{
			"kind": StatusKind, "attempts": o.attempts, "result": replacedText}); err != nil {
			return err
		}
	}
	return nil
}

// replacedText is the result of a status intent a later verdict replaced.
const replacedText = "not sent: a later verdict for the commit replaced it"

// intentStamp is the format of the intents table's times (internal/state).
const intentStamp = "2006-01-02T15:04:05.000Z"

// cut keeps at most max characters of s, never splitting one.
func cut(s string, max int) string {
	if r := []rune(s); len(r) > max {
		return string(r[:max])
	}
	return s
}

// What a status intent's result says.
const (
	sent    = "sent"
	notSent = "not sent: no forge that sets a commit status"
)

// doStatus is the status intent's Do, run with no transaction open: it sets
// the commit status physa/record on the payload's commit, through the forge of
// the repo root, and calls nothing else on the forge. With no forge, or one
// that sets no commit status, it sends nothing and is done. The forge's
// failure fails the intent, so its backoff tries it again; the stored verdict
// is not its to touch.
func doStatus(ctx context.Context, in state.Intent, newForge func(string) forge.Forge) (string, error) {
	var p statusIn
	if err := json.Unmarshal(in.Payload, &p); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if newForge == nil {
		return notSent, nil
	}
	statuses, ok := newForge(filepath.Dir(filepath.Dir(p.Store))).(forge.Statuses)
	if !ok {
		return notSent, nil
	}
	if err := statuses.SetStatus(ctx, p.Commit, forge.Status{Context: StatusContext, State: p.State, Description: p.Description}); err != nil {
		return "", fmt.Errorf("set the commit status %s on %s: %w", StatusContext, short(p.Commit), err)
	}
	return sent, nil
}

// View is what a reader sees for a run: the verdict (ready, held, or none for
// a run that ended in error or was stopped), the commit it is for when there
// is one, and what holds the change; Reasons is empty, never nil.
type View struct {
	Verdict string   `json:"verdict"`
	Commit  string   `json:"commit,omitempty"`
	Reasons []Reason `json:"reasons"`
}

// Show returns what a reader sees for the run, as Seen does, in one read of
// the store. An unknown run is refused.
func Show(ctx context.Context, s work.Submitter, run int64) (View, error) {
	var out View
	err := s.Submit(ctx, func(tx *state.Tx) error {
		r, err := staterun.Lookup(tx, run)
		if err != nil {
			return err
		}
		out, err = Seen(tx, r)
		return err
	})
	if err != nil {
		return View{}, err
	}
	return out, nil
}

// Seen returns what a reader sees for the run r, in the caller's transaction,
// from the store alone: it never calls version control. A run that ended in
// error or was stopped shows none. A run with no result is held for that,
// with the stored reasons when a verdict was stored for no commit. A run whose
// stored verdict is for its latest result's commit shows it. A run with a
// result newer than the stored verdict, or none stored yet, is held as not
// decided yet: a verdict for another commit is never shown.
func Seen(tx *state.Tx, r staterun.Run) (View, error) {
	if over(r) {
		return View{Verdict: None, Reasons: []Reason{}}, nil
	}
	var verdict, commit, stored sql.NullString
	if err := tx.QueryRow(`SELECT verdict, verdict_commit, verdict_reasons FROM runs WHERE id = ?`, r.ID).Scan(&verdict, &commit, &stored); err != nil {
		return View{}, err
	}
	reasons := []Reason{}
	if verdict.Valid && stored.String != "" {
		if err := json.Unmarshal([]byte(stored.String), &reasons); err != nil {
			return View{}, fmt.Errorf("run %d: read the stored reasons: %w", r.ID, err)
		}
	}
	switch {
	case r.Commit == "" && verdict.Valid && commit.String == "" && len(reasons) > 0:
		return View{Verdict: Held, Reasons: reasons}, nil
	case r.Commit == "":
		return View{Verdict: Held, Reasons: Decide(Input{}).Reasons}, nil
	case verdict.Valid && commit.String == r.Commit:
		if reasons == nil {
			reasons = []Reason{}
		}
		return View{Verdict: verdict.String, Commit: r.Commit, Reasons: reasons}, nil
	}
	return View{Verdict: Held, Commit: r.Commit, Reasons: []Reason{{Kind: Undecided, Text: undecidedText}}}, nil
}
