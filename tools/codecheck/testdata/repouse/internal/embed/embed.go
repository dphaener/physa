// Package embed takes the port by embedding it in its own interface.
package embed

import "example.com/repouse/internal/vcs"

// Source is a named history.
type Source interface {
	vcs.Repo
	Name() string
}
