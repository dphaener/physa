// Package keyed hands the port on as a field of another package's struct.
package keyed

import (
	"example.com/repouse/internal/small"
	"example.com/repouse/internal/vcs"
)

// Hold wraps a history.
func Hold(repo vcs.Repo) *small.Holder {
	return &small.Holder{Repo: repo}
}
