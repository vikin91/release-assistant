package app

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"release-assistant/internal/apilog"
	"release-assistant/internal/githubread"
	"release-assistant/internal/release"
)

type (
	pinningSearch struct {
		running, checked bool
		problem          string
		matches          []release.PinningPRMatch
	}
	// PinningPRSearch holds the pinning search and preview for a release.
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
		MatchesSelection         bool
		Request                  release.PinningRequest
		Downgrades               []release.PinChange
	}
)

// MatchingPR is the first open search result verified to contain every selected version.
func (s PinningPRSearch) MatchingPR() int {
	for _, pr := range s.Updates {
		if pr.MatchesSelection {
			return pr.Number
		}
	}
	return 0
}

func (s *Session) findPinningPRs(ctx context.Context, a Action) error {
	s.mu.Lock()
	if s.config.Validate() != nil || a.Generation != s.generation || !s.targetsActiveProfile(a.ProfileID) {
		s.mu.Unlock()
		return fmt.Errorf("pinning PR search is unavailable for this release")
	}
	work, cfg, revision := s.releaseWork, s.config, s.workRevision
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
	ctx = githubread.WithWork(ctx, source.Repo, "Pinning PR search")
	var matches []release.PinningPRMatch
	var searchErr error
	published := false
	refreshErr := s.refresh(ctx, a.Generation, source, true, sourceWork{
		scope: ReadPRs | ReadTargets | ReadPins, revision: revision,
		pinningSearch: func(found []release.PinningPRMatch, err error) {
			matches, searchErr, published = found, err, true
		},
	})
	err := cmp.Or(searchErr, refreshErr)
	if !published && err == nil {
		err = fmt.Errorf("the release changed during the search; try again")
	}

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
	s.rememberPinningPR(matches, err == nil)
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

// rememberPinningPR checkpoints one verified result, favoring a PR with the selected versions.
func (s *Session) rememberPinningPR(matches []release.PinningPRMatch, complete bool) {
	if s.activeProfile == "" {
		return
	}
	var selected *release.PinningPRMatch
	for _, match := range matches {
		if !verifiedPinningMatch(match, s.config.Version) {
			continue
		}
		if match.Pins.CompareVersions(s.config.Version, s.choices.Tags) == release.Yes {
			selected = new(match)
			break
		}
		if selected == nil {
			selected = new(match)
		}
	}
	if selected == nil && !complete {
		return
	}
	saved := s.dashboardForUpdate()
	saved.PinningPR = selected
	s.storeDashboard(saved)
}

// restoredPinningPR uses only the live ACS inventory to verify a saved PR head.
func (s *Session) restoredPinningPR(work *releaseWork, profileID string) (release.PinningPRMatch, bool) {
	saved := s.dashboards.Profiles[profileID]
	acs := work.repos["acs"]
	if saved.PinningPR == nil || !sameDashboardConfig(saved.Config, work.config) ||
		acs.Source != work.config.ACS() || !acs.PRListEvidence.Fresh() ||
		!verifiedPinningMatch(*saved.PinningPR, work.config.Version) {
		return release.PinningPRMatch{}, false
	}
	match := *saved.PinningPR
	target := release.Target{Repo: acs.Source.Repo, PR: match.Number}
	for _, pr := range acs.PRs {
		if pr.Target == target && pr.Evidence.Fresh() && pr.State == "open" && pr.Base == acs.Source.Branch && pr.SHA == match.Head {
			match.Title = cmp.Or(pr.Title, match.Title)
			return match, true
		}
	}
	return release.PinningPRMatch{}, false
}

func verifiedPinningMatch(match release.PinningPRMatch, version string) bool {
	if match.Number <= 0 || !release.ValidRef(match.Head) || !release.ValidRepo(match.HeadRepo) || !release.ValidRef(match.HeadRef) ||
		match.Pins.Head != match.Head || !match.Pins.Evidence.Fresh() {
		return false
	}
	for name := range release.PinPaths(version) {
		if pin := match.Pins.Versions[name]; !release.ValidPinVersion(pin) || strings.TrimSpace(match.Pins.Contents[name]) != pin {
			return false
		}
	}
	return true
}

func pinningPRSearch(x Snapshot, state pinningSearch) PinningPRSearch {
	result := PinningPRSearch{
		Available: x.Monitoring && x.Config.Validate() == nil,
		Running:   state.running, Checked: state.checked, Problem: state.problem,
	}
	var acs release.Repository
	if i := slices.IndexFunc(x.Repositories, func(repo release.Repository) bool { return repo.Source.Name == "acs" }); i >= 0 {
		acs = x.Repositories[i]
	}
	for _, match := range state.matches {
		target := release.Target{Repo: acs.Source.Repo, PR: match.Number}
		update := pinningPRUpdate(x.PinningPreview, match)
		if pinningPRChanged(acs, match, target, x.Choices.PRs[target]) {
			update.MatchesSelection = false
			update.Request.Changes, update.Downgrades = nil, nil
			update.Problem = "The PR changed since the search. Run Find existing pinning PR again."
		}
		result.Updates = append(result.Updates, update)
	}
	return result
}

// pinningPRChanged uses newer ordinary PR observations to invalidate a search result.
func pinningPRChanged(acs release.Repository, match release.PinningPRMatch, target release.Target, choice release.Choice) bool {
	if !match.Pins.Evidence.Fresh() {
		return false
	}
	at := match.Pins.Evidence.At
	i := slices.IndexFunc(acs.PRs, func(pr release.PR) bool { return pr.Target == target })
	if i >= 0 {
		pr := acs.PRs[i]
		if pr.Evidence.Fresh() && pr.Evidence.At.After(at) {
			return pr.State != "open" || pr.Base != acs.Source.Branch || pr.SHA != match.Head
		}
	}
	return choice != release.Ignored && acs.PRListEvidence.Fresh() && acs.PRListEvidence.At.After(at) &&
		(i < 0 || !acs.PRs[i].Evidence.Fresh())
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
	update.MatchesSelection = len(preview.Rows) != 0 && len(update.Request.Changes) == 0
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
