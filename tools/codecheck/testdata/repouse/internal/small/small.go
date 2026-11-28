// Package small declares the two methods it needs and never names the port.
package small

// Repo is the smallest part of the port that checking reads.
type Repo interface {
	HasChange(id string) bool
	Partial() bool
}

// Options holds what a check may open.
type Options struct {
	OpenRepo func() (Repo, error)
}

// Holder holds an opened history.
type Holder struct {
	Repo Repo
}

// Check checks one change.
func Check(r Repo, id string) bool {
	return r.HasChange(id) || r.Partial()
}

// Run opens the history and checks one change.
func Run(o Options, id string) bool {
	r, err := o.OpenRepo()
	return err == nil && Check(r, id)
}
