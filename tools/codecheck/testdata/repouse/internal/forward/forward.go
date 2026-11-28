// Package forward is handed an opener of the port and forwards it to a
// package whose opener returns two methods.
package forward

import (
	"example.com/repouse/internal/small"
	"example.com/repouse/internal/vcs"
)

// Session holds what a run may open.
type Session struct {
	OpenRepo func() (vcs.Repo, error)
}

// Run checks one change.
func (s Session) Run(id string) bool {
	o := small.Options{OpenRepo: func() (small.Repo, error) { return s.OpenRepo() }}
	return small.Run(o, id)
}
