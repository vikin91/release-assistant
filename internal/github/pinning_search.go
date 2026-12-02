package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"release-assistant/internal/release"
)

// FindPinningPRs looks for version-file changes in open PRs targeting the source branch.
func (c *Client) FindPinningPRs(ctx context.Context, source release.Source, version string) ([]release.PinningPRMatch, error) {
	cycle := &discoveryCycle{reads: map[string]cachedRead{}, limit: maxDiscoveryRequests, remaining: maxDiscoveryRequests}
	ctx = context.WithValue(ctx, discoveryCycleKey{}, cycle)
	prs, err := c.listOpenPRs(ctx, source)
	var issues []error
	if err != nil {
		issues = append(issues, err)
	}
	paths := release.PinPaths(version)
	var matches []release.PinningPRMatch
	for _, pr := range prs {
		if ctx.Err() != nil || cycle.budgetErr != nil || cycle.rateErr != nil {
			break
		}
		match, found, err := c.findPinningPR(ctx, source, version, paths, pr)
		if found {
			matches = append(matches, match)
		}
		if err != nil {
			issues = append(issues, fmt.Errorf("PR #%d: %w", pr.Number, err))
		}
	}
	return matches, errors.Join(append(issues, ctx.Err())...)
}

func (c *Client) findPinningPR(ctx context.Context, source release.Source, version string, paths map[string]string, pr prResponse) (release.PinningPRMatch, bool, error) {
	endpoint := fmt.Sprintf("%s/pulls/%d", repoPath(source.Repo), pr.Number)
	match := release.PinningPRMatch{Number: pr.Number, Title: pr.Title}
	files := 0
	changesPins := false
	err := c.pages(ctx, endpoint+"/files", func(raw json.RawMessage) error {
		var file struct {
			Filename string
			Previous string `json:"previous_filename"`
		}
		if err := json.Unmarshal(raw, &file); err != nil || file.Filename == "" {
			return fmt.Errorf("GitHub returned an incomplete changed-file record")
		}
		files++
		for _, path := range paths {
			if file.Filename == path || file.Previous == path {
				changesPins = true
			}
		}
		return nil
	})
	if err != nil {
		return match, changesPins, err
	}
	var current prResponse
	if err := c.get(ctx, endpoint, &current); err != nil {
		return match, changesPins, err
	}
	if current.Number != pr.Number || current.State != "open" || current.Head.SHA == "" ||
		current.Head != pr.Head || current.Base != pr.Base || current.Base.Ref != source.Branch {
		return match, false, fmt.Errorf("the open PR changed during the search")
	}
	if current.ChangedFiles != nil && *current.ChangedFiles != files {
		return match, changesPins, fmt.Errorf("GitHub returned an incomplete changed-file list")
	}
	if !changesPins {
		return match, false, nil
	}

	match.Title = current.Title
	match.Head, match.HeadRef, match.HeadRepo = current.Head.SHA, current.Head.Ref, current.Head.Repo.FullName
	if !release.ValidRepo(match.HeadRepo) || !release.ValidRef(match.HeadRef) {
		return match, true, fmt.Errorf("GitHub did not verify the source branch")
	}
	pins, err := c.readPins(ctx, match.HeadRepo, match.Head, version)
	match.Pins = pins
	return match, true, err
}
