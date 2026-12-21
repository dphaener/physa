package needsyou

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/dphaener/physa/internal/state"
	"github.com/dphaener/physa/internal/state/needsyou/answerfile"
	staterun "github.com/dphaener/physa/internal/state/run"
	"github.com/dphaener/physa/internal/state/work"
)

// AnswerIn is a person's answer to an ask: the ask's number, the answer's
// text and By, the person. Nothing answers on a person's behalf.
type AnswerIn struct {
	Ask      int64
	Text, By string
}

// Answered is a stored answer: the ask with its text, the answer, who gave
// it and when, and the run as the answer left it. File is where the answer's
// file is written for the harness, empty when no file is written because the
// state has no store directory.
type Answered struct {
	Run    staterun.Run
	Ask    int64
	Asked  string
	Answer string
	By     string
	At     time.Time
	File   string
}

// Answer stores a person's answer to an ask, as one command: the answer, who
// gave it and when go on the ask, its Needs you item ends naming the person,
// the event run.answered is appended with the person, and the intent that
// writes the answer's file in the run's directory is written, unless the
// state has no store directory and so no run directory. When that was the
// run's last open ask and the run is blocked, the run's state becomes the one
// the harness last reported, working when it reported none. An answer is a
// person's act, not the run's progress. An empty text, nobody named, an
// unknown ask, an ask already answered (naming who answered and when) and an
// ask whose run has ended (naming how it ended) are refused, and nothing is
// stored.
func Answer(ctx context.Context, s work.Submitter, in AnswerIn) (Answered, error) {
	text, by := strings.TrimSpace(in.Text), strings.TrimSpace(in.By)
	if text == "" {
		return Answered{}, refuse(work.ErrNoText, "the answer to the ask %d has no text", in.Ask)
	}
	if by == "" {
		return Answered{}, refuse(work.ErrNoPerson, "a person must be named to answer the ask %d", in.Ask)
	}
	out := Answered{Ask: in.Ask, Answer: text, By: by}
	err := s.Submit(ctx, func(tx *state.Tx) error {
		var run int64
		var who, when string
		err := tx.QueryRow(`SELECT run_id, question, coalesce(answered_by, ''), coalesce(answered_at, '') FROM run_asks WHERE id = ?`, in.Ask).
			Scan(&run, &out.Asked, &who, &when)
		if errors.Is(err, sql.ErrNoRows) {
			return refuse(ErrUnknownAsk, "no ask has the id %d", in.Ask)
		} else if err != nil {
			return err
		}
		if when != "" {
			return refuse(ErrAnswered, "the ask %d was already answered by %s at %s", in.Ask, who, when)
		}
		r, err := staterun.Lookup(tx, run)
		if err != nil {
			return err
		}
		if !r.Ended.IsZero() {
			return refuse(staterun.ErrEnded, "the run %d %s; its ask %d can no longer be answered", r.ID, staterun.Ending(r, true), in.Ask)
		}
		out.At = tx.Now().UTC().Truncate(time.Second)
		at := stamp(out.At)
		if _, err := tx.Exec(`UPDATE run_asks SET answer = ?, answered_by = ?, answered_at = ? WHERE id = ?`, text, by, at, in.Ask); err != nil {
			return err
		}
		res, err := tx.Exec(`UPDATE needs_you SET done_at = ?, done_by = ? WHERE ask_id = ? AND kind = 'ask' AND done_at IS NULL`, at, by, in.Ask)
		if err != nil {
			return err
		}
		blocking, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if err := tx.Event(EventAnswered, "run", r.ID, by, map[string]any{
			"pursuit": r.Pursuit, "change": r.Change, "ask": in.Ask, "answer": text, "by": by}); err != nil {
			return err
		}
		if dir := tx.StoreDir(); dir != "" {
			if _, err := tx.Intent(answerfile.Kind, answerfile.Payload{Store: dir, Run: r.ID, Ask: in.Ask,
				Question: out.Asked, Answer: text, AnsweredBy: by, AnsweredAt: at}); err != nil {
				return err
			}
			out.File = filepath.Join(answerfile.Dir(dir, r.ID), answerfile.Name(in.Ask))
		}
		if out.Run, err = restore(ctx, tx, r, blocking > 0); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return Answered{}, err
	}
	return out, nil
}

// restore gives a blocked run the state the harness last reported, working
// when it reported none, once its last open ask is answered. It changes
// nothing when the answered ask was not open (it had no item, so it never
// blocked the run), when another ask is still open, when the run is not
// blocked, or when the harness itself last reported blocked. It returns the
// run as stored.
func restore(ctx context.Context, tx *state.Tx, r staterun.Run, blocking bool) (staterun.Run, error) {
	if !blocking || r.State != staterun.StateBlocked {
		return r, nil
	}
	if n, err := openAsks(tx, r.ID); err != nil || n > 0 {
		return r, err
	}
	to := staterun.StateWorking
	var last string
	if err := tx.QueryRow(`SELECT coalesce(reported_state, '') FROM runs WHERE id = ?`, r.ID).Scan(&last); err != nil {
		return r, err
	}
	if last != "" {
		to = last
	}
	if to == staterun.StateBlocked {
		return r, nil
	}
	return staterun.SetState(ctx, inTx{tx}, staterun.StateIn{Run: r.ID, State: to})
}
