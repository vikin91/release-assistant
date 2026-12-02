package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"release-assistant/internal/dispatch"
	"release-assistant/internal/release"
)

type pinningSearchFixture struct {
	*fixture
	source  release.Source
	version string
	calls   int
	err     error
	empty   bool
}

func (f *pinningSearchFixture) Discover(ctx context.Context, req DiscoveryRequest) (release.Repository, error) {
	repo, err := f.fixture.Discover(ctx, req)
	if req.PinningSearch == nil {
		return repo, err
	}
	f.source, f.version = req.Source, req.Version
	f.calls++
	if f.empty {
		req.PinningSearch(nil, f.err)
		return repo, err
	}
	req.PinningSearch([]release.PinningPRMatch{{
		Number: 42, Title: "Update versions", Head: "pr-head", HeadRepo: "example/stackrox", HeadRef: "update-pins",
		Pins: release.Pins{Head: "pr-head", Contents: map[string]string{"fact": "0.3.76\r\n", "collector": "v3.25.8\n"}, Evidence: observed()},
	}}, f.err)
	return repo, err
}

func TestPinningPRSearchLogsStartAndOutcome(t *testing.T) {
	for name, tc := range map[string]struct {
		cause       error
		empty       bool
		want, level string
	}{
		"match":      {want: "Found 1 matching PR (#42)", level: "Info"},
		"no matches": {empty: true, want: "Found 0 matching PRs", level: "Info"},
		"incomplete": {cause: errors.New("first read failed\nsecond read failed"), want: "Found 1 matching PR (#42). first read failed", level: "Error"},
	} {
		t.Run(name, func(t *testing.T) {
			s, fixture, cfg := branchPinFixture(t, false)
			s.discovery = &pinningSearchFixture{fixture: fixture, empty: tc.empty, err: tc.cause}
			apply(t, s, Action{Kind: "find-pinning-pr"})
			searchRecords := slices.DeleteFunc(s.Snapshot().LogEntries, func(r Record) bool {
				return !strings.HasPrefix(r.Decision, "pinning-search-")
			})
			if len(searchRecords) != 2 {
				t.Fatalf("got %d search entries, want start and outcome", len(searchRecords))
			}
			start, end := searchRecords[0], searchRecords[1]
			if start.Origin != "user" || start.Level() != "Info" || !strings.Contains(start.Message(), "Searching for open pinning PRs") ||
				start.Release != cfg.Version || !strings.Contains(start.Message(), cfg.Branch) {
				t.Errorf("unexpected start entry %+v", start)
			}
			if end.Origin != "system" || end.Level() != tc.level || !strings.Contains(end.Message(), tc.want) ||
				end.Release != cfg.Version || !strings.Contains(end.Message(), cfg.Branch) || strings.Contains(end.Message(), "\n") {
				t.Errorf("unexpected outcome entry %+v", end)
			}
		})
	}
}

func TestPinningPRSearchPreviewsDifferenceFromPRHead(t *testing.T) {
	s, fixture, cfg := branchPinFixture(t, false)
	f := &pinningSearchFixture{fixture: fixture, err: errors.New("another PR could not be inspected")}
	s.discovery = f
	s.dispatcher = dispatch.New(f, f, f, dispatch.Options{})
	refreshAll(t, s)
	if x := s.Snapshot(); f.calls != 0 || !x.PinningPRSearch.Available || x.WritesEnabled {
		t.Fatal("search should be available on demand in read-only mode")
	}
	branch := fixture.repos["acs"]
	branch.Head, branch.Pins.Head = "updated-branch", "updated-branch"
	branch.Pins.Versions = map[string]string{"fact": "0.3.75", "collector": "v3.25.8"}
	branch.PRs = []release.PR{{
		Target: release.Target{Repo: cfg.ACS().Repo, PR: 42}, SHA: "pr-head", State: "open",
		Base: cfg.Branch, Evidence: observed(),
	}}
	fixture.repos["acs"] = branch
	apply(t, s, Action{Kind: "find-pinning-pr"})
	x := s.Snapshot()
	result := x.PinningPRSearch
	if f.calls != 1 || f.source != cfg.ACS() || f.version != cfg.Version || !result.Checked || result.Problem != f.err.Error() ||
		len(result.Updates) != 1 || len(x.Choices.PRs) != 0 {
		t.Fatalf("search altered ordinary PR choices or lost evidence: %+v", result)
	}
	if s.repos["acs"].Head != branch.Head || len(s.repos["acs"].PRs) != 1 ||
		x.Assessment.Pins.BranchStatus != release.No || x.PinningPreview.Request.Head != branch.Head {
		t.Fatal("search did not publish the ordinary ACS PR list and branch pins")
	}
	pr := result.Updates[0]
	want := []release.PinChange{{Path: "FACT_VERSION", Before: "0.3.76\r\n", After: "0.3.77\r\n"}}
	if pr.Number != 42 || pr.Problem != "" || !slices.Equal(pr.Request.Changes, want) || len(pr.Downgrades) != 0 {
		t.Fatalf("expected only a Fact change from the PR head, got %+v", pr)
	}
	apply(t, s, Action{Kind: "clear-tag", Component: "fact"})
	pr = s.Snapshot().PinningPRSearch.Updates[0]
	if len(pr.Request.Changes) != 0 || pr.Problem == "" || f.calls != 1 {
		t.Fatalf("search preview did not respect the cleared tag: %+v", pr)
	}
}

func TestPinningPRSearchDetectsDowngradesFromPRHead(t *testing.T) {
	preview := PinningPreview{Rows: []PinningRow{
		{Name: "Collector", Path: "COLLECTOR_VERSION", Current: "3.25.7", Tag: "3.25.8", Verified: true},
		{Name: "Fact", Path: "FACT_VERSION", Current: "0.3.76", Tag: "0.3.77", Verified: true},
	}}
	for name, tc := range map[string]struct {
		current   string
		downgrade bool
	}{
		"higher numeric patch":           {current: "v3.25.10\r\n", downgrade: true},
		"higher development version":     {current: "v3.26.0-rc.1\r\n", downgrade: true},
		"prerelease of the selected tag": {current: "v3.25.8-rc.1\r\n"},
		"matches the selected tag":       {current: "v3.25.8\r\n"},
		"lower version":                  {current: "v3.24.99\r\n"},
	} {
		t.Run(name, func(t *testing.T) {
			match := release.PinningPRMatch{
				Head: "pr-head",
				Pins: release.Pins{Head: "pr-head", Evidence: observed(),
					Contents: map[string]string{"fact": "0.3.76\n", "collector": tc.current}},
			}
			pr := pinningPRUpdate(preview, match)
			var want []release.PinChange
			if tc.downgrade {
				want = []release.PinChange{{Path: "COLLECTOR_VERSION", Before: tc.current, After: "v3.25.8\r\n"}}
			}
			if pr.Problem != "" || !slices.Equal(pr.Downgrades, want) {
				t.Fatalf("got downgrades %+v and problem %q, want %+v", pr.Downgrades, pr.Problem, want)
			}
		})
	}
}

func TestPinningPRSearchMatchesOnlyVerifiedPRHead(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*release.Repository, *PinningPreview)
		want   bool
	}{
		"all selected tags match": {want: true},
		"selection changed": {
			change: func(_ *release.Repository, preview *PinningPreview) { preview.Rows[0].Tag = "0.3.78" },
		},
		"selection unverified": {
			change: func(_ *release.Repository, preview *PinningPreview) { preview.Rows[0].Verified = false },
		},
		"newer open observation still matches": {
			change: func(acs *release.Repository, _ *PinningPreview) { acs.PRs[0].Evidence.At = time.Now().Add(time.Minute) },
			want:   true,
		},
		"newer PR revision": {
			change: func(acs *release.Repository, _ *PinningPreview) {
				acs.PRs[0].SHA = "new-head"
				acs.PRs[0].Evidence.At = time.Now().Add(time.Minute)
			},
		},
		"PR closed": {
			change: func(acs *release.Repository, _ *PinningPreview) {
				acs.PRs[0].State = "closed"
				acs.PRs[0].Evidence.At = time.Now().Add(time.Minute)
			},
		},
		"PR missing from newer open list": {
			change: func(acs *release.Repository, _ *PinningPreview) {
				acs.PRs = nil
				acs.PRListEvidence = release.Evidence{Known: true, At: time.Now().Add(time.Minute)}
			},
		},
		"failed open list does not invalidate a match": {
			change: func(acs *release.Repository, _ *PinningPreview) {
				acs.PRs = nil
				acs.PRListEvidence = release.Evidence{Error: "GitHub unavailable", At: time.Now().Add(time.Minute)}
			},
			want: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := configuration()
			source := cfg.ACS()
			pr := release.PR{Target: release.Target{Repo: source.Repo, PR: 42}, State: "open", Base: source.Branch, SHA: "pr-head", Evidence: observed()}
			match := release.PinningPRMatch{Number: 42, Head: pr.SHA, Pins: release.Pins{
				Head: pr.SHA, Evidence: observed(), Contents: map[string]string{"fact": "0.3.77\n", "collector": "v3.25.8\n"},
			}}
			acs := release.Repository{Source: source, PRs: []release.PR{pr}}
			preview := PinningPreview{Rows: []PinningRow{
				{Name: "Fact", Path: "FACT_VERSION", Tag: "0.3.77", Verified: true},
				{Name: "Collector", Path: "COLLECTOR_VERSION", Tag: "3.25.8", Verified: true},
			}}
			if tc.change != nil {
				tc.change(&acs, &preview)
			}
			search := pinningPRSearch(Snapshot{Config: cfg, Repositories: []release.Repository{acs}, PinningPreview: preview},
				pinningSearch{checked: true, matches: []release.PinningPRMatch{match}})
			if len(search.Updates) != 1 || search.Updates[0].MatchesSelection != tc.want {
				t.Fatalf("got %+v, want matching selection = %t", search.Updates, tc.want)
			}
		})
	}
}
