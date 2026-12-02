package github

import (
	"context"
	"fmt"

	"release-assistant/internal/release"
)

// ReadBranchPins verifies the current StackRox branch and reads its required pins.
func (c *Client) ReadBranchPins(ctx context.Context, branch, version string) (release.Pins, error) {
	const repo = "stackrox/stackrox"
	if !release.ValidRef(branch) {
		return release.Pins{}, fmt.Errorf("invalid StackRox release branch")
	}
	endpoint := repoPath(repo) + "/branches/" + segment(branch)
	var start branchResponse
	if err := c.get(ctx, endpoint, &start); err != nil {
		return release.Pins{}, fmt.Errorf("could not verify the StackRox release branch: %w", err)
	}
	if start.Commit.SHA == "" {
		return release.Pins{}, fmt.Errorf("GitHub returned no commit SHA for the StackRox release branch")
	}
	pins, err := c.readPins(ctx, repo, start.Commit.SHA, version)
	if err != nil {
		return pins, err
	}
	var current branchResponse
	if err := c.get(ctx, endpoint, &current); err != nil {
		return release.Pins{}, fmt.Errorf("could not recheck the StackRox release branch: %w", err)
	}
	if current.Commit.SHA != pins.Head {
		return release.Pins{}, fmt.Errorf("the StackRox release branch changed while reading pins")
	}
	return pins, nil
}
