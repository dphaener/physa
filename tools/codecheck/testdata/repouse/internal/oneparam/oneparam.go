// Package oneparam takes the port as a parameter for one method.
package oneparam

import "example.com/repouse/internal/vcs"

// Shallow reports whether the history is incomplete.
func Shallow(repo vcs.Repo) bool {
	return repo.Partial()
}
