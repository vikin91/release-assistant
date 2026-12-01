package app

import (
	"context"
	"fmt"
	"slices"
	"time"

	"release-assistant/internal/release"
)

type (
	// ComponentTagDetails holds display evidence for the selected tag and its branch comparison.
	ComponentTagDetails struct {
		Range                                                         release.CommitRange
		RangeHistorical, PRsLoading                                   bool
		DiscoveryError, VerificationError, SelectionError, RangeError string
		NextRetry                                                     time.Time
	}
	componentTagRangeReader interface {
		ReadComponentTagRange(context.Context, release.Source, string, string, func(release.CommitRange)) (release.CommitRange, error)
	}
	componentTagRange struct {
		tag, tagSHA, headSHA string
	}
	componentTagHistory struct {
		span       componentTagRange
		comparison release.CommitRange
		err        string
		pending    bool
	}
)

func (s *releaseWork) componentTagSpan(repo release.Repository) componentTagRange {
	name := repo.Source.Name
	selected := s.choices.Tags[name]
	sha := s.confirmedSHAs[name]
	if name == "acs" || selected == "" || sha == "" || repo.Head == "" {
		return componentTagRange{}
	}
	return componentTagRange{tag: selected, tagSHA: sha, headSHA: repo.Head}
}

func (s *Session) refreshComponentTagHistory(ctx context.Context, generation, revision uint64, source release.Source) error {
	reader, ok := s.discovery.(componentTagRangeReader)
	if !ok || source.Name == "acs" {
		return nil
	}
	s.mu.Lock()
	work := s.releaseWork
	span := work.componentTagSpan(work.repos[source.Name])
	previous := work.componentTagHistory[source.Name]
	current := func() bool {
		return generation == s.generation && revision == s.workRevision && !canceled(ctx) &&
			span == work.componentTagSpan(work.repos[source.Name])
	}
	start := current() && span.tag != "" && (previous.span != span || previous.err != "")
	s.mu.Unlock()
	if !start {
		return nil
	}
	published := false
	comparison, err := reader.ReadComponentTagRange(ctx, source, span.tagSHA, span.headSHA, func(progress release.CommitRange) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if current() {
			work.componentTagHistory[source.Name] = componentTagHistory{span: span, comparison: progress, pending: true}
			published = true
		}
	})
	s.mu.Lock()
	defer s.mu.Unlock()
	if !current() {
		if history := work.componentTagHistory[source.Name]; published && history.pending && history.span == span {
			work.componentTagHistory[source.Name] = previous
		}
		return nil
	}
	history := componentTagHistory{span: span, comparison: comparison}
	if err != nil {
		history.err = err.Error()
	}
	work.componentTagHistory[source.Name] = history
	s.recordReadResult(release.Target{Repo: source.Repo, Tag: span.tag}, "tag-history", history.err, "commits after "+span.tag)
	if err != nil {
		return fmt.Errorf("reading commits after %s: %w", span.tag, err)
	}
	return nil
}

func (s *Session) componentTagDetails(work *releaseWork, source release.Source, active bool) ComponentTagDetails {
	target := release.Target{Repo: source.Repo}
	details := ComponentTagDetails{
		DiscoveryError:    work.readErrors["tags "+target.String()],
		VerificationError: work.readErrors["tag-verification "+target.String()],
		SelectionError:    work.readErrors["tag-selection "+target.String()],
	}
	history := work.componentTagHistory[source.Name]
	repo := work.repos[source.Name]
	span := work.componentTagSpan(repo)
	if history.span == span && span.tag != "" {
		details.Range = history.comparison
		details.Range.PRs = slices.Clone(history.comparison.PRs)
		details.Range.CommitsWithoutPR = slices.Clone(history.comparison.CommitsWithoutPR)
		details.RangeHistorical = !repo.Evidence.Fresh() || details.DiscoveryError != ""
		details.PRsLoading = history.pending
		details.RangeError = history.err
	}
	if !active || (details.DiscoveryError == "" && details.RangeError == "") {
		return details
	}
	var retry time.Time
	for _, job := range s.pollJobs(source) {
		if (job.kind != pollTags || details.DiscoveryError == "") && (job.kind != pollComponentTagHistory || details.RangeError == "") {
			continue
		}
		record := work.polls[job.id(source)]
		if record.failures == 0 || record.identity != job.identity {
			continue
		}
		next := record.next(s.options.RefreshIntervals[job.setting], s.startupUntil)
		if resume := s.githubReadResumeAt(); job.kind == pollTags && resume.After(next) {
			next = resume
		}
		if retry.IsZero() || next.Before(retry) {
			retry = next
		}
	}
	if retry.After(time.Now()) {
		details.NextRetry = retry
	}
	return details
}
