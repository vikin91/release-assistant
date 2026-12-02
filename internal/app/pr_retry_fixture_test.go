package app

import (
	"context"
	"strings"
	"testing"

	"release-assistant/internal/dispatch"
	"release-assistant/internal/release"
)

type prRetryServices struct {
	*fixture
	plan     release.Plan
	planErr  error
	identity dispatch.Identity
	writes   int
}

func (f *prRetryServices) PlanRetries(ctx context.Context, target release.Target) (release.RetryPlan, error) {
	plan, err := f.Plan(ctx, target)
	return plan.RetryPlan(), err
}

func (f *prRetryServices) Plan(_ context.Context, target release.Target) (release.Plan, error) {
	if target == f.plan.Target {
		return clonePlan(f.plan), f.planErr
	}
	return release.Plan{Target: target}, nil
}
func (f *prRetryServices) ReadTarget(context.Context, release.Target) (dispatch.Identity, error) {
	return f.identity, nil
}
func (f *prRetryServices) Write(context.Context, release.Proposal) (dispatch.Delivery, error) {
	f.writes++
	return dispatch.Delivery{Status: "sent"}, nil
}
func includedACSPRFixture(t *testing.T) (*Session, *prRetryServices, release.Config) {
	t.Helper()
	s, fixture := newFixture()
	config := configuration()
	target := release.Target{Repo: config.ACS().Repo, PR: 123}
	pin := release.PR{Target: target, SHA: "pin-head", Base: config.Branch, State: "open", Evidence: observed(), ChecksEvidence: observed(), Checks: []release.Check{{Name: "build", Status: "completed", Conclusion: "success", Required: release.Yes}}}
	acs := fixture.repos["acs"]
	acs.PRs = []release.PR{pin}
	fixture.repos["acs"] = acs
	proposal := release.Proposal{Target: target, SHA: pin.SHA, Job: "main-on-push", RunID: "17", Payload: "/konflux-retest main-on-push"}
	f := &prRetryServices{fixture: fixture, identity: dispatch.Identity{Target: target, SHA: pin.SHA, Base: pin.Base, Open: true, Evidence: observed()}, plan: release.Plan{
		Target: target, SHA: pin.SHA, Action: "Retest", Evidence: observed(), Proposals: []release.Proposal{proposal},
		Runs: []release.Run{{Job: proposal.Job, ID: proposal.RunID, Status: "completed", Outcome: "failure", Eligible: true, Image: release.Image{Reference: "quay.io/rhacs-eng/release-main@sha256:" + strings.Repeat("a", 64), Evidence: observed()}}},
	}}
	s.planner, s.images = f, f
	s.dispatcher = dispatch.New(f, f, f, dispatch.Options{EnableWrites: true})
	apply(t, s, Action{Kind: "configure", Config: config})
	s.choices.PRs[target] = release.Included
	return s, f, config
}
