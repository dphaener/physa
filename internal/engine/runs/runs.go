package runs

import (
	"cmp"
	"context"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dphaener/physa/internal/engine/bound"
	"github.com/dphaener/physa/internal/state"
	"github.com/dphaener/physa/internal/state/needsyou"
	"github.com/dphaener/physa/internal/state/needsyou/answerfile"
	staterun "github.com/dphaener/physa/internal/state/run"
)

// Why the supervisor ends a run as error without asking for its result.
const (
	reasonLost  = "the engine stopped while the run's process was running"
	reasonNever = "the run's start was never carried out"
)

// What a start intent's Do found, which its Record reads. A failure is
// resFailed followed by its reason.
const (
	resStarted = "started"
	resEnded   = "ended"
	resLost    = "lost"
	resStopped = "stopped"
	resFailed  = "failed: "
)

// markName is the file in a run's directory that says its process was
// started: no engine starts a second one for the run once it exists.
const markName = "started"

// runDir is a run's directory, under the store directory. It holds the run's
// spec file, its started mark and the answers to its asks; the answer's
// package is the one place that says where it is.
func runDir(store string, run int64) string { return answerfile.Dir(store, run) }

// Options configures a Supervisor.
type Options struct {
	// Env is the engine's environment, which the bound commands' is made
	// from.
	Env []string
	// State reaches a repo's state by the repo's root. UseState may set it
	// after New; a run started before either is set ends as error.
	State func(ctx context.Context, root string) (*state.State, error)
	// Grace is how long a process has to exit after SIGHUP and SIGTERM
	// before SIGKILL, and how long its output has to end after it exits; 0
	// means 5 seconds.
	Grace time.Duration
	// ResultTimeout and StopTimeout are the deadlines of the bound result
	// and stop commands; 0 means 2 minutes and 30 seconds.
	ResultTimeout, StopTimeout time.Duration
	// Now is the state's clock, which times a run's terminal output so the
	// watch timer can compare it with the transaction's time; nil means
	// time.Now.
	Now func() time.Time
}

// StopIn stops a run, saying who stopped it. Store is the repo's store
// directory, which with the run names the process the supervisor holds; Root
// is only the directory a command runs in. StopCmd is the bound stop line to
// run when the supervisor holds no process for the run: a run it holds is
// stopped with the stop line it was started with.
type StopIn struct {
	Run                      int64
	By, Store, Root, StopCmd string
}

// key names a run in the supervisor's table.
type key struct {
	store string
	run   int64
}

// held is one run the supervisor holds: starting, from its start intent's Do
// registering it until that Do has finished its step, then live while its
// process runs and its loop supervises it.
type held struct {
	key     key
	p       staterun.StartPayload
	started chan struct{} // closed when Do has finished its step
	end     chan struct{} // one slot: the watch timer asks the loop to end the process
	done    chan struct{} // closed when the run's loop has returned
	// output is when the run's process last wrote to its terminal, by
	// Options.Now, nil while it has not. The terminal's reader sets it and
	// the watch timer reads it; it is kept here only, never in the store.
	output atomic.Pointer[time.Time]

	// Guarded by the table lock.
	live      bool               // the process was started and its loop runs
	finishing bool               // the loop's own valid result is ending the run
	abort     string             // while starting: Do starts nothing and returns this result
	halt      context.CancelFunc // with live: a stop cuts a result command in flight
	cancel    context.CancelFunc // with live: Close ends the loop
}

// Supervisor holds the live processes of one engine's runs, in memory. Its
// kinds start a run's process and watch the run; Stop ends one; Close ends
// them all.
type Supervisor struct {
	o Options

	// mu is the table lock. Lock order: the watch timer's Fire and the start
	// intent's Record run on a state's loop, inside a transaction, so they
	// take only this lock, for a map read or a flag write, and Fire's signal
	// to a run's loop is a non-blocking send. Fire's stall check follows it
	// too: it takes the lock to read whether the run is held and when it
	// last wrote to its terminal, lets go, and only then writes through
	// Needs you on its own transaction. The lock is never held across a
	// Submit, a subprocess, a Wait or an End: those block on the loop Fire
	// runs on, or for seconds. A stop and a run's loop are serialised
	// without it: Stop cancels the loop's result command and waits for the
	// loop to return before it writes. A terminal read takes no lock and
	// writes nothing to the store: it sets the held run's atomic time.
	mu     sync.Mutex
	get    func(ctx context.Context, root string) (*state.State, error)
	runs   map[key]*held
	closed bool
	wg     sync.WaitGroup // one per run's loop, which joins its other goroutines
}

// New returns a Supervisor that holds no run.
func New(o Options) *Supervisor {
	o.Grace = cmp.Or(o.Grace, 5*time.Second)
	o.ResultTimeout = cmp.Or(o.ResultTimeout, 2*time.Minute)
	o.StopTimeout = cmp.Or(o.StopTimeout, 30*time.Second)
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Supervisor{o: o, get: o.State, runs: map[key]*held{}}
}

// UseState sets how the supervisor reaches a repo's state, for an engine
// that can only say so once it is built.
func (s *Supervisor) UseState(get func(ctx context.Context, root string) (*state.State, error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.get = get
}

// register puts the run in the table as starting. The second result is true
// when the table already holds the run live: a Do carried out again in the
// engine that started the process, which must leave it alone.
func (s *Supervisor) register(p staterun.StartPayload) (*held, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := key{p.Store, p.Run}
	if h := s.runs[k]; h != nil && h.live {
		return h, true
	}
	h := &held{key: k, p: p, started: make(chan struct{}), end: make(chan struct{}, 1), done: make(chan struct{})}
	s.runs[k] = h
	return h, false
}

// drop takes h out of the table, if the table still holds it.
func (s *Supervisor) drop(h *held) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runs[h.key] == h {
		delete(s.runs, h.key)
	}
}

// output reports whether the table holds the run, starting or live, and when
// its process last wrote to its terminal: the zero time when it has not.
func (s *Supervisor) output(k key) (time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h := s.runs[k]; h == nil {
		return time.Time{}, false
	} else if at := h.output.Load(); at != nil {
		return *at, true
	}
	return time.Time{}, true
}

// Live returns how many runs the supervisor holds, starting or live, for
// store directories other than except: the runs of the other repos the
// engine has open. It follows the lock order of Supervisor.mu: it takes only
// the table lock, for the map read, so a state's loop may call it inside a
// transaction.
func (s *Supervisor) Live(except string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for k := range s.runs {
		if k.store != except {
			n++
		}
	}
	return n
}

// setFinishing marks, or unmarks, a run whose loop is ending it with its own
// valid result, so the watch timer leaves its stop line alone.
func (s *Supervisor) setFinishing(h *held, on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h.finishing = on
}

// Stop ends a run as stopped by in.By and returns it. A run that has already
// ended is refused, naming how it ended, and so is an empty By; nothing is
// run for either. For a run the supervisor holds it cuts a result command in
// flight, runs the stop line the run was started with, ends the process and
// waits for it; for one that is still starting it makes the start start
// nothing; for any other it runs in.StopCmd. Then it records the stop through
// Needs you, which ends the run's open items and adds none, and removes the
// run's directory.
//
// Once the run is known not to have ended, Stop finishes whatever happens to
// ctx: it works on a context of its own, bounded by StopTimeout plus twice
// Grace, so a caller that gives up never leaves an ended process with no
// record of who stopped it.
func (s *Supervisor) Stop(ctx context.Context, st *state.State, in StopIn) (staterun.Run, error) {
	record := staterun.StopIn{Run: in.Run, By: in.By}
	if strings.TrimSpace(in.By) == "" {
		return needsyou.Stop(ctx, st, record) // refuses: nobody is named
	}
	d, err := staterun.Show(ctx, st, in.Run)
	if err != nil {
		return staterun.Run{}, err
	}
	if !d.Ended.IsZero() {
		return needsyou.Stop(ctx, st, record) // refuses, naming how it ended
	}
	limit := s.o.StopTimeout + 2*s.o.Grace
	own, cancel := context.WithTimeout(context.WithoutCancel(ctx), limit)
	defer cancel()
	h, live := s.stopping(key{in.Store, in.Run})
	switch {
	case h == nil && in.StopCmd != "":
		change, run := d.Pursuit+"/"+d.Change, strconv.FormatInt(in.Run, 10)
		s.command(own, in.StopCmd, in.Root, change, run, "", s.o.StopTimeout)
	case h != nil && live:
		<-h.done // the loop has run the stop line and ended the process
	case h != nil:
		select { // Do sees the stop asked and starts nothing
		case <-h.started:
		case <-own.Done():
			return staterun.Run{}, own.Err()
		}
	}
	if h != nil {
		defer s.drop(h) // after the stop is recorded: no Fire sees the run unheld before
	}
	// A context of its own again: ending the process may have used the first up.
	own, cancel = context.WithTimeout(context.WithoutCancel(ctx), limit)
	defer cancel()
	out, err := needsyou.Stop(own, st, record)
	if err == nil {
		_ = os.RemoveAll(runDir(in.Store, in.Run)) // a directory left behind harms nothing
	}
	return out, err
}

// stopping finds the run for Stop and marks the stop on it: a live run's
// loop is told to stop, cutting a result command in flight, and a starting
// one's Do is told to start nothing.
func (s *Supervisor) stopping(k key) (h *held, live bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h = s.runs[k]; h == nil {
		return nil, false
	}
	if h.live {
		h.halt()
	} else {
		h.abort = resStopped
	}
	return h, h.live
}

// command runs one bound command line as a subprocess, in root, with its
// placeholders filled and the run's environment, and waits for it.
func (s *Supervisor) command(ctx context.Context, line, root, change, run, spec string, timeout time.Duration) bound.Outcome {
	return bound.Run(ctx, bound.Command{Line: bound.Fill(line, change, run), Dir: root,
		Env: bound.Environ(s.o.Env, run, change, spec), Timeout: timeout, Tail: staterun.TailMax})
}

// Close ends every process the supervisor holds and cuts every result and
// stop command in flight, then waits for every goroutine it owns. It writes
// nothing to the store: the next engine's watch timer ends those runs as
// error. A run whose start is carried out after Close starts no process.
func (s *Supervisor) Close() {
	s.mu.Lock()
	s.closed = true
	for _, h := range s.runs {
		if h.live {
			h.cancel()
		}
	}
	s.mu.Unlock()
	s.wg.Wait()
}
