// Package aliased imports the port under another name, for one method.
package aliased

import history "example.com/repouse/internal/vcs"

// Has reports whether id names a change.
func Has(r history.Repo, id string) bool {
	return r.HasChange(id)
}
