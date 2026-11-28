// Package reused binds a name to the port in one function and to another
// type in a second, which calls methods the port also has.
package reused

import "example.com/repouse/internal/vcs"

type fake struct{}

func (fake) Partial() bool         { return true }
func (fake) HasChange(string) bool { return false }

// Read reads a history.
func Read(repo vcs.Repo) int {
	return len(repo.Changes("")) + len(repo.Latest(1)) + len(repo.Files("."))
}

// Stub answers for a history that is not there.
func Stub(id string) bool {
	repo := fake{}
	return repo.Partial() || repo.HasChange(id)
}
