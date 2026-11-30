package initrun

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dphaener/physa/internal/adapter"
	"github.com/dphaener/physa/internal/command"
	"github.com/dphaener/physa/internal/forge"
	"github.com/dphaener/physa/internal/initrecord"
	"github.com/dphaener/physa/internal/store"
	"github.com/dphaener/physa/internal/walk"
)

var walkAreaOf = regexp.MustCompile("## The area `([^`]+)`")

// walkReplies answers each area of areasReply by its name.
var walkReplies = map[string]string{
	"zz-area-marker":   "```json\n" + `{"capabilities":[{"name":"zz-cap-marker","promise":"zz-cap-promise.","sources":["web/app.js"],"tests":[],"docs":[]}],"shared":[]}` + "\n```",
	"zz-second-marker": "```json\n" + `{"capabilities":[{"name":"zz-cap-second","promise":"zz-cap-second-promise.","sources":["main.go"],"tests":[],"docs":[]}],"shared":[]}` + "\n```",
}

// walkAgent answers the walk phase's sessions by the area their message names
// and gives every other session to next, when set. Each walk session reports
// tokens ({10, 2} when zero). The session of an area in fail fails as an agent
// failure does. The session of the area cut waits until a session of
// another area has ended, then calls cancel and ends as a stopped session
// does once its ctx is done. areas holds the area of each walk session
// started.
type walkAgent struct {
	mu     sync.Mutex
	starts int
	areas  []string
	next   adapter.Adapter
	tokens adapter.Tokens
	fail   map[string]bool
	cut    string
	cancel context.CancelFunc
	ended  chan struct{} // closed when a session of an area other than cut ended
	once   sync.Once
}

func (a *walkAgent) Name() string { return "fake" }

func (a *walkAgent) Start(ctx context.Context, s adapter.Spec) (adapter.Session, error) {
	if !strings.HasPrefix(s.System, strings.TrimRight(walk.Walk, "\n")) {
		return a.next.Start(ctx, s)
	}
	m := walkAreaOf.FindStringSubmatch(s.Prompt)
	name := ""
	if m != nil {
		name = m[1]
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.starts++
	a.areas = append(a.areas, name)
	if a.ended == nil {
		a.ended = make(chan struct{})
	}
	t := cmp.Or(a.tokens, adapter.Tokens{Input: 10, Output: 2})
	res := adapter.Result{Text: walkReplies[name], Model: "fake-model", Tokens: t, SessionID: s.SessionID}
	return &walkSession{a: a, ctx: ctx, area: name, res: res, usage: s.Usage}, nil
}

// walkSession is one walk session of a walkAgent.
type walkSession struct {
	a     *walkAgent
	ctx   context.Context
	area  string
	res   adapter.Result
	usage func(adapter.Tokens)
}

func (s *walkSession) Wait() (adapter.Result, error) {
	if s.usage != nil {
		s.usage(s.res.Tokens)
	}
	switch {
	case s.area == s.a.cut && s.a.cut != "":
		<-s.a.ended
		s.a.cancel()
		<-s.ctx.Done()
		return adapter.Result{Tokens: adapter.Tokens{Input: 5}}, fmt.Errorf("%w: %w", adapter.ErrFailed, s.ctx.Err())
	case s.a.fail[s.area]:
		defer s.a.once.Do(func() { close(s.a.ended) })
		return adapter.Result{Tokens: s.res.Tokens}, fmt.Errorf("%w: the agent stopped", adapter.ErrFailed)
	}
	defer s.a.once.Do(func() { close(s.a.ended) })
	return s.res, nil
}

// walked is the areas of the walk sessions a started, sorted.
func (a *walkAgent) walked() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Sorted(slices.Values(a.areas))
}

// walkEnv is areasEnv with the areas phase already run.
func walkEnv(t *testing.T) (Env, *walkAgent) {
	t.Helper()
	a := &walkAgent{next: &areaAgent{}}
	env := areasEnv(t, a)
	if code, _, errOut := runInit(env, "--areas"); code != 0 {
		t.Fatalf("areas: %d %s", code, errOut)
	}
	return env, a
}

func TestWalkPrintsTheFootprints(t *testing.T) {
	t.Parallel()
	env, a := walkEnv(t)
	code, out, errOut := runInit(env, "--walk")
	if code != 0 || a.starts != 2 {
		t.Fatalf("code %d, %d sessions\nstdout %s\nstderr %s", code, a.starts, out, errOut)
	}
	for _, want := range []string{"zz-cap-marker", "zz-cap-second", "Model: fake-model"} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
	st, err := env.Store(context.Background(), env.Proc.Dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if rec, ok, err := walk.Load(t.Context(), initrecord.Of(st)); !ok || err != nil || len(rec.Capabilities) != 2 {
		t.Errorf("walk stored: %+v %v %v", rec, ok, err)
	}
	if spent, err := initrecord.Of(st).Spending(context.Background()); err != nil || len(spent) == 0 || spent[len(spent)-1].Phase != "walk" {
		t.Errorf("spending %v %v", spent, err)
	}
}

func TestWalkJSON(t *testing.T) {
	t.Parallel()
	env, _ := walkEnv(t)
	code, out, errOut := runInit(env, "--walk", "--json")
	var doc map[string]any
	if err := json.Unmarshal([]byte(out), &doc); code != 0 || err != nil || !strings.Contains(out, "zz-cap-marker") {
		t.Errorf("code %d, err %v\nstdout %s\nstderr %s", code, err, out, errOut)
	}
}

func TestWalkWithoutAreasSaysToRunAreasFirst(t *testing.T) {
	t.Parallel()
	env := areasEnv(t, &areaAgent{})
	a := &areaAgent{}
	env.Agent = func(string) (adapter.Adapter, error) { a.starts++; return a, nil }
	code, out, errOut := runInit(env, "--walk")
	if code != 2 || out != "" || a.starts != 0 || !strings.Contains(errOut, "run physa init --areas first") {
		t.Errorf("code %d, %d agents\nstdout %s\nstderr %s", code, a.starts, out, errOut)
	}
}

func TestWalkOnAStoppedGatherWarnsAndRuns(t *testing.T) {
	t.Parallel()
	dir, _ := remoteRepo(t)
	a := &walkAgent{next: &areaAgent{}}
	env := fullEnv(t, dir, nil, a)
	shortWait(&env, 3*time.Minute)
	f, _ := stoppingForge(fixedNow(&env))
	env.Forge = func(string) forge.Forge { return f }
	if code, _, errOut := runInit(env, "--gather"); code != 2 {
		t.Fatalf("gather: code %d\n%s", code, errOut)
	}
	if code, _, errOut := runInit(env, "--areas"); code != 0 {
		t.Fatalf("areas: %d %s", code, errOut)
	}
	code, out, errOut := runInit(env, "--walk")
	if code != 0 || !strings.Contains(out, "zz-cap-") || !strings.Contains(errOut, "physa init: warning: the stored gather was stopped short by the forge") {
		t.Errorf("code %d\nstdout %s\nstderr %s", code, out, errOut)
	}
}

func TestWalkIsBadUsageWithOtherFlags(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"--areas"}, {"--gather"}, {"--recover"}, {"--write"}, {"--push"}, {"--hooks"},
		{"--answers", "x"}, {"--yes"}, {"--only", "x"}, {"--since", "2026-01-01"}, {"--max-prs", "3"}} {
		if code, _, _ := runInit(testEnv(t, t.TempDir(), nil, nil), append([]string{"--walk"}, args...)...); code != command.BadUsage {
			t.Errorf("--walk %v: code %d, want bad usage", args, code)
		}
	}
}

// TestWalkFootprintsNeverReachTheMap: the footprints are kept in init's record
// under .git/physa and the repo is untouched by --walk; the map written from
// what init stored lists the walk's capabilities by name and promise, and
// holds none of the file paths of their footprints.
func TestWalkFootprintsNeverReachTheMap(t *testing.T) {
	t.Parallel()
	dir, _ := remoteRepo(t)
	r := newRoutedAgent()
	r.replies = map[string]string{"zz-cap-marker": capReply("marker"), "zz-cap-second": capReply("second")}
	a := &walkAgent{next: &areaAgent{next: r}}
	env := fullEnv(t, dir, &prForge{mergedFake: mergedFake{prs: []forge.PR{{Number: 3, Title: "A change", Body: "why", MergedAt: time.Now()}}}}, a)
	env.Store = func(context.Context, string) (*store.Store, error) {
		return store.Open(context.Background(), filepath.Join(dir, ".git", "physa"))
	}
	for _, args := range [][]string{{"--gather"}, {"--areas"}} {
		if code, _, errOut := runInit(env, args...); code != 0 {
			t.Fatalf("%v: %d %s", args, code, errOut)
		}
	}
	before := personState(t, dir)
	if code, out, errOut := runInit(env, "--walk"); code != 0 || !strings.Contains(out, "zz-cap-marker") {
		t.Fatalf("walk: %d\n%s\n%s", code, out, errOut)
	}
	if after := personState(t, dir); after != before {
		t.Errorf("--walk changed the working copy:\nbefore %s\nafter  %s", before, after)
	}
	if got := gitIn(t, dir, "branch", "--list", "physa/*"); strings.TrimSpace(got) != "" {
		t.Errorf("--walk made a branch: %s", got)
	}
	if got := gitIn(t, dir, "ls-files", ".physa"); got != "" {
		t.Errorf(".physa is tracked: %s", got)
	}
	for _, args := range [][]string{{"--place"}, {"--recover", "--write"}} {
		if code, _, errOut := runInit(env, args...); code != 0 {
			t.Fatalf("%v: %d %s", args, code, errOut)
		}
	}
	st, err := env.Store(context.Background(), env.Proc.Dir)
	if err != nil {
		t.Fatal(err)
	}
	rec, ok, err := walk.Load(t.Context(), initrecord.Of(st))
	st.Close()
	if !ok || err != nil || len(rec.Capabilities) != 2 {
		t.Fatalf("the footprints were not kept through the placements and the recovery: %+v %v %v", rec, ok, err)
	}
	files := strings.Fields(gitIn(t, dir, "ls-tree", "-r", "--name-only", "physa/init"))
	if !slices.Contains(files, ".physa/capabilities/zz-cap-marker/index.md") || !slices.Contains(files, ".physa/capabilities/zz-cap-second/index.md") {
		t.Fatalf("physa/init holds %v, without the walk's capabilities", files)
	}
	if idx := gitIn(t, dir, "show", "physa/init:.physa/capabilities/zz-cap-marker/index.md"); !strings.Contains(idx, "zz-cap-promise.") {
		t.Errorf("the capability's promise is not the walk's:\n%s", idx)
	}
	for _, f := range files {
		if !strings.HasPrefix(f, ".physa/") && f != "AGENTS.md" { // the repo's own files, not the map's
			continue
		}
		body := gitIn(t, dir, "show", "physa/init:"+f)
		for _, word := range []string{"web/app.js", "main.go"} {
			if strings.Contains(body, word) || strings.Contains(f, word) {
				t.Errorf("%s holds %q", f, word)
			}
		}
	}
}

// TestStuckWalkAreaFailsAndContinues checks that a --walk in which one
// area's session fails exits 2, names that area, says the other is kept and
// that physa init --walk walks only what is left, and stores no walk; a
// second --walk starts a session only for the stuck area and stores the walk.
func TestStuckWalkAreaFailsAndContinues(t *testing.T) {
	t.Parallel()
	env, a := walkEnv(t)
	a.fail = map[string]bool{"zz-second-marker": true}
	code, out, errOut := runInit(env, "--walk")
	if code != 2 || out != "" || a.starts != 2 {
		t.Fatalf("code %d, sessions %v\nstdout %s\nstderr %s", code, a.walked(), out, errOut)
	}
	want := "physa init: 1 of 2 areas did not end whole: zz-second-marker: "
	if !strings.Contains(errOut, want) || !strings.HasSuffix(errOut, "; the other 1 is kept, and physa init --walk walks only what is left\n") {
		t.Errorf("stderr lacks %q or does not end with what was kept:\n%s", want, errOut)
	}
	if _, wk, _, _, _ := stored(t, env); wk {
		t.Error("a walk was stored")
	}

	b := &walkAgent{next: &areaAgent{}}
	env.Agent = func(string) (adapter.Adapter, error) { return b, nil }
	code, out, errOut = runInit(env, "--walk")
	if code != 0 || !slices.Equal(b.walked(), []string{"zz-second-marker"}) {
		t.Fatalf("second walk: code %d, sessions %v, want only zz-second-marker\nstdout %s\nstderr %s", code, b.walked(), out, errOut)
	}
	if _, wk, _, _, _ := stored(t, env); !wk {
		t.Error("the continued walk stored no walk")
	}
}
