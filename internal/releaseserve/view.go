package releaseserve

import (
	"context"
	"time"

	"github.com/dphaener/physa/internal/release"
)

// View is a flag as the admin API shows it: where it stands, its evidence,
// what the evidence says, and with detail its moves.
type View struct {
	Key         string     `json:"key"`
	Rung        string     `json:"rung"`
	Next        string     `json:"next,omitempty"`
	Auto        bool       `json:"auto"`
	Fallen      bool       `json:"fallen"`
	Falls       int        `json:"falls"`
	Bar         int        `json:"bar"`
	InternalBar int        `json:"internalBar"`
	Dwell       string     `json:"dwell"`
	Historic    bool       `json:"historic"`
	Margin      float64    `json:"margin"`
	On          CountView  `json:"on"`
	Baseline    CountView  `json:"baseline"`
	Earned      bool       `json:"earned"`
	Why         string     `json:"why"`
	Changed     time.Time  `json:"changed"`
	Moves       []MoveView `json:"moves,omitempty"`
}

// CountView is a group's people, exposures, errors and completions.
type CountView struct {
	Users       int     `json:"users"`
	Exposures   int     `json:"exposures"`
	Errors      int     `json:"errors"`
	Successes   int     `json:"successes"`
	ErrorRate   float64 `json:"errorRate"`
	SuccessRate float64 `json:"successRate"`
}

// MoveView is one move of a flag.
type MoveView struct {
	At   time.Time `json:"at"`
	Kind string    `json:"kind"`
	From string    `json:"from"`
	To   string    `json:"to"`
	By   string    `json:"by"`
	Why  string    `json:"why"`
}

func (s *Server) view(ctx context.Context, f release.Flag, detail bool) (View, error) {
	e, err := s.store.Evidence(ctx, f)
	if err != nil {
		return View{}, err
	}
	v := release.Judge(f.Rung, f.Policy, e)
	out := View{Key: f.Key, Rung: f.Rung.String(), Auto: f.Auto, Fallen: f.Fallen, Falls: f.Epoch, Bar: f.Policy.Bar, InternalBar: f.Policy.InternalBar, Dwell: f.Policy.Dwell.String(), Historic: e.Historic, Margin: f.Policy.Margin,
		On: counts(e.On), Baseline: counts(e.Baseline), Earned: v.Earned, Why: v.Why, Changed: f.Changed}
	if next, ok := f.Rung.Next(); ok {
		out.Next = next.String()
	}
	if !detail {
		return out, nil
	}
	moves, err := s.store.Moves(ctx, f.Key)
	if err != nil {
		return View{}, err
	}
	for _, m := range moves {
		out.Moves = append(out.Moves, MoveView{At: m.At, Kind: m.Kind, From: m.From.String(), To: m.To.String(), By: m.By, Why: m.Why})
	}
	return out, nil
}

func counts(c release.Counts) CountView {
	return CountView{Users: c.Users, Exposures: c.Exposures, Errors: c.Errors, Successes: c.Successes, ErrorRate: c.ErrorRate(), SuccessRate: c.SuccessRate()}
}
