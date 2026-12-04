package github

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/dphaener/physa/internal/forge"
)

const prURL = "https://github.com/o/r/pull/7"

var prStateArgs = []string{"pr", "view", prURL, "--json", "state", "--jq", ".state"}

func TestPRState(t *testing.T) {
	for out, want := range map[string]forge.PRState{
		"OPEN\n": forge.PROpen, "MERGED\n": forge.PRMerged, "CLOSED": forge.PRClosed,
	} {
		f := &stdinFake{out: out}
		got, err := NewWithStdinRunner(".", f.run).PRState(t.Context(), prURL)
		if err != nil || got != want {
			t.Errorf("%q: got %q, %v, want %q", out, got, err, want)
		}
		if len(f.calls) != 1 || !reflect.DeepEqual(f.calls[0].args, prStateArgs) {
			t.Errorf("%q: calls = %v, want one read %v", out, f.calls, prStateArgs)
		}
	}
}

func TestPRStateUnknown(t *testing.T) {
	f := &stdinFake{out: "DRAFT\n"}
	got, err := NewWithStdinRunner(".", f.run).PRState(t.Context(), prURL)
	if err == nil || got != "" || !strings.Contains(err.Error(), `"DRAFT"`) {
		t.Fatalf("got %q, %v; want an error naming DRAFT", got, err)
	}
}

func TestPRStateNotFound(t *testing.T) {
	f := &stdinFake{err: &Error{Stderr: "GraphQL: Could not resolve to a PullRequest (HTTP 404)", ExitCode: 1}}
	_, err := NewWithStdinRunner(".", f.run).PRState(t.Context(), prURL)
	if !errors.Is(err, forge.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestPRStateLimit(t *testing.T) {
	f := &stdinFake{err: &Error{Stderr: "You have exceeded a secondary rate limit.", ExitCode: 1}}
	_, err := NewWithStdinRunner(".", f.run).PRState(t.Context(), prURL)
	var l *forge.RateLimit
	if !errors.As(err, &l) {
		t.Fatalf("err = %v (%T), want a *forge.RateLimit", err, err)
	}
	t.Log(l)
}
