// Package git is the adapter: it makes the port, so the rule leaves it alone.
package git

import "example.com/repouse/internal/vcs"

var _ vcs.Repo = (*repo)(nil)

type repo struct{}

// Open makes a Repo.
func Open() (vcs.Repo, error) { return &repo{}, nil }

func shallow(r vcs.Repo) bool { return r.Partial() }

func (*repo) Changes(string) []string       { return nil }
func (*repo) Latest(int) []string           { return nil }
func (*repo) HasChange(string) bool         { return false }
func (r *repo) Partial() bool               { return shallow(nil) }
func (*repo) Files(string) []string         { return nil }
func (*repo) Resolve(string) (string, bool) { return "", false }
