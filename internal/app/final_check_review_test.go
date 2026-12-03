package app

import (
	"path/filepath"
	"testing"

	"release-assistant/internal/dispatch"
	"release-assistant/internal/release"
)

func TestFinalCheckReviewPersistsWithoutFollowingARetry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	config := configuration()
	target := release.Target{Repo: config.ACS().Repo, Tag: config.Version}
	const sha = "final-commit"
	finalRepo := release.Repository{
		Source:   config.ACS(),
		FinalTag: release.Tag{Name: target.Tag, SHA: sha, Belongs: release.Yes, Evidence: observed()},
	}
	makeSession := func() *Session {
		t.Helper()
		state, err := OpenReleaseState(path, nil)
		if err != nil {
			t.Fatal(err)
		}
		s := New(nil, nil, nil, dispatch.New(nil, nil, nil, dispatch.Options{}), nil,
			Options{Initial: config, ReleaseState: state})
		s.repos["acs"] = finalRepo
		return s
	}
	setCheck := func(s *Session, check release.ValidationCheck) {
		s.tagChecks[target] = tagCheckObservation{sha: sha, validation: release.Validation{
			SHA: sha, Evidence: observed(), Checks: []release.ValidationCheck{check},
		}}
	}
	s := makeSession()
	initial := release.ValidationCheck{ID: 11, Check: release.Check{Name: "CI", Conclusion: "failure"}}
	setCheck(s, initial)
	before := s.Snapshot()
	if before.WritesEnabled || !before.CanReviewFinalChecks {
		t.Fatal("local review should work in Read-only mode")
	}
	action := Action{Kind: "review-final-check", Target: target, SHA: sha,
		ID: initial.ExecutionKey(), CheckReview: "infrastructure", Generation: before.Generation}
	if err := s.Apply(t.Context(), action); err != nil {
		t.Fatal(err)
	}
	s = makeSession()
	setCheck(s, initial)
	if got := s.Snapshot().FinalCheckReviews[action.ID]; got != "infrastructure" {
		t.Fatalf("reopened decision = %q", got)
	}
	retry := release.ValidationCheck{ID: 12, Attempt: 2, Check: release.Check{Name: initial.Name, Status: "in_progress"}}
	setCheck(s, retry)
	if got := s.Snapshot().FinalCheckReviews[retry.ExecutionKey()]; got != "" {
		t.Fatalf("rerun inherited review %q", got)
	}
	if err := s.Apply(t.Context(), action); err == nil {
		t.Fatal("accepted a decision for a superseded run")
	}
	action.ID, action.CheckReview = retry.ExecutionKey(), "investigate"
	if err := s.Apply(t.Context(), action); err != nil {
		t.Fatal(err)
	}
	retry.Status, retry.Conclusion = "completed", "failure"
	setCheck(s, retry)
	if got := s.Snapshot().FinalCheckReviews[action.ID]; got != "investigate" {
		t.Fatalf("a status change on the same execution lost its review: %q", got)
	}
	validPath := s.options.ReleaseState.path
	s.options.ReleaseState.path = t.TempDir()
	action.CheckReview = reviewToDo
	if err := s.Apply(t.Context(), action); err == nil {
		t.Fatal("save succeeded despite a state file error")
	}
	if got := s.Snapshot().FinalCheckReviews[action.ID]; got != "investigate" {
		t.Fatalf("failed save changed the review to %q", got)
	}
	s.options.ReleaseState.path = validPath
	if err := s.Apply(t.Context(), action); err != nil {
		t.Fatal(err)
	}
	if got := makeSession().Snapshot().FinalCheckReviews[action.ID]; got != "" {
		t.Fatalf("setting To do kept decision %q on disk", got)
	}
}
