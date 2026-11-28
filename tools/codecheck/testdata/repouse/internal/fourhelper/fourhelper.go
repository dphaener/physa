// Package fourhelper calls four of the port's methods, three in a helper.
package fourhelper

import "example.com/repouse/internal/vcs"

type reader struct{ dir string }

// Run reads a history.
func Run(repo vcs.Repo) int {
	if repo.Partial() {
		return 0
	}
	return reader{dir: "."}.rest(repo)
}

func (r reader) rest(repo vcs.Repo) int {
	id, _ := repo.Resolve("HEAD")
	if !repo.HasChange(id) {
		return 0
	}
	return len(repo.Files(r.dir))
}
