// Package vcs is the port: what the fixture's packages read from history.
package vcs

// Repo is a history the fixture can read.
type Repo interface {
	Changes(rng string) []string
	Latest(n int) []string
	HasChange(id string) bool
	Partial() bool
	Files(dir string) []string
	Resolve(ref string) (string, bool)
}
