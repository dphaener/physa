package run

import (
	"context"
	"database/sql"
	"time"

	"github.com/dphaener/physa/internal/state"
	"github.com/dphaener/physa/internal/state/work"
)

// Reads run as commands that write nothing, as work's and plan's do.

// Detail is a run and every report on it, oldest first.
type Detail struct {
	Run
	Outcomes []OutcomeRecord
	Asks     []AskRecord
	Calls    []CallRecord
	Findings []FindingRecord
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
// first, each outcome's Stale worked out against the run's latest result. An
// unknown run is refused.
func Show(ctx context.Context, s work.Submitter, id int64) (Detail, error) {
	var d Detail
	err := s.Submit(ctx, func(tx *state.Tx) error {
		r, err := lookup(tx, id)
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
		return each(tx, `SELECT id, check_name, level, text, said_by, at FROM run_findings WHERE run_id = ? ORDER BY id`, id,
			func(rows *sql.Rows) (err error) {
				var f FindingRecord
				var at string
				if err = rows.Scan(&f.ID, &f.Check, &f.Level, &f.Text, &f.SaidBy, &at); err == nil {
					f.At, err = parse(at)
				}
				d.Findings = append(d.Findings, f)
				return err
			})
	})
	return d, err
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
