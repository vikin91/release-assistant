package app

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"release-assistant/internal/githubread"
	"release-assistant/internal/konflux"
	"release-assistant/internal/release"
)

// PRListRefresh reports progress for the active release's branch-wide PR refresh.
type PRListRefresh struct {
	Pending    bool
	Error      string
	generation uint64
}

// requestPRListRefresh binds the refresh to a configured source under s.mu.
func (s *Session) requestPRListRefresh(name string) error {
	if err := s.config.Validate(); err != nil {
		return err
	}
	if name != "acs" && !slices.ContainsFunc(s.config.Components, func(source release.Source) bool {
		return source.Name == name
	}) {
		return fmt.Errorf("unknown source for PR refresh")
	}
	if current := s.prListRefreshes[name]; !current.Pending || current.generation != s.generation {
		s.prListRefreshes[name] = PRListRefresh{Pending: true, generation: s.generation}
		s.wakePolls()
	}
	return nil
}

// runPRListRefresh shares the source worker so scheduled PR reads cannot overtake the refresh.
func (s *Session) runPRListRefresh(ctx context.Context, generation, revision uint64, source release.Source) {
	ctx, cancel := context.WithTimeout(ctx, s.options.Timeout)
	defer cancel()
	ctx = konflux.WithReadCycle(githubread.WithWork(ctx, source.Repo, "On-demand PR list refresh"))
	discoveryCtx := githubread.WithPriority(ctx, githubread.PRs, source.Repo)
	scope := ReadPRs | ReadTargets | ReadChecks
	if source.Name == "acs" {
		scope |= ReadPins
	}
	err := s.refresh(discoveryCtx, generation, source, true, sourceWork{
		revision: revision, scope: scope, prListRefresh: true,
	})
	s.mu.Lock()
	prs := s.repos[source.Name].PRs
	var actions []Action
	if generation == s.generation && revision == s.workRevision && ctx.Err() == nil {
		for _, pr := range prs {
			action := Action{Generation: generation, ProfileID: s.activeProfile, Target: pr.Target, SHA: pr.SHA}
			if _, allowed := s.retryCheckSource(action); allowed {
				actions = append(actions, action)
			}
		}
	}
	s.mu.Unlock()
	for _, action := range actions {
		if ctx.Err() != nil {
			break
		}
		err = errors.Join(err, s.readPRRetryEvidence(ctx, action))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if generation != s.generation || revision != s.workRevision || canceled(ctx) {
		return
	}
	result := PRListRefresh{generation: generation}
	if err := errors.Join(err, ctx.Err()); err != nil {
		result.Error = err.Error()
	}
	s.prListRefreshes[source.Name] = result
}
