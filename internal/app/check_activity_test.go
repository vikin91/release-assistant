package app

import (
	"bytes"
	"strings"
	"testing"

	"release-assistant/internal/release"
)

func TestIncludedPRLogsCheckStatusChanges(t *testing.T) {
	s, f := newFixture()
	s.config = configuration()
	source := s.config.Components[0]
	target := release.Target{Repo: source.Repo, PR: 7}
	s.choices.PRs[target] = release.Included
	var output bytes.Buffer
	s.log = NewLog(&output, false)
	pr := release.PR{
		Target: target, SHA: "pr-head", State: "open", Base: source.Branch,
		Evidence: observed(), ChecksEvidence: observed(), CheckResultsEvidence: observed(),
		Checks: []release.Check{{Name: "Unit tests", Required: release.Yes, Status: "in_progress"}},
	}
	refresh := func() {
		t.Helper()
		repo := f.repos[source.Name]
		repo.PRs = []release.PR{pr}
		f.repos[source.Name] = repo
		if err := fetchSourcePolls(t, s, source, pollChecks); (err != nil) != (pr.ChecksEvidence.Error != "") {
			t.Fatalf("poll error = %v for checks evidence %+v", err, pr.ChecksEvidence)
		}
	}
	refresh()
	pr.Checks[0].Conclusion = "failure"
	refresh()
	refresh()
	pr.ChecksEvidence.Error = "required settings are unavailable"
	refresh()
	pr.ChecksEvidence.Error = ""
	pr.Checks[0].Conclusion = "success"
	refresh()
	for _, want := range []string{
		"Info: Required GitHub checks are pending for fact#7",
		"Warn: Required GitHub checks are failing for fact#7",
		"Warn: GitHub checks are failing for fact#7 (pull request head commit pr-head). Required checks could not be verified. required settings are unavailable",
		"Info: Required GitHub checks are passing for fact#7",
	} {
		if strings.Count(output.String(), want) != 1 {
			t.Fatalf("expected one occurrence of %q in\n%s", want, output.String())
		}
	}
}

func TestRCLogsValidationStatusChanges(t *testing.T) {
	s, _ := newFixture()
	target := release.Target{Repo: configuration().ACS().Repo, Tag: "5.0.1-rc.0"}
	var output bytes.Buffer
	s.log = NewLog(&output, false)
	plan := release.Plan{SHA: "rc-head", Validation: release.Validation{
		SHA: "rc-head", Evidence: observed(),
		Checks: []release.ValidationCheck{
			{Check: release.Check{Name: "Upgrade", Conclusion: "failure", Diagnostic: "Database schema check failed"}},
			{Check: release.Check{Name: "External CI", Status: "error", Diagnostic: "No compatible runner"}},
		},
	}}
	s.observeRCPlan(target, plan)
	plan.Validation.Checks[0], plan.Validation.Checks[1] = plan.Validation.Checks[1], plan.Validation.Checks[0]
	s.observeRCPlan(target, plan)
	plan.Validation.Checks = []release.ValidationCheck{{Check: release.Check{Name: "Upgrade", Conclusion: "success"}}}
	s.observeRCPlan(target, plan)
	for _, want := range []string{
		"Warn: GitHub validation checks are failing for stackrox/5.0.1-rc.0",
		`"Upgrade" (failure): Database schema check failed`,
		`"External CI" (error): No compatible runner`,
		"Info: GitHub validation checks are passing for stackrox/5.0.1-rc.0",
	} {
		if strings.Count(output.String(), want) != 1 {
			t.Fatalf("expected one occurrence of %q in\n%s", want, output.String())
		}
	}
}
