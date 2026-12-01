package app

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"release-assistant/internal/release"
)

type tagHistoryFixture struct {
	*fixture
	read func(release.Source, string, string) (release.CommitRange, error)
}

func (f tagHistoryFixture) ReadComponentTagRange(_ context.Context, source release.Source, tagSHA, headSHA string) (release.CommitRange, error) {
	return f.read(source, tagSHA, headSHA)
}

func TestComponentTagHistoryFollowsBranchHeadWithoutATagInventory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f, _ := rcFixture(t)
		source := s.config.Components[1]
		repo := s.repos[source.Name]
		selected := repo.Tags[0].SHA
		repo.Tags, repo.TagsPending = nil, true
		repo.Head = "branch-head"
		s.repos[source.Name] = repo
		merged := release.Target{Repo: source.Repo, PR: 11}
		s.choices.PRs[merged] = release.Excluded
		attempts := 0
		s.discovery = tagHistoryFixture{f, func(got release.Source, tagSHA, headSHA string) (release.CommitRange, error) {
			attempts++
			if got != source || tagSHA != selected || headSHA != repo.Head {
				t.Fatalf("unexpected range %v %s...%s", got, tagSHA, headSHA)
			}
			comparison := release.CommitRange{Ahead: 2, CompareURL: "https://example.com/compare/" + tagSHA + "..." + headSHA}
			if attempts == 1 {
				return comparison, errors.New("GitHub unavailable")
			}
			comparison.PRs = []release.CandidatePR{{Number: merged.PR}}
			return comparison, nil
		}}
		nextJob := func() pollJob {
			t.Helper()
			jobs := s.pollJobs(source)
			index := slices.IndexFunc(jobs, func(job pollJob) bool { return job.kind == pollComponentTagHistory })
			if index < 0 {
				t.Fatal("component tag history poll missing")
			}
			return jobs[index]
		}
		job := nextJob()
		s.runPoll(t.Context(), s.generation, s.workRevision, source, job)
		details := s.Snapshot().ComponentTagDetails[source.Name]
		if details.Range.Ahead != 2 || details.RangeError == "" || !details.NextRetry.After(time.Now()) {
			t.Fatalf("failed poll details = %+v", details)
		}
		time.Sleep(time.Until(details.NextRetry))
		s.runPoll(t.Context(), s.generation, s.workRevision, source, job)
		details = s.Snapshot().ComponentTagDetails[source.Name]
		if len(details.Range.PRs) != 1 || details.Range.PRs[0].Number != merged.PR || details.RangeError != "" || !details.NextRetry.IsZero() {
			t.Fatalf("successful poll details = %+v", details)
		}
		s.runPoll(t.Context(), s.generation, s.workRevision, source, job)
		if attempts != 2 {
			t.Fatalf("successful range was read again, attempts = %d", attempts)
		}
		repo.Head = "new-branch-head"
		s.repos[source.Name] = repo
		if details := s.Snapshot().ComponentTagDetails[source.Name]; details.Range.CompareURL != "" {
			t.Fatalf("stale comparison returned for new head: %+v", details)
		}
		s.runPoll(t.Context(), s.generation, s.workRevision, source, nextJob())
		if attempts != 3 {
			t.Fatalf("new head did not trigger a comparison, attempts = %d", attempts)
		}
	})
}
