package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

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

func (f *pinningSearchFixture) FindPinningPRs(_ context.Context, source release.Source, version string) ([]release.PinningPRMatch, error) {
	f.source, f.version = source, version
	f.calls++
	if f.empty {
		return nil, f.err
	}
	return []release.PinningPRMatch{{
		Number: 42, Title: "Update versions", Head: "pr-head", HeadRepo: "example/stackrox", HeadRef: "update-pins",
		Pins: release.Pins{Head: "pr-head", Contents: map[string]string{"fact": "0.3.76\r\n", "collector": "v3.25.8\n"}, Evidence: observed()},
	}}, f.err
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
	apply(t, s, Action{Kind: "find-pinning-pr"})
	x := s.Snapshot()
	result := x.PinningPRSearch
	if f.calls != 1 || f.source != cfg.ACS() || f.version != cfg.Version || !result.Checked || result.Problem != f.err.Error() ||
		len(result.Updates) != 1 || len(x.Choices.PRs) != 0 {
		t.Fatalf("search altered ordinary PR choices or lost evidence: %+v", result)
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
