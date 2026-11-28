// Package passwhole hands the port on to a package that takes it whole.
package passwhole

import (
	"example.com/repouse/internal/vcs"
	"example.com/repouse/internal/whole"
)

// Run reads a history.
func Run(repo vcs.Repo) int {
	return whole.Use(repo)
}
