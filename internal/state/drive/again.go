package drive

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/dphaener/physa/internal/state"
	stateplan "github.com/dphaener/physa/internal/state/plan"
	"github.com/dphaener/physa/internal/state/work"
)

// AgainIn is a person's answer for a change the loop holds for them: run it
// again. By is the person; nothing answers on a person's behalf.
type AgainIn struct {
	Pursuit, Change, By string
}

// Again records a person's answer that a held change may be run again, as one
// command: it ends the change's open abandoned and error items with who
// answered (an open ask stays open: it takes an answer of its own), stamps
// the change with now and the number of its newest run, so only a run after
// the answer counts as new, and appends the event change.again. It
// starts nothing itself: the next look does. An empty By, an unknown pursuit,
// a change not in the plan, a pursuit that is not driven and a change that is
// not waiting on a person (it has no unanswered abandoned item, and its
// newest run did not end without a PR since the last answer) are refused.
func Again(ctx context.Context, s work.Submitter, in AgainIn) (Status, error) {
	by := strings.TrimSpace(in.By)
	if by == "" {
		return Status{}, refuse(work.ErrNoPerson, "a person must be named to answer for the change %q", in.Pursuit+"/"+in.Change)
	}
	var out Status
	err := s.Submit(ctx, func(tx *state.Tx) error {
		pu, err := lookup(tx, in.Pursuit)
		if err != nil {
			return err
		}
		var changeID, newest int64
		err = tx.QueryRow(`SELECT c.id, coalesce((SELECT max(r.id) FROM runs r WHERE r.change_id = c.id), 0)
			FROM changes c WHERE c.pursuit_id = ? AND c.name = ? AND c.planned = 1`, pu.id, in.Change).Scan(&changeID, &newest)
		if errors.Is(err, sql.ErrNoRows) {
			return refuse(stateplan.ErrUnknownChange, "the pursuit %q has no planned change %q", pu.slug, in.Change)
		} else if err != nil {
			return err
		}
		if pu.drivenAt == "" {
			return refuse(ErrNotDriven, "the pursuit %q is not driven; turn the loop on with physa pursuit drive %s", pu.slug, pu.slug)
		}
		facts, err := gather(tx, pu)
		if err != nil {
			return err
		}
		if f := facts.Runs[in.Change]; facts.Landed[in.Change] || !(f.Abandoned || f.NoPR) {
			return refuse(ErrNotWaiting, "the change %q is not waiting on a person", pu.slug+"/"+in.Change)
		}
		at := stamp(tx.Now())
		if _, err := tx.Exec(`UPDATE needs_you SET done_at = ?, done_by = ? WHERE change_id = ? AND kind IN ('abandoned', 'error') AND done_at IS NULL`,
			at, by, changeID); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE changes SET again_at = ?, again_run = ? WHERE id = ?`, at, newest, changeID); err != nil {
			return err
		}
		if err := tx.Event("change.again", "change", changeID, by, map[string]any{"pursuit": pu.slug, "change": in.Change, "by": by}); err != nil {
			return err
		}
		out, err = status(tx, pu.slug)
		return err
	})
	if err != nil {
		return Status{}, err
	}
	return out, nil
}
