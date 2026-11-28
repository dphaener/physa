// Package untold takes the port and only stores it where the rule cannot
// follow.
package untold

import "example.com/repouse/internal/vcs"

var held []any

// Keep remembers a history.
func Keep(repo vcs.Repo) {
	held = append(held, repo)
}
