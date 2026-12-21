// Package look is the reading half of one look of the engine's loop at a
// driven pursuit: with no transaction open it reads which changes have landed
// from version control, asks the forge whether each run's PR is open, merged
// or closed when the forge's next time has come, loads the harness binding and
// reads the machine's slots, and returns all of it as one result. It touches
// no store and no clock but the time in its payload, and it only reads the
// forge: it never merges, closes or edits a PR.
package look

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/dphaener/physa/internal/forge"
	"github.com/dphaener/physa/internal/progress"
	"github.com/dphaener/physa/internal/vcs/git"
)

// What a look did with the forge. Empty is that it did not ask: there is no
// forge that reads PR states, no PR to ask about, or its next time had not
// come.
const (
	ForgeOK     = "ok"
	ForgeFailed = "failed"
)

// Scheme is how a PR's value must start for the forge to be asked about it. A
// PR is a harness's word and reaches the forge's tool as an argument, so any
// other value is never asked about and stays unseen.
const Scheme = "https://"

// PR is one run's PR to ask the forge about.
type PR struct {
	Run int64  `json:"run"`
	URL string `json:"url"`
}

// In is a look's payload: the store directory, the pursuit and when it was
// created, the PRs to ask the forge about, the forge's backoff as the store
// held it, and At, the time of the tick that asked for the look. At is the
// look's only clock.
type In struct {
	Store         string    `json:"store"`
	Pursuit       string    `json:"pursuit"`
	Since         time.Time `json:"since,omitzero"`
	PRs           []PR      `json:"prs,omitempty"`
	ForgeFailures int       `json:"forge_failures"`
	ForgeNext     time.Time `json:"forge_next,omitzero"`
	At            time.Time `json:"at"`
}

// Seen is what the forge said of one run's PR.
type Seen struct {
	Run   int64         `json:"run"`
	URL   string        `json:"url"`
	State forge.PRState `json:"state"`
}

// Binding is the harness binding's level, command lines and stall time, as a
// run is started with them; a stall time of 0 is the default.
type Binding struct {
	Level  int           `json:"level"`
	Start  string        `json:"start"`
	Result string        `json:"result"`
	Stop   string        `json:"stop"`
	Stall  time.Duration `json:"stall,omitempty"`
}

// Out is a look's result. Landed is what version control showed, and VCSError
// why it could not be read. Seen holds each PR state the forge gave, Unread
// each PR it could not read and why, Forge what the asking came to, with
// ForgeError when it failed and ForgeRetry the time a rate limit named. Bind
// is the binding, or BindError says why no run can start. Slots is how many
// runs may be live at once on this machine.
type Out struct {
	Landed     map[string]progress.Landing `json:"landed"`
	VCSError   string                      `json:"vcs_error,omitempty"`
	Seen       []Seen                      `json:"seen,omitempty"`
	Unread     []string                    `json:"unread,omitempty"`
	Forge      string                      `json:"forge,omitempty"`
	ForgeError string                      `json:"forge_error,omitempty"`
	ForgeRetry time.Time                   `json:"forge_retry,omitzero"`
	Bind       Binding                     `json:"bind"`
	BindError  string                      `json:"bind_error,omitempty"`
	Slots      int                         `json:"slots"`
}

// Deps is what a look reads through. Env is the environment git runs in.
// NewForge gives the forge of a repo root; nil, a nil forge or one that does
// not read PR states means the forge is not asked. Bind gives the binding of
// a repo root, or why no run can start there; nil means none can. Slots nil
// means 1.
type Deps struct {
	Env      []string
	NewForge func(root string) forge.Forge
	Bind     func(root string) (Binding, error)
	Slots    func() int
}

// NoBind is why no run can start on an engine that was given no way to load
// a harness binding.
const NoBind = "this engine was given no way to load the harness binding, so it can start no run"

// Check refuses a payload a look cannot use: one without its store directory,
// pursuit or time, or with a PR that names no run or does not start with
// Scheme.
func Check(payload json.RawMessage) error {
	var in In
	if err := json.Unmarshal(payload, &in); err != nil {
		return err
	}
	if in.Store == "" || in.Pursuit == "" || in.At.IsZero() {
		return errors.New("a look needs the store directory, the pursuit and the time it was asked for")
	}
	for _, pr := range in.PRs {
		if pr.Run <= 0 || !strings.HasPrefix(pr.URL, Scheme) {
			return fmt.Errorf("a look asks the forge only about a run's PR that starts with %s, not %q", Scheme, pr.URL)
		}
	}
	return nil
}

// Do carries out one look. The repo root is the store directory's grandparent
// (.git/physa). A failure of version control, the forge or the binding is
// part of the result, never an error: Do fails only when its payload cannot
// be read. It never fetches and never writes to the forge.
func Do(ctx context.Context, payload json.RawMessage, d Deps) (string, error) {
	var in In
	if err := json.Unmarshal(payload, &in); err != nil {
		return "", fmt.Errorf("read the look's payload: %w", err)
	}
	root := filepath.Dir(filepath.Dir(in.Store))
	out := Out{Landed: map[string]progress.Landing{}, Slots: 1, BindError: NoBind}
	if repo, err := git.Open(ctx, root, d.Env); err != nil {
		out.VCSError = fmt.Sprintf("open the repo at %s: %v", root, err)
	} else if landed, err := progress.Landed(repo, in.Pursuit, in.Since); err != nil {
		out.VCSError = fmt.Sprintf("read version control: %v", err)
	} else {
		out.Landed = landed
	}
	if d.NewForge != nil {
		ask(ctx, in, d.NewForge(root), &out)
	}
	if d.Bind != nil {
		b, err := d.Bind(root)
		out.Bind, out.BindError = b, ""
		if err != nil {
			out.Bind, out.BindError = Binding{}, err.Error()
		}
	}
	if d.Slots != nil {
		out.Slots = d.Slots()
	}
	body, err := json.Marshal(out)
	return string(body), err
}

// ask asks the forge for the state of each PR in the payload, in order, when
// the forge reads PR states, there is a PR to ask about and the forge's next
// time has come. A rate limit, or a forge that is unavailable or has no
// login, stops the asking and counts as the forge failing; what was seen
// before it is kept. Any other error is that one PR's: it stays unseen and
// the asking goes on, so one unreadable PR never hides the others.
func ask(ctx context.Context, in In, f forge.Forge, out *Out) {
	states, ok := f.(forge.PRStates)
	if !ok || len(in.PRs) == 0 || in.ForgeNext.After(in.At) {
		return
	}
	out.Forge = ForgeOK
	for _, pr := range in.PRs {
		st, err := states.PRState(ctx, pr.URL)
		var limit *forge.RateLimit
		switch {
		case err == nil && (st == forge.PROpen || st == forge.PRMerged || st == forge.PRClosed):
			out.Seen = append(out.Seen, Seen{Run: pr.Run, URL: pr.URL, State: st})
		case err == nil:
			out.Unread = append(out.Unread, fmt.Sprintf("%s: the forge gave the state %q, which is not open, merged or closed", pr.URL, st))
		case errors.As(err, &limit):
			// The later of the limit's reset and now plus its retry-after.
			out.ForgeRetry = in.At.Add(limit.RetryAfter)
			if limit.Reset.After(out.ForgeRetry) {
				out.ForgeRetry = limit.Reset
			}
			out.Forge, out.ForgeError = ForgeFailed, err.Error()
			return
		case errors.Is(err, forge.ErrUnavailable), errors.Is(err, forge.ErrUnauthenticated):
			out.Forge, out.ForgeError = ForgeFailed, err.Error()
			return
		default:
			out.Unread = append(out.Unread, pr.URL+": "+err.Error())
		}
	}
}
