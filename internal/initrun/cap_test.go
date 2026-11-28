package initrun

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dphaener/physa/internal/adapter"
	"github.com/dphaener/physa/internal/command"
	"github.com/dphaener/physa/internal/initrecord"
	"github.com/dphaener/physa/internal/recovery"
	"github.com/dphaener/physa/internal/walk"
)

// usageAgent is an agent that reports its plan's usage: one active weekly
// limit at percent.
type usageAgent struct {
	*fakeAgent
	percent float64
	reads   atomic.Int64
}

func (u *usageAgent) Usage(context.Context) (adapter.Usage, error) {
	u.reads.Add(1)
	return adapter.Usage{Limits: []adapter.Limit{{Kind: "weekly_all", Percent: u.percent, Active: true, ResetsAt: time.Date(2026, 11, 30, 14, 0, 0, 0, time.UTC)}}}, nil
}

// recoveredRows is what init's record holds of each capability's recovery.
func recoveredRows(t *testing.T, env Env) map[string]string {
	t.Helper()
	st, err := env.Store(context.Background(), env.Proc.Dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rows, err := initrecord.Of(st).Recovered(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, r := range rows {
		out[r.Capability] = r.Status
	}
	return out
}

// TestCappedRecoverStopsThenContinues checks acceptance 1 for money: a
// --recover capped at $0.60 starts the first capability's session, whose
// budget fits, and refuses the next, whose budget would pass the cap; it
// says the cap was reached, what init spent in dollars and that physa init
// --recover continues, and exits 1. A second --recover with a larger cap
// recovers only the capability left.
func TestCappedRecoverStopsThenContinues(t *testing.T) {
	t.Parallel()
	a := newRoutedAgent()
	a.priced, a.recovers = true, 300_000 // each recovering session spends about $1.20
	a.replies["delivery"] = recoverReply // checks clean, so no retry starts a second session
	env := areasEnv(t, a)
	for _, phase := range []string{"--areas", "--walk", "--place"} { // priced, so a budget has a price
		if code, _, errOut := runInit(env, phase); code != 0 {
			t.Fatalf("%s: %d %s", phase, code, errOut)
		}
	}
	before := len(a.started)
	code, out, errOut := runInit(env, "--recover", "--cap", "$0.60")
	t.Logf("first run, sessions %v:\n%s", a.started[before:], errOut)
	if code != 1 {
		t.Fatalf("code %d\nstdout %s\nstderr %s", code, out, errOut)
	}
	first := a.started[before:]
	if len(first) != 1 {
		t.Fatalf("recovering started %v; want one session before the cap", first)
	}
	rows := recoveredRows(t, env)
	rest := "search"
	if first[0] == "search" {
		rest = "delivery"
	}
	if rows[first[0]] != recovery.StatusRecovered || rows[rest] != recovery.StatusNotYet {
		t.Errorf("stored %v", rows)
	}
	for _, want := range []string{
		"physa init: the cap is $0.60: init stops before a session that would pass it; init has spent $0.16 (40k tokens) so far.\n",
		"physa init: " + rest + ": not yet recovered\n",
		"physa init: the cap of $0.60 was reached: nothing more was started and sessions already running finished; init has spent $",
		"To continue, run physa init --recover with a larger --cap, or none.\n",
	} {
		if !strings.Contains(errOut, want) {
			t.Errorf("stderr lacks %q:\n%s", want, errOut)
		}
	}
	if !regexp.MustCompile(`init has spent \$1\.3[0-9] \([0-9.]+k tokens\)\. To continue`).MatchString(errOut) {
		t.Errorf("the spend is not in dollars:\n%s", errOut)
	}
	if strings.Contains(errOut, "failed") {
		t.Errorf("a line says something failed:\n%s", errOut)
	}

	n := len(a.started)
	code, out, errOut = runInit(env, "--recover", "--cap", "$5")
	t.Logf("second run, sessions %v:\n%s", a.started[n:], errOut)
	if code != 0 || !slices.Equal(a.started[n:], []string{rest}) {
		t.Fatalf("code %d, sessions %v; want only %s\nstdout %s\nstderr %s", code, a.started[n:], rest, out, errOut)
	}
	if rows := recoveredRows(t, env); rows["delivery"] != recovery.StatusRecovered || rows["search"] != recovery.StatusRecovered {
		t.Errorf("stored %v", rows)
	}
	if !regexp.MustCompile(`physa init: init has spent \$[0-9.]+ \([0-9.]+k tokens\) of its cap of \$5\.00\.\n`).MatchString(errOut) {
		t.Errorf("no end line against the cap:\n%s", errOut)
	}
}

// TestCappedWalkStopsCleanly checks that a --walk capped at 1k tokens, less
// than any session's budget, starts no session, stores no walk, keeps the
// stored areas, says no area was kept and no phase failed, and gives physa
// init --walk to continue.
func TestCappedWalkStopsCleanly(t *testing.T) {
	t.Parallel()
	env, a := walkEnv(t)
	code, out, errOut := runInit(env, "--walk", "--cap", "1k")
	if code != 1 || a.starts != 0 || out != "" {
		t.Fatalf("code %d, %d sessions\nstdout %s\nstderr %s", code, a.starts, out, errOut)
	}
	for _, want := range []string{
		"physa init: the cap is 1k tokens: init stops before a session that would pass it;",
		"physa init: walk: no area was finished, so nothing of the walk was kept\nphysa init: the cap of 1k tokens was reached: nothing more was started and sessions already running finished; init has spent ",
		"To continue, run physa init --walk with a larger --cap, or none.\n",
	} {
		if !strings.Contains(errOut, want) {
			t.Errorf("stderr lacks %q:\n%s", want, errOut)
		}
	}
	if strings.Contains(errOut, "did not end whole") || strings.Contains(errOut, "not started:") {
		t.Errorf("a line says the walk failed:\n%s", errOut)
	}
	st, err := env.Store(context.Background(), env.Proc.Dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, ok, err := walk.Load(t.Context(), initrecord.Of(st)); ok || err != nil {
		t.Errorf("a walk was stored: %v %v", ok, err)
	}
	if _, ok, err := initrecord.Of(st).Areas(context.Background()); !ok || err != nil {
		t.Errorf("the areas were not kept: %v %v", ok, err)
	}
}

// TestCappedWalkKeepsItsWholeAreasAndContinues checks that a --walk the cap
// stops after one area exits 1, says before the cap's line that the area is
// kept and that physa init --walk walks the other, and stores no walk; a
// second --walk starts a session only for the area left, stores the walk,
// and --place then reads it. It uses the real guard: a cap of 150k tokens
// holds one walk session's budget (about 90k: the reply reserve five times
// over and the prompt twice) but not two at once, and a session the fake
// says used 1M tokens leaves no room for the next, so exactly one area,
// either, is walked whichever starts first.
func TestCappedWalkKeepsItsWholeAreasAndContinues(t *testing.T) {
	t.Parallel()
	env, a := walkEnv(t)
	a.tokens = adapter.Tokens{Input: 1_000_000}
	code, out, errOut := runInit(env, "--walk", "--cap", "150k")
	if code != 1 || a.starts != 1 || out != "" {
		t.Fatalf("code %d, sessions %v\nstdout %s\nstderr %s", code, a.walked(), out, errOut)
	}
	inOrder(t, errOut, "physa init: walk: 1 of 2 areas is kept, and physa init --walk walks the other 1\n",
		"physa init: the cap of 150k tokens was reached: ", "To continue, run physa init --walk with a larger --cap, or none.\n")
	if strings.Contains(errOut, "did not end whole") || strings.Contains(errOut, "nothing of the walk") {
		t.Errorf("a line says the walk failed or kept nothing:\n%s", errOut)
	}
	if ar, wk, _, _, _ := stored(t, env); !ar || wk {
		t.Errorf("areas stored %v, walk stored %v; want the areas kept and no walk", ar, wk)
	}

	first := a.walked()
	b := &walkAgent{next: &areaAgent{}}
	env.Agent = func(string) (adapter.Adapter, error) { return b, nil }
	code, out, errOut = runInit(env, "--walk")
	rest := slices.DeleteFunc([]string{"zz-area-marker", "zz-second-marker"}, func(n string) bool { return slices.Contains(first, n) })
	if code != 0 || !slices.Equal(b.walked(), rest) {
		t.Fatalf("second walk: code %d, sessions %v, want %v\nstdout %s\nstderr %s", code, b.walked(), rest, out, errOut)
	}
	if !strings.Contains(errOut, "physa init: walk: 1 of 2 areas is kept from an earlier walk; walking the other 1\n") {
		t.Errorf("the second walk does not say what it kept:\n%s", errOut)
	}
	if code, _, errOut := runInit(env, "--place"); code != 0 {
		t.Errorf("place on the continued walk: %d %s", code, errOut)
	}
	if _, wk, pl, _, _ := stored(t, env); !wk || !pl {
		t.Errorf("walk stored %v, placements stored %v", wk, pl)
	}
}

// TestStuckWalkAreaBesideTheCapExitsTwo checks that a --walk in which one
// area's session failed and the cap refused the other exits 2, as a
// recovery in which a capability failed does: it names the stuck area and
// still says the cap was reached. The cap holds one session, as in
// TestCappedWalkKeepsItsWholeAreasAndContinues; every walk session fails, so
// whichever area started is the stuck one.
func TestStuckWalkAreaBesideTheCapExitsTwo(t *testing.T) {
	t.Parallel()
	env, a := walkEnv(t)
	a.tokens = adapter.Tokens{Input: 1_000_000}
	a.fail = map[string]bool{"zz-area-marker": true, "zz-second-marker": true}
	code, out, errOut := runInit(env, "--walk", "--cap", "150k")
	if code != 2 || a.starts != 1 || out != "" {
		t.Fatalf("code %d, sessions %v\nstdout %s\nstderr %s", code, a.walked(), out, errOut)
	}
	inOrder(t, errOut, "physa init: 1 of 2 areas did not end whole: "+a.walked()[0]+": ", "no area was finished, so nothing of the walk was kept\n",
		"physa init: the cap of 150k tokens was reached: ")
	if _, wk, _, _, _ := stored(t, env); wk {
		t.Error("a walk was stored")
	}
}

// TestShareCapAtThePlanUsageStartsNoSession checks that a share cap at or
// under the plan's usage starts no session and says when to continue, that
// one above it reads usage before each session and runs, and that a run with
// no --cap says nothing of a cap.
func TestShareCapAtThePlanUsageStartsNoSession(t *testing.T) {
	t.Parallel()
	u := &usageAgent{fakeAgent: recoverAgent(100), percent: 60}
	env := walkedEnv(t, u)
	code, _, errOut := runInit(env, "--recover", "--cap", "60%")
	if code != 1 || u.starts != 0 {
		t.Fatalf("code %d, %d sessions\nstderr %s", code, u.starts, errOut)
	}
	for _, want := range []string{
		"physa init: the cap of 60% was reached: nothing more was started and sessions already running finished; the plan's usage is 60% (weekly_all resets ",
		"To continue, run physa init --recover once the plan's usage is under 60% (weekly_all resets ",
	} {
		if !strings.Contains(errOut, want) {
			t.Errorf("stderr lacks %q:\n%s", want, errOut)
		}
	}
	u.reads.Store(0)
	code, _, errOut = runInit(env, "--recover", "--cap", "80%")
	if code != 0 || u.starts != 2 || u.reads.Load() < 3 { // once to check, then before each session
		t.Fatalf("code %d, %d sessions, %d reads\nstderr %s", code, u.starts, u.reads.Load(), errOut)
	}
	if !strings.Contains(errOut, "physa init: the cap is 80% of the plan's usage: init starts no session while it is at or over that; the plan's usage is 60% (weekly_all resets ") {
		t.Errorf("stderr:\n%s", errOut)
	}
	code, _, errOut = runInit(env, "--recover", "--only", "delivery")
	if code != 0 || strings.Contains(errOut, "the cap") {
		t.Errorf("an uncapped run: code %d\nstderr %s", code, errOut)
	}
}

// TestUsageCapWithoutUsageRefusesToStart checks acceptance 4: a share cap
// with an agent that cannot report its plan's usage refuses the run before
// anything starts, says why and exits 2, with nothing gathered.
func TestUsageCapWithoutUsageRefusesToStart(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	f := oneAgent()
	env := testEnv(t, dir, onePR(), f)
	code, out, errOut := runInit(env, "--cap", "80%")
	want := "physa init: --cap 80% needs the agent's plan usage, and fake cannot report its plan's usage: it has no way to read it\n"
	if code != 2 || f.starts != 0 || out != "" || errOut != want {
		t.Fatalf("code %d, %d sessions\nstdout %s\nstderr %q\nwant %q", code, f.starts, out, errOut, want)
	}
	st, err := env.Store(context.Background(), env.Proc.Dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, ok, err := st.Gathered(context.Background()); ok || err != nil {
		t.Errorf("gathered: %v %v", ok, err)
	}
}

// TestBareCappedRunNamesTheCapFirst checks that a bare capped run's first
// line names the cap beside what a token is worth, that it shows its spend
// in dollars, and that it ends with what init spent against the cap.
func TestBareCappedRunNamesTheCapFirst(t *testing.T) {
	t.Parallel()
	dir, _ := remoteRepo(t)
	a := newRoutedAgent()
	a.priced = true
	env := fullEnv(t, dir, onePR(), a)
	code, out, errOut := runInit(env, "--cap", "$5")
	if code != 0 || !strings.Contains(out, "## delivery: recovered") {
		t.Fatalf("code %d\nstdout %s\nstderr %s", code, out, errOut)
	}
	if want := "physa init: the cap is $5.00: init stops before a session that would pass it; init has spent $0.00 (0 tokens) so far. Spend is shown in tokens;"; !strings.HasPrefix(errOut, want) {
		t.Errorf("stderr starts %q, want %q", errOut, want)
	}
	if !regexp.MustCompile(`physa init: this run spent \$0\.[0-9]{2} \([0-9.]+k tokens\)\.\n`).MatchString(errOut) ||
		!regexp.MustCompile(`physa init: init has spent \$0\.[0-9]{2} \([0-9.]+k tokens\) of its cap of \$5\.00\.\n`).MatchString(errOut) {
		t.Errorf("stderr:\n%s", errOut)
	}
}

// branches lists the physa/ branches of the repo at dir.
func branches(t *testing.T, dir string) string {
	t.Helper()
	return strings.TrimSpace(gitIn(t, dir, "branch", "--list", "physa/*"))
}

// stored says which of the areas, the walk, the placements and the
// consolidation init's record holds, and how many capabilities are recovered.
func stored(t *testing.T, env Env) (areas, walked, placed, consolidated bool, recovered int) {
	t.Helper()
	st, err := env.Store(context.Background(), env.Proc.Dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rec := initrecord.Of(st)
	_, areas, errA := rec.Areas(t.Context())
	_, walked, errW := rec.Walk(t.Context())
	_, placed, errP := rec.Place(t.Context())
	_, consolidated, errC := rec.Consolidated(t.Context())
	rows, errR := rec.Recovered(t.Context())
	if err := errors.Join(errA, errW, errP, errC, errR); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Status == recovery.StatusRecovered {
			recovered++
		}
	}
	return areas, walked, placed, consolidated, recovered
}

// TestBareCappedRunStoppedInTheWalkNamesTheWalkFirst checks that a bare run
// the cap stops before the walk's first session exits 1, keeps the areas,
// says no area of the walk was kept, stores no walk, writes nothing though --write was typed, and gives physa
// init --walk first and each later phase after it, the write flags on the
// --consolidate line alone and the gather's bound on none.
func TestBareCappedRunStoppedInTheWalkNamesTheWalkFirst(t *testing.T) {
	t.Parallel()
	dir, _ := remoteRepo(t)
	a := newRoutedAgent()
	a.priced = true
	a.spend["areas"] = 200_000 // the areas session spends about $0.80
	env := fullEnv(t, dir, onePR(), a)
	code, out, errOut := runInit(env, "--write", "--since", "2025-01-01", "--cap=$0.80")
	t.Logf("sessions %v:\n%s", a.started, errOut)
	if code != 1 || !slices.Equal(a.kinds(), []string{"discover", "areas"}) {
		t.Fatalf("code %d, sessions %v\nstdout %s\nstderr %s", code, a.started, out, errOut)
	}
	if !strings.HasSuffix(errOut, "To continue, run physa init --walk, then physa init --place, physa init --recover and physa init --consolidate --write, with a larger --cap on each line that starts sessions, or none.\n") {
		t.Errorf("stderr:\n%s", errOut)
	}
	inOrder(t, errOut, "physa init: walk: no area was finished, so nothing of the walk was kept\n", "physa init: the cap of $0.80 was reached: ")
	if strings.Contains(errOut, "did not end whole") || strings.Contains(errOut, "this run spent") {
		t.Errorf("the stop is said as a failure, or as a run that ended:\n%s", errOut)
	}
	if ar, wk, _, _, _ := stored(t, env); !ar || wk || branches(t, dir) != "" || strings.Contains(out, "Wrote physa/init") {
		t.Errorf("areas stored %v, walk stored %v, branches %q\nstdout %s", ar, wk, branches(t, dir), out)
	}
}

// TestBareCappedRunStoppedWhileRecoveringContinuesWithRecover checks that a
// bare run the cap stops once the walk is done exits 1, writes nothing though
// --write was typed, and gives physa init --recover, with the words of the
// line --recover takes, then --consolidate with the write flags, to continue.
func TestBareCappedRunStoppedWhileRecoveringContinuesWithRecover(t *testing.T) {
	t.Parallel()
	dir, _ := remoteRepo(t)
	a := newRoutedAgent()
	a.priced = true
	a.spend["walk"] = 250_000 // each walk session spends about $1
	env := fullEnv(t, dir, onePR(), a)
	code, out, errOut := runInit(env, "--write", "--since", "2025-01-01", "--cap=$2")
	t.Logf("sessions %v:\n%s", a.started, errOut)
	if code != 1 || !slices.Equal(a.kinds(), []string{"discover", "areas", "walk"}) {
		t.Fatalf("code %d, sessions %v\nstdout %s\nstderr %s", code, a.started, out, errOut)
	}
	if !strings.HasSuffix(errOut, "To continue, run physa init --recover, then physa init --consolidate --write, with a larger --cap on each line that starts sessions, or none.\n") {
		t.Errorf("stderr:\n%s", errOut)
	}
	if _, wk, pl, co, n := stored(t, env); !wk || !pl || co || n != 0 || branches(t, dir) != "" || strings.Contains(out, "Wrote physa/init") || strings.Contains(errOut, "this run spent") {
		t.Errorf("walk %v, placements %v, consolidation %v, %d recovered, branches %q\nstdout %s", wk, pl, co, n, branches(t, dir), out)
	}
}

// TestBareCappedRunStoppedWhileConsolidatingContinuesWithConsolidate checks
// that a bare run the cap stops before consolidation's first session exits
// 1, keeps what it recovered, stores no consolidation, writes nothing though
// --write was typed, and gives physa init --consolidate with the write flags
// to continue.
func TestBareCappedRunStoppedWhileConsolidatingContinuesWithConsolidate(t *testing.T) {
	t.Parallel()
	dir, _ := remoteRepo(t)
	a := newRoutedAgent()
	a.priced, a.recovers = true, 250_000 // each recovering session spends about $1
	a.replies["delivery"] = recoverReply // checks clean, so no retry starts a session the cap would refuse
	a.replies["search"] = searchTwoRules // two entries in an area, so consolidation starts a session
	env := fullEnv(t, dir, onePR(), a)
	code, out, errOut := runInit(env, "--write", "--since", "2025-01-01", "--cap=$2")
	t.Logf("sessions %v:\n%s", a.started, errOut)
	if code != 1 || slices.Contains(a.started, "consolidate") || !slices.Contains(a.started, "search") {
		t.Fatalf("code %d, sessions %v\nstdout %s\nstderr %s", code, a.started, out, errOut)
	}
	if !strings.HasSuffix(errOut, "To continue, run physa init --consolidate --write with a larger --cap, or none.\n") {
		t.Errorf("stderr:\n%s", errOut)
	}
	if strings.Contains(errOut, "nothing is stored") || strings.Contains(errOut, "could not run") || strings.Contains(errOut, "this run spent") {
		t.Errorf("the stop is said as a failure, or as a run that ended:\n%s", errOut)
	}
	if _, _, _, co, n := stored(t, env); co || n != 2 || branches(t, dir) != "" || strings.Contains(out, "Wrote physa/init") {
		t.Errorf("consolidation %v, %d recovered, branches %q\nstdout %s", co, n, branches(t, dir), out)
	}
}

// TestBadCapIsBadUsage checks that a --cap init cannot read, or one with
// --place, is bad usage that says why, before anything starts.
func TestBadCapIsBadUsage(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	for args, want := range map[string]string{
		"--gather --cap 120%":           `physa init: --cap "120%" must be above 0% and at most 100%: give an amount of money ($5 or 5usd), a share of the plan's usage (80%) or tokens (2m)`,
		"--place --cap 5usd":            "physa init: --place starts no session, so it takes no --cap",
		"--recover --cap lots":          `physa init: --cap "lots" is not a cap: give`,
		"--walk --cap $0":               `physa init: --cap "$0" must be more than zero`,
		"--consolidate --cap=-5":        `physa init: --cap "-5" is not a cap`,
		"--areas --cap 0%":              `physa init: --cap "0%" must be above 0% and at most 100%`,
		"--recover --cap 12.5":          `physa init: --cap "12.5" is not a cap`,
		"--write --cap 5usd x":          "usage: physa init",
		"--gather --cap 5usd --recover": "usage: physa init",
	} {
		f := oneAgent()
		code, _, errOut := runInit(testEnv(t, dir, onePR(), f), strings.Fields(args)...)
		if code != command.BadUsage || f.starts != 0 || !strings.Contains(errOut, want) {
			t.Errorf("%s: code %d, %d sessions, stderr %q", args, code, f.starts, errOut)
		}
	}
}

// TestCappedGatherStoresNothing checks that a --gather whose discovery
// session the cap refuses stores no gather, so the earlier one stays whole,
// and gives physa init --gather to continue.
func TestCappedGatherStoresNothing(t *testing.T) {
	t.Parallel()
	env := gatheredEnv(t, oneAgent())
	before := storedGather(t, env).Run.At
	code, _, errOut := runInit(env, "--gather", "--cap", "1k")
	if code != 1 || !strings.Contains(errOut, "To continue, run physa init --gather with a larger --cap, or none.\n") {
		t.Fatalf("code %d\nstderr %s", code, errOut)
	}
	if after := storedGather(t, env).Run.At; !after.Equal(before) {
		t.Errorf("the gather was replaced: %v, was %v", after, before)
	}
	if strings.Contains(errOut, "Gathered into") || strings.Contains(errOut, "not started:") {
		t.Errorf("stderr:\n%s", errOut)
	}
}
