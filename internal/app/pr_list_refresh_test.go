package app

import (
	"context"
	"slices"
	"testing"

	"release-assistant/internal/dispatch"
	"release-assistant/internal/release"
)

func TestPRListRefreshScopesDiscoveryAndRetries(t *testing.T) {
	session, fixture := newFixture()
	apply(t, session, Action{Kind: "configure", Config: configuration()})
	source := session.config.Components[0]
	makePR := func(number int, state, sha string) release.PR {
		return release.PR{Target: release.Target{Repo: source.Repo, PR: number}, State: state,
			SHA: sha, Base: source.Branch, Evidence: observed()}
	}
	included := makePR(1, "open", "before")
	excluded := makePR(2, "open", "excluded")
	ignored := makePR(3, "open", "hidden")
	closed := makePR(4, "open", "closing")
	newPR := makePR(5, "open", "new")
	repo := fixture.repos[source.Name]
	repo.PRs = []release.PR{included, excluded, ignored, closed}
	session.repos[source.Name] = cloneRepository(repo)
	session.choices.PRs[included.Target] = release.Included
	session.choices.PRs[closed.Target] = release.Included
	session.choices.PRs[excluded.Target] = release.Excluded
	session.choices.PRs[ignored.Target] = release.Ignored

	included.SHA = "after"
	included.MergeState, excluded.MergeState, newPR.MergeState = "blocked", "dirty", "clean"
	included.ChecksEvidence = observed()
	included.Checks = []release.Check{{Name: "required", Conclusion: "failure"}}
	closed.State = "closed"
	repo.PRs = []release.PR{included, excluded, closed, newPR}
	fixture.repos[source.Name] = repo

	writer := &writeCounter{}
	session.dispatcher = dispatch.New(fixture, fixture, writer, dispatch.Options{EnableWrites: true})
	session.planner = buildPollPlanner(func(_ context.Context, target release.Target) (release.Plan, error) {
		if target != included.Target {
			t.Errorf("unexpected Konflux check for %v", target)
		}
		return release.Plan{Target: target, SHA: included.SHA, Evidence: observed(),
			Proposals: []release.Proposal{{Target: target, SHA: included.SHA, Job: "build", RunID: "1", Payload: "/konflux-retest build"}}}, nil
	})
	session.options.CIPlanner = manualReaderFunc(func(_ context.Context, target release.Target) (release.ManualRetryReport, error) {
		if target != included.Target {
			t.Errorf("unexpected CI check for %v", target)
		}
		return release.ManualRetryReport{Target: target, SHA: included.SHA, Jobs: []release.ManualJob{{ID: 2}}}, nil
	})
	apply(t, session, Action{Kind: "refresh-prs", Component: source.Name})
	if !session.Snapshot().PRListRefreshes[source.Name].Pending {
		t.Fatal("the targeted list should show a pending refresh")
	}
	session.runPRListRefresh(t.Context(), session.generation, session.workRevision, source)
	if len(fixture.requests) != 1 {
		t.Fatalf("discovery requests = %d, want one", len(fixture.requests))
	}
	request := fixture.requests[0]
	if request.Source != source || !request.PRListRefresh || request.Scope != ReadPRs|ReadChecks|ReadTargets ||
		len(request.Tracked) != 2 || !slices.Contains(request.Tracked, included.Target) || !slices.Contains(request.Tracked, closed.Target) ||
		!slices.Equal(request.Ignored, []release.Target{ignored.Target}) {
		t.Fatalf("PR list refresh request = %+v", request)
	}
	state := session.Snapshot()
	if refresh := state.PRListRefreshes[source.Name]; refresh.Pending || refresh.Error != "" {
		t.Fatalf("refresh state = %+v", refresh)
	}
	prs := session.repos[source.Name].PRs
	wantStatus := []release.PR{included, excluded, ignored, closed, newPR}
	for _, want := range wantStatus {
		i := slices.IndexFunc(prs, func(pr release.PR) bool { return pr.Target == want.Target })
		if i < 0 || prs[i].SHA != want.SHA || prs[i].Evidence != want.Evidence ||
			prs[i].State != want.State || prs[i].MergeState != want.MergeState || !slices.Equal(prs[i].Checks, want.Checks) {
			t.Fatalf("PR %v did not retain the expected evidence: %+v", want.Target, prs)
		}
	}
	if check := state.PRRetryChecks[included.Target]; check.SHA != included.SHA || len(check.CI.Jobs) != 1 || len(check.Konflux.Proposals) != 1 {
		t.Fatalf("retry evidence = %+v", check)
	}
	if len(state.RetestQueue) != 2 || writer.calls != 0 {
		t.Fatalf("refresh should queue both retries without posting: %+v, writes=%d", state.RetestQueue, writer.calls)
	}
}
