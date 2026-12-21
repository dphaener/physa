//go:build linux || darwin

package runs

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/dphaener/physa/internal/engine/bound"
	"github.com/dphaener/physa/internal/engine/osc"
	"github.com/dphaener/physa/internal/engine/pty"
	specfile "github.com/dphaener/physa/internal/engine/runs/spec"
	"github.com/dphaener/physa/internal/state"
	"github.com/dphaener/physa/internal/state/needsyou"
	staterun "github.com/dphaener/physa/internal/state/run"
)

// start is the start intent's Do once the run is registered. It returns the
// Do's result: resStarted with the process running and its loop started, or
// why no process runs.
func (s *Supervisor) start(ctx context.Context, h *held) string {
	p := h.p
	failed := func(what string, err error) string { return resFailed + what + ": " + err.Error() }
	s.mu.Lock()
	get := s.get
	s.mu.Unlock()
	if get == nil {
		return resFailed + "the engine gave its supervisor no way to reach the repo's state"
	}
	st, err := get(ctx, p.Root)
	if err != nil {
		return failed("reaching the repo's state", err)
	}
	spec, err := specfile.Of(ctx, st, p.Run)
	if err != nil {
		return failed("reading the run's change", err)
	}
	if !spec.Run.Ended.IsZero() {
		return resEnded
	}
	if res := s.goLive(h, nil, nil); res != "" { // asked to start nothing, before the mark
		return res
	}
	dir := runDir(p.Store, p.Run)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return failed("making the run directory", err)
	}
	mark, err := os.OpenFile(filepath.Join(dir, markName), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return resLost
	} else if err != nil {
		return failed("marking the run as started", err)
	}
	if err := mark.Close(); err != nil {
		return failed("marking the run as started", err)
	}
	slice, err := specfile.Slice(ctx, p.Root, spec.Change.Capability)
	if err != nil {
		return failed("writing the spec file", err)
	}
	path, err := specfile.Write(dir, specfile.In{Pursuit: p.Pursuit, Change: spec.Change, Slice: slice})
	if err != nil {
		return failed("writing the spec file", err)
	}
	w := &watch{s: s, h: h, st: st, change: p.Pursuit + "/" + p.Change, run: strconv.FormatInt(p.Run, 10), spec: path,
		q: queue{wake: make(chan struct{}, 1)}, exit: make(chan struct{}), eof: make(chan struct{})}
	w.proc, err = pty.Start(pty.Options{Command: bound.Fill(p.Start, w.change, w.run), Dir: p.Root,
		Env: bound.Environ(s.o.Env, w.run, w.change, path)})
	if err != nil {
		return failed("starting the run's process", err)
	}
	go w.wait()
	go w.read()
	runCtx, cancel := context.WithCancel(context.Background())
	askCtx, halt := context.WithCancel(runCtx)
	if res := s.goLive(h, halt, cancel); res != "" { // asked to start nothing while it started
		cancel()
		w.release(s.o.Grace, 0)
		return res
	}
	go w.loop(runCtx, askCtx)
	return resStarted
}

// goLive says whether the run's start must start nothing after all, and why:
// a stop or an end was asked while it was starting, or the supervisor is
// closed. Otherwise it returns "" and, given the loop's two cancel functions,
// marks the run live and counts its loop, in one step under the table lock,
// so a Stop or a Close sees either a starting run or a live one.
func (s *Supervisor) goLive(h *held, halt, cancel context.CancelFunc) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case h.abort != "":
		return h.abort
	case s.closed:
		return resFailed + "the engine stopped as the run's process was starting"
	case halt != nil:
		h.live, h.halt, h.cancel = true, halt, cancel
		s.wg.Add(1)
	}
	return ""
}

// queue holds the state reports read from a run's terminal until its loop
// takes them: a slice under a lock, with a one-slot channel that wakes the
// loop. The reader never waits for the loop, so the terminal is drained, and
// its queries answered, even while a result or stop command runs.
type queue struct {
	mu    sync.Mutex
	items []osc.Report
	wake  chan struct{}
}

func (q *queue) put(reports []osc.Report) {
	if len(reports) == 0 {
		return
	}
	q.mu.Lock()
	q.items = append(q.items, reports...)
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default: // the loop has a wake waiting already
	}
}

func (q *queue) take() []osc.Report {
	q.mu.Lock()
	defer q.mu.Unlock()
	reports := q.items
	q.items = nil
	return reports
}

// watch is one live run: its process and the three goroutines the supervisor
// owns for it. wait reaps the process, read drains its terminal, and loop
// supervises the run to its end and joins the other two, in release.
type watch struct {
	s                 *Supervisor
	h                 *held
	st                *state.State // asked for once, kept for the run
	proc              *pty.Process
	change, run, spec string        // as the bound commands are given them
	q                 queue         // the reports read and not yet applied
	exit              chan struct{} // closed when the process has been reaped
	eof               chan struct{} // closed when the terminal's output has ended
	last              string        // loop only: the last state it wrote
	released          bool          // loop only, or Do before the loop exists
}

func (w *watch) wait() {
	_, _ = w.proc.Wait() // the code decides nothing: the result does
	close(w.exit)
}

// read drains the terminal until its output ends: it queues the state
// reports and types the terminal's answers to the program's queries. After
// each read that returned bytes it sets the held run's last output time, in
// memory: output is the run's progress, a state report the loop will skip as
// a repeat included, and no read writes to the store.
func (w *watch) read() {
	defer close(w.eof)
	var r osc.Reader
	out, buf := w.proc.Output(), make([]byte, 4096)
	for {
		n, err := out.Read(buf)
		if n > 0 {
			at := w.s.o.Now()
			w.h.output.Store(&at)
		}
		reports, answers := r.Feed(buf[:n])
		if len(answers) > 0 {
			_, _ = w.proc.Write(answers) // a terminal that takes no answer is ending: the next Read says so
		}
		w.q.put(reports)
		if err != nil {
			return
		}
	}
}

// next is what the loop does next: goOn, or how its run's supervision ends.
type next int

const (
	goOn     next = iota
	finished      // a valid result was stored, which ended the run
	errored       // the run was ended as error, its process gone
	gone          // the run ended some other way in the store
	fault         // a write failed for a reason that is no refusal
	halted        // a Stop is ending the run
	closing       // the supervisor is closing
)

// loop supervises the run. ctx ends when the supervisor closes; askCtx, its
// child, also when a Stop begins. When the process exits it first lets the
// terminal's output end, then applies every report still queued, in order,
// and only then, if the run has not ended, asks for the result once more.
func (w *watch) loop(ctx, askCtx context.Context) {
	defer w.s.wg.Done()
	defer close(w.h.done)
	how := goOn
	for how == goOn {
		select {
		case <-ctx.Done():
			how = closing
		case <-askCtx.Done():
			how = halted
		case <-w.h.end:
			how = gone
		case <-w.q.wake:
			how = w.reports(ctx, askCtx)
		case <-w.exit:
			w.release(w.s.o.Grace, w.s.o.Grace)
			if how = w.reports(ctx, askCtx); how == goOn {
				how = w.ask(ctx, askCtx, true)
			}
		}
	}
	grace, drain := w.s.o.Grace, w.s.o.Grace
	switch how {
	case closing:
		grace, drain = min(grace, 2*time.Second), 0
	case finished, halted:
		if w.h.p.Stop != "" { // its failure changes nothing: the process is ended next
			w.s.command(ctx, w.h.p.Stop, w.h.p.Root, w.change, w.run, w.spec, w.s.o.StopTimeout)
		}
	}
	w.release(grace, drain)
	if how == finished || how == errored || how == gone {
		// Only after a write that ended the run has landed. A directory that
		// cannot be removed harms nothing: no run has its number again.
		_ = os.RemoveAll(runDir(w.h.p.Store, w.h.p.Run))
	}
	if how != halted && how != closing { // a Stop drops the run itself, once the stop is recorded
		w.s.drop(w.h)
	}
}

// cut says whether the loop must stop what it is doing: the supervisor is
// closing, or a Stop has begun.
func cut(ctx, askCtx context.Context) next {
	switch {
	case ctx.Err() != nil:
		return closing
	case askCtx.Err() != nil:
		return halted
	}
	return goOn
}

// unwritten says how the loop ends after a write to the run failed: the run
// had ended another way, or the write itself failed.
func unwritten(ctx, askCtx context.Context, err error) next {
	if how := cut(ctx, askCtx); how != goOn {
		return how
	}
	if errors.Is(err, staterun.ErrEnded) || errors.Is(err, staterun.ErrUnknownRun) {
		return gone
	}
	return fault
}

// reports applies the queued reports in order: each state is written through
// Needs you unless it is the last one this loop wrote, and every done asks
// for the result. A skipped repeat loses nothing: Needs you keeps the state
// the harness last reported in the store, and gives it back to a run whose
// last open ask is answered.
func (w *watch) reports(ctx, askCtx context.Context) next {
	for reports := w.q.take(); len(reports) > 0; reports = w.q.take() {
		for _, r := range reports {
			if how := cut(ctx, askCtx); how != goOn {
				return how
			}
			if r.State != w.last {
				if _, err := needsyou.SetState(ctx, w.st, staterun.StateIn{Run: w.h.p.Run, State: r.State}); err != nil {
					return unwritten(ctx, askCtx, err)
				}
				w.last = r.State
			}
			if r.State == staterun.StateDone {
				if how := w.ask(ctx, askCtx, false); how != goOn {
					return how
				}
			}
		}
	}
	return goOn
}

// ask asks the harness for the run's result with the bound result command
// and stores a valid one, which ends the run. Only the loop asks, so never
// two at once for a run. An invalid result changes nothing while the process
// runs; the final one, asked after the process has exited, ends the run as
// error with the reason and the end of the command's stderr.
func (w *watch) ask(ctx, askCtx context.Context, final bool) next {
	p := w.h.p
	var out bound.Outcome
	in, reason := staterun.ResultIn{}, "the harness binding has no result command"
	if p.Result != "" {
		out = w.s.command(askCtx, p.Result, p.Root, w.change, w.run, w.spec, w.s.o.ResultTimeout)
		if how := cut(ctx, askCtx); how != goOn {
			return how
		}
		var r bound.Result
		r, reason = out.Result()
		in = staterun.ResultIn{Run: p.Run, Branch: r.Branch, Commit: r.Commit, PR: r.PR}
	}
	if reason == "" {
		// Marked before the write, so a Fire that sees the run ended by it
		// never cuts the stop line short.
		w.s.setFinishing(w.h, true)
		_, err := needsyou.Result(ctx, w.st, in)
		if err == nil {
			return finished
		}
		w.s.setFinishing(w.h, false)
		if !errors.Is(err, staterun.ErrMissing) && !errors.Is(err, staterun.ErrBadCommit) {
			return unwritten(ctx, askCtx, err)
		}
		reason = err.Error()
	}
	if !final {
		return goOn
	}
	if _, err := needsyou.SetState(ctx, w.st, staterun.StateIn{Run: p.Run, State: staterun.StateError, Reason: reason, StderrTail: out.Stderr}); err != nil {
		return unwritten(ctx, askCtx, err)
	}
	return errored
}

// release ends the run's process group, waits for the process, gives the
// terminal's output drain to end, then closes the terminal and waits for the
// reader. A process left holding the terminal is killed with the rest of the
// group, so it cannot keep the run from ending. Only its first call acts.
//
// After the process has exited by itself the group is signalled once it has
// been reaped, since the terminal's Wait reaps: the group's id could be
// another's by then only if every member is gone and the system has gone
// round all its process ids in that instant.
func (w *watch) release(grace, drain time.Duration) {
	if w.released {
		return
	}
	w.released = true
	w.proc.End(grace)
	<-w.exit
	t := time.NewTimer(drain)
	defer t.Stop()
	select {
	case <-w.eof:
	case <-t.C:
		_ = syscall.Kill(-w.proc.Pid(), syscall.SIGKILL) // ESRCH: the group is gone already
	}
	_ = w.proc.Close() // the reader's Read returns; nothing else holds it
	<-w.eof
}
