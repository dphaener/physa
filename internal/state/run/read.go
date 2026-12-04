package run

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/dphaener/physa/internal/plan"
	"github.com/dphaener/physa/internal/state"
	stateplan "github.com/dphaener/physa/internal/state/plan"
	"github.com/dphaener/physa/internal/state/work"
)

// Reads run as commands that write nothing, as work's and plan's do.

// Detail is a run and every report on it, oldest first, with the acceptance
// items of its change in the plan revision the run recorded, in the plan's
// order.
type Detail struct {
	Run
	Outcomes   []OutcomeRecord
	Asks       []AskRecord
	Calls      []CallRecord
	Findings   []FindingRecord
	Acceptance []AcceptanceItem
}

// AcceptanceItem is one acceptance item of the run's change: its place in the
// list from 1, its text and the outcome it shows, nil for none. Once the run
// has a result, that is the newest outcome stored for the item with the
// result's commit; before any result, the newest outcome stored for the item.
// Newest is the order stored, never the time.
type AcceptanceItem struct {
	Item    int
	Text    string
	Outcome *OutcomeRecord
}

// OutcomeRecord is a stored outcome. Stale is worked out on read, never
// stored: the run has a result and its commit is not this outcome's.
type OutcomeRecord struct {
	ID                         int64
	Item                       int
	Verdict, Commit, VouchedBy string
	Stale                      bool
	At                         time.Time
}

// AskRecord is a stored ask.
type AskRecord struct {
	ID       int64
	Question string
	At       time.Time
}

// CallRecord is a stored call.
type CallRecord struct {
	ID             int64
	Choice, Reason string
	At             time.Time
}

// FindingRecord is a stored finding; SaidBy is always "harness".
type FindingRecord struct {
	ID                         int64
	Check, Level, Text, SaidBy string
	At                         time.Time
}

// Show returns the run with its outcomes, asks, calls and findings, oldest
// first, each outcome's Stale worked out against the run's latest result, and
// its acceptance items from the plan revision it recorded, never the plan's
// latest. An unknown run is refused; a revision or change that can't be found
// is an error.
func Show(ctx context.Context, s work.Submitter, id int64) (Detail, error) {
	var d Detail
	err := s.Submit(ctx, func(tx *state.Tx) error {
		r, err := Lookup(tx, id)
		if err != nil {
			return err
		}
		d = Detail{Run: r, Outcomes: []OutcomeRecord{}, Asks: []AskRecord{}, Calls: []CallRecord{}, Findings: []FindingRecord{}}
		if err := each(tx, `SELECT id, item, verdict, commit_sha, vouched_by, at FROM run_outcomes WHERE run_id = ? ORDER BY id`, id,
			func(rows *sql.Rows) (err error) {
				var o OutcomeRecord
				var at string
				if err = rows.Scan(&o.ID, &o.Item, &o.Verdict, &o.Commit, &o.VouchedBy, &at); err == nil {
					o.At, err = parse(at)
				}
				o.Stale = stale(r.Commit, o.Commit)
				d.Outcomes = append(d.Outcomes, o)
				return err
			}); err != nil {
			return err
		}
		if err := each(tx, `SELECT id, question, at FROM run_asks WHERE run_id = ? ORDER BY id`, id,
			func(rows *sql.Rows) (err error) {
				var a AskRecord
				var at string
				if err = rows.Scan(&a.ID, &a.Question, &at); err == nil {
					a.At, err = parse(at)
				}
				d.Asks = append(d.Asks, a)
				return err
			}); err != nil {
			return err
		}
		if err := each(tx, `SELECT id, choice, reason, at FROM run_calls WHERE run_id = ? ORDER BY id`, id,
			func(rows *sql.Rows) (err error) {
				var c CallRecord
				var at string
				if err = rows.Scan(&c.ID, &c.Choice, &c.Reason, &at); err == nil {
					c.At, err = parse(at)
				}
				d.Calls = append(d.Calls, c)
				return err
			}); err != nil {
			return err
		}
		if err := each(tx, `SELECT id, check_name, level, text, said_by, at FROM run_findings WHERE run_id = ? ORDER BY id`, id,
			func(rows *sql.Rows) (err error) {
				var f FindingRecord
				var at string
				if err = rows.Scan(&f.ID, &f.Check, &f.Level, &f.Text, &f.SaidBy, &at); err == nil {
					f.At, err = parse(at)
				}
				d.Findings = append(d.Findings, f)
				return err
			}); err != nil {
			return err
		}
		d.Acceptance, err = acceptance(tx, r, d.Outcomes)
		return err
	})
	if err != nil {
		return Detail{}, err
	}
	return d, nil
}

// acceptance reads the acceptance items of the run's change from the plan
// revision the run recorded, each with the outcome it shows among outcomes,
// which are in the order stored. An outcome whose item is not in the list
// belongs to no item.
func acceptance(tx *state.Tx, r Run, outcomes []OutcomeRecord) ([]AcceptanceItem, error) {
	c, err := Recorded(tx, r)
	if err != nil {
		return nil, err
	}
	items := make([]AcceptanceItem, len(c.Acceptance))
	for i, text := range c.Acceptance {
		items[i] = AcceptanceItem{Item: i + 1, Text: text}
	}
	for _, o := range outcomes {
		if o.Item < 1 || o.Item > len(items) || (r.Commit != "" && o.Commit != r.Commit) {
			continue
		}
		shown := o
		items[o.Item-1].Outcome = &shown
	}
	return items, nil
}

// Recorded reads the run's change from the plan revision the run recorded,
// never the plan's latest, in the caller's transaction. A revision or change
// that can't be found is an error naming the run.
func Recorded(tx *state.Tx, r Run) (plan.Change, error) {
	var pursuitID int64
	if err := tx.QueryRow(`SELECT pursuit_id FROM runs WHERE id = ?`, r.ID).Scan(&pursuitID); err != nil {
		return plan.Change{}, err
	}
	changes, err := stateplan.RevisionChanges(tx, pursuitID, r.PlanRevision)
	if err != nil {
		return plan.Change{}, fmt.Errorf("run %d: %w", r.ID, err)
	}
	for _, c := range changes {
		if c.Name == r.Change {
			return c, nil
		}
	}
	return plan.Change{}, fmt.Errorf("run %d: the plan revision %d of the pursuit %q has no change %q", r.ID, r.PlanRevision, r.Pursuit, r.Change)
}

// SpecOf is a run and its change as the plan revision the run recorded has
// it: what the run's spec file is written from.
type SpecOf struct {
	Run    Run
	Change plan.Change
}

// Spec returns the run and its change from the plan revision the run
// recorded, never the current one. An unknown run is refused; a revision or
// change that can't be found is an error.
func Spec(ctx context.Context, s work.Submitter, id int64) (SpecOf, error) {
	var out SpecOf
	err := s.Submit(ctx, func(tx *state.Tx) error {
		r, err := Lookup(tx, id)
		if err != nil {
			return err
		}
		c, err := Recorded(tx, r)
		out = SpecOf{Run: r, Change: c}
		return err
	})
	if err != nil {
		return SpecOf{}, err
	}
	return out, nil
}

// each runs query for the run and calls scan on every row.
func each(tx *state.Tx, query string, id int64, scan func(*sql.Rows) error) error {
	rows, err := tx.Query(query, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}
