package drive

import (
	"testing"

	"github.com/dphaener/physa/internal/forge"
	"github.com/dphaener/physa/internal/state/drive/decide"
)

// restart closes the state and the store and opens both again on the same
// directory with the same kinds, as an engine that stops and starts does.
func (e *env) restart() {
	e.t.Helper()
	e.close()
	e.open()
}

// After a restart, a change whose run has not ended gets no second run. The
// stub watch kind ends nothing, so the run is still unended after every tick:
// what holds the change is that run, not a run that ended without a PR.
func TestRestartWithAnUnendedRunStartsNoSecond(t *testing.T) {
	e := newEnv(t, newForge())
	e.pursuit("quiet", change("a"))
	e.drive("quiet", "ana")
	e.wantRuns("after driving", "quiet", "a unended -")
	first := e.run("quiet", "a")

	e.restart()
	for range 5 {
		e.tick()
	}
	e.wantRuns("after a restart and five ticks", "quiet", "a unended -")
	if got := e.run("quiet", "a"); got != first {
		t.Fatalf("the change's newest run is %d, want the first, %d", got, first)
	}
	e.wantStates("after a restart", "quiet", "a running")
	e.wantEvents("after a restart", map[string]int{"run.created": 1, "pursuit.driven": 1})
	if !e.ticking("quiet") {
		t.Fatal("the restart ended the pursuit's tick")
	}
	if n := e.count(`SELECT count(*) FROM intents WHERE kind = ? AND state = 'done'`, LookKind); n < 6 {
		t.Fatalf("%d looks were done, want one per tick and the first", n)
	}
}

// After a restart, a change whose ended run has an open PR gets no second
// run, whether the forge said the PR is open or has never been asked.
func TestRestartWithAnOpenPRStartsNoSecond(t *testing.T) {
	for _, c := range []struct {
		name  string
		ff    *fakeForge
		state string // the run's stored pr_state
	}{
		{"the forge says open", newForge(), "open"},
		{"never asked", nil, "-"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, c.ff)
			e.pursuit("quiet", change("a"))
			e.drive("quiet", "ana")
			if c.ff != nil {
				c.ff.say(pr(1), forge.PROpen)
			}
			e.result(e.run("quiet", "a"), pr(1))
			e.tick()
			e.wantRuns("before the restart", "quiet", "a ended "+c.state)

			e.restart()
			for range 5 {
				e.tick()
			}
			e.wantRuns("after a restart and five ticks", "quiet", "a ended "+c.state)
			e.wantStates("after a restart", "quiet", "a held: "+decide.ReasonOpenPR+pr(1))
			e.wantEvents("after a restart", map[string]int{"run.created": 1, "change.abandoned": 0})
			if c.ff != nil {
				if asked := len(c.ff.urls()); asked != 6 {
					t.Fatalf("the forge was asked %d times, want once per look after the result (6): an open PR is asked about again", asked)
				}
			}
		})
	}
}
