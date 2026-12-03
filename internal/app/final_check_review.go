package app

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"release-assistant/internal/release"
)

// CheckReviewOption is a local review decision offered on the final tag page.
type CheckReviewOption struct {
	Value, Label string
	NonBlocking  bool
}

const reviewToDo = "to-do"

var finalCheckReviewOptions = []CheckReviewOption{
	{Value: reviewToDo, Label: "To do"},
	{Value: "investigate", Label: "Needs investigation"},
	{Value: "blocker", Label: "Release blocker"},
	{Value: "flake", Label: "Flake", NonBlocking: true},
	{Value: "infrastructure", Label: "Infrastructure issue", NonBlocking: true},
	{Value: "covered", Label: "Covered by another check", NonBlocking: true},
	{Value: "external", Label: "External issue", NonBlocking: true},
	{Value: "accepted", Label: "Known issue accepted for this release", NonBlocking: true},
}

// FinalCheckReviewOptions returns the decisions in dropdown order.
func FinalCheckReviewOptions() []CheckReviewOption {
	return slices.Clone(finalCheckReviewOptions)
}

func finalCheckReviewScope(target release.Target, sha string) string {
	return target.String() + " " + sha
}

func (s *Session) reviewFinalCheck(a Action) error {
	if !slices.ContainsFunc(finalCheckReviewOptions, func(option CheckReviewOption) bool { return option.Value == a.CheckReview }) {
		return fmt.Errorf("invalid check review decision")
	}
	target, sha := s.repos["acs"].FinalRelease()
	if sha == "" || target != a.Target || sha != a.SHA {
		return fmt.Errorf("the displayed final tag is no longer verified at that commit")
	}
	plan := s.plans[target]
	validation := plan.Validation
	if observed, ok := s.tagChecks[target]; ok && observed.sha == sha {
		validation = observed.validation
	}
	githubCheck := a.ID != "" && validation.SHA == sha && slices.ContainsFunc(validation.Checks, func(check release.ValidationCheck) bool {
		return check.ExecutionKey() == a.ID && check.Reviewable() &&
			(check.Ref == "" || strings.TrimPrefix(check.Ref, "refs/tags/") == target.Tag)
	})
	konfluxCheck := a.ID != "" && plan.SHA == sha && slices.ContainsFunc(plan.Runs, func(run release.Run) bool {
		check := release.Check{Status: run.Status, Conclusion: run.Outcome}
		return run.ExecutionKey() == a.ID && check.Reviewable()
	})
	if !githubCheck && !konfluxCheck {
		return fmt.Errorf("the check execution has changed; reload to review the current attempt")
	}
	state := s.options.ReleaseState
	if state == nil {
		return fmt.Errorf("local release state is unavailable")
	}
	key := finalCheckReviewScope(target, sha)
	saved := state.file.FinalCheckReviews[key]
	if saved[a.ID] == a.CheckReview || (saved[a.ID] == "" && a.CheckReview == reviewToDo) {
		return nil
	}
	next := state.file
	next.FinalCheckReviews = make(map[string]map[string]string, len(next.FinalCheckReviews)+1)
	maps.Copy(next.FinalCheckReviews, state.file.FinalCheckReviews)
	reviews := make(map[string]string, len(saved)+1)
	maps.Copy(reviews, saved)
	if a.CheckReview == reviewToDo {
		delete(reviews, a.ID)
	} else {
		reviews[a.ID] = a.CheckReview
	}
	if len(reviews) == 0 {
		delete(next.FinalCheckReviews, key)
	} else {
		next.FinalCheckReviews[key] = reviews
	}
	return state.commit(next)
}
