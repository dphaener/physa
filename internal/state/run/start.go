package run

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/dphaener/physa/internal/state"
	"github.com/dphaener/physa/internal/state/work"
)

// The kinds a started run writes, which the engine's supervisor registers:
// the intent that starts the run's process, and the per-run timer that keeps
// the engine up while the run has not ended, set again every WatchEvery.
const (
	StartKind  = "run.start"
	WatchKind  = "run.watch"
	WatchEvery = 5 * time.Second
)

// StartPayload is the payload of a run's start intent and of its watch timer:
// the run, the store directory and the repo's root (its grandparent), the
// pursuit and change, the bound start, result and stop command lines, and the
// time with no progress after which the run is stalled. A payload stored
// without the stall time reads 0, the default.
type StartPayload struct {
	Run     int64         `json:"run"`
	Store   string        `json:"store"`
	Root    string        `json:"root"`
	Pursuit string        `json:"pursuit"`
	Change  string        `json:"change"`
	Start   string        `json:"start"`
	Result  string        `json:"result"`
	Stop    string        `json:"stop"`
	Stall   time.Duration `json:"stall,omitempty"`
}

// StartIn starts a run on the pursuit's planned change, at a level 0 to 3,
// with the harness binding's start, result and stop command lines and its
// stall time.
type StartIn struct {
	Pursuit, Change              string
	Level                        int
	StartCmd, ResultCmd, StopCmd string
	// Stall is the time with no progress after which the run is stalled, 0
	// for the default.
	Stall time.Duration
}

// StopIn stops a run, saying who stopped it.
type StopIn struct {
	Run int64
	By  string
}

// Start creates the run as Create does, with its refusals and its one event
// run.created, and in the same transaction writes the intent StartKind and
// sets the timer WatchKind, keyed by the run's number and due WatchEvery from
// now, both with the StartPayload. A missing start command is refused. If
// either kind is not registered the command fails and nothing is stored.
func Start(ctx context.Context, s work.Submitter, in StartIn) (Run, error) {
	if err := level(in.Level); err != nil {
		return Run{}, err
	}
	if err := need(field{"start command", &in.StartCmd}); err != nil {
		return Run{}, err
	}
	var out Run
	err := s.Submit(ctx, func(tx *state.Tx) (err error) {
		if out, err = create(tx, CreateIn{Pursuit: in.Pursuit, Change: in.Change, Level: in.Level}); err != nil {
			return err
		}
		p := StartPayload{Run: out.ID, Store: tx.StoreDir(), Pursuit: out.Pursuit, Change: out.Change,
			Start: in.StartCmd, Result: in.ResultCmd, Stop: in.StopCmd,
			Stall: in.Stall}
		if p.Store != "" {
			p.Root = filepath.Dir(filepath.Dir(p.Store))
		}
		if _, err := tx.Intent(StartKind, p); err != nil {
			return err
		}
		return tx.SetTimer(WatchKind, strconv.FormatInt(out.ID, 10), tx.Now().Add(WatchEvery), p)
	})
	if err != nil {
		return Run{}, err
	}
	return out, nil
}

// Stop ends a run in the state stopped, now, with the end reason "stopped by
// <by>" and event run.stopped. An empty by, an unknown run and a run that has
// already ended are refused, the last naming how it ended.
func Stop(ctx context.Context, s work.Submitter, in StopIn) (Run, error) {
	if err := need(field{"by", &in.By}); err != nil {
		return Run{}, err
	}
	var out Run
	err := s.Submit(ctx, func(tx *state.Tx) error {
		r, err := Lookup(tx, in.Run)
		if err != nil {
			return err
		}
		if !r.Ended.IsZero() {
			return refuse(ErrEnded, "the run %d %s; it cannot be stopped", r.ID, Ending(r, true))
		}
		reason := "stopped by " + in.By
		if _, err := tx.Exec(`UPDATE runs SET state = ?, ended_at = ?, end_reason = ? WHERE id = ?`,
			StateStopped, stamp(tx.Now()), reason, r.ID); err != nil {
			return err
		}
		if out, err = Lookup(tx, r.ID); err != nil {
			return err
		}
		return event(tx, "run.stopped", out, map[string]any{"state": StateStopped, "reason": reason})
	})
	return out, err
}

// Lost ends a run that has not ended as error with the reason, and event
// run.state with the fields an error set through SetState has. On a run that
// has already ended it does nothing and appends no event. It runs in the
// caller's transaction: an intent's Record or a timer's Fire.
func Lost(tx *state.Tx, id int64, reason string) error {
	r, err := Lookup(tx, id)
	if err != nil || !r.Ended.IsZero() {
		return err
	}
	fields := map[string]any{"state": StateError}
	q, args := `UPDATE runs SET state = ?, ended_at = ?`, []any{StateError, stamp(tx.Now())}
	if reason = strings.TrimSpace(reason); reason != "" {
		q, args = q+`, end_reason = ?`, append(args, reason)
		fields["reason"] = reason
	}
	if _, err := tx.Exec(q+` WHERE id = ?`, append(args, r.ID)...); err != nil {
		return err
	}
	if r, err = Lookup(tx, id); err != nil {
		return err
	}
	return event(tx, "run.state", r, fields)
}

// StartPending reports whether a start intent for the run is still pending:
// neither done nor failed for good. It only reads, in the caller's
// transaction.
func StartPending(tx *state.Tx, id int64) (bool, error) {
	var n int
	err := tx.QueryRow(`SELECT count(*) FROM intents WHERE kind = ? AND state = 'pending' AND json_extract(payload, '$.run') = ?`,
		StartKind, id).Scan(&n)
	return n > 0, err
}
