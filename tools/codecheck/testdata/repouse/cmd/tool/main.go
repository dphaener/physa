// Command tool makes a Repo and takes none: a result is not a take.
package main

import (
	"example.com/repouse/internal/vcs"
	"example.com/repouse/internal/vcs/git"
)

func open() (vcs.Repo, error) { return git.Open() }

func main() {
	r, err := open()
	if err != nil {
		return
	}
	r.Partial()
}
