package app

import (
	"context"
	"errors"
	"slices"
	"testing"

	"release-assistant/internal/konflux"
	"release-assistant/internal/release"
)

type branchVulnerabilityFixture struct {
	*fixture
	snapshot konflux.BranchSnapshot
	scans    int
}

func (f *branchVulnerabilityFixture) ReadBranchVulnerabilityChecks(_ context.Context, _ release.Source, _ string) ([]release.ValidationCheck, error) {
	return []release.ValidationCheck{{
		Check: release.Check{Name: "Red Hat Konflux / create-custom-snapshot"}, App: "red-hat-konflux",
		DetailsURL: "https://example.com/snapshot",
	}}, nil
}

func (f *branchVulnerabilityFixture) ReadBranchSnapshot(_ context.Context, _ release.Source, _ string, _ release.ValidationCheck) (konflux.BranchSnapshot, error) {
	return f.snapshot, nil
}

func (f *branchVulnerabilityFixture) ReadKonfluxScan(_ context.Context, reference string) ([]release.Vulnerability, error) {
	f.scans++
	if reference != "quay.io/rhacs-eng/release-main@sha256:head-main" {
		return nil, errors.New("unexpected image identity")
	}
	return []release.Vulnerability{{ID: "CVE-branch", Severity: "Critical", Fixed: "2"}}, nil
}

func TestBranchReviewFollowsVerifiedHeadAndScanStatus(t *testing.T) {
	s, fixture, _ := rcFixture(t)
	repo := fixture.repos["acs"]
	repo.Head = "branch-head"
	s.repos["acs"] = repo
	f := &branchVulnerabilityFixture{fixture: fixture, snapshot: konflux.BranchSnapshot{Pending: true}}
	s.discovery, s.planner, s.images = f, f, f
	hasPoll := func() bool {
		return slices.ContainsFunc(s.pollJobs(repo.Source), func(job pollJob) bool {
			return job.kind == pollBranchVulnerabilities && job.identity == repo.Head
		})
	}
	refresh := func() release.RCVulnerabilities {
		t.Helper()
		if err := s.refreshBranchVulnerabilities(t.Context(), s.generation, s.workRevision, repo.Head); err != nil {
			t.Fatal(err)
		}
		return s.Snapshot().BranchVulnerabilities
	}
	if !hasPoll() {
		t.Fatal("verified tip ahead of the RC has no scan poll")
	}
	pending := refresh()
	if pending.SHA != repo.Head || len(pending.Images) == 0 || !slices.ContainsFunc(pending.Images, func(image release.ImageVulnerabilities) bool {
		return image.Image == "release-main" && image.Status == "Pending"
	}) || f.scans != 0 {
		t.Fatalf("snapshot build should leave images pending: %+v", pending)
	}
	f.snapshot = konflux.BranchSnapshot{Images: map[string]string{"quay.io/rhacs-eng/release-main": "sha256:head-main"}}
	finished := refresh()
	for _, name := range []string{"release-main", "release-central-db"} {
		index := slices.IndexFunc(finished.Images, func(image release.ImageVulnerabilities) bool { return image.Image == name })
		if index < 0 {
			t.Fatalf("missing row for %s", name)
		}
		row := finished.Images[index]
		if name == "release-main" && (row.Status != "Available" || len(row.Findings) != 1) ||
			name == "release-central-db" && row.Status != "Unavailable" {
			t.Fatalf("unexpected result for %s: %+v", name, row)
		}
	}
	refresh()
	if f.scans != 1 {
		t.Fatalf("immutable scan read %d times, want 1", f.scans)
	}
	repo.Head = "new-branch-head"
	s.repos["acs"] = repo
	if snapshot := s.Snapshot(); snapshot.VulnerabilityBranchSHA != repo.Head || snapshot.BranchVulnerabilities.SHA != "" {
		t.Fatalf("prior scans should be hidden after head changes: %+v", snapshot.BranchVulnerabilities)
	}
	repo.Head = repo.Candidate.SHA
	s.repos["acs"] = repo
	if hasPoll() || s.Snapshot().VulnerabilityBranchSHA != repo.Candidate.SHA {
		t.Fatal("branch tip at the RC should only mark the existing review")
	}
}
