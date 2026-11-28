// Package twofield holds the port in a struct field for two methods.
package twofield

import "example.com/repouse/internal/vcs"

type checker struct {
	root string
	repo vcs.Repo
}

func (c *checker) known(id string) bool {
	return c.repo.HasChange(id)
}

func (c *checker) hint() string {
	if c.repo.Partial() {
		return c.root
	}
	return ""
}
