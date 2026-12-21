package drive

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/dphaener/physa/internal/state"
	"github.com/dphaener/physa/internal/state/drive/decide"
	"github.com/dphaener/physa/internal/state/drive/look"
	"github.com/dphaener/physa/internal/state/needsyou"
	stateplan "github.com/dphaener/physa/internal/state/plan"
	staterun "github.com/dphaener/physa/internal/state/run"
	"github.com/dphaener/physa/internal/state/work"
)

// intentStamp is the format of the intents table's times (internal/state).
const intentStamp = "2006-01-02T15:04:05.000Z"

// record is the look's Record, in the transaction that marks the look done.
// Everything it stores it decides from the store's own latest state, never
// from what the store held when the look was asked for. In order: it deletes
// the pursuit's done looks older than a day; then, for a pursuit still driven
// and active, it lands what version control showed, stores the PR states the
// forge gave, records abandoned changes, moves the forge's backoff, and
// starts the changes decide chooses. Any error fails the record, so nothing
// of the look is stored and the look is tried again.
func record(tx *state.Tx, in state.Intent, result string, o Options) error {
	var p look.In
	var out look.Out
	if err := json.Unmarshal(in.Payload, &p); err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(result), &out); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM intents WHERE kind = ? AND state = 'done' AND done_at < ? AND json_extract(payload, '$.pursuit') = ?`,
		LookKind, tx.Now().Add(-keepLooks).UTC().Format(intentStamp), p.Pursuit); err != nil {
		return err
	}
	pu, err := lookup(tx, p.Pursuit)
	if errors.Is(err, work.ErrUnknownPursuit) {
		return nil
	} else if err != nil {
		return err
	}
	if !pu.driving() {
		return tx.DeleteTimer(TickKind, pu.slug)
	}
	// Record has no context of its own; the commands run on this transaction.
	if err := stateplan.Land(context.Background(), inTx{tx}, pu.slug, out.Landed); err != nil {
		return err
	}
	if err := storeSeen(tx, pu, out.Seen); err != nil {
		return err
	}
	if err := abandon(tx, pu); err != nil {
		return err
	}
	if err := moveForge(tx, pu, p, out, o.ForgeEvery); err != nil {
		return err
	}
	// Landing the last change sets the pursuit done: its tick ends here.
	if pu, err = lookup(tx, pu.slug); err != nil {
		return err
	}
	if pu.state != stateActive {
		return tx.DeleteTimer(TickKind, pu.slug)
	}
	return start(tx, pu, out, o)
}

// storeSeen stores each PR state the forge gave that differs from the stored
// one, with event run.pr. A state for a PR the run no longer names (a later
// result replaced it) is dropped.
func storeSeen(tx *state.Tx, pu pursuit, seen []look.Seen) error {
	for _, s := range seen {
		var change, old string
		err := tx.QueryRow(`SELECT c.name, coalesce(r.pr_state, '') FROM runs r JOIN changes c ON c.id = r.change_id
			WHERE r.id = ? AND r.pursuit_id = ? AND r.pr = ?`, s.Run, pu.id, s.URL).Scan(&change, &old)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && old == string(s.State)) {
			continue
		} else if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE runs SET pr_state = ?, pr_seen_at = ? WHERE id = ?`, string(s.State), stamp(tx.Now()), s.Run); err != nil {
			return err
		}
		if err := tx.Event("run.pr", "run", s.Run, "", map[string]any{"pursuit": pu.slug, "change": change, "pr": s.URL, "state": s.State}); err != nil {
			return err
		}
	}
	return nil
}

// abandon records each change whose run's PR was closed without merging: for
// a run whose PR is closed, whose change is planned and has not landed, and
// that has no abandoned item yet, one abandoned item for the pursuit's
// person, saying how to answer, with event change.abandoned. The run's other
// items (an ask, a stall, an error) do not count: a run that asked and then
// gave a PR that was closed is abandoned all the same. The run is left
// as it ended. An open abandoned item whose change has since landed or left
// the plan is ended with nobody named: nobody is waited on any more.
func abandon(tx *state.Tx, pu pursuit) error {
	type closed struct {
		run, change int64
		pr, name    string
	}
	var found []closed
	err := each(tx, `SELECT r.id, c.id, r.pr, c.name FROM runs r JOIN changes c ON c.id = r.change_id
		WHERE r.pursuit_id = ? AND r.pr_state = 'closed' AND c.planned = 1 AND c.state = 'open'
		AND NOT EXISTS (SELECT 1 FROM needs_you n WHERE n.run_id = r.id AND n.kind = 'abandoned') ORDER BY r.id`, pu.id,
		func(scan func(...any) error) error {
			var c closed
			if err := scan(&c.run, &c.change, &c.pr, &c.name); err != nil {
				return err
			}
			found = append(found, c)
			return nil
		})
	if err != nil {
		return err
	}
	at := stamp(tx.Now())
	for _, c := range found {
		text := fmt.Sprintf("the change %q was abandoned: its PR %s was closed without merging; to run it again: physa pursuit drive %s --again %s",
			pu.slug+"/"+c.name, c.pr, pu.slug, c.name)
		if _, err := tx.Exec(`INSERT INTO needs_you (person, kind, pursuit_id, change_id, run_id, text, created_at) VALUES (?, 'abandoned', ?, ?, ?, ?, ?)`,
			pu.person, pu.id, c.change, c.run, text, at); err != nil {
			return err
		}
		if err := tx.Event("change.abandoned", "change", c.change, "", map[string]any{
			"pursuit": pu.slug, "change": c.name, "run": c.run, "pr": c.pr, "person": pu.person}); err != nil {
			return err
		}
	}
	_, err = tx.Exec(`UPDATE needs_you SET done_at = ? WHERE pursuit_id = ? AND kind = 'abandoned' AND done_at IS NULL
		AND change_id IN (SELECT id FROM changes WHERE pursuit_id = ? AND (state = 'landed' OR planned = 0))`, at, pu.id, pu.id)
	return err
}

// moveForge moves the forge's backoff when the look asked the forge, and only
// if the store still holds the failures and next time the look started with,
// so a look recorded twice moves nothing twice. A success sets the failures
// to 0 and the next time every from now. A failure adds one and sets the next
// time to now plus every doubled per failure before it, at most an hour, or
// the time a rate limit named when that is later.
func moveForge(tx *state.Tx, pu pursuit, p look.In, out look.Out, every time.Duration) error {
	if out.Forge == "" {
		return nil
	}
	failures, next := 0, tx.Now().Add(every)
	if out.Forge == look.ForgeFailed {
		failures = p.ForgeFailures + 1
		next = tx.Now().Add(min(every<<min(p.ForgeFailures, 10), forgeMost))
		// Whole seconds are stored: round a rate limit's time up, never down.
		if retry := out.ForgeRetry.Add(time.Second - 1).Truncate(time.Second); retry.After(next) {
			next = retry
		}
	}
	var was string
	if !p.ForgeNext.IsZero() {
		was = stamp(p.ForgeNext)
	}
	_, err := tx.Exec(`UPDATE pursuits SET drive_forge_failures = ?, drive_forge_next_at = ?
		WHERE id = ? AND drive_forge_failures = ? AND coalesce(drive_forge_next_at, '') = ?`, failures, stamp(next), pu.id, p.ForgeFailures, was)
	return err
}

// start decides from the store which changes to start and starts each, in
// the record's transaction. The free slots are the machine's slots less this
// store's unended runs, every pursuit's, driven or not, less the runs the
// engine holds for other stores. A look whose binding did not load starts
// nothing. Each start goes through Needs you, so a later run of a change ends
// the open error items of its earlier runs.
func start(tx *state.Tx, pu pursuit, out look.Out, o Options) error {
	if out.BindError != "" {
		return nil
	}
	in, err := gather(tx, pu)
	if err != nil {
		return err
	}
	var unended int
	if err := tx.QueryRow(`SELECT count(*) FROM runs WHERE ended_at IS NULL`).Scan(&unended); err != nil {
		return err
	}
	in.Free = out.Slots - unended
	if o.Live != nil {
		in.Free -= o.Live(tx.StoreDir())
	}
	for _, name := range decide.Decide(in).Start {
		_, err := needsyou.Start(context.Background(), inTx{tx}, staterun.StartIn{Pursuit: pu.slug, Change: name,
			Level: out.Bind.Level, StartCmd: out.Bind.Start, ResultCmd: out.Bind.Result, StopCmd: out.Bind.Stop,
			Stall: out.Bind.Stall})
		// A start the store refuses skips that change. That is safe with no
		// rollback only because Start refuses before it writes anything:
		// needsyou.Start runs the run's own Start first and writes nothing
		// before it, its level and start command are checked before its
		// command runs, and its command looks the pursuit and the change up
		// before the run's row is inserted. Any other error fails the record.
		if refused := (*work.Refusal)(nil); errors.As(err, &refused) {
			continue
		} else if err != nil {
			return err
		}
	}
	return nil
}
