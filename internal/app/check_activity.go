package app

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"release-assistant/internal/release"
)

type (
	checkActivity struct {
		state    checkState
		note     string
		failures []string
	}
	checkState uint8
)

const (
	checksUnobserved checkState = iota
	checksAbsent
	checksPassed
	checksUnverified
	checksPending
	checksFailed
)

func checkStateOf(check release.Check) checkState {
	switch {
	case check.Result() == release.No:
		return checksFailed
	case check.Running():
		return checksPending
	case check.Result() == release.Yes:
		return checksPassed
	default:
		return checksUnverified
	}
}

func (a *checkActivity) observe(check release.Check) {
	state := checkStateOf(check)
	a.state = max(a.state, state)
	if state != checksFailed {
		return
	}
	detail := fmt.Sprintf("%q (%s)", cmp.Or(check.Name, "Unnamed check"), cmp.Or(check.Conclusion, check.Status))
	if check.Diagnostic != "" {
		detail += ": " + check.Diagnostic
	}
	a.failures = append(a.failures, detail)
}

func prCheckActivity(pr release.PR) checkActivity {
	if pr.ChecksEvidence.At.IsZero() && pr.CheckResultsEvidence.At.IsZero() {
		return checkActivity{}
	}
	if !pr.Evidence.Fresh() {
		return checkActivity{state: checksUnverified, note: pr.Evidence.Error}
	}
	if pr.ChecksEvidence.Fresh() {
		activity := checkActivity{state: checksAbsent}
		for _, check := range pr.Checks {
			if check.Required == release.Yes {
				activity.observe(check)
			}
		}
		return activity
	}
	activity := checkActivity{state: checksUnverified, note: "Required checks could not be verified."}
	if pr.ChecksEvidence.Error != "" {
		activity.note += " " + pr.ChecksEvidence.Error
	}
	if pr.CheckResultsEvidence.Known {
		results := checkActivity{state: checksAbsent}
		for _, check := range pr.Checks {
			results.observe(check)
		}
		if results.state >= checksPending || (results.state == checksPassed && pr.CheckResultsEvidence.Fresh()) {
			activity.state, activity.failures = results.state, results.failures
		}
	}
	return activity
}

func rcCheckActivity(validation release.Validation) checkActivity {
	if validation.Evidence.At.IsZero() {
		return checkActivity{}
	}
	activity := checkActivity{state: checksAbsent}
	for _, check := range validation.Checks {
		activity.observe(check.Check)
	}
	if !validation.Evidence.Fresh() {
		activity.note = validation.Evidence.Error
		if activity.state < checksPending {
			activity.state = checksUnverified
		} else if activity.note == "" {
			activity.note = "Some check results could not be verified."
		}
	}
	return activity
}

func (s *Session) recordCheckChange(target release.Target, sha string, before, after checkActivity) {
	slices.Sort(after.failures)
	slices.Sort(before.failures)
	after.failures = slices.Compact(after.failures)
	if after.state == checksUnobserved ||
		(after.state == before.state && after.note == before.note && slices.Equal(after.failures, slices.Compact(before.failures))) {
		return
	}
	subject := "GitHub validation checks"
	if target.PR > 0 {
		subject = "Required GitHub checks"
		if after.note != "" || after.state == checksUnverified {
			subject = "GitHub checks"
		}
	}
	decision := "github-checks-changed"
	status := "unverified"
	switch after.state {
	case checksAbsent:
		status = "absent"
	case checksPassed:
		status = "passing"
	case checksPending:
		status = "pending"
	case checksFailed:
		status = "failing"
	}
	if after.state == checksFailed || after.state == checksUnverified || after.note != "" {
		decision = "github-checks-attention"
	}
	message := subject + " are " + status + " for " + consoleRevision(target, sha) + "."
	if after.note != "" {
		message += " " + after.note
	}
	if len(after.failures) > 0 {
		message += "\n" + strings.Join(after.failures, "\n")
	}
	s.record(target, sha, decision, "", status, "system", message)
}
