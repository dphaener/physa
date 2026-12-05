package driveapi

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dphaener/physa/client"
	"github.com/dphaener/physa/internal/api"
	"github.com/dphaener/physa/internal/plan"
	"github.com/dphaener/physa/internal/signal"
	"github.com/dphaener/physa/internal/state"
	"github.com/dphaener/physa/internal/state/drive"
	stateplan "github.com/dphaener/physa/internal/state/plan"
	staterun "github.com/dphaener/physa/internal/state/run"
	"github.com/dphaener/physa/internal/state/work"
	"github.com/dphaener/physa/internal/store"
)

var bg = context.Background()

// env serves the two methods over a real socket, on a state opened on a
// scratch store with the loop's kinds and no binding, so the loop's looks
// start nothing. What the methods' functions answer is set per test.
type env struct {
	t    *testing.T
	s    *state.State
	root string
	c    *client.Client

	mu      sync.Mutex
	name    string // what name answers
	bindErr error  // what bind fails with, if set
	binds   int    // how many times bind was called
}

func newEnv(t *testing.T) *env {
	t.Helper()
	tmp, err := os.MkdirTemp("", "px") // short, for the socket's path
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(tmp) })
	e := &env{t: t, root: filepath.Join(tmp, "repo"), name: "cy"}
	dir := filepath.Join(e.root, ".git", "physa")
	st, err := store.Open(bg, dir)
	if err != nil {
		t.Fatal(err)
	}
	timers, intents := drive.Kinds(drive.Options{})
	if e.s, err = state.Open(st, state.Options{StoreDir: dir, Timers: timers, Intents: intents}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.s.Close(bg); st.Close() })
	where := func(_ context.Context, repo string) (work.Submitter, string, error) {
		if repo != e.root {
			return nil, "", &api.Error{Code: api.CodeBadRequest, Message: "not served: " + repo}
		}
		return e.s, e.root, nil
	}
	name := func(context.Context, string) string { e.mu.Lock(); defer e.mu.Unlock(); return e.name }
	bind := func(string) (staterun.StartIn, error) {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.binds++
		return staterun.StartIn{Level: 1, StartCmd: "start", ResultCmd: "result"}, e.bindErr
	}
	refused := func(err error) error {
		if errors.As(err, new(*work.Refusal)) {
			return &api.Error{Code: api.CodeBadRequest, Message: err.Error()}
		}
		return err
	}
	e.c = serve(t, tmp, Methods(where, name, bind, refused)...)
	return e
}

// serve runs a server for the methods on a Unix socket in dir and dials it,
// closing everything when the test ends.
func serve(t *testing.T, dir string, methods ...api.Method) *client.Client {
	t.Helper()
	socket := filepath.Join(dir, "engine.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := api.NewServer(api.NewTable(methods...), api.Hooks{})
	hs := &http.Server{Handler: srv}
	served := make(chan struct{})
	go func() {
		defer close(served)
		hs.Serve(ln)
	}()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(bg, 2*time.Second)
		defer cancel()
		hs.Shutdown(ctx)
		srv.Close(ctx)
		<-served
	})
	ctx, cancel := context.WithTimeout(bg, 2*time.Second)
	defer cancel()
	c, err := client.Dial(ctx, socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func (e *env) set(name string, bindErr error) {
	e.mu.Lock()
	e.name, e.bindErr = name, bindErr
	e.mu.Unlock()
}

// pursuit adds an idea and starts its pursuit, with a plan of two changes,
// b after a, when withPlan is set.
func (e *env) pursuit(slug string, withPlan bool) {
	e.t.Helper()
	if _, err := work.AddIdea(bg, e.s, work.IdeaIn{Text: slug, Slug: slug, Person: "ana"}); err != nil {
		e.t.Fatal(err)
	}
	sig := signal.Signal{Claim: "Fewer pings.", For: "pings fall", Against: "pings stay", Window: "2099-01-01", Resolver: "ana"}
	if _, err := work.StartPursuit(bg, e.s, work.PursueIn{Slug: slug, Signal: sig, Person: "ana"}); err != nil {
		e.t.Fatal(err)
	}
	if !withPlan {
		return
	}
	changes := []plan.Change{
		{Name: "a", Capability: "ideas", What: "Do a.", Acceptance: []string{"it works"}},
		{Name: "b", Capability: "ideas", What: "Do b.", Acceptance: []string{"it works"}, After: []string{"a"}},
	}
	if _, err := stateplan.Set(bg, e.s, stateplan.SetIn{Pursuit: slug, Person: "ana", Plan: plan.Plan{Changes: changes}}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) call(method string, in, out any) error {
	ctx, cancel := context.WithTimeout(bg, 5*time.Second)
	defer cancel()
	return e.c.Call(ctx, method, in, out)
}

// badRequest checks the call replies bad_request with a message holding
// every part of want.
func (e *env) badRequest(method string, in any, want ...string) {
	e.t.Helper()
	var ae *api.Error
	if err := e.call(method, in, nil); !errors.As(err, &ae) || ae.Code != api.CodeBadRequest {
		e.t.Fatalf("%s: err = %v, want bad_request", method, err)
	}
	for _, w := range want {
		if !strings.Contains(ae.Message, w) {
			e.t.Errorf("%s: message %q lacks %q", method, ae.Message, w)
		}
	}
}

// driven reads whether the pursuit is driven, from the store.
func (e *env) driven(slug string) bool {
	e.t.Helper()
	s, err := drive.Read(bg, e.s, slug)
	if err != nil {
		e.t.Fatal(err)
	}
	return s.Driven
}

func TestDriveRepliesDrivenThenAlready(t *testing.T) {
	e := newEnv(t)
	e.pursuit("quiet", true)
	var out client.DriveOut
	if err := e.call("pursuit.drive", client.DriveIn{Repo: e.root, Pursuit: "quiet"}, &out); err != nil {
		t.Fatal(err)
	}
	if out.Pursuit != "quiet" || !out.Driven || out.By != "cy" || !strings.HasSuffix(out.At, "Z") || out.Already || len(out.Changes) != 2 ||
		out.Changes[0] != (client.DriveChangeOut{Change: "a", State: "ready"}) ||
		out.Changes[1] != (client.DriveChangeOut{Change: "b", State: "held", Reason: "after a has not landed"}) {
		t.Fatalf("pursuit.drive = %+v", out)
	}
	var again client.DriveOut
	if err := e.call("pursuit.drive", client.DriveIn{Repo: e.root, Pursuit: "quiet", Person: "bo"}, &again); err != nil {
		t.Fatal(err)
	}
	if !again.Already || again.By != "cy" || again.At != out.At {
		t.Errorf("pursuit.drive again = %+v, want already, still by cy", again)
	}
}

func TestDriveRefusedWhenTheBindingFails(t *testing.T) {
	e := newEnv(t)
	e.pursuit("quiet", true)
	e.set("cy", &api.Error{Code: api.CodeBadRequest, Message: "the repo has no harness binding"})
	e.badRequest("pursuit.drive", client.DriveIn{Repo: e.root, Pursuit: "quiet"}, "no harness binding")
	if e.driven("quiet") {
		t.Error("a refused pursuit.drive drove the pursuit")
	}
	e.set("cy", errors.New("no run supervisor"))
	var ae *api.Error
	if err := e.call("pursuit.drive", client.DriveIn{Repo: e.root, Pursuit: "quiet"}, nil); !errors.As(err, &ae) || ae.Code != api.CodeInternal {
		t.Errorf("a bind fault: err = %v, want internal", err)
	}
}

func TestDriveRefusedWithNobodyNamedOrByTheStore(t *testing.T) {
	e := newEnv(t)
	e.pursuit("quiet", true)
	e.pursuit("bare", false)
	e.set("", nil)
	e.badRequest("pursuit.drive", client.DriveIn{Repo: e.root, Pursuit: "quiet"}, "person is missing", "turn the loop on")
	e.badRequest("pursuit.drive", client.DriveIn{Repo: e.root, Pursuit: "bare", Person: "ann"}, `"bare" has no plan`)
	e.badRequest("pursuit.drive", client.DriveIn{Repo: e.root, Pursuit: "nope", Person: "ann"}, `"nope"`)
	e.badRequest("pursuit.drive", client.DriveIn{Repo: "/elsewhere", Pursuit: "quiet", Person: "ann"}, "not served")
	if e.driven("quiet") || e.driven("bare") {
		t.Error("a refused pursuit.drive drove a pursuit")
	}
}

func TestAgainRefusedUnlessTheChangeWaits(t *testing.T) {
	e := newEnv(t)
	e.pursuit("quiet", true)
	e.badRequest("pursuit.again", client.AgainIn{Repo: e.root, Pursuit: "quiet", Change: "a", Person: "ann"}, "is not driven")
	if err := e.call("pursuit.drive", client.DriveIn{Repo: e.root, Pursuit: "quiet"}, nil); err != nil {
		t.Fatal(err)
	}
	e.badRequest("pursuit.again", client.AgainIn{Repo: e.root, Pursuit: "quiet", Change: "a", Person: "ann"}, `"quiet/a" is not waiting on a person`)
	e.set("", nil)
	e.badRequest("pursuit.again", client.AgainIn{Repo: e.root, Pursuit: "quiet", Change: "a"}, "person is missing", "answer for the change")
	e.mu.Lock()
	binds := e.binds
	e.mu.Unlock()
	if binds != 1 {
		t.Errorf("bind was called %d times, want once, by pursuit.drive alone", binds)
	}
}

func TestMethodsAreDescribed(t *testing.T) {
	e := newEnv(t)
	for _, m := range []string{"pursuit.drive", "pursuit.again"} {
		var d api.Description
		if err := e.call("api.describe", api.DescribeInput{Name: m}, &d); err != nil {
			t.Fatalf("describe %s: %v", m, err)
		}
		if d.Summary == "" || d.RequestExample == "" || d.ResponseExample == "" || !strings.Contains(strings.Join(d.Notes, " "), "Only a pursuit someone opted in is driven") {
			t.Errorf("describe %s = %+v", m, d)
		}
		for name, p := range d.Input.Properties {
			if p.Description == "" {
				t.Errorf("%s: input field %s has no description", m, name)
			}
		}
		for name, p := range d.Output.Properties {
			if p.Description == "" {
				t.Errorf("%s: output field %s has no description", m, name)
			}
		}
	}
}
