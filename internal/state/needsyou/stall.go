package needsyou

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/dphaener/physa/internal/binding"
	"github.com/dphaener/physa/internal/state"
	staterun "github.com/dphaener/physa/internal/state/run"
)

// DefaultStall is the time a run may make no progress before it is stalled,
// for a binding that sets none: binding's, so the engine and the harness check
// read one value.
const DefaultStall = binding.DefaultStall

// The events Watch appends: a run that made no progress for its stall time,
// and a stalled run that made progress again.
const (
	EventStalled   = "run.stalled"
	EventUnstalled = "run.unstalled"
)

// Watch is what the watch timer does on each firing, on its transaction. For a
// run that has not ended, progress is the latest of its start, its last report
// (progress_at) and lastOutput, the last time it wrote to its terminal (the
// zero time when it has not). A run with an open stall item whose progress is
// after the item was raised has its item ended, with nobody named. A run with
// no open stall item whose progress is stall or more behind the transaction's
// time (0 meaning DefaultStall) gets one stall item for the pursuit's person.
// It stops and ends nothing, and an ended run is left alone; an unknown run
// is an error. It reads and writes only the transaction: no file, no process,
// no wall clock.
func Watch(tx *state.Tx, run int64, lastOutput time.Time, stall time.Duration) error {
	if stall <= 0 {
		stall = DefaultStall
	}
	r, err := staterun.Lookup(tx, run)
	if err != nil {
		return err
	}
	if !r.Ended.IsZero() {
		return nil
	}
	last := r.Started
	var reported string
	if err := tx.QueryRow(`SELECT coalesce(progress_at, '') FROM runs WHERE id = ?`, run).Scan(&reported); err != nil {
		return err
	}
	if reported != "" {
		t, err := time.Parse(time.RFC3339, reported)
		if err != nil {
			return err
		}
		if t.After(last) {
			last = t
		}
	}
	if lastOutput.After(last) {
		last = lastOutput
	}
	var item int64
	var raised string
	err = tx.QueryRow(`SELECT id, created_at FROM needs_you WHERE run_id = ? AND kind = 'stall' AND done_at IS NULL ORDER BY id LIMIT 1`, run).Scan(&item, &raised)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil {
		at, err := time.Parse(time.RFC3339, raised)
		if err != nil {
			return err
		}
		if !last.After(at) {
			return nil
		}
		if _, err := tx.Exec(`UPDATE needs_you SET done_at = ? WHERE id = ?`, stamp(tx.Now()), item); err != nil {
			return err
		}
		return tx.Event(EventUnstalled, "run", run, "", map[string]any{"pursuit": r.Pursuit, "change": r.Change})
	}
	quiet := tx.Now().Sub(last)
	if quiet < stall {
		return nil
	}
	w, err := of(tx, run)
	if err != nil {
		return err
	}
	quiet = quiet.Truncate(time.Second)
	text := fmt.Sprintf("the run %d of the change %q has made no progress for %s; to stop it: physa run stop %d", run, r.Pursuit+"/"+r.Change, quiet, run)
	if err := add(tx, w, KindStall, run, 0, text); err != nil {
		return err
	}
	return tx.Event(EventStalled, "run", run, "", map[string]any{"pursuit": r.Pursuit, "change": r.Change, "quiet": quiet.String()})
}
