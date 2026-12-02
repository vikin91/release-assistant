package app

import (
	"context"
	"fmt"
	"strings"

	"release-assistant/internal/apilog"
	"release-assistant/internal/githubread"
	"release-assistant/internal/release"
)

type (
	pinningPRFinder interface {
		FindPinningPRs(context.Context, release.Source, string) ([]release.PinningPRMatch, error)
	}
	pinningSearch struct {
		running, checked bool
		problem          string
		matches          []release.PinningPRMatch
	}
	// PinningPRSearch is the transient search and preview shown on the creation screen.
	PinningPRSearch struct {
		Available, Running, Checked bool
		Problem                     string
		Updates                     []PinningPRUpdate
	}
	// PinningPRUpdate describes a manual update to one reviewed open PR head.
	PinningPRUpdate struct {
		Number                   int
		Title, HeadRepo, HeadRef string
		Problem                  string
		Request                  release.PinningRequest
	}
)

func (s *Session) findPinningPRs(ctx context.Context, a Action) error {
	finder, available := s.discovery.(pinningPRFinder)
	s.mu.Lock()
	if !available || s.config.Validate() != nil || a.Generation != s.generation || !s.targetsActiveProfile(a.ProfileID) {
		s.mu.Unlock()
		return fmt.Errorf("pinning PR search is unavailable for this release")
	}
	work, cfg := s.releaseWork, s.config
	if work.pinningSearch.running {
		s.mu.Unlock()
		return fmt.Errorf("a pinning PR search is already in progress")
	}
	work.pinningSearch = pinningSearch{running: true}
	s.mu.Unlock()

	source := cfg.ACS()
	ctx = githubread.WithPriority(apilog.WithRelease(ctx, cfg.Version), githubread.PRs, source.Repo)
	ctx, cancel := context.WithTimeout(githubread.WithWork(ctx, source.Repo, "Pinning PR search"), s.options.Timeout)
	defer cancel()
	matches, err := finder.FindPinningPRs(ctx, source, cfg.Version)

	s.mu.Lock()
	defer s.mu.Unlock()
	work.pinningSearch.running = false
	if s.releaseWork != work || a.Generation != s.generation {
		return fmt.Errorf("the active release changed during the search")
	}
	work.pinningSearch.checked = true
	work.pinningSearch.matches = matches
	if err != nil {
		work.pinningSearch.problem = err.Error()
	}
	return nil
}

func (s *Session) pinningPRSearch(x Snapshot, state pinningSearch) PinningPRSearch {
	_, available := s.discovery.(pinningPRFinder)
	result := PinningPRSearch{
		Available: available && x.Monitoring && x.Config.Validate() == nil,
		Running:   state.running, Checked: state.checked, Problem: state.problem,
	}
	for _, match := range state.matches {
		result.Updates = append(result.Updates, pinningPRUpdate(x.PinningPreview, match))
	}
	return result
}

func pinningPRUpdate(preview PinningPreview, match release.PinningPRMatch) PinningPRUpdate {
	update := PinningPRUpdate{
		Number: match.Number, Title: match.Title, HeadRepo: match.HeadRepo, HeadRef: match.HeadRef,
		Request: release.PinningRequest{Repo: preview.Request.Repo, Branch: preview.Request.Branch, Version: preview.Request.Version, Head: match.Head},
	}
	if match.Head == "" || match.Pins.Head != match.Head || !match.Pins.Evidence.Fresh() {
		update.Problem = "The version files at this PR’s head could not be verified."
		return update
	}
	for _, row := range preview.Rows {
		if !row.Verified {
			update.Problem = "Select verified component tags to prepare the update."
			return update
		}
	}
	for _, row := range preview.Rows {
		before := match.Pins.Contents[strings.ToLower(row.Name)]
		after, ok := release.ReplacementPin(before, strings.TrimPrefix(row.Tag, "v"))
		if !ok {
			update.Request.Changes = nil
			update.Problem = fmt.Sprintf("The version in %s could not be verified at this PR’s head.", row.Path)
			return update
		}
		if before != after {
			update.Request.Changes = append(update.Request.Changes, release.PinChange{Path: row.Path, Before: before, After: after})
		}
	}
	if len(update.Request.Changes) == 0 {
		update.Problem = "This PR already has all the selected component versions."
	}
	return update
}
