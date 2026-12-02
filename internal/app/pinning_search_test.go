package app

import (
	"context"
	"errors"
	"slices"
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
}

func (f *pinningSearchFixture) FindPinningPRs(_ context.Context, source release.Source, version string) ([]release.PinningPRMatch, error) {
	f.source, f.version = source, version
	f.calls++
	return []release.PinningPRMatch{{
		Number: 42, Title: "Update versions", Head: "pr-head", HeadRepo: "example/stackrox", HeadRef: "update-pins",
		Pins: release.Pins{Head: "pr-head", Contents: map[string]string{"fact": "0.3.76\r\n", "collector": "v3.25.8\n"}, Evidence: observed()},
	}}, f.err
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
	if pr.Number != 42 || pr.Problem != "" || !slices.Equal(pr.Request.Changes, want) {
		t.Fatalf("expected only a Fact change from the PR head, got %+v", pr)
	}
	apply(t, s, Action{Kind: "clear-tag", Component: "fact"})
	pr = s.Snapshot().PinningPRSearch.Updates[0]
	if len(pr.Request.Changes) != 0 || pr.Problem == "" || f.calls != 1 {
		t.Fatalf("search preview did not respect the cleared tag: %+v", pr)
	}
}
