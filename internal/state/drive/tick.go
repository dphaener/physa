package drive

import (
	"errors"
	"strings"
	"time"

	"github.com/dphaener/physa/internal/state"
	"github.com/dphaener/physa/internal/state/drive/look"
	"github.com/dphaener/physa/internal/state/work"
)

// tick is the tick timer's Fire, for the pursuit its key names. A pursuit
// that is gone, not driven or not active sets nothing, so the timer ends.
// Otherwise, unless a look is already pending for the pursuit, it writes one
// from the store, with the tick's own time as the look's clock; then it sets
// itself again every from now, which is what keeps the engine up while a
// driven pursuit is active (03 section 18). It reads nothing outside the
// store.
func tick(tx *state.Tx, t state.Timer, every time.Duration) error {
	pu, err := lookup(tx, t.Key)
	if errors.Is(err, work.ErrUnknownPursuit) {
		return nil
	} else if err != nil {
		return err
	}
	if !pu.driving() {
		return nil
	}
	var pending int
	if err := tx.QueryRow(`SELECT count(*) FROM intents WHERE kind = ? AND state = 'pending' AND json_extract(payload, '$.pursuit') = ?`,
		LookKind, pu.slug).Scan(&pending); err != nil {
		return err
	}
	if pending == 0 {
		in := look.In{Store: tx.StoreDir(), Pursuit: pu.slug, ForgeFailures: pu.failures, At: tx.Now()}
		var errs [2]error
		in.Since, errs[0] = parse(pu.created)
		in.ForgeNext, errs[1] = parse(pu.forgeNext)
		if err := errors.Join(errs[:]...); err != nil {
			return err
		}
		if in.PRs, err = toAsk(tx, pu.id); err != nil {
			return err
		}
		if _, err := tx.Intent(LookKind, in); err != nil {
			return err
		}
	}
	return tx.SetTimer(t.Kind, t.Key, tx.Now().Add(every), nil)
}

// toAsk lists the PRs to ask the forge about: each ended run of a planned
// change that has not landed, whose PR the forge has not described or last
// said was open. A PR whose value does not start with https:// is left out:
// it is a harness's word and would reach the forge's tool as an argument, so
// it is never asked about and stays unseen.
func toAsk(tx *state.Tx, pursuitID int64) ([]look.PR, error) {
	rows, err := tx.Query(`SELECT r.id, r.pr FROM runs r JOIN changes c ON c.id = r.change_id
		WHERE r.pursuit_id = ? AND c.planned = 1 AND c.state = 'open' AND r.ended_at IS NOT NULL
		AND coalesce(r.pr, '') != '' AND (r.pr_state IS NULL OR r.pr_state = 'open') ORDER BY r.id`, pursuitID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []look.PR
	for rows.Next() {
		var pr look.PR
		if err := rows.Scan(&pr.Run, &pr.URL); err != nil {
			return nil, err
		}
		if strings.HasPrefix(pr.URL, look.Scheme) {
			out = append(out, pr)
		}
	}
	return out, rows.Err()
}
