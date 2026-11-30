// Package walkrun runs init's walk: one read-only session per stored area, which names the area's capabilities with their footprints or splits it once. It keeps every area that ended whole in init's record the moment it is done, walks only the areas not yet kept, and stores the walk from the kept areas when the last one is done. The skill, the check and the record's types are walk's. Nothing reaches the repo or the map.
package walkrun

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dphaener/physa/internal/adapter"
	"github.com/dphaener/physa/internal/areas"
	"github.com/dphaener/physa/internal/draft"
	"github.com/dphaener/physa/internal/initrecord"
	"github.com/dphaener/physa/internal/productpromise"
	"github.com/dphaener/physa/internal/sourceset"
	"github.com/dphaener/physa/internal/vcs"
	"github.com/dphaener/physa/internal/walk"
)

const (
	// Concurrency is the most sessions running at once.
	Concurrency = 3
	// MaxFixRounds is how often a session is sent back its answer's faults.
	MaxFixRounds = 2
	partFault    = "this area is already a part of a split area, and a part is never split again: name its capabilities under `new` and its shared files under `shared`"
	answerNow    = "Your answer could not be read: %v. Answer now, as the skill says: end with exactly one fenced block marked `json` and nothing after it."
	answerSoFar  = "## Your answer so far\n\n```json\n%s\n```\n\n"
	stillNot     = "still not whole after %d fix rounds (source files in no capability and not shared: %d, claimed twice: %d, paths outside the area: %d, tests or docs paths of the wrong kind: %d, owners of no source file: %d, other faults: %d)"
)

// Store is init's record as the walk uses it.
type Store interface {
	Areas(ctx context.Context) (initrecord.Areas, bool, error)
	PutWalk(context.Context, initrecord.Walk) error
	WalkAreas(ctx context.Context) ([]initrecord.WalkArea, error)
	PutWalkArea(context.Context, initrecord.WalkArea) error
}

// Session is the agent, the root its sessions read, progress and the clock.
type Session struct {
	Agent    func() (adapter.Adapter, error)
	Root     string
	Progress io.Writer
	Now      func() time.Time
}

// AreaResult is one area of a Result, or a part of the split area Parent.
type AreaResult struct {
	Name         string   `json:"name"`
	Parent       string   `json:"parent,omitempty"`
	Capabilities []string `json:"capabilities"`
	Owned        int      `json:"owned"`
	Shared       int      `json:"shared"`
	Parts        []string `json:"parts"`
}

// Result is what the walk ended with: each area in stored order, its parts
// after it, and the totals, over the areas kept and this run's sessions.
// Unclaimed is 0 when the walk was stored. Of the Of stored areas, Kept were
// kept by an earlier walk and Done are kept now.
type Result struct {
	Areas        []AreaResult   `json:"areas"`
	Capabilities int            `json:"capabilities"`
	Owned        int            `json:"owned"`
	Shared       int            `json:"shared"`
	Unclaimed    int            `json:"unclaimed"`
	FixRounds    int            `json:"fix_rounds"`
	Renamed      []walk.Rename  `json:"renamed"`
	Model        string         `json:"model"`
	Tokens       adapter.Tokens `json:"tokens"`
	Kept         int            `json:"kept"`
	Done         int            `json:"done"`
	Of           int            `json:"of"`
}

// Run is init's walk: one read-only session per stored area not yet kept,
// at most Concurrency at once, names the area's capabilities with their
// footprints and its shared files, or splits it once into parts walked the
// same way. Each area that ends whole is kept in init's record the moment it
// is done. When every stored area is kept, the walk is stored from the kept
// areas, in stored order, which clears them. Otherwise no walk is stored and
// the error is the cancelled ctx's, a *Stuck naming each area that failed, or
// one wrapping adapter.ErrCapped. Nothing reaches the repo or the map.
func Run(ctx context.Context, st Store, s Session) (Result, error) {
	stored, _, err := st.Areas(ctx)
	if err != nil {
		return Result{}, err
	}
	from, ok, err := areas.Load(ctx, st)
	if err == nil && (!ok || len(from.Areas) == 0) {
		err = errors.New("no areas stored yet; run physa init --areas first")
	}
	if err != nil {
		return Result{}, err
	}
	rows, err := st.WalkAreas(ctx)
	if err != nil {
		return Result{}, err
	}
	r := &runner{st: st, s: s, at: stored.At, now: time.Now, split: from.Split, sizes: map[string]int{}, lead: productpromise.Lead(ctx, st), kept: earlier(rows, stored.At, from.Areas)}
	if s.Now != nil {
		r.now = s.Now
	}
	r.res.Kept, r.res.Done, r.res.Of = len(r.kept), len(r.kept), len(from.Areas)
	r.res.Model, r.res.Tokens = r.totals(from.Areas)
	var jobs []*job
	walked := map[string]*job{}
	for _, ar := range from.Areas {
		if _, ok := r.kept[ar.Name]; ok {
			continue
		}
		j := &job{system: walk.Walk + "\n" + walk.Split, area: walk.Area{Name: ar.Name, Promise: ar.Promise, Files: ar.Files}}
		jobs, walked[ar.Name] = append(jobs, j), j
		for _, f := range ar.Files {
			if l, err := sourceset.List(s.Root, []vcs.TrackedFile{{Path: f}}); err == nil && len(l.Files) == 1 {
				r.sizes[f] = l.Files[0].Lines
			}
		}
	}
	if r.res.Kept > 0 && s.Progress != nil {
		fmt.Fprintln(s.Progress, continuing(r.res.Kept, r.res.Of))
	}
	if len(jobs) > 0 { // with every area kept, no agent is needed
		if r.a, err = s.Agent(); err != nil {
			return r.res, err
		}
		r.all(ctx, jobs)
	}
	var list []keptArea
	for _, ar := range from.Areas {
		if k, ok := r.kept[ar.Name]; ok {
			list = append(list, k.area)
			continue
		}
		j := walked[ar.Name]
		list = append(list, j.view())
		for _, p := range append([]*job{j}, j.parts...) {
			r.res.Unclaimed += p.unclaimed
		}
	}
	rec := collect(list, &r.res)
	r.res.Done = len(r.kept)
	if err := ctx.Err(); err != nil {
		return r.res, err // a cancelled walk stores no walk; its whole areas are kept
	}
	if r.res.Done < r.res.Of {
		return r.res, r.stopped(jobs)
	}
	r.res.Model, r.res.Tokens = r.totals(from.Areas)
	body, _ := json.Marshal(rec) // strings only: it cannot fail
	t := r.res.Tokens
	return r.res, st.PutWalk(ctx, initrecord.Walk{AreasAt: stored.At, At: r.now().UTC(), Model: r.res.Model, Input: t.Input, CachedInput: t.CachedInput, Output: t.Output, Body: body})
}

// job is one area's walk, written only by the goroutine walking it, apart
// from ids, model and used, which the runner's lock guards.
type job struct {
	area              walk.Area
	system, msg, id   string
	rounds, unclaimed int
	fp                walk.Footprints
	parts             []*job
	err               error

	top   *job           // the area a part was split from; nil in a top-level area
	ids   []string       // a top-level area's session ids in the order they started, its parts' among them
	model string         // the model of the last of those sessions that named one
	used  adapter.Tokens // what those sessions used
}

// runner holds what every area's session shares.
type runner struct {
	a     adapter.Adapter
	st    Store
	s     Session
	at    time.Time // the stored areas' time
	now   func() time.Time
	split sourceset.Division
	sizes map[string]int
	lead  string // the product's promise block, ahead of each message; empty when none is stated

	mu   sync.Mutex // guards progress, res, kept and each job's ids, model and used
	res  Result
	kept map[string]keptRow // the areas kept, by name: an earlier walk's and this one's
}

// all walks jobs in order, at most Concurrency at once, each one's parts
// after it when it split, keeps each area the moment it and its parts are
// done, and returns when none is left.
func (r *runner) all(ctx context.Context, jobs []*job) {
	slots := make(chan struct{}, Concurrency)
	each := func(jobs []*job, after func(*job)) {
		var wg sync.WaitGroup
		for _, j := range jobs {
			slots <- struct{}{} // taken before the next job is, so jobs start in order
			wg.Add(1)
			go func() {
				defer wg.Done()
				j.err = r.walk(ctx, j)
				<-slots
				after(j)
			}()
		}
		wg.Wait()
	}
	each(jobs, func(j *job) {
		each(j.parts, func(*job) {})
		r.keep(ctx, j)
	})
}

// turn sends prompt to j's session, read-only in the root, and adds what it
// used to the result and to j's top-level area. The first prompt starts the session; when the agent
// cannot resume, a later one starts afresh after the area's message and sofar.
func (r *runner) turn(ctx context.Context, j *job, sofar, prompt, what string) (string, error) {
	// A cancelled ctx starts no session.
	if err := ctx.Err(); err != nil {
		return "", err
	}
	spec := adapter.Spec{Prompt: prompt, SessionID: j.id, Resume: j.id != "", Dir: r.s.Root, ReadOnly: true}
	top := cmp.Or(j.top, j)
	var last atomic.Pointer[adapter.Tokens]
	spec.Usage = func(t adapter.Tokens) { last.Store(&t) }
	r.mu.Lock()
	if !spec.Resume {
		j.id = draft.NewSessionID()
		spec.System, spec.SessionID = j.system, j.id
		top.ids = append(top.ids, j.id)
	}
	if r.s.Progress != nil {
		fmt.Fprintf(r.s.Progress, "physa init: walk: %s: %s; session %s\n", j.area.Name, what, spec.SessionID)
	}
	r.mu.Unlock()
	sess, err := r.a.Start(ctx, spec)
	if spec.Resume && errors.Is(err, adapter.ErrNoResume) {
		j.id = ""
		return r.turn(ctx, j, "", j.msg+"\n"+sofar+prompt, what+" to a new session, as the agent cannot resume")
	}
	if err != nil {
		return "", err
	}
	out, err := sess.Wait()
	if p := last.Load(); p != nil && out.Tokens == (adapter.Tokens{}) {
		out.Tokens = *p
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.res.Tokens, top.used = plus(r.res.Tokens, out.Tokens), plus(top.used, out.Tokens)
	r.res.Model, top.model = cmp.Or(out.Model, r.res.Model), cmp.Or(out.Model, top.model)
	return out.Text, err
}

// walk runs one area's session to its end: the answer, one more turn when
// it cannot be read, then a fix round for each answer a check faults. It
// leaves in j the footprints, or the parts of a top-level area that split.
func (r *runner) walk(ctx context.Context, j *job) error {
	a := j.area
	j.msg, j.unclaimed = r.lead+walk.Message(a, r.split, r.sizes), len(a.Files)
	text, err := r.turn(ctx, j, "", j.msg, "walking "+sourceset.FileCount(len(a.Files)))
	if err != nil {
		return err
	}
	ans, err := walk.Parse(text)
	if err != nil {
		if text, err = r.turn(ctx, j, "", fmt.Sprintf(answerNow, err), "asked to answer now"); err != nil {
			return err
		}
		if ans, err = walk.Parse(text); err != nil {
			return fmt.Errorf("the walk answer: %w", err)
		}
	}
	for round := 0; ; round++ {
		var p walk.Problems
		var parts []walk.Area
		switch {
		case len(ans.Capabilities) > 0:
			ans.Split = nil
			j.fp, p = walk.Check(a, ans, r.split)
			j.unclaimed = len(p.Unclaimed) + len(p.Twice)
		case a.Parent != "":
			p.Names = []string{partFault}
		default:
			j.fp = walk.Footprints{}
			parts, p = walk.CheckSplit(a, ans)
		}
		if p.Empty() {
			for _, part := range parts {
				j.parts = append(j.parts, &job{area: part, system: walk.Walk, top: j})
			}
			j.unclaimed = 0
			return nil
		}
		if round == MaxFixRounds {
			return fmt.Errorf(stillNot, MaxFixRounds, len(p.Unclaimed), len(p.Twice), len(p.Outside), len(p.NotTest)+len(p.NotDoc), len(p.NoSource), len(p.Names))
		}
		j.rounds++
		sofar, _ := json.Marshal(ans)
		if text, err = r.turn(ctx, j, fmt.Sprintf(answerSoFar, sofar), walk.FixPrompt(p), fmt.Sprintf("fix round %d", round+1)); err != nil {
			return err
		}
		if whole, err := walk.Parse(text); err == nil {
			ans = whole
		} else if fix, err := walk.ParseFix(text); err == nil {
			ans = walk.Apply(ans, fix)
		}
	}
}
