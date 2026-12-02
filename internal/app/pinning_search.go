package app

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"time"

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
		Downgrades               []release.PinChange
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
	source := cfg.ACS()
	target := release.Target{Repo: source.Repo}
	start := fmt.Sprintf("Searching for open pinning PRs on %s.", consoleBranch(source))
	s.record(target, "", "pinning-search-start", "", start, "user")
	s.mu.Unlock()

	ctx = githubread.WithPriority(apilog.WithRelease(ctx, cfg.Version), githubread.PRs, source.Repo)
	ctx, cancel := context.WithTimeout(githubread.WithWork(ctx, source.Repo, "Pinning PR search"), s.options.Timeout)
	defer cancel()
	matches, err := finder.FindPinningPRs(ctx, source, cfg.Version)

	s.mu.Lock()
	defer s.mu.Unlock()
	result := Record{At: time.Now(), Release: cfg.Version, Target: target, Decision: "pinning-search-complete", Origin: "system"}
	if s.log != nil {
		defer func() { s.log.Append(result) }()
	}
	work.pinningSearch.running = false
	if s.releaseWork != work || a.Generation != s.generation {
		result.Result = fmt.Sprintf("Discarded the pinning PR search for %s because the active release changed.", consoleBranch(source))
		return fmt.Errorf("the active release changed during the search")
	}
	work.pinningSearch.checked = true
	work.pinningSearch.matches = matches
	found := counted(len(matches), "matching PR")
	if len(matches) == 1 {
		found += fmt.Sprintf(" (#%d)", matches[0].Number)
	}
	if err != nil {
		work.pinningSearch.problem = err.Error()
		cause, _, _ := strings.Cut(err.Error(), "\n")
		result.Decision = "pinning-search-error"
		result.Result = fmt.Sprintf("Pinning PR search incomplete on %s. Found %s. %s", consoleBranch(source), found, cause)
	} else {
		result.Result = fmt.Sprintf("Found %s on %s.", found, consoleBranch(source))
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
	for _, change := range update.Request.Changes {
		if isPinDowngrade(change) {
			update.Downgrades = append(update.Downgrades, change)
		}
	}
	return update
}

func isPinDowngrade(change release.PinChange) bool {
	// The selected tag is final, so only a higher version core can be a downgrade.
	current, _, _ := strings.Cut(strings.TrimSpace(change.Before), "-")
	current, _, _ = strings.Cut(current, "+")
	major, minor, patch, currentOK := release.Version(current)
	wantMajor, wantMinor, wantPatch, selectedOK := release.Version(strings.TrimSpace(change.After))
	return currentOK && selectedOK && cmp.Or(
		cmp.Compare(major, wantMajor),
		cmp.Compare(minor, wantMinor),
		cmp.Compare(patch, wantPatch),
	) > 0
}
