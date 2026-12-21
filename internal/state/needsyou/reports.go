package needsyou

import (
	"context"
	"strings"
	"unicode/utf8"

	"github.com/dphaener/physa/internal/state"
	staterun "github.com/dphaener/physa/internal/state/run"
	"github.com/dphaener/physa/internal/state/work"
)

// Asked is a stored ask. Waits says whether a person is waited on: the run
// had not ended, so it is blocked and the ask is in Needs you. An ask on an
// ended run is stored on the run's record and waits for nobody.
type Asked struct {
	staterun.Report
	Waits bool
}

// Ask stores the ask as the run's Ask does. On a run that has not ended it
// also, in the same transaction, sets the run blocked when it is not blocked
// already, adds one ask item for the pursuit's person with the ask's text,
// and stamps the run's progress. On an ended run the ask is stored only.
func Ask(ctx context.Context, s work.Submitter, in staterun.AskIn) (Asked, error) {
	var out Asked
	err := s.Submit(ctx, func(tx *state.Tx) error {
		was, err := live(tx, in.Run)
		if err != nil {
			return err
		}
		if out.Report, err = staterun.Ask(ctx, inTx{tx}, in); err != nil || !was {
			return err
		}
		r, err := staterun.Lookup(tx, in.Run)
		if err != nil {
			return err
		}
		if r.State != staterun.StateBlocked {
			if _, err := staterun.SetState(ctx, inTx{tx}, staterun.StateIn{Run: r.ID, State: staterun.StateBlocked}); err != nil {
				return err
			}
		}
		w, err := of(tx, r.ID)
		if err != nil {
			return err
		}
		var text string // as the run's command stored it
		if err := tx.QueryRow(`SELECT question FROM run_asks WHERE id = ?`, out.ID).Scan(&text); err != nil {
			return err
		}
		if err := add(tx, w, KindAsk, r.ID, out.ID, text); err != nil {
			return err
		}
		out.Waits = true
		_, err = progress(tx, r.ID)
		return err
	})
	if err != nil {
		return Asked{}, err
	}
	return out, nil
}

// report runs one of the run's report commands and, when the run had not
// ended, stamps its progress in the same transaction.
func report(ctx context.Context, s work.Submitter, run int64, do func(work.Submitter) (staterun.Report, error)) (staterun.Report, error) {
	var out staterun.Report
	err := s.Submit(ctx, func(tx *state.Tx) error {
		was, err := live(tx, run)
		if err != nil {
			return err
		}
		if out, err = do(inTx{tx}); err != nil || !was {
			return err
		}
		_, err = progress(tx, run)
		return err
	})
	if err != nil {
		return staterun.Report{}, err
	}
	return out, nil
}

// Call is the run's Call, and the run's progress.
func Call(ctx context.Context, s work.Submitter, in staterun.CallIn) (staterun.Report, error) {
	return report(ctx, s, in.Run, func(s work.Submitter) (staterun.Report, error) { return staterun.Call(ctx, s, in) })
}

// Finding is the run's Finding, and the run's progress.
func Finding(ctx context.Context, s work.Submitter, in staterun.FindingIn) (staterun.Report, error) {
	return report(ctx, s, in.Run, func(s work.Submitter) (staterun.Report, error) { return staterun.Finding(ctx, s, in) })
}

// Outcome is the run's Outcome, and the run's progress.
func Outcome(ctx context.Context, s work.Submitter, in staterun.OutcomeIn) (staterun.Report, error) {
	return report(ctx, s, in.Run, func(s work.Submitter) (staterun.Report, error) { return staterun.Outcome(ctx, s, in) })
}

// tail keeps the last staterun.TailMax bytes of s, starting on a whole
// character, as the run's command cuts a stderr tail.
func tail(s string) string {
	if len(s) <= staterun.TailMax {
		return s
	}
	s = s[len(s)-staterun.TailMax:]
	for len(s) > 0 && !utf8.RuneStart(s[0]) {
		s = s[1:]
	}
	return s
}

// SetState takes a state the harness reports. It refuses what the run's
// SetState refuses, with the same kinds and words, before anything else. An
// error ends the run through the run's command, and the end adds the run's
// error item. Working, blocked or done is stored as the state the harness
// last reported and stamps the run's progress. With no open ask it is then
// the run's command. With an open ask the run stays blocked: a reported state
// that differs from the last one reported appends the event run.state with
// the reported state and "kept": "blocked"; the same state reported again
// appends no run.state, and when it moved the progress stamp or brought a
// stderr tail it appends run.progress, since the state takes no change
// without its event. A stderr tail is stored either way, cut as the run's
// command cuts it. The run is returned as stored.
func SetState(ctx context.Context, s work.Submitter, in staterun.StateIn) (staterun.Run, error) {
	st := strings.TrimSpace(in.State)
	switch st {
	case staterun.StateWorking, staterun.StateBlocked, staterun.StateDone, staterun.StateError:
	default:
		return staterun.Run{}, refuse(staterun.ErrBadState, "the state %q is not working, blocked, done or error", in.State)
	}
	if strings.TrimSpace(in.Reason) != "" && st != staterun.StateError {
		return staterun.Run{}, refuse(staterun.ErrBadReason, "a reason goes with the state error, not %q", st)
	}
	var out staterun.Run
	err := s.Submit(ctx, func(tx *state.Tx) error {
		r, err := staterun.Lookup(tx, in.Run)
		if err != nil {
			return err
		}
		if !r.Ended.IsZero() {
			return refuse(staterun.ErrEnded, "the run %d %s; it takes no further state", r.ID, staterun.Ending(r, false))
		}
		stamped, err := progress(tx, r.ID)
		if err != nil {
			return err
		}
		if st == staterun.StateError {
			if out, err = staterun.SetState(ctx, inTx{tx}, in); err != nil {
				return err
			}
			return ended(tx, out)
		}
		var last string
		if err := tx.QueryRow(`SELECT coalesce(reported_state, '') FROM runs WHERE id = ?`, r.ID).Scan(&last); err != nil {
			return err
		}
		if st != last {
			if _, err := tx.Exec(`UPDATE runs SET reported_state = ? WHERE id = ?`, st, r.ID); err != nil {
				return err
			}
		}
		if n, err := openAsks(tx, r.ID); err != nil {
			return err
		} else if n == 0 {
			out, err = staterun.SetState(ctx, inTx{tx}, in)
			return err
		}
		fields := map[string]any{"pursuit": r.Pursuit, "change": r.Change, "state": st, "kept": staterun.StateBlocked}
		keep := tail(in.StderrTail)
		if keep != "" {
			if _, err := tx.Exec(`UPDATE runs SET stderr_tail = ? WHERE id = ?`, keep, r.ID); err != nil {
				return err
			}
			fields["stderr_tail"] = keep
		}
		switch {
		case st != last:
			err = tx.Event("run.state", "run", r.ID, "", fields)
		case stamped || keep != "":
			err = tx.Event(EventProgress, "run", r.ID, "", fields)
		}
		if err != nil {
			return err
		}
		out, err = staterun.Lookup(tx, r.ID)
		return err
	})
	if err != nil {
		return staterun.Run{}, err
	}
	return out, nil
}

// Result is the run's Result. A first result is the run's progress and its
// end, so the same transaction ends the run's open ask and stall items.
func Result(ctx context.Context, s work.Submitter, in staterun.ResultIn) (staterun.Run, error) {
	var out staterun.Run
	err := s.Submit(ctx, func(tx *state.Tx) error {
		was, err := live(tx, in.Run)
		if err != nil {
			return err
		}
		if out, err = staterun.Result(ctx, inTx{tx}, in); err != nil || !was {
			return err
		}
		if _, err := progress(tx, out.ID); err != nil {
			return err
		}
		return ended(tx, out)
	})
	if err != nil {
		return staterun.Run{}, err
	}
	return out, nil
}

// Stop is the run's Stop, and the same transaction ends the run's open ask
// and stall items. A stopped run adds no item.
func Stop(ctx context.Context, s work.Submitter, in staterun.StopIn) (staterun.Run, error) {
	var out staterun.Run
	err := s.Submit(ctx, func(tx *state.Tx) (err error) {
		if out, err = staterun.Stop(ctx, inTx{tx}, in); err != nil {
			return err
		}
		return ended(tx, out)
	})
	if err != nil {
		return staterun.Run{}, err
	}
	return out, nil
}

// Lost is the run's Lost, in the caller's transaction: an intent's Record or
// a timer's Fire. When it ended the run, the run's open ask and stall items
// end and the run gets its error item. On a run that had already ended it
// does nothing.
func Lost(tx *state.Tx, id int64, reason string) error {
	was, err := live(tx, id)
	if err != nil {
		return err
	}
	if err := staterun.Lost(tx, id, reason); err != nil || !was {
		return err
	}
	r, err := staterun.Lookup(tx, id)
	if err != nil {
		return err
	}
	return ended(tx, r)
}
