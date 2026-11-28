// Package passsmall hands the port on to a function that takes two methods.
package passsmall

import (
	"example.com/repouse/internal/small"
	"example.com/repouse/internal/vcs"
)

// Run checks one change.
func Run(repo vcs.Repo, id string) bool {
	return small.Check(repo, id)
}
