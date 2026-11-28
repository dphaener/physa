// Package whole keeps the port: it calls four of its methods.
package whole

import "example.com/repouse/internal/vcs"

// Use reads a history.
func Use(repo vcs.Repo) int {
	n := len(repo.Changes("")) + len(repo.Latest(1)) + len(repo.Files("."))
	if _, ok := repo.Resolve("HEAD"); ok {
		n++
	}
	return n
}
