package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"time"

	"release-assistant/internal/release"
)

// tagCheckObservation binds a read, including a failed one, to the selection that requested it.
type tagCheckObservation struct {
	sha          string
	validation   release.Validation
	lastSyncedAt time.Time
}

// tagCheckTarget returns the selected tag only while discovery verifies its commit.
// The caller holds the session lock.
func (s *releaseWork) tagCheckTarget(repo release.Repository) (release.Target, string) {
	if repo.Source.Name == "acs" {
		if rcImageWaitReason(repo.Candidate) == "" {
			return repo.Candidate.Target, repo.Candidate.SHA
		}
	} else {
		selected := s.choices.Tags[repo.Source.Name]
		for _, tag := range repo.Tags {
			if selected != "" && tag.Name == selected && tag.Evidence.Fresh() &&
				tag.SHA != "" && tag.SHA == s.confirmedSHAs[repo.Source.Name] {
				return release.Target{Repo: repo.Source.Repo, Tag: tag.Name}, tag.SHA
			}
		}
	}
	return release.Target{}, ""
}

func (s *Session) refreshTagChecks(ctx context.Context, generation, revision uint64, source release.Source) error {
	err := s.readSelectedTagChecks(ctx, generation, revision, source, s.tagCheckTarget)
	if source.Name == "acs" {
		err = errors.Join(err, s.readSelectedTagChecks(ctx, generation, revision, source, release.Repository.FinalRelease))
	}
	return errors.Join(err, s.readManualRetries(ctx, generation, revision, source, ReadTags))
}

func (s *Session) readSelectedTagChecks(ctx context.Context, generation, revision uint64, source release.Source, selected func(release.Repository) (release.Target, string)) error {
	reader, ok := s.discovery.(TagCheckReader)
	if !ok {
		return nil
	}
	s.mu.Lock()
	target, sha := selected(s.repos[source.Name])
	current := generation == s.generation && revision == s.workRevision
	s.mu.Unlock()
	if !current || sha == "" {
		return nil
	}
	validation, err := reader.ReadTagChecks(ctx, target)
	finishedAt := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	currentTarget, currentSHA := selected(s.repos[source.Name])
	if generation != s.generation || revision != s.workRevision || canceled(ctx) || target != currentTarget || sha != currentSHA {
		return nil
	}
	if validation.SHA != sha {
		if err == nil {
			err = fmt.Errorf("the tag %s no longer resolves to the selected commit %s", target, sha)
		}
		validation.SHA = ""
		validation.Checks = nil
	}
	if err != nil {
		validation.Evidence.Known = false
		if validation.Evidence.Error == "" {
			validation.Evidence.Error = err.Error()
		}
	}
	previous := s.tagChecks[target]
	var before checkActivity
	var lastSyncedAt time.Time
	if previous.sha == sha {
		before = rcCheckActivity(previous.validation)
		lastSyncedAt = previous.lastSyncedAt
	}
	if validation.Evidence.Fresh() {
		lastSyncedAt = finishedAt
	}
	s.recordCheckChange(target, sha, before, rcCheckActivity(validation))
	s.tagChecks[target] = tagCheckObservation{sha: sha, validation: validation, lastSyncedAt: lastSyncedAt}
	s.observeDashboardPlan(release.Plan{Target: target, SHA: sha, Validation: validation})
	return err
}

// plansForDisplay joins independent GitHub and Konflux observations only for the current tag revision.
// The joined plans are display data. The dispatcher receives only the planner's original evidence.
func (s *releaseWork) plansForDisplay() []release.Plan {
	plans := maps.Clone(s.plans)
	join := func(target release.Target, sha string) {
		observed, ok := s.tagChecks[target]
		if !ok || observed.sha != sha {
			return
		}
		plan := plans[target]
		if plan.SHA != "" && plan.SHA != sha {
			plan = release.Plan{}
		}
		plan.Target, plan.SHA, plan.Validation = target, sha, observed.validation
		plans[target] = plan
	}
	for _, repo := range s.repos {
		if repo.Source.Name == "acs" {
			join(repo.Candidate.Target, repo.Candidate.SHA)
			join(repo.FinalRelease())
		} else {
			join(s.tagCheckTarget(repo))
		}
	}
	copies := make([]release.Plan, 0, len(plans))
	for _, plan := range plans {
		copies = append(copies, clonePlan(plan))
	}
	return copies
}
