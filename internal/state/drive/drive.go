package drive

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dphaener/physa/internal/forge"
	"github.com/dphaener/physa/internal/state"
	"github.com/dphaener/physa/internal/state/drive/look"
	stateplan "github.com/dphaener/physa/internal/state/plan"
	staterun "github.com/dphaener/physa/internal/state/run"
	"github.com/dphaener/physa/internal/state/work"
)

// The kinds this package registers: the per-pursuit timer, keyed by the
// pursuit's slug, and the intent each tick writes.
const (
	TickKind = "drive.tick"
	LookKind = "drive.look"
)

const (
	every       = time.Minute    // the tick's cadence, and the forge's first wait
	forgeMost   = time.Hour      // the forge's longest backoff, unless a rate limit names a later time
	keepLooks   = 24 * time.Hour // done looks are kept a day; failed ones are kept
	stateActive = "active"
)

// repeat is the look's Repeat text.
const repeat = "A look only reads version control, the forge, the harness binding and the slots, so a repeat reads again; its record then decides from the store's latest state in one transaction, so a change that already has a run gets no second one."

// The kinds of Refusal this package adds to work's and the plan's. Each is a
// *work.Refusal, so the API replies bad_request with its message.
var (
	ErrNotDriven  = errors.New("pursuit not driven")
	ErrNotWaiting = errors.New("change not waiting on a person")
)

func refuse(kind error, format string, args ...any) error {
	return &work.Refusal{Kind: kind, Msg: fmt.Sprintf(format, args...)}
}

// Options configures the loop. Env is the environment git runs in. NewForge
// gives the forge of a repo root; nil means no forge, so no PR's state is
// ever seen. Bind returns the harness binding's level, command lines and
// stall time for a repo root, with the pursuit and change left empty, or an
// error saying why no run can start there; nil means nothing can be started,
// and each look's result says so. Live counts the runs the engine holds for
// stores other than the one named; nil counts 0. Slots is how many runs may
// be live at once on this machine; nil means 1. Every is the tick's cadence
// and ForgeEvery the forge's cadence and first backoff; 0 is 1 minute for
// each.
type Options struct {
	Env               []string
	NewForge          func(root string) forge.Forge
	Bind              func(root string) (staterun.StartIn, error)
	Live              func(exceptStore string) int
	Slots             func() int
	Every, ForgeEvery time.Duration
}

// Kinds returns the loop's timer kind and intent kind, to pass in
// state.Options. The timer has no key of its own: Drive sets one per pursuit.
func Kinds(o Options) ([]state.TimerKind, []state.IntentKind) {
	o.Every, o.ForgeEvery = cmp.Or(o.Every, every), cmp.Or(o.ForgeEvery, every)
	deps := look.Deps{Env: o.Env, NewForge: o.NewForge, Slots: o.Slots}
	if o.Bind != nil {
		deps.Bind = func(root string) (look.Binding, error) {
			b, err := o.Bind(root)
			return look.Binding{Level: b.Level, Start: b.StartCmd, Result: b.ResultCmd, Stop: b.StopCmd,
				Stall: b.Stall}, err
		}
	}
	timers := []state.TimerKind{{
		Name: TickKind,
		Fire: func(tx *state.Tx, t state.Timer) error { return tick(tx, t, o.Every) },
	}}
	intents := []state.IntentKind{{
		Name:   LookKind,
		Repeat: repeat,
		Check:  look.Check,
		Do:     func(ctx context.Context, in state.Intent) (string, error) { return look.Do(ctx, in.Payload, deps) },
		Record: func(tx *state.Tx, in state.Intent, result string) error { return record(tx, in, result, o) },
	}}
	return timers, intents
}

// inTx is a work.Submitter that runs a command on a transaction that is
// already open. The look's record lands changes and starts runs through it,
// so those commands' rows and events are part of the record's one
// transaction, and the packages that own them need no second entry point.
type inTx struct{ tx *state.Tx }

func (s inTx) Submit(_ context.Context, c state.Command) error { return c(s.tx) }

// DriveIn turns the loop on for a pursuit, saying who turned it on.
type DriveIn struct {
	Pursuit, By string
}

// Drive turns the loop on for an active pursuit that has a plan, as one
// command: it records who and when, appends the event pursuit.driven and sets
// the pursuit's tick due now. An unknown pursuit, an empty By, a pursuit that
// is done or stopped and one with no plan are refused. A pursuit already
// driven is no error and writes nothing, and the Status says Already; if it
// is active and its tick is missing, the tick is set again. If the loop's
// kinds are not registered the command fails and nothing is stored.
func Drive(ctx context.Context, s work.Submitter, in DriveIn) (Status, error) {
	by := strings.TrimSpace(in.By)
	if by == "" {
		return Status{}, refuse(work.ErrNoPerson, "nobody is named as turning the loop on for the pursuit %q", in.Pursuit)
	}
	var out Status
	err := s.Submit(ctx, func(tx *state.Tx) error {
		pu, err := lookup(tx, in.Pursuit)
		if err != nil {
			return err
		}
		already := pu.drivenAt != ""
		switch {
		case already:
			if err := ensureTick(tx, pu); err != nil {
				return err
			}
		case pu.state != stateActive:
			return refuse(work.ErrNotActive, "the pursuit %q is %s; only an active pursuit is driven", pu.slug, pu.state)
		default:
			if n, err := revision(tx, pu.id); err != nil {
				return err
			} else if n == 0 {
				return refuse(stateplan.ErrNoPlan, "the pursuit %q has no plan; set one with physa pursuit plan set", pu.slug)
			}
			if _, err := tx.Exec(`UPDATE pursuits SET driven_by = ?, driven_at = ? WHERE id = ?`, by, stamp(tx.Now()), pu.id); err != nil {
				return err
			}
			if err := tx.Event("pursuit.driven", "pursuit", pu.id, by, map[string]any{"pursuit": pu.slug, "by": by}); err != nil {
				return err
			}
			if err := tx.SetTimer(TickKind, pu.slug, tx.Now(), nil); err != nil {
				return err
			}
		}
		out, err = status(tx, pu.slug)
		out.Already = already
		return err
	})
	if err != nil {
		return Status{}, err
	}
	return out, nil
}

// ensureTick sets a driven, active pursuit's tick due now when it has none:
// a tick that ended, or a store written by an engine without the loop.
func ensureTick(tx *state.Tx, pu pursuit) error {
	if pu.state != stateActive {
		return nil
	}
	var n int
	if err := tx.QueryRow(`SELECT count(*) FROM timers WHERE kind = ? AND key = ?`, TickKind, pu.slug).Scan(&n); err != nil || n > 0 {
		return err
	}
	return tx.SetTimer(TickKind, pu.slug, tx.Now(), nil)
}
