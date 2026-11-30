package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"release-assistant/internal/apilog"
	"release-assistant/internal/dispatch"
	"release-assistant/internal/githubread"
	"release-assistant/internal/release"
)

// displayedPR resolves local actions against the live or saved row of the active release.
func (s *Session) displayedPR(target release.Target) (release.Source, release.PR) {
	saved := s.dashboards.Profiles[s.activeProfile]
	for _, source := range append([]release.Source{s.config.ACS()}, s.config.Components...) {
		if source.Repo != target.Repo {
			continue
		}
		matches := func(pr release.PR) bool { return pr.Target == target }
		current := s.repos[source.Name]
		var pr release.PR
		if i := slices.IndexFunc(current.PRs, matches); i >= 0 {
			pr = current.PRs[i]
		} else {
			pr.Evidence = current.Evidence
		}
		if old := saved.Repositories[source.Name]; old.Source == source && sameDashboardConfig(saved.Config, s.config) {
			if i := slices.IndexFunc(old.PRs, matches); i >= 0 {
				pr = dashboardPR(old.PRs[i], pr)
			}
		}
		return source, pr
	}
	return release.Source{}, release.PR{}
}

func (s *Session) refreshPR(ctx context.Context, a Action) error {
	s.mu.Lock()
	current := func() (release.Source, release.PR, bool) {
		source, pr := s.displayedPR(a.Target)
		return source, pr, a.Generation == s.generation && s.targetsActiveProfile(a.ProfileID) &&
			a.Target.PR > 0 && a.Target.Valid() && a.Target == pr.Target && a.SHA != "" && a.SHA == pr.SHA &&
			pr.Base == source.Branch && !pr.Merged && !pr.Evidence.Fresh() && pr.Evidence.Error != "" && s.choices.PRs[a.Target] != release.Ignored
	}
	source, previous, allowed := current()
	ctx = apilog.WithRelease(ctx, s.config.Version)
	s.mu.Unlock()
	if !allowed {
		return fmt.Errorf("PR refresh requires the current failed observation")
	}
	reader, ok := s.discovery.(PRReader)
	if !ok {
		return fmt.Errorf("PR status reader unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, s.options.Timeout)
	defer cancel()
	pr, err := readPRStatus(ctx, reader, a.Target)
	if canceled(ctx) {
		return ctx.Err()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, latest, allowed := current(); !allowed || latest.Evidence != previous.Evidence {
		return nil
	}
	if err != nil {
		message := fmt.Sprintf("Could not refresh %s. %s", consoleRevision(a.Target, a.SHA), err)
		s.record(a.Target, a.SHA, "pr-refresh-error", "", err.Error(), "user", message)
		return fmt.Errorf("refreshing %s: %w", consoleTarget(a.Target), err)
	}
	s.observePRHead(source, pr)
	s.observeDashboardRepo(s.repos[source.Name], false, "")
	s.recordReadResult(a.Target, "pr-refresh", "", consoleRevision(a.Target, pr.SHA))
	return nil
}

func readPRStatus(ctx context.Context, reader PRReader, target release.Target) (release.PR, error) {
	ctx = githubread.WithPriority(ctx, githubread.PRs, target.Repo)
	ctx = githubread.WithWork(ctx, target.Repo, "On-demand PR status")
	pr, err := reader.ReadPR(ctx, target)
	if err == nil && (pr.Target != target || pr.SHA == "" || !pr.Evidence.Fresh()) {
		err = errors.New("response did not verify the requested PR head")
	}
	return pr, err
}

// refreshChangedPRHead verifies a planner-detected head without advancing the poll schedules.
func (s *Session) refreshChangedPRHead(ctx context.Context, generation, revision uint64, source release.Source, target release.Target, sha string) {
	s.mu.Lock()
	current := func() bool {
		choice := s.choices.PRs[target]
		return !canceled(ctx) && generation == s.generation && revision == s.workRevision && choice != release.Excluded && choice != release.Ignored
	}
	prs := s.repos[source.Name].PRs
	i := slices.IndexFunc(prs, func(pr release.PR) bool { return pr.Target == target && pr.State == "open" })
	if !current() || i < 0 {
		s.mu.Unlock()
		return
	}
	pending := prs[i]
	if pending.SHA == sha && pending.Evidence.Fresh() {
		delete(s.prRefreshHeads, target)
	}
	if pending.SHA == sha || s.prRefreshHeads[target] == sha {
		s.mu.Unlock()
		return
	}
	s.prRefreshHeads[target] = sha
	pending.SHA = sha
	pending.Evidence = release.Evidence{At: time.Now(), Error: "PR head changed; awaiting GitHub verification"}
	delete(s.plans, target)
	s.observePRHead(source, pending)
	s.mu.Unlock()

	reader, ok := s.discovery.(PRReader)
	if !ok {
		return
	}
	pr, err := reader.ReadPR(githubread.WithPriority(ctx, githubread.PRs, source.Repo), target)
	s.mu.Lock()
	defer s.mu.Unlock()
	if !current() || !slices.ContainsFunc(s.repos[source.Name].PRs, func(pr release.PR) bool {
		return pr.Target == target && pr.SHA == sha && pr.Evidence == pending.Evidence
	}) {
		return
	}
	if err == nil && (pr.Target != target || pr.SHA == "" || !pr.Evidence.Fresh()) {
		err = errors.New("response did not verify the requested PR head")
	}
	if err != nil {
		pending.Evidence.Error = "Could not verify the new PR head on GitHub"
		s.observePRHead(source, pending)
		s.recordReadResult(target, "pr-head", err.Error(), "the new PR head for "+consoleTarget(target))
		return
	}
	s.recordReadResult(target, "pr-head", "", "the new PR head for "+consoleTarget(target))
	s.observePRHead(source, pr)
}

// observePRHead keeps PR and pinning evidence aligned under the session lock.
func (s *Session) observePRHead(source release.Source, pr release.PR) {
	old := s.repos[source.Name]
	request := DiscoveryRequest{Source: source, Tracked: []release.Target{pr.Target}, Scope: ReadTargets}
	repo := mergeDiscovery(old, release.Repository{Source: source, Head: old.Head, Evidence: old.Evidence, PRs: []release.PR{pr}}, request)
	s.recordDiscoveryChanges(old, repo, request)
	s.repos[source.Name] = repo
	s.dispatcher.ObserveIdentity(dispatch.Identity{Target: pr.Target, SHA: pr.SHA, Base: pr.Base, Open: pr.State == "open" && pr.Base == source.Branch, OptOut: pr.OptOut, CommentLabel: pr.CommentLabel, Evidence: pr.Evidence})
	s.revalidateRCPlan()
	s.drain()
}
