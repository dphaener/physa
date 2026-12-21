package runs

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/dphaener/physa/internal/state"
	"github.com/dphaener/physa/internal/state/needsyou"
	staterun "github.com/dphaener/physa/internal/state/run"
)

// Kinds returns the two kinds a started run needs, for the state's options:
// the watch timer and the start intent.
func (s *Supervisor) Kinds() ([]state.TimerKind, []state.IntentKind) {
	return []state.TimerKind{{Name: staterun.WatchKind, Fire: s.fire}},
		[]state.IntentKind{{
			Name:   staterun.StartKind,
			Repeat: "A repeat finds the run's started mark in its run directory and starts no second process: it ends the run as error instead.",
			Check:  check, Do: s.do, Record: s.record,
		}}
}

// check refuses a start with no run, store directory, root or start command.
func check(payload json.RawMessage) error {
	var p staterun.StartPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return err
	}
	if p.Run <= 0 || p.Store == "" || p.Root == "" || strings.TrimSpace(p.Start) == "" {
		return errors.New("a run's start needs its run, store directory, root and start command")
	}
	return nil
}

// do is the start intent's Do. It registers the run, so the watch timer sees
// it held, and starts its process, returning as soon as the process runs: the
// intent worker is never held for a run's life. Whatever goes wrong is the
// run's failure, not the intent's: do returns it as a result for Record to
// end the run with, and never an error, so the intent is done on its first
// attempt and no retry can start a second process.
//
// A do that started no process leaves the run registered until its Record,
// so the watch timer sees no gap between the two and never ends the run with
// another reason.
func (s *Supervisor) do(ctx context.Context, in state.Intent) (string, error) {
	var p staterun.StartPayload
	if err := json.Unmarshal(in.Payload, &p); err != nil {
		return resFailed + "the run's start cannot be read: " + err.Error(), nil
	}
	h, live := s.register(p)
	if live {
		return resStarted, nil
	}
	defer close(h.started)
	return s.start(ctx, h), nil
}

// record is the start intent's Record: it ends as error a run whose start
// found the mark of an earlier one or failed, and drops a registration that
// holds no process. A stopped start's registration is kept: the Stop that
// asked for it drops it once the stop is recorded.
func (s *Supervisor) record(tx *state.Tx, in state.Intent, result string) error {
	var p staterun.StartPayload
	if err := json.Unmarshal(in.Payload, &p); err != nil {
		return err
	}
	reason, failed := strings.CutPrefix(result, resFailed)
	switch {
	case result == resStarted, result == resStopped:
		return nil
	case result == resLost:
		reason, failed = reasonLost, true
	}
	if failed {
		if err := needsyou.Lost(tx, p.Run, reason); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if h := s.runs[key{p.Store, p.Run}]; h != nil && !h.live {
		delete(s.runs, h.key)
	}
	return nil
}

// fire is the watch timer's Fire. While the supervisor holds the run, or its
// start is still pending, it sets the timer again, which keeps the engine up.
// For a run it holds it first checks for a stall, on its transaction: Needs
// you's Watch is given when the run's process last wrote to its terminal,
// read under the table lock, and the stall time the run was started with. It
// ends as error a run whose mark exists but whose process this engine does
// not hold (the engine stopped while it ran) and one whose start can no
// longer happen. For a run that has ended it sets nothing, checks nothing,
// and asks the supervisor to end a process it still holds for it. It does no
// slow work: one stat at most, and what Watch reads and writes in the
// transaction.
func (s *Supervisor) fire(tx *state.Tx, t state.Timer) error {
	var p staterun.StartPayload
	if err := json.Unmarshal(t.Payload, &p); err != nil {
		return err
	}
	r, err := staterun.Lookup(tx, p.Run)
	if err != nil {
		return err
	}
	k := key{p.Store, p.Run}
	again := func() error { return tx.SetTimer(t.Kind, t.Key, tx.Now().Add(staterun.WatchEvery), t.Payload) }
	switch output, held := s.output(k); {
	case !r.Ended.IsZero():
		s.ended(k)
		return nil
	case held:
		if err := needsyou.Watch(tx, p.Run, output, p.Stall); err != nil {
			return err
		}
		return again()
	}
	if _, err := os.Stat(filepath.Join(runDir(p.Store, p.Run), markName)); err == nil {
		return needsyou.Lost(tx, p.Run, reasonLost)
	}
	pending, err := staterun.StartPending(tx, p.Run)
	if err != nil {
		return err
	}
	if pending {
		return again()
	}
	return needsyou.Lost(tx, p.Run, reasonNever)
}

// ended tells a run the supervisor holds that it has ended in the store. A
// live run's loop is asked to end its process, unless the loop's own valid
// result ended the run: then the loop is finishing, and its stop line must
// not be cut short. A starting run's Do is told to start nothing. It never
// blocks: it runs on a state's loop.
func (s *Supervisor) ended(k key) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.runs[k]
	switch {
	case h == nil:
	case !h.live && h.abort == "":
		h.abort = resEnded
	case h.live && !h.finishing:
		select {
		case h.end <- struct{}{}:
		default: // already asked
		}
	}
}
