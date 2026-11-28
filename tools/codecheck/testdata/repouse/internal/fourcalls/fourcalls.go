// Package fourcalls calls four of the port's methods across two functions.
package fourcalls

import "example.com/repouse/internal/vcs"

// Read reads a range.
func Read(repo vcs.Repo, rng string) int {
	return len(repo.Changes(rng)) + len(repo.Latest(1))
}

// Check checks one change.
func Check(repo vcs.Repo, id string) bool {
	return repo.HasChange(id) || repo.Partial()
}
