package app

import (
	"testing"
	"time"

	"release-assistant/internal/release"
)

func TestRetriedBuildsKeepExactJobAndRevision(t *testing.T) {
	previous := release.Plan{SHA: "commit", Runs: []release.Run{
		{Job: "build", ID: "11", CheckID: 11, Outcome: "failure"},
		{Job: "other", ID: "12", CheckID: 12},
	}}
	current := release.Plan{SHA: "commit", Runs: []release.Run{
		{Job: "build", ID: "13", CheckID: 13},
		{Job: "other", ID: "12", CheckID: 12},
		{Job: "unverified", CheckID: 14},
	}}
	markRetriedBuilds(previous, &current)
	if current.Runs[0].ExecutionKey() != "check:13" || !current.Runs[0].Retried ||
		current.Runs[1].Retried || current.Runs[2].Retried {
		t.Fatalf("incorrect retry labels: %+v", current.Runs)
	}
	next := release.Plan{SHA: "commit", Runs: []release.Run{{Job: "build", ID: "13", CheckID: 13}}}
	markRetriedBuilds(current, &next)
	if !next.Runs[0].Retried {
		t.Fatal("retry label disappeared on refresh")
	}
}

func TestRetainedBuildObservationStaysDisplayOnly(t *testing.T) {
	now := time.Now()
	previous := release.Plan{
		SHA: "head", Evidence: release.Evidence{At: now.Add(-time.Minute), Known: true},
		Runs: []release.Run{{CheckID: 17, Job: "main-on-push", ID: "17", Status: "completed", Outcome: "failure", Eligible: true}},
	}
	current := release.Plan{
		SHA: "head", Evidence: release.Evidence{At: now, Error: "reads deferred"},
		Runs: []release.Run{
			{CheckID: 17, Job: "main-on-push", Status: "unknown"},
			{CheckID: 18, Job: "main-on-push", Status: "unknown"},
		},
	}
	want := release.BuildObservation{Status: "completed", Outcome: "failure", At: previous.Evidence.At}
	retainVerifiedBuilds(previous, &current)
	assertObservation := func(plan release.Plan) {
		t.Helper()
		run := plan.Runs[0]
		if run.LastVerified != want || run.ID != "" || run.Status != "unknown" || run.Eligible || len(plan.Proposals) != 0 {
			t.Fatalf("retained evidence changed current authority or observation: %+v", plan)
		}
		if !plan.Runs[1].LastVerified.At.IsZero() {
			t.Fatalf("retained evidence attached to a different check: %+v", plan)
		}
	}
	assertObservation(current)
	next := clonePlan(current)
	next.Runs[0].LastVerified = release.BuildObservation{}
	retainVerifiedBuilds(current, &next)
	assertObservation(next)
	next.SHA = "new-head"
	next.Runs[0].LastVerified = release.BuildObservation{}
	retainVerifiedBuilds(current, &next)
	if !next.Runs[0].LastVerified.At.IsZero() {
		t.Fatal("retained evidence crossed a commit boundary")
	}
}
