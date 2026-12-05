package look

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dphaener/physa/internal/forge"
)

var bg = context.Background()

// fakeForge answers PRState from its maps and records every URL asked.
type fakeForge struct {
	states map[string]forge.PRState
	errs   map[string]error
	asked  []string
}

func (f *fakeForge) Name() string                                { return "fake" }
func (f *fakeForge) PRExists(context.Context, int) (bool, error) { return false, nil }
func (f *fakeForge) ChangePR(context.Context, string) (forge.PR, bool, error) {
	return forge.PR{}, false, nil
}

func (f *fakeForge) PRState(_ context.Context, url string) (forge.PRState, error) {
	f.asked = append(f.asked, url)
	if err := f.errs[url]; err != nil {
		return "", err
	}
	return f.states[url], nil
}

// readOnly is a forge that cannot read PR states.
type readOnly struct{ forge.Forge }

// repo makes a scratch git repo and returns its root and its store directory.
func repo(t *testing.T) (root, store string) {
	t.Helper()
	root = t.TempDir()
	runGit(t, root, "init", "-q", "-b", "main")
	return root, filepath.Join(root, ".git", "physa")
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=T", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func commit(t *testing.T, root, name, message string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, name), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, root, "add", "-A")
	runGit(t, root, "commit", "-q", "-m", message)
}

// do runs Do on in and reads its result.
func do(t *testing.T, in In, d Deps) Out {
	t.Helper()
	d.Env = os.Environ()
	payload, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	if err := Check(payload); err != nil {
		t.Fatalf("Check refused the payload: %v", err)
	}
	result, err := Do(bg, payload, d)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	var out Out
	if err := json.Unmarshal([]byte(result), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

var at = time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)

const (
	pr1 = "https://forge.example/pr/1"
	pr2 = "https://forge.example/pr/2"
	pr3 = "https://forge.example/pr/3"
)

func three() []PR { return []PR{{Run: 1, URL: pr1}, {Run: 2, URL: pr2}, {Run: 3, URL: pr3}} }

func TestDoReadsLandedTheBindingAndTheSlots(t *testing.T) {
	root, store := repo(t)
	commit(t, root, "a", "Land a\n\nChange: quiet/a")
	commit(t, root, "b", "Land another pursuit's\n\nChange: loud/b")
	bind := Binding{Level: 2, Start: "harness start", Result: "harness result", Stop: "harness stop"}
	var bound string
	out := do(t, In{Store: store, Pursuit: "quiet", At: at}, Deps{
		Bind:  func(root string) (Binding, error) { bound = root; return bind, nil },
		Slots: func() int { return 3 },
	})
	if len(out.Landed) != 1 || out.Landed["a"].Commit == "" || out.VCSError != "" {
		t.Fatalf("landed = %+v, error %q; want only a", out.Landed, out.VCSError)
	}
	if out.Bind != bind || out.BindError != "" || out.Slots != 3 || bound != root {
		t.Fatalf("bind = %+v (%q) for %q, slots %d; want the binding of %s and 3", out.Bind, out.BindError, bound, out.Slots, root)
	}
	if out.Forge != "" || len(out.Seen) != 0 {
		t.Fatalf("forge = %q, seen %v; want no forge asked", out.Forge, out.Seen)
	}
}

func TestDoWithNoBindSaysWhyAndCountsOneSlot(t *testing.T) {
	_, store := repo(t)
	out := do(t, In{Store: store, Pursuit: "quiet", At: at}, Deps{})
	if out.BindError != NoBind || out.Slots != 1 {
		t.Fatalf("bind error = %q, slots %d; want %q and 1", out.BindError, out.Slots, NoBind)
	}
	out = do(t, In{Store: store, Pursuit: "quiet", At: at}, Deps{Bind: func(string) (Binding, error) {
		return Binding{Level: 2, Start: "x"}, errors.New("the repo has no harness binding")
	}})
	if out.BindError != "the repo has no harness binding" || out.Bind != (Binding{}) {
		t.Fatalf("bind = %+v, error %q; want no binding and the reason", out.Bind, out.BindError)
	}
}

func TestDoCarriesAVersionControlFailureAsText(t *testing.T) {
	store := filepath.Join(t.TempDir(), ".git", "physa") // no repo there
	out := do(t, In{Store: store, Pursuit: "quiet", At: at}, Deps{})
	if out.VCSError == "" || len(out.Landed) != 0 {
		t.Fatalf("vcs error = %q, landed %v; want the failure as text and nothing landed", out.VCSError, out.Landed)
	}
}

func TestDoAsksEachPRAndOneUnreadablePRHidesNoOther(t *testing.T) {
	_, store := repo(t)
	ff := &fakeForge{
		states: map[string]forge.PRState{pr1: forge.PROpen, pr3: forge.PRMerged},
		errs:   map[string]error{pr2: &forge.Error{Class: forge.ErrNotFound, Reason: "no such PR"}},
	}
	out := do(t, In{Store: store, Pursuit: "quiet", PRs: three(), At: at}, Deps{NewForge: func(string) forge.Forge { return ff }})
	want := []Seen{{Run: 1, URL: pr1, State: forge.PROpen}, {Run: 3, URL: pr3, State: forge.PRMerged}}
	if !slices.Equal(out.Seen, want) || out.Forge != ForgeOK || out.ForgeError != "" {
		t.Fatalf("seen = %+v, forge %q (%q); want %+v and ok", out.Seen, out.Forge, out.ForgeError, want)
	}
	if len(out.Unread) != 1 || !strings.HasPrefix(out.Unread[0], pr2+": ") {
		t.Fatalf("unread = %v, want the second PR and why", out.Unread)
	}
	if !slices.Equal(ff.asked, []string{pr1, pr2, pr3}) {
		t.Fatalf("asked = %v, want each PR in order", ff.asked)
	}
}

func TestDoKeepsAnUnknownStateUnseen(t *testing.T) {
	_, store := repo(t)
	ff := &fakeForge{states: map[string]forge.PRState{pr1: "draft"}}
	out := do(t, In{Store: store, Pursuit: "quiet", PRs: three()[:1], At: at}, Deps{NewForge: func(string) forge.Forge { return ff }})
	if len(out.Seen) != 0 || len(out.Unread) != 1 || !strings.Contains(out.Unread[0], `"draft"`) {
		t.Fatalf("seen = %v, unread = %v; want the state named and nothing seen", out.Seen, out.Unread)
	}
}

func TestDoStopsAtAFailingForgeAndKeepsWhatItSaw(t *testing.T) {
	_, store := repo(t)
	for _, c := range []struct {
		name  string
		err   error
		retry time.Time
	}{
		{"a rate limit with a later reset", &forge.RateLimit{RetryAfter: 10 * time.Minute, Reset: at.Add(30 * time.Minute)}, at.Add(30 * time.Minute)},
		{"a rate limit with a retry-after", &forge.RateLimit{Secondary: true, RetryAfter: 10 * time.Minute}, at.Add(10 * time.Minute)},
		{"a rate limit with no time", &forge.RateLimit{}, at},
		{"no forge", &forge.Error{Class: forge.ErrUnavailable, Reason: "gh is not installed"}, time.Time{}},
		{"no login", &forge.Error{Class: forge.ErrUnauthenticated, Reason: "gh has no login"}, time.Time{}},
	} {
		t.Run(c.name, func(t *testing.T) {
			ff := &fakeForge{states: map[string]forge.PRState{pr1: forge.PRClosed, pr3: forge.PROpen}, errs: map[string]error{pr2: c.err}}
			out := do(t, In{Store: store, Pursuit: "quiet", PRs: three(), At: at}, Deps{NewForge: func(string) forge.Forge { return ff }})
			if out.Forge != ForgeFailed || out.ForgeError == "" || !out.ForgeRetry.Equal(c.retry) {
				t.Fatalf("forge = %q (%q), retry %s; want failed, with retry %s", out.Forge, out.ForgeError, out.ForgeRetry, c.retry)
			}
			if !slices.Equal(out.Seen, []Seen{{Run: 1, URL: pr1, State: forge.PRClosed}}) {
				t.Fatalf("seen = %+v, want the first PR kept", out.Seen)
			}
			if !slices.Equal(ff.asked, []string{pr1, pr2}) {
				t.Fatalf("asked = %v, want the asking stopped at the failure", ff.asked)
			}
		})
	}
}

func TestDoDoesNotAskTheForge(t *testing.T) {
	_, store := repo(t)
	ff := &fakeForge{states: map[string]forge.PRState{pr1: forge.PROpen}}
	forgeOf := func(f forge.Forge) func(string) forge.Forge { return func(string) forge.Forge { return f } }
	for _, c := range []struct {
		name string
		in   In
		d    Deps
	}{
		{"before its next time", In{PRs: three(), ForgeNext: at.Add(time.Second)}, Deps{NewForge: forgeOf(ff)}},
		{"with no PR to ask about", In{}, Deps{NewForge: forgeOf(ff)}},
		{"when it cannot read PR states", In{PRs: three()}, Deps{NewForge: forgeOf(readOnly{ff})}},
		{"when there is none", In{PRs: three()}, Deps{NewForge: forgeOf(nil)}},
		{"when none is configured", In{PRs: three()}, Deps{}},
	} {
		t.Run(c.name, func(t *testing.T) {
			c.in.Store, c.in.Pursuit, c.in.At = store, "quiet", at
			out := do(t, c.in, c.d)
			if out.Forge != "" || len(out.Seen) != 0 || len(ff.asked) != 0 {
				t.Fatalf("forge = %q, seen %v, asked %v; want the forge not asked", out.Forge, out.Seen, ff.asked)
			}
		})
	}
	// At its next time exactly, the forge is asked.
	out := do(t, In{Store: store, Pursuit: "quiet", PRs: three()[:1], ForgeNext: at, At: at}, Deps{NewForge: forgeOf(ff)})
	if out.Forge != ForgeOK || len(out.Seen) != 1 {
		t.Fatalf("forge = %q, seen %v; want it asked once its next time has come", out.Forge, out.Seen)
	}
}

func TestCheckRefuses(t *testing.T) {
	for _, c := range []struct {
		name string
		in   In
		says string
	}{
		{"no store", In{Pursuit: "quiet", At: at}, "needs the store directory"},
		{"no pursuit", In{Store: "/s", At: at}, "needs the store directory"},
		{"no time", In{Store: "/s", Pursuit: "quiet"}, "needs the store directory"},
		{"a PR that is not https", In{Store: "/s", Pursuit: "quiet", At: at, PRs: []PR{{Run: 1, URL: "--repo=evil"}}}, `not "--repo=evil"`},
		{"a PR in upper case", In{Store: "/s", Pursuit: "quiet", At: at, PRs: []PR{{Run: 1, URL: "HTTPS://forge.example/pr/1"}}}, "starts with https://"},
		{"a PR of no run", In{Store: "/s", Pursuit: "quiet", At: at, PRs: []PR{{URL: pr1}}}, "starts with https://"},
	} {
		t.Run(c.name, func(t *testing.T) {
			payload, _ := json.Marshal(c.in)
			if err := Check(payload); err == nil || !strings.Contains(err.Error(), c.says) {
				t.Fatalf("Check = %v, want a refusal saying %q", err, c.says)
			}
		})
	}
	if err := Check(json.RawMessage(`{`)); err == nil {
		t.Fatal("Check took a payload that is not JSON")
	}
}

func TestDoFailsOnlyOnAnUnreadablePayload(t *testing.T) {
	if _, err := Do(bg, json.RawMessage(`{`), Deps{}); err == nil || !strings.Contains(err.Error(), "read the look's payload") {
		t.Fatalf("Do = %v, want an error naming the payload", err)
	}
}
