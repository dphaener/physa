package workapi

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"time"

	"github.com/dphaener/physa/client/run"
	"github.com/dphaener/physa/internal/api"
	"github.com/dphaener/physa/internal/binding"
	"github.com/dphaener/physa/internal/engine/runs"
	"github.com/dphaener/physa/internal/engine/slots"
	"github.com/dphaener/physa/internal/forge"
	"github.com/dphaener/physa/internal/state"
	"github.com/dphaener/physa/internal/state/drive"
	"github.com/dphaener/physa/internal/state/needsyou"
	staterun "github.com/dphaener/physa/internal/state/run"
	"github.com/dphaener/physa/internal/workapi/runout"
)

// EngineIn is what Engine builds an engine's methods and state options from.
type EngineIn struct {
	// Env is the engine's environment: git's, and the one the bound
	// commands' environment is made from.
	Env []string
	// Name names the person running Physa on this machine, as the CLI names
	// them; "" when no name can be had. idea.add and run.stop use it.
	Name func(ctx context.Context, dir string) string
	// State is the base state options the supervisor's kinds are added to:
	// StateOptions(Env) in production, a test's own (or the zero value) in
	// tests.
	State state.Options
	// Grace, ResultTimeout and StopTimeout are the supervisor's durations; 0
	// means its defaults.
	Grace, ResultTimeout, StopTimeout time.Duration
	// Dir is the engine's settings directory, the one it serves: the loop
	// reads the machine's slots from its slots file at each look.
	Dir string
	// Forge gives the forge the loop reads PR states from, for a repo root:
	// GitHub in production; nil means no forge.
	Forge func(root string) forge.Forge
	// DriveEvery and DriveForgeEvery are the loop's tick and forge cadences;
	// 0 means its defaults.
	DriveEvery, DriveForgeEvery time.Duration
}

// Engine builds the engine's methods, its state options and the close of its
// run supervisor, all sharing one supervisor. build is what the engine calls
// with its state opener, which the supervisor then reaches each repo's state
// through; opts is in.State with the supervisor's and the loop's timer and
// intent kinds added, the loop counting the supervisor's live runs and binding
// as run.start does; closeRuns ends every run process the supervisor holds and
// is called once the engine has returned.
func Engine(in EngineIn) (build func(get func(ctx context.Context, repo string) (*state.State, error)) []api.Method, opts state.Options, closeRuns func()) {
	sup := runs.New(runs.Options{Env: in.Env, Grace: in.Grace, ResultTimeout: in.ResultTimeout, StopTimeout: in.StopTimeout, Now: in.State.Now})
	timers, intents := sup.Kinds()
	loopTimers, loopIntents := drive.Kinds(drive.Options{Env: in.Env, NewForge: in.Forge, Bind: bind, Live: sup.Live,
		Slots: func() int { return slots.Count(in.Dir) }, Every: in.DriveEvery, ForgeEvery: in.DriveForgeEvery})
	opts = in.State
	opts.Timers = slices.Concat(in.State.Timers, timers, loopTimers)
	opts.Intents = slices.Concat(in.State.Intents, intents, loopIntents)
	build = func(get func(ctx context.Context, repo string) (*state.State, error)) []api.Method {
		sup.UseState(get)
		return methods(get, in.Env, in.Name, sup)
	}
	return build, opts, sup.Close
}

// noRuns is what run.start, run.stop and pursuit.drive reply in an engine
// built from Methods and StateOptions, which hold no supervisor and no loop.
func noRuns() error {
	return &api.Error{Code: api.CodeInternal, Message: "this engine has no run supervisor: it cannot start or stop a run"}
}

// storeDir reads the store directory of the repo whose state st is, with a
// command that writes nothing: the directory the run's start records, and
// the key the supervisor holds the run by.
func storeDir(ctx context.Context, st *state.State) (string, error) {
	var dir string
	err := st.Submit(ctx, func(tx *state.Tx) error { dir = tx.StoreDir(); return nil })
	if err == nil && dir == "" {
		err = errors.New("the repo's state has no store directory")
	}
	return dir, err
}

// where opens the repo's state and finds its store directory and its root,
// the store directory's grandparent (03 §18).
func (g getter) where(ctx context.Context, repo string) (st *state.State, store, root string, err error) {
	if st, err = g.open(ctx, repo); err != nil {
		return nil, "", "", err
	}
	if store, err = storeDir(ctx, st); err != nil {
		return nil, "", "", err
	}
	return st, store, filepath.Dir(filepath.Dir(store)), nil
}

// bind loads the harness binding of the repo at root, for run.start and the
// loop alike: its level and command lines, with the pursuit and change left
// empty. A repo with no binding, or one with problems, is bad_request saying
// why no run can start there.
func bind(root string) (staterun.StartIn, error) {
	b, err := binding.Load(filepath.Join(root, binding.Path))
	if errors.As(err, new(*binding.Error)) {
		return staterun.StartIn{}, &api.Error{Code: api.CodeBadRequest, Message: "the harness binding " + binding.Path + " has problems: " + err.Error()}
	} else if err != nil {
		return staterun.StartIn{}, err
	}
	if b.Level() == 0 {
		return staterun.StartIn{}, &api.Error{Code: api.CodeBadRequest, Message: "the repo has no harness binding: " + binding.Path + " needs a start and a result command to start a run"}
	}
	return staterun.StartIn{Level: b.Level(), StartCmd: b.Run.Start, ResultCmd: b.Run.Result, StopCmd: b.Run.Stop,
		Stall: b.Run.Stall}, nil
}

// startStopMethods are run.start and run.stop, which start a run's process
// and stop it through the supervisor sup; nil sup makes both reply an error.
func startStopMethods(g getter, name func(context.Context, string) string, sup *runs.Supervisor) []api.Method {
	const (
		repo    = `"repo":"/home/me/code/shop"`
		runJSON = `{"id":1,"pursuit":"try-a-quiet-mode","change":"quiet-flag","plan_revision":1,"level":1,"state":"working","started":"2026-11-22T10:00:00Z"}`
	)
	return []api.Method{
		api.Define("run.start", "Starts a run of a planned change: the engine runs the harness binding's start command in a terminal it owns.",
			[]string{"The repo needs a harness binding (" + binding.Path + ") of level 1 or more, with a start and a result command; with none, or one with problems, it replies bad_request and creates no run.",
				"The run is created in the state working at the binding's level, as run.create creates one; the pursuit and the change must exist and the change must be in the pursuit's current plan.",
				"It replies once the run exists and its start is written, never waiting for the process. The engine then sets the run's state from what the process reports and asks the result command for its result, which ends the run."},
			`{`+repo+`,"pursuit":"try-a-quiet-mode","change":"quiet-flag"}`, runJSON,
			func(ctx context.Context, _ *api.Conn, in run.StartIn) (run.Out, error) {
				if sup == nil {
					return run.Out{}, noRuns()
				}
				st, _, root, err := g.where(ctx, in.Repo)
				if err != nil {
					return run.Out{}, err
				}
				start, err := bind(root)
				if err != nil {
					return run.Out{}, err
				}
				start.Pursuit, start.Change = in.Pursuit, in.Change
				r, err := needsyou.Start(ctx, st, start)
				return runout.Run(r), refused(err)
			}),
		api.Define("run.stop", "Stops a run: the engine ends its process and the run ends in the state stopped, saying who stopped it.",
			[]string{"stopped is set only by the engine, here; run.state refuses it. The end reason is \"stopped by <by>\"; left out, by is the person's name, and when none can be had it replies bad_request.",
				"For a run whose process the engine holds, it runs the stop command the run was started with, ends the process and waits for it; for any other it runs the harness binding's stop command, if there is one. A missing or broken binding means no stop command, never a refusal to stop.",
				"It replies once the run has ended as stopped. A run that has already ended replies bad_request naming how it ended, and nothing is run; an unknown run replies bad_request naming it."},
			`{`+repo+`,"run":1,"by":"ann"}`,
			`{"id":1,"pursuit":"try-a-quiet-mode","change":"quiet-flag","plan_revision":1,"level":1,"state":"stopped","end_reason":"stopped by ann","started":"2026-11-22T10:00:00Z","ended":"2026-11-22T10:20:00Z"}`,
			func(ctx context.Context, _ *api.Conn, in run.StopIn) (run.Out, error) {
				if sup == nil {
					return run.Out{}, noRuns()
				}
				st, store, root, err := g.where(ctx, in.Repo)
				if err != nil {
					return run.Out{}, err
				}
				by := in.By
				if by == "" {
					if by = name(ctx, root); by == "" {
						return run.Out{}, &api.Error{Code: api.CodeBadRequest, Message: "the by is missing, and no person could be named to stop the run"}
					}
				}
				b, _ := binding.Load(filepath.Join(root, binding.Path)) // a missing or broken binding has no stop line
				r, err := sup.Stop(ctx, st, runs.StopIn{Run: in.Run, By: by, Store: store, Root: root, StopCmd: b.Run.Stop})
				return runout.Run(r), refused(err)
			}),
	}
}
