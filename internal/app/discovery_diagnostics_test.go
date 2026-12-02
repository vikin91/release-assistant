package app

import (
	"errors"
	"testing"

	"release-assistant/internal/release"
)

func TestDiscoveryBranchFailurePreservesVerifiedPRMerge(t *testing.T) {
	target := release.Target{Repo: "stackrox/collector", PR: 4339}
	previous := release.Repository{PRs: []release.PR{{Target: target, State: "open", Evidence: observed()}}}
	merged := release.PR{Target: target, State: "merged", Merged: true, MergeSHA: "merge", Evidence: observed()}
	latest := release.Repository{PRs: []release.PR{merged}, PRListEvidence: observed()}
	retained := retainDiscoveryFailure(previous, latest, errors.New("branch lookup failed"))
	if !retained.PRListEvidence.Fresh() || len(retained.PRs) != 1 {
		t.Fatalf("expected the latest PR observations, got %+v", retained)
	}
	pr := retained.PRs[0]
	if !pr.Evidence.Fresh() || !pr.Merged || pr.MergeSHA != merged.MergeSHA {
		t.Fatalf("verified merge was discarded: %+v", pr)
	}
}

func TestPinFailureMapsAreSnapshotCopies(t *testing.T) {
	s, f := newFixture()
	config := configuration()
	apply(t, s, Action{Kind: "configure", Config: config})
	repo := f.repos["acs"]
	repo.Pins.Failures = map[string]string{"fact": "branch cause"}
	f.repos["acs"] = repo
	if err := s.Refresh(t.Context(), s.Snapshot().Generation, config.ACS(), true); err != nil {
		t.Fatal(err)
	}
	for _, r := range s.Snapshot().Repositories {
		if r.Source.Name == "acs" {
			r.Pins.Failures["fact"] = "changed"
		}
	}
	for _, r := range s.Snapshot().Repositories {
		if r.Source.Name == "acs" && (r.Pins.Failures["fact"] != "branch cause") {
			t.Fatal("snapshot mutates pin failures")
		}
	}
}
