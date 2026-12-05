package github

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/dphaener/physa/internal/forge"
)

const sha = "0123456789abcdef0123456789abcdef01234567"

func statusArgs(state, desc string) []string {
	return []string{"api", "--method", "POST", "repos/{owner}/{repo}/statuses/" + sha,
		"-f", "state=" + state, "-f", "context=physa/record", "-f", "description=" + desc}
}

func TestSetStatusSuccessAndPending(t *testing.T) {
	for _, tc := range []struct{ state, desc string }{
		{forge.StateSuccess, "The record is complete."},
		{forge.StatePending, "Acceptance item 2 has no outcome."},
	} {
		f := &stdinFake{}
		err := NewWithStdinRunner(".", f.run).SetStatus(t.Context(), sha, forge.Status{Context: "physa/record", State: tc.state, Description: tc.desc})
		if err != nil || len(f.calls) != 1 {
			t.Fatalf("%s: err = %v, calls = %d", tc.state, err, len(f.calls))
		}
		want := statusArgs(tc.state, tc.desc)
		if !reflect.DeepEqual(f.calls[0].args, want) {
			t.Errorf("args = %v, want %v", f.calls[0].args, want)
		}
		t.Logf("gh %s", strings.Join(f.calls[0].args, " "))
	}
}

func TestSetStatusCutsTheDescription(t *testing.T) {
	f := &stdinFake{}
	long := strings.Repeat("é", 200)
	if err := NewWithStdinRunner(".", f.run).SetStatus(t.Context(), sha, forge.Status{Context: "physa/record", State: forge.StatePending, Description: long}); err != nil {
		t.Fatal(err)
	}
	got := strings.TrimPrefix(f.calls[0].args[len(f.calls[0].args)-1], "description=")
	if utf8.RuneCountInString(got) != 140 || !utf8.ValidString(got) {
		t.Errorf("description has %d runes, valid %v", utf8.RuneCountInString(got), utf8.ValidString(got))
	}
}

func TestSetStatusKeepsAShortDescription(t *testing.T) {
	f := &stdinFake{}
	desc := strings.Repeat("a", 140)
	if err := NewWithStdinRunner(".", f.run).SetStatus(t.Context(), sha, forge.Status{Context: "physa/record", State: forge.StateSuccess, Description: desc}); err != nil {
		t.Fatal(err)
	}
	if got := f.calls[0].args[len(f.calls[0].args)-1]; got != "description="+desc {
		t.Errorf("description changed: %q", got)
	}
}

func TestSetStatusRunnerFailureIsClassed(t *testing.T) {
	for name, tc := range map[string]struct {
		err   error
		class error
	}{
		"unauthenticated": {&Error{ExitCode: 4, Stderr: "To get started with GitHub CLI, please run:  gh auth login"}, forge.ErrUnauthenticated},
		"not found":       {&Error{ExitCode: 1, Stderr: "gh: Not Found (HTTP 404)"}, forge.ErrNotFound},
	} {
		f := &stdinFake{err: tc.err}
		err := NewWithStdinRunner(".", f.run).SetStatus(t.Context(), sha, forge.Status{Context: "physa/record", State: forge.StateSuccess})
		if !errors.Is(err, tc.class) {
			t.Errorf("%s: err = %v, want class %v", name, err, tc.class)
		}
		var fe *forge.Error
		if !errors.As(err, &fe) {
			t.Errorf("%s: err %v is not a forge.Error", name, err)
		}
	}
}

func TestSetStatusRefusesBadInput(t *testing.T) {
	ok := forge.Status{Context: "physa/record", State: forge.StateSuccess}
	for name, tc := range map[string]struct {
		commit string
		s      forge.Status
	}{
		"empty commit":     {"", ok},
		"short commit":     {"abc123", ok},
		"upper case":       {strings.ToUpper(sha), ok},
		"not hex":          {strings.Repeat("g", 40), ok},
		"a ref":            {"refs/heads/main", ok},
		"empty context":    {sha, forge.Status{State: forge.StateSuccess}},
		"failure state":    {sha, forge.Status{Context: "physa/record", State: "failure"}},
		"empty state":      {sha, forge.Status{Context: "physa/record"}},
		"upper case state": {sha, forge.Status{Context: "physa/record", State: "Success"}},
	} {
		f := &stdinFake{}
		err := NewWithStdinRunner(".", f.run).SetStatus(t.Context(), tc.commit, tc.s)
		if err == nil {
			t.Errorf("%s: want an error", name)
		}
		if len(f.calls) != 0 {
			t.Errorf("%s: %d calls recorded, want none", name, len(f.calls))
		}
		t.Logf("%s refused: %v (calls: %d)", name, err, len(f.calls))
	}
}
