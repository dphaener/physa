package drive

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/dphaener/physa/internal/state"
	"github.com/dphaener/physa/internal/state/drive/decide"
	stateplan "github.com/dphaener/physa/internal/state/plan"
	"github.com/dphaener/physa/internal/state/work"
)

// The states of a change in a Status.
const (
	StateLanded  = "landed"
	StateRunning = "running"
	StateReady   = "ready"
	StateHeld    = "held"
)

// ChangeStatus is one change of the plan as the loop sees it: landed, running
// (it has an unended run), ready, or held with the reason decide gives.
type ChangeStatus struct {
	Name, State, Reason string
}

// Status is a pursuit as the loop sees it: whether it is driven, by whom and
// since when, and each change of its plan in plan order. Already is set by
// Drive when the pursuit was driven before the call. It is read from the
// store only, with every slot counted as free: ready means the next look
// starts the change if a slot is free and the harness binding loads, not that
// a run is sure to start. A pursuit that is not driven shows what the loop
// would see.
type Status struct {
	Pursuit string
	Driven  bool
	By      string
	At      time.Time
	Already bool
	Changes []ChangeStatus
}

// stamp writes a time as whole-second RFC 3339 in UTC, the format runs are
// stamped with, so the loop's times compare with theirs as text.
func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// parse reads a stored time; an empty one is the zero time.
func parse(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	return time.Parse(time.RFC3339, s)
}

// pursuit is a pursuit's row, as the loop needs it. drivenAt and forgeNext
// are empty when the columns are NULL.
type pursuit struct {
	id                          int64
	slug, state, person         string
	drivenBy, drivenAt, created string
	failures                    int
	forgeNext                   string
}

// driving reports whether the loop drives the pursuit: someone opted it in
// and it is active.
func (pu pursuit) driving() bool { return pu.drivenAt != "" && pu.state == stateActive }

func lookup(tx *state.Tx, slug string) (pursuit, error) {
	pu := pursuit{slug: slug}
	err := tx.QueryRow(`SELECT id, state, person, coalesce(driven_by, ''), coalesce(driven_at, ''), created_at,
		drive_forge_failures, coalesce(drive_forge_next_at, '') FROM pursuits WHERE slug = ?`, slug).
		Scan(&pu.id, &pu.state, &pu.person, &pu.drivenBy, &pu.drivenAt, &pu.created, &pu.failures, &pu.forgeNext)
	if errors.Is(err, sql.ErrNoRows) {
		return pu, refuse(work.ErrUnknownPursuit, "no pursuit has the slug %q", slug)
	}
	return pu, err
}

// revision is the number of the pursuit's latest plan revision; 0 is no plan.
func revision(tx *state.Tx, pursuitID int64) (int, error) {
	var n int
	err := tx.QueryRow(`SELECT coalesce(max(r.n), 0) FROM plan_revisions r JOIN plans p ON p.id = r.plan_id WHERE p.pursuit_id = ?`,
		pursuitID).Scan(&n)
	return n, err
}

// gather builds decide's input from the store, all but Free: the latest plan
// revision's changes and after lists, which changes have landed, and what the
// runs of each change that has not landed say. A pursuit with no plan gives
// no changes.
func gather(tx *state.Tx, pu pursuit) (decide.Input, error) {
	in := decide.Input{Landed: map[string]bool{}, Runs: map[string]decide.RunFacts{}}
	n, err := revision(tx, pu.id)
	if err != nil || n == 0 {
		return in, err
	}
	changes, err := stateplan.RevisionChanges(tx, pu.id, n)
	if err != nil {
		return in, err
	}
	for _, c := range changes {
		in.Changes = append(in.Changes, decide.Change{Name: c.Name, After: c.After})
	}
	again := map[string]int64{} // the run a person last answered at; absent when nobody has
	err = each(tx, `SELECT name, state = 'landed', coalesce(again_run, -1) FROM changes WHERE pursuit_id = ? AND planned = 1`, pu.id,
		func(scan func(...any) error) error {
			var name string
			var landed bool
			var run int64
			if err := scan(&name, &landed, &run); err != nil {
				return err
			}
			if in.Landed[name] = landed; run >= 0 {
				again[name] = run
			}
			return nil
		})
	if err != nil {
		return in, err
	}
	// Oldest run first, so the newest run of a change decides NoPR.
	err = each(tx, `SELECT c.name, r.id, coalesce(r.pr, ''), coalesce(r.pr_state, ''), r.ended_at IS NULL FROM runs r
		JOIN changes c ON c.id = r.change_id WHERE r.pursuit_id = ? AND c.planned = 1 AND c.state = 'open' ORDER BY r.id`, pu.id,
		func(scan func(...any) error) error {
			var name, pr, prState string
			var id int64
			var unended bool
			if err := scan(&name, &id, &pr, &prState, &unended); err != nil {
				return err
			}
			f := in.Runs[name]
			answered, ok := again[name]
			f.NoPR = !unended && pr == "" && !(ok && answered >= id)
			switch {
			case unended:
				f.Unended = true
			case pr != "" && (prState == "" || prState == "open"): // an unseen PR counts as open
				f.OpenPR = pr
			case prState == "merged":
				f.MergedPR = pr
			}
			in.Runs[name] = f
			return nil
		})
	if err != nil {
		return in, err
	}
	err = each(tx, `SELECT DISTINCT c.name FROM needs_you n JOIN changes c ON c.id = n.change_id
		WHERE n.pursuit_id = ? AND n.kind = 'abandoned' AND n.done_at IS NULL AND c.planned = 1 AND c.state = 'open'`, pu.id,
		func(scan func(...any) error) error {
			var name string
			if err := scan(&name); err != nil {
				return err
			}
			f := in.Runs[name]
			f.Abandoned = true
			in.Runs[name] = f
			return nil
		})
	return in, err
}

// each runs a read and hands every row's Scan to row.
func each(tx *state.Tx, query string, arg any, row func(scan func(...any) error) error) error {
	rows, err := tx.Query(query, arg)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := row(rows.Scan); err != nil {
			return err
		}
	}
	return rows.Err()
}

// status reads the pursuit's Status in tx.
func status(tx *state.Tx, slug string) (Status, error) {
	pu, err := lookup(tx, slug)
	if err != nil {
		return Status{}, err
	}
	st := Status{Pursuit: pu.slug, Driven: pu.drivenAt != "", By: pu.drivenBy, Changes: []ChangeStatus{}}
	if st.At, err = parse(pu.drivenAt); err != nil {
		return Status{}, err
	}
	in, err := gather(tx, pu)
	if err != nil {
		return Status{}, err
	}
	in.Free = len(in.Changes)
	held := map[string]string{}
	for _, h := range decide.Decide(in).Held {
		held[h.Change] = h.Reason
	}
	for _, c := range in.Changes {
		cs := ChangeStatus{Name: c.Name, State: StateReady}
		switch {
		case in.Landed[c.Name]:
			cs.State = StateLanded
		case in.Runs[c.Name].Unended:
			cs.State = StateRunning
		case held[c.Name] != "":
			cs.State, cs.Reason = StateHeld, held[c.Name]
		}
		st.Changes = append(st.Changes, cs)
	}
	return st, nil
}

// Read returns the pursuit's Status, for any pursuit, driven or not. An
// unknown pursuit is refused. It writes nothing.
func Read(ctx context.Context, s work.Submitter, slug string) (Status, error) {
	var out Status
	err := s.Submit(ctx, func(tx *state.Tx) (err error) {
		out, err = status(tx, slug)
		return err
	})
	return out, err
}
