package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"release-assistant/internal/dispatch"
	"release-assistant/internal/release"
)

func TestRefreshExcludedPR(t *testing.T) {
	session, fixture := newFixture()
	config := configuration()
	apply(t, session, Action{Kind: "configure", Config: config})
	source := config.Components[1]
	target := release.Target{Repo: source.Repo, PR: 42}
	pr := release.PR{Target: target, SHA: "old-head", Base: source.Branch, State: "open", Evidence: observed()}
	session.repos[source.Name] = release.Repository{Source: source, PRs: []release.PR{pr}}
	apply(t, session, Action{Kind: "choice", Target: target, SHA: pr.SHA, Choice: release.Excluded})
	if err := session.refresh(t.Context(), session.generation, source, true, sourceWork{revision: session.workRevision, scope: ReadPRs}); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(session.log.Recent(), func(entry Record) bool {
		return entry.Target == target && entry.Decision == "pr-refresh-error" && strings.Contains(entry.message, pr.SHA)
	}) {
		t.Fatal("missing discovery failure was not logged against the PR and commit")
	}
	readErr := errors.New("GitHub HTTP 503")
	var reads []release.Target
	session.discovery = prPollReader{fixture: fixture, read: func(got release.Target) (release.PR, error) {
		reads = append(reads, got)
		pr.SHA, pr.Evidence = "new-head", observed()
		return pr, readErr
	}}
	action := Action{Kind: "refresh-pr", Generation: session.generation, Target: target, SHA: "old-head"}
	if err := session.Apply(t.Context(), action); !errors.Is(err, readErr) {
		t.Fatalf("refresh error = %v, want %v", err, readErr)
	}
	if !slices.ContainsFunc(session.log.Recent(), func(entry Record) bool {
		return entry.Target == target && entry.SHA == action.SHA && entry.Decision == "pr-refresh-error" && entry.Result == readErr.Error()
	}) {
		t.Fatal("failed manual refresh was not logged against the PR and commit")
	}
	readErr = nil
	apply(t, session, action)
	if !slices.Equal(reads, []release.Target{target, target}) || session.choices.PRs[target] != release.Excluded {
		t.Fatalf("refresh should only read %s and preserve its choice, read %v and got %q", target, reads, session.choices.PRs[target])
	}
	if got := session.repos[source.Name].PRs[0]; got.SHA != "new-head" || !got.Evidence.Fresh() {
		t.Fatalf("refreshed PR = %+v", got)
	}
}

func TestCheckPRRetriesUsesBothReadersForIncludedHead(t *testing.T) {
	for name, scenario := range map[string]struct {
		choice      release.Choice
		stale       bool
		ciSHA       string
		githubState string
		githubErr   error
		konfluxErr  error
	}{
		"should refresh an included PR":              {choice: release.Included, ciSHA: "head", githubState: "open", stale: true},
		"should reject an undecided PR":              {githubState: "open"},
		"should reject an excluded PR":               {choice: release.Excluded, githubState: "open"},
		"should hide commands when the head changes": {choice: release.Included, ciSHA: "new-head", githubState: "open"},
		"should refresh a merged PR without checks":  {choice: release.Included, githubState: "merged"},
		"should refresh a closed PR without checks":  {choice: release.Included, githubState: "closed"},
		"should still check retries on read failure": {
			choice: release.Included, ciSHA: "head", githubState: "merged", githubErr: errors.New("GitHub unavailable"),
		},
		"should show a target-level failure before resolving the head": {
			choice: release.Included, ciSHA: "head", githubState: "open", konfluxErr: errors.New("GitHub returned HTTP 403"),
		},
	} {
		t.Run(name, func(t *testing.T) {
			session, fixture := newFixture()
			writer := &writeCounter{}
			session.dispatcher = dispatch.New(fixture, fixture, writer, dispatch.Options{EnableWrites: true})
			source := configuration().ACS()
			target := release.Target{Repo: source.Repo, PR: 42}
			pr := release.PR{Target: target, SHA: "head", Base: source.Branch, State: "open", Evidence: observed()}
			stored := pr
			if scenario.stale {
				stored.Evidence.Known = false
			}
			session.repos[source.Name] = release.Repository{Source: source, PRs: []release.PR{stored}}
			session.choices.PRs[target] = scenario.choice

			var prReads, konfluxCalls, ciCalls int
			session.discovery = prPollReader{fixture: fixture, read: func(got release.Target) (release.PR, error) {
				prReads++
				fresh := pr
				fresh.Target, fresh.State = got, scenario.githubState
				fresh.Merged = scenario.githubState == "merged"
				return fresh, scenario.githubErr
			}}
			session.planner = buildPollPlanner(func(_ context.Context, got release.Target) (release.Plan, error) {
				konfluxCalls++
				if scenario.konfluxErr != nil {
					return release.Plan{Target: got, Diagnostics: []release.KonfluxDiagnostic{
						{Category: "Rate limit reached", Detail: scenario.konfluxErr.Error(), IsError: true},
						{Job: "old-check", CheckID: 17, Detail: "unverified finding"},
					}}, scenario.konfluxErr
				}
				return release.Plan{Target: got, SHA: pr.SHA, Evidence: observed(),
					Proposals: []release.Proposal{{Target: got, SHA: pr.SHA, Job: "checks", RunID: "1", Payload: "/konflux-retest checks"}}}, nil
			})
			session.options.CIPlanner = manualReaderFunc(func(_ context.Context, got release.Target) (release.ManualRetryReport, error) {
				ciCalls++
				return release.ManualRetryReport{Target: got, SHA: scenario.ciSHA, Jobs: []release.ManualJob{{ID: 123}}}, nil
			})
			session.dispatcher.Interactive(true)

			action := Action{Kind: "check-pr-retries", Generation: session.generation, Target: target, SHA: pr.SHA}
			err := session.Apply(t.Context(), action)
			snapshot := session.Snapshot()
			result := snapshot.PRRetryChecks[target]
			if scenario.choice != release.Included {
				if err == nil || prReads != 0 || konfluxCalls != 0 || ciCalls != 0 || result.SHA != "" {
					t.Fatalf("unauthorized retry check read or published evidence: %v, %+v", err, result)
				}
				return
			}
			if prReads != 1 {
				t.Fatalf("got %d PR status reads, want 1", prReads)
			}
			if scenario.githubErr == nil && scenario.githubState != "open" {
				updated := snapshot.Repositories[0].PRs[0]
				if err != nil || updated.State != scenario.githubState || updated.Merged != (scenario.githubState == "merged") ||
					konfluxCalls != 0 || ciCalls != 0 || result.SHA != "" {
					t.Fatalf("expected only the PR status to update, got %+v, retry check %+v, error %v", updated, result, err)
				}
				return
			}
			if err != nil || konfluxCalls != 1 || ciCalls != 1 {
				t.Fatalf("expected both retry results, got %+v, %v", result, err)
			}
			if scenario.konfluxErr != nil {
				findings := result.Konflux.Diagnostics
				if len(findings) != 1 || findings[0].Category != "Rate limit reached" ||
					result.Konflux.Evidence.Fresh() || len(result.Konflux.Proposals) != 0 || len(result.CI.Jobs) != 1 {
					t.Fatalf("expected only the target-level diagnostic and the CI offer: %+v", result)
				}
			} else if scenario.ciSHA == pr.SHA {
				if len(result.Konflux.Proposals) != 1 || len(result.CI.Jobs) != 1 {
					t.Fatalf("expected both retry commands, got %+v", result)
				}
				if queue := snapshot.RetestQueue; len(queue) != 2 ||
					!slices.ContainsFunc(queue, func(item RetestItem) bool { return item.Kind == "actions" }) ||
					!slices.ContainsFunc(queue, func(item RetestItem) bool {
						expected := ""
						if scenario.githubErr != nil {
							expected = "Waiting for the posting eligibility check."
						}
						return item.Kind == "konflux" && item.Blocked == expected
					}) {
					t.Fatalf("expected both on-demand retries in the queue, got %+v", queue)
				}
			} else if len(result.Konflux.Proposals) != 0 || len(result.CI.Jobs) != 0 ||
				result.Konflux.Evidence.Error == "" || !result.CI.Incomplete {
				t.Fatalf("expected the changed head to suppress both sets of commands, got %+v", result)
			}
			if writer.calls != 0 {
				t.Fatal("checking retries reached the writer")
			}
		})
	}
}

func TestNewlyIncludedPRRefreshesBeforeTheNextInterval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		session, fixture := newFixture()
		config := configuration()
		source := config.ACS()
		repo := fixture.repos[source.Name]
		for _, number := range []int{41, 42} {
			repo.PRs = append(repo.PRs, release.PR{
				Target: release.Target{Repo: source.Repo, PR: number}, SHA: "head",
				State: "open", Base: source.Branch, Evidence: observed(),
			})
		}
		fixture.repos[source.Name] = repo
		var konflux, ci []release.Target
		session.planner = buildPollPlanner(func(_ context.Context, target release.Target) (release.Plan, error) {
			if target.Repo == source.Repo && target.PR > 0 {
				konflux = append(konflux, target)
			}
			return release.Plan{Target: target, SHA: "head", Evidence: observed()}, nil
		})
		session.options.CIPlanner = manualReaderFunc(func(_ context.Context, target release.Target) (release.ManualRetryReport, error) {
			if target.Repo == source.Repo && target.PR > 0 {
				ci = append(ci, target)
			}
			return release.ManualRetryReport{Target: target, SHA: "head"}, nil
		})
		apply(t, session, Action{Kind: "configure", Config: config})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go session.Run(ctx)
		synctest.Wait()

		old, added := repo.PRs[0].Target, repo.PRs[1].Target
		apply(t, session, Action{Kind: "choice", Target: old, SHA: "head", Choice: release.Included})
		synctest.Wait()
		konflux, ci = nil, nil
		apply(t, session, Action{Kind: "choice", Target: added, SHA: "head", Choice: release.Included})
		synctest.Wait()
		want := []release.Target{added, old}
		if !slices.Equal(konflux, want) || !slices.Equal(ci, want) {
			t.Fatalf("both immediate polls should read the added PR first: Konflux %v, CI %v", konflux, ci)
		}
	})
}
