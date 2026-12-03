package app

import (
	"context"
	"slices"

	"release-assistant/internal/dispatch"
	"release-assistant/internal/release"
)

func (s *Session) observeFinalTag(old, latest release.Repository) {
	before, after := old.FinalTag, latest.FinalTag
	changed := before.Name != after.Name || before.SHA != after.SHA
	oldTarget, oldSHA := old.FinalRelease()
	target, sha := latest.FinalRelease()
	if changed {
		previous := release.Target{Repo: old.Source.Repo, Tag: before.Name}
		if previous.Valid() {
			delete(s.plans, previous)
			delete(s.tagChecks, previous)
			delete(s.manualRetries, previous)
			s.dispatcher.ObserveIdentity(dispatch.Identity{Target: previous})
		}
		s.finalImages, s.finalImageError = nil, ""
	}
	if sha != "" {
		s.dispatcher.ObserveIdentity(dispatch.Identity{
			Target: target, SHA: sha, Open: true, Evidence: after.Evidence,
		})
	} else if !changed && oldSHA != "" {
		s.dispatcher.ObserveIdentity(dispatch.Identity{
			Target: oldTarget, SHA: oldSHA, Evidence: after.Evidence,
		})
	}
	if changed || sha != oldSHA {
		s.wakePolls()
	}
}

func (s *Session) refreshFinalImages(ctx context.Context, generation, revision uint64, source release.Source, job pollJob) error {
	s.mu.Lock()
	config := s.config
	target, sha := s.repos[source.Name].FinalRelease()
	previous := s.polls[job.id(source)]
	force := previous.identity != job.identity || previous.imageRefresh != job.imageRefresh
	current := generation == s.generation && revision == s.workRevision
	s.mu.Unlock()
	if !current || sha == "" || job.identity != target.Tag+":"+sha {
		return nil
	}
	publish := func(inventory release.Inventory, err error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		latestTarget, latestSHA := s.repos[source.Name].FinalRelease()
		if canceled(ctx) || generation != s.generation || revision != s.workRevision || target != latestTarget || sha != latestSHA {
			return
		}
		rows := slices.Clone(inventory.ReleaseImages)
		s.finalImageError = ""
		if err != nil && len(rows) == 0 {
			s.finalImageError = err.Error()
			rows = unverifiedImages(s.finalImages, s.finalImageError)
		}
		s.finalImages = retainLastImagePresence(rows, s.finalImages)
	}
	tags := map[string]string{"acs": target.Tag}
	var inventory release.Inventory
	var err error
	if inspector, ok := s.images.(ProgressiveInspector); ok {
		inventory, err = inspector.InspectImages(ctx, config, tags, force, func(partial release.Inventory) {
			publish(partial, nil)
		})
	} else {
		inventory, err = s.images.Inspect(ctx, config, tags)
	}
	publish(inventory, err)
	return err
}
