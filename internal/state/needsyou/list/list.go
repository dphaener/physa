// Package list reads everything open in Needs you in one repo's store, and
// writes nothing: the open items of every kind, newest first, and the calls
// of runs that have not ended, which have no item of their own.
package list

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/dphaener/physa/internal/state"
	"github.com/dphaener/physa/internal/state/work"
)

// Item is one thing open in Needs you. ID is the item's number, or "call-N"
// for call N of a run, which has no item. Pursuit is the pursuit's slug;
// Change and Run are empty and 0 where the item names none. Ask is the ask's
// number for an ask, else 0. HowTo is the command that answers an ask or
// stops a stalled run, empty for the rest. MadeBy is who made a call, empty
// for the other kinds.
type Item struct {
	ID, Kind, Person, Pursuit, Change, Text, MadeBy, HowTo string
	Run, Ask                                               int64
	At                                                     time.Time
}

// Open returns every open item of the store, newest first: the rows of
// Needs you not yet ended, of every kind, and each call of a run that has not
// ended, as kind "call" made by the harness of that run on behalf of the
// pursuit's person. Nothing is written and no event is appended. With
// nothing open it returns an empty list, never nil.
func Open(ctx context.Context, s work.Submitter) ([]Item, error) {
	out := []Item{}
	err := s.Submit(ctx, func(tx *state.Tx) error {
		items, err := rows(tx)
		if err != nil {
			return err
		}
		calls, err := calls(tx)
		if err != nil {
			return err
		}
		out = append(append(out, items...), calls...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	return out, nil
}

func rows(tx *state.Tx) ([]Item, error) {
	rs, err := tx.Query(`SELECT n.id, n.kind, n.person, coalesce(pu.slug, ''), coalesce(c.name, ''), n.text,
		coalesce(n.run_id, 0), coalesce(n.ask_id, 0), n.created_at
		FROM needs_you n LEFT JOIN pursuits pu ON pu.id = n.pursuit_id LEFT JOIN changes c ON c.id = n.change_id
		WHERE n.done_at IS NULL ORDER BY n.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []Item
	for rs.Next() {
		var it Item
		var id int64
		var at string
		if err := rs.Scan(&id, &it.Kind, &it.Person, &it.Pursuit, &it.Change, &it.Text, &it.Run, &it.Ask, &at); err != nil {
			return nil, err
		}
		it.ID = strconv.FormatInt(id, 10)
		if it.At, err = time.Parse(time.RFC3339, at); err != nil {
			return nil, err
		}
		switch {
		case it.Kind == "ask" && it.Ask != 0:
			it.HowTo = fmt.Sprintf("physa run answer %d <text>", it.Ask)
		case it.Kind == "stall" && it.Run != 0:
			it.HowTo = fmt.Sprintf("physa run stop %d", it.Run)
		}
		out = append(out, it)
	}
	return out, rs.Err()
}

func calls(tx *state.Tx) ([]Item, error) {
	rs, err := tx.Query(`SELECT k.id, k.choice, k.reason, k.at, r.id, pu.person, pu.slug, c.name
		FROM run_calls k JOIN runs r ON r.id = k.run_id JOIN pursuits pu ON pu.id = r.pursuit_id JOIN changes c ON c.id = r.change_id
		WHERE r.ended_at IS NULL ORDER BY k.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []Item
	for rs.Next() {
		it := Item{Kind: "call"}
		var id int64
		var choice, reason, at string
		if err := rs.Scan(&id, &choice, &reason, &at, &it.Run, &it.Person, &it.Pursuit, &it.Change); err != nil {
			return nil, err
		}
		it.ID = fmt.Sprintf("call-%d", id)
		it.Text = choice + ": " + reason
		it.MadeBy = fmt.Sprintf("the harness of run %d, on behalf of %s", it.Run, it.Person)
		if it.At, err = time.Parse(time.RFC3339, at); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rs.Err()
}
