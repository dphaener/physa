// Package history reads anchors from the history of changes, through version
// control: the changes of a range with the capability each one's Capability
// trailer names and the sessions its Session trailers name, and checks the
// capabilities as design 07 section 5 asks. Every change
// names exactly one capability, and its slug is in the map as that change
// leaves it (a capability folder, or at a change from before the folders an
// old capability file), except changes made before the map, which serve no
// capability yet and get no finding, and prints a range's changes and findings as text or JSON. It reads
// history only through its Repo, a part of vcs.Repo, and never changes it.
package history

import (
	"context"

	"github.com/dphaener/physa/internal/vcs"
)

// Repo is the smallest part of vcs.Repo that reading anchors from history
// reads.
type Repo interface {
	Changes(ctx context.Context, rng string) ([]vcs.Change, error)
	Resolve(ctx context.Context, ref string) (id string, ok bool)
	Files(ctx context.Context, id, dir string) ([]string, error)
}

// CapabilitiesDir is where the map keeps its capability folders (and, in the
// old layout, its capability files), relative to the repo's working
// directory.
const CapabilitiesDir = ".physa/capabilities"

// Commit is one change of a range with the capabilities its trailers name.
// Capabilities holds the slugs of its Capability trailers in the order
// written; Sessions holds the ids of its Session trailers, without
// duplicates, in the order written.
type Commit struct {
	Hash         string   `json:"hash"`
	Short        string   `json:"short"`
	Subject      string   `json:"subject"`
	Capabilities []string `json:"capabilities"`
	Sessions     []string `json:"sessions"`
}

// Read returns the non-merge changes of the range rng, newest first, each
// with the capabilities its trailers name. The adapter's own message is the
// error when the range is not valid.
func Read(ctx context.Context, repo Repo, rng string) ([]Commit, error) {
	changes, err := repo.Changes(ctx, rng)
	if err != nil {
		return nil, err
	}
	commits := make([]Commit, 0, len(changes))
	for _, ch := range changes {
		commits = append(commits, Commit{
			Hash: ch.ID, Short: ch.Short, Subject: ch.Subject,
			Capabilities: readTrailers(ch.Message), Sessions: Sessions(ch.Message),
		})
	}
	return commits, nil
}
