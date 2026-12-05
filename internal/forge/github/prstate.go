package github

import (
	"context"
	"fmt"
	"strings"

	"github.com/dphaener/physa/internal/forge"
)

// PRState reads the state of the PR at url through gh pr view and changes
// nothing. OPEN, MERGED and CLOSED map to the forge's three states; any other
// answer is an error naming it. A rate-limited call is a *forge.RateLimit.
func (c *Client) PRState(ctx context.Context, url string) (forge.PRState, error) {
	out, err := c.gh(ctx, "pr", "view", url, "--json", "state", "--jq", ".state")
	if err != nil {
		if l := stderrLimit(err); l != nil {
			return "", l
		}
		return "", err
	}
	got := strings.TrimSpace(string(out))
	switch s := forge.PRState(strings.ToLower(got)); s {
	case forge.PROpen, forge.PRMerged, forge.PRClosed:
		return s, nil
	}
	return "", fmt.Errorf("gh pr view %s: unknown state %q", url, got)
}
