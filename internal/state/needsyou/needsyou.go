// Package needsyou puts what a run needs from a person into Needs you and
// takes a person's answer back: asks, stalled runs and runs ended in error,
// each written in the transaction of the write that caused it. It wraps the
// commands of internal/state/run, so every caller that writes a run calls
// this package: an ask blocks its run until a person answers, a run's end
// ends the items that waited on it, and only Answer, with a person named,
// stores an answer.
package needsyou

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/dphaener/physa/internal/state"
	staterun "github.com/dphaener/physa/internal/state/run"
	"github.com/dphaener/physa/internal/state/work"
)

// The kinds of Needs you item this package writes: an ask from a run, a run
// that stalled, and a run that ended in error.
const (
	KindAsk   = "ask"
	KindStall = "stall"
	KindError = "error"
)

// The events this package appends beside the run's own: a person's answer,
// and progress a run made that changed nothing else (a state reported again
// while an ask is open).
const (
	EventAnswered = "run.answered"
	EventProgress = "run.progress"
)

// The kinds of Refusal this package adds to the run's and work's. Each is a
// *work.Refusal, so the API replies bad_request with its message.
var (
	ErrUnknownAsk = errors.New("unknown ask")
	ErrAnswered   = errors.New("ask already answered")
)

func refuse(kind error, format string, args ...any) error {
	return &work.Refusal{Kind: kind, Msg: fmt.Sprintf(format, args...)}
}

// inTx is a work.Submitter that runs a command on a transaction that is
// already open, so a command of internal/state/run and the items it causes
// are one transaction with that command's own event.
type inTx struct{ tx *state.Tx }

func (s inTx) Submit(_ context.Context, c state.Command) error { return c(s.tx) }

// stamp writes a time as whole-second RFC 3339 in UTC, as runs are stamped.
func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// live reports whether the run exists and has not ended. It only reads, so
// the run's own command still makes every refusal.
func live(tx *state.Tx, run int64) (bool, error) {
	var n int
	err := tx.QueryRow(`SELECT count(*) FROM runs WHERE id = ? AND ended_at IS NULL`, run).Scan(&n)
	return n > 0, err
}

// whose is what an item needs of its run: the pursuit, the change, the
// pursuit's person, who is the one waited on, whether the pursuit is driven,
// and whether the change is over: landed, or no longer in the plan.
type whose struct {
	pursuit, change int64
	person          string
	driven, over    bool
}

func of(tx *state.Tx, run int64) (whose, error) {
	var w whose
	err := tx.QueryRow(`SELECT r.pursuit_id, r.change_id, pu.person, pu.driven_at IS NOT NULL, c.state = 'landed' OR c.planned = 0
		FROM runs r JOIN pursuits pu ON pu.id = r.pursuit_id JOIN changes c ON c.id = r.change_id WHERE r.id = ?`, run).
		Scan(&w.pursuit, &w.change, &w.person, &w.driven, &w.over)
	return w, err
}

// add writes one open item of the kind for the run, waiting on the pursuit's
// person. ask is the ask an ask item is about, 0 for the other kinds.
func add(tx *state.Tx, w whose, kind string, run, ask int64, text string) error {
	var askID any // NULL unless the item is about an ask
	if ask != 0 {
		askID = ask
	}
	_, err := tx.Exec(`INSERT INTO needs_you (person, kind, pursuit_id, change_id, run_id, ask_id, text, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		w.person, kind, w.pursuit, w.change, run, askID, text, stamp(tx.Now()))
	return err
}

// openAsks counts the run's open asks. An ask is open exactly when its item
// is: an ask stored before Needs you took asks has no item and never blocks.
func openAsks(tx *state.Tx, run int64) (int, error) {
	var n int
	err := tx.QueryRow(`SELECT count(*) FROM needs_you WHERE run_id = ? AND kind = 'ask' AND done_at IS NULL`, run).Scan(&n)
	return n, err
}

// progress stamps the run's last report with the transaction's time, and
// reports whether the stamp moved: within one second it does not.
func progress(tx *state.Tx, run int64) (bool, error) {
	res, err := tx.Exec(`UPDATE runs SET progress_at = ?1 WHERE id = ?2 AND progress_at IS NOT ?1`, stamp(tx.Now()), run)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ended is what a run's end does to Needs you, in the transaction that ended
// it: the run's open ask and stall items end with nobody named, the asks
// staying unanswered on the run's record, and a run that ended in error gets
// its one error item. A stopped run and a run with a result get none, and
// neither does one whose change is over: landing or leaving the plan ends a
// change's error items, so one added after that would wait for good.
func ended(tx *state.Tx, r staterun.Run) error {
	if _, err := tx.Exec(`UPDATE needs_you SET done_at = ? WHERE run_id = ? AND kind IN ('ask', 'stall') AND done_at IS NULL`,
		stamp(tx.Now()), r.ID); err != nil {
		return err
	}
	if r.State != staterun.StateError {
		return nil
	}
	var had int
	if err := tx.QueryRow(`SELECT count(*) FROM needs_you WHERE run_id = ? AND kind = 'error'`, r.ID).Scan(&had); err != nil || had > 0 {
		return err
	}
	w, err := of(tx, r.ID)
	if err != nil || w.over {
		return err
	}
	text := fmt.Sprintf("the run %d of the change %q ended in error", r.ID, r.Pursuit+"/"+r.Change)
	if r.EndReason != "" {
		text += ": " + r.EndReason
	}
	again := fmt.Sprintf("physa run start %s %s", r.Pursuit, r.Change)
	if w.driven {
		again = fmt.Sprintf("physa pursuit drive %s --again %s", r.Pursuit, r.Change)
	}
	return add(tx, w, KindError, r.ID, 0, text+"; to run it again: "+again)
}

// later ends the open error items of earlier runs of the new run's change,
// with nobody named: the change is being run again, so nobody is waited on
// for those runs any more.
func later(tx *state.Tx, r staterun.Run) error {
	_, err := tx.Exec(`UPDATE needs_you SET done_at = ? WHERE kind = 'error' AND done_at IS NULL AND run_id <> ?
		AND change_id = (SELECT change_id FROM runs WHERE id = ?)`, stamp(tx.Now()), r.ID, r.ID)
	return err
}

// Create is the run's Create, and then ends the open error items of earlier
// runs of the same change. The run's command comes first, so a refused
// Create writes nothing.
func Create(ctx context.Context, s work.Submitter, in staterun.CreateIn) (staterun.Run, error) {
	var out staterun.Run
	err := s.Submit(ctx, func(tx *state.Tx) (err error) {
		if out, err = staterun.Create(ctx, inTx{tx}, in); err != nil {
			return err
		}
		return later(tx, out)
	})
	if err != nil {
		return staterun.Run{}, err
	}
	return out, nil
}

// Start is the run's Start, and then ends the open error items of earlier
// runs of the same change. The run's command comes first and refuses before
// it writes, so a refused Start writes nothing, even on a transaction its
// caller goes on with.
func Start(ctx context.Context, s work.Submitter, in staterun.StartIn) (staterun.Run, error) {
	var out staterun.Run
	err := s.Submit(ctx, func(tx *state.Tx) (err error) {
		if out, err = staterun.Start(ctx, inTx{tx}, in); err != nil {
			return err
		}
		return later(tx, out)
	})
	if err != nil {
		return staterun.Run{}, err
	}
	return out, nil
}
