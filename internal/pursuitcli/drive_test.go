//go:build linux || darwin

package pursuitcli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/dphaener/physa/client"
	"github.com/dphaener/physa/internal/api"
	"github.com/dphaener/physa/internal/forge"
	"github.com/dphaener/physa/internal/ideacli"
)

// fakeLoop stands in for pursuit.drive and pursuit.again: it records what it
// is called with and replies with out, or refuses with err.
type fakeLoop struct {
	mu    sync.Mutex
	drive []client.DriveIn
	again []client.AgainIn
	out   client.DriveOut
	err   error
}

func (f *fakeLoop) methods() []api.Method {
	const ex = `{"pursuit":"p","driven":true,"already":false,"changes":[]}`
	return []api.Method{
		api.Define("pursuit.drive", "Fake.", nil, `{"repo":"/r","pursuit":"p"}`, ex,
			func(_ context.Context, _ *api.Conn, in client.DriveIn) (client.DriveOut, error) {
				f.mu.Lock()
				defer f.mu.Unlock()
				f.drive = append(f.drive, in)
				return f.out, f.err
			}),
		api.Define("pursuit.again", "Fake.", nil, `{"repo":"/r","pursuit":"p","change":"c"}`, ex,
			func(_ context.Context, _ *api.Conn, in client.AgainIn) (client.DriveOut, error) {
				f.mu.Lock()
				defer f.mu.Unlock()
				f.again = append(f.again, in)
				return f.out, f.err
			}),
	}
}

func (f *fakeLoop) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.drive) + len(f.again)
}

func driveOut(already bool) client.DriveOut {
	return client.DriveOut{Pursuit: "quiet", Driven: true, By: "tester", At: "2026-12-01T10:00:00Z", Already: already, Changes: []client.DriveChangeOut{
		{Change: "a", State: "landed"}, {Change: "b", State: "running"}, {Change: "c", State: "ready"},
		{Change: "d", State: "held", Reason: "after b has not landed"}}}
}

func newLoop(t *testing.T, out client.DriveOut) (*tenv, *fakeLoop) {
	t.Helper()
	f := &fakeLoop{out: out}
	return newTestWith(t, f.methods()), f
}

const changeLines = "  a  landed\n  b  running\n  c  ready\n  d  held: after b has not landed\n"

func TestDriveTextDrivenAndAlreadyDriven(t *testing.T) {
	te, f := newLoop(t, driveOut(false))
	if got, want := te.must("drive", "quiet"), "Driving quiet, turned on by tester.\n"+changeLines; got != want {
		t.Errorf("driven:\n%s\nwant:\n%s", got, want)
	}
	f.out = driveOut(true)
	if got, want := te.must("drive", "quiet"), "Already driving quiet, turned on by tester.\n"+changeLines; got != want {
		t.Errorf("already driven:\n%s\nwant:\n%s", got, want)
	}
	if len(f.drive) != 2 || f.drive[0].Pursuit != "quiet" || f.drive[0].Person != "tester" || f.drive[0].Repo == "" {
		t.Errorf("drive calls: %+v", f.drive)
	}
}

func TestDriveJSONDrivenAlreadyAndAgain(t *testing.T) {
	te, f := newLoop(t, driveOut(false))
	for _, args := range [][]string{{"drive", "quiet", "--json"}, {"drive", "quiet", "--again", "d", "--json"}} {
		var got client.DriveOut
		if err := json.Unmarshal([]byte(te.must(args...)), &got); err != nil || got.Pursuit != "quiet" || got.Already || len(got.Changes) != 4 {
			t.Errorf("%v: %+v, %v", args, got, err)
		}
	}
	f.out = driveOut(true)
	var got client.DriveOut
	if err := json.Unmarshal([]byte(te.must("drive", "quiet", "--json")), &got); err != nil || !got.Already {
		t.Errorf("already: %+v, %v", got, err)
	}
}

func TestDriveAgainTextNamesThePerson(t *testing.T) {
	te, f := newLoop(t, driveOut(false))
	if got, want := te.must("drive", "quiet", "--again", "d"), "quiet/d will be run again.\n"+changeLines; got != want {
		t.Errorf("again:\n%s\nwant:\n%s", got, want)
	}
	if len(f.again) != 1 || f.again[0].Pursuit != "quiet" || f.again[0].Change != "d" || f.again[0].Person != "tester" || len(f.drive) != 0 {
		t.Errorf("calls: drive %+v again %+v", f.drive, f.again)
	}
}

func TestDriveAgainInAgentSessionIsRefusedBeforeTheEngine(t *testing.T) {
	te, f := newLoop(t, driveOut(false))
	te.setenv("CLAUDE_CODE_SESSION_ID", "x")
	te.setenv("CLAUDECODE", "1")
	te.e.Person = func(string, forge.Forge, io.Writer) string { t.Error("person asked"); return "" }
	errs := te.fails("drive", "x", "--again", "y")
	if want := "physa pursuit drive: A person must answer for this change: physa is running inside a Claude Code session.\n"; errs != want {
		t.Errorf("stderr %q, want %q", errs, want)
	}
	if n := f.calls(); n != 0 {
		t.Errorf("the engine was called %d times", n)
	}
}

func TestDriveInAgentSessionNamesTheAgentAndThePerson(t *testing.T) {
	te, f := newLoop(t, driveOut(false))
	te.setenv("CLAUDE_CODE_SESSION_ID", "x")
	te.setenv("CLAUDECODE", "1")
	te.must("drive", "quiet")
	if len(f.drive) != 1 || f.drive[0].Person != "Claude Code session, on behalf of tester" {
		t.Errorf("calls: %+v", f.drive)
	}
}

func TestDriveWithNoPersonToName(t *testing.T) {
	te, f := newLoop(t, driveOut(false))
	te.e.Person = func(_ string, _ forge.Forge, stderr io.Writer) string {
		io.WriteString(stderr, "no person: set one\n")
		return ""
	}
	for _, args := range [][]string{{"drive", "quiet"}, {"drive", "quiet", "--again", "d"}} {
		if errs := te.fails(args...); errs != "no person: set one\n" {
			t.Errorf("%v: %q", args, errs)
		}
	}
	if n := f.calls(); n != 0 {
		t.Errorf("the engine was called %d times", n)
	}
}

func TestDriveShowsTheEnginesRefusal(t *testing.T) {
	te, f := newLoop(t, driveOut(false))
	f.err = &api.Error{Code: api.CodeBadRequest, Message: "pursuit quiet has no plan"}
	for _, args := range [][]string{{"drive", "quiet"}, {"drive", "quiet", "--again", "d"}} {
		if errs := te.fails(args...); errs != "physa pursuit drive: pursuit quiet has no plan\n" {
			t.Errorf("%v: %q", args, errs)
		}
	}
}

func TestDriveWithoutAPursuitOffTerminalListsTheChoices(t *testing.T) {
	te, f := newLoop(t, driveOut(false))
	if errs := te.fails("drive"); !strings.Contains(errs, "name a pursuit; there are none yet") {
		t.Errorf("no pursuits: %q", errs)
	}
	te.idea("Try a quiet mode", "")
	te.pursue("try-a-quiet-mode", "--appetite", "1k")
	if errs := te.fails("drive"); !strings.Contains(errs, "try-a-quiet-mode  Try a quiet mode") || !strings.Contains(errs, "usage: physa pursuit drive") {
		t.Errorf("choices: %q", errs)
	}
	if code, _, _ := te.pursuit("drive", "a", "b"); code != 2 || f.calls() != 0 {
		t.Errorf("two pursuits: code %d, calls %d", code, f.calls())
	}
}

func TestShowPrintsWhoDrivesAPursuit(t *testing.T) {
	te, _ := newLoop(t, driveOut(false))
	var b bytes.Buffer
	showPursuit(te.e.View(&b), client.PursuitOut{Slug: "quiet", State: "active", CreatedAt: "2026-12-01T09:00:00Z", DrivenBy: "ann", DrivenAt: "2026-12-01T10:00:00Z"})
	if want := "ann since " + ideacli.When("2026-12-01T10:00:00Z"); !strings.Contains(b.String(), "driven by") || !strings.Contains(b.String(), want) {
		t.Errorf("no driven-by line:\n%s", b.String())
	}
	b.Reset()
	showPursuit(te.e.View(&b), client.PursuitOut{Slug: "quiet", State: "active", CreatedAt: "2026-12-01T09:00:00Z"})
	if strings.Contains(b.String(), "driven by") {
		t.Errorf("an undriven pursuit shows driven by:\n%s", b.String())
	}
}
