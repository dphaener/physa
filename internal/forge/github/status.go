package github

import (
	"context"
	"fmt"
	"regexp"
	"unicode/utf8"

	"github.com/dphaener/physa/internal/forge"
)

// maxDescription is GitHub's limit on a status description, in characters.
const maxDescription = 140

var fullSHA = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// SetStatus sets the status s on commit through gh api. It refuses, without
// calling gh, a commit that is not a full lowercase hex id, an empty context
// and a state other than success or pending, and cuts the description to the
// forge's limit.
func (c *Client) SetStatus(ctx context.Context, commit string, s forge.Status) error {
	if !fullSHA.MatchString(commit) {
		return fmt.Errorf("status: %q is not a full lowercase hex commit id", commit)
	}
	if s.Context == "" {
		return fmt.Errorf("status: the context is empty")
	}
	if s.State != forge.StateSuccess && s.State != forge.StatePending {
		return fmt.Errorf("status: state %q is neither %s nor %s", s.State, forge.StateSuccess, forge.StatePending)
	}
	_, err := c.gh(ctx, "api", "--method", "POST", "repos/{owner}/{repo}/statuses/"+commit,
		"-f", "state="+s.State, "-f", "context="+s.Context, "-f", "description="+cut(s.Description, maxDescription))
	return err
}

// cut returns s cut to at most n characters, on a rune boundary.
func cut(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}
