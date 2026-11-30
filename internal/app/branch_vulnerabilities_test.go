package app

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"release-assistant/internal/konflux"
	"release-assistant/internal/release"
)

type branchVulnerabilityFixture struct {
	*fixture
	snapshot konflux.BranchSnapshot
	scans    atomic.Int64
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
	f.scans.Add(1)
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
	}) || f.scans.Load() != 0 {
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
	if got := f.scans.Load(); got != 1 {
		t.Fatalf("immutable scan read %d times, want 1", got)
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

type earlyBranchFixture struct {
	*branchVulnerabilityFixture
	releaseSlowReport <-chan struct{}
	buildReads        atomic.Int64
}

func (f *earlyBranchFixture) ReadBranchVulnerabilityChecks(ctx context.Context, source release.Source, sha string) ([]release.ValidationCheck, error) {
	checks, err := f.branchVulnerabilityFixture.ReadBranchVulnerabilityChecks(ctx, source, sha)
	if err != nil {
		return nil, err
	}
	for i, image := range []string{"main", "central-db", "operator"} {
		checks = append(checks,
			release.ValidationCheck{
				ID: int64(10 + i), App: "red-hat-konflux",
				Check: release.Check{Name: "Red Hat Konflux / " + image + "-on-push", Status: "completed", Conclusion: "success"},
			},
			release.ValidationCheck{
				ID: int64(20 + i), App: "red-hat-konflux", ConformaDetails: "https://example.com/policy/" + image,
				Check: release.Check{Name: "Red Hat Konflux / acs-conforma-dev-5-0 / " + image + "-5-0", Status: "completed", Conclusion: "failure"},
			})
	}
	return checks, nil
}

func (f *earlyBranchFixture) ReadBranchImageDigest(_ context.Context, _ release.Source, _ string, _ release.ValidationCheck, repository string) (string, error) {
	f.buildReads.Add(1)
	return "sha256:" + repository[len("quay.io/rhacs-eng/release-"):], nil
}

func (f *earlyBranchFixture) VerifyKonfluxImageDigest(_ context.Context, reference string) error {
	if reference == "quay.io/rhacs-eng/release-operator@sha256:operator" {
		return errors.New("image digest not found")
	}
	return nil
}

func (f *earlyBranchFixture) ReadConformaReport(ctx context.Context, _ int64, url, repository, digest string) release.ConformaReport {
	if repository == "quay.io/rhacs-eng/release-central-db" {
		select {
		case <-ctx.Done():
			return release.ConformaReport{}
		case <-f.releaseSlowReport:
		}
	}
	if digest == "sha256:snapshot-main" {
		return release.ConformaReport{Digest: "sha256:main", RunURL: url}
	}
	return release.ConformaReport{Digest: digest, RunURL: url, Findings: []release.ConformaFinding{{
		ID: "CVE-fixture", Rule: "cve.cve_blockers", Message: "CVE-fixture vulnerability of critical security level",
	}}}
}

func TestPendingSnapshotPublishesEachVerifiedReportAndReconcilesDigests(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, fixture, _ := rcFixture(t)
		repo := fixture.repos["acs"]
		repo.Head = "branch-head"
		s.repos["acs"] = repo
		releaseSlow := make(chan struct{})
		f := &earlyBranchFixture{
			branchVulnerabilityFixture: &branchVulnerabilityFixture{fixture: fixture, snapshot: konflux.BranchSnapshot{Pending: true}},
			releaseSlowReport:          releaseSlow,
		}
		s.discovery, s.planner, s.images, s.options.Conforma = f, f, f, f
		refresh := func() error {
			return s.refreshBranchVulnerabilities(t.Context(), s.generation, s.workRevision, repo.Head)
		}
		row := func(name string) release.ImageVulnerabilities {
			t.Helper()
			images := s.Snapshot().BranchVulnerabilities.Images
			i := slices.IndexFunc(images, func(image release.ImageVulnerabilities) bool { return image.Image == name })
			if i < 0 {
				t.Fatalf("no preview for %s", name)
			}
			return images[i]
		}

		done := make(chan error, 1)
		go func() { done <- refresh() }()
		synctest.Wait()
		main := row("release-main")
		if main.ImageDigest != "sha256:main" || main.Status != "Pending" || len(main.ReviewFindings()) != 1 || !main.ReviewFindings()[0].ConformaOnly {
			t.Fatalf("verified main report should be visible before other reads finish: %+v", main)
		}
		for _, name := range []string{"release-central-db", "release-operator"} {
			if image := row(name); image.Status != "Pending" || image.ConformaReport.Digest != "" {
				t.Fatalf("unverified result must remain pending: %+v", image)
			}
		}
		close(releaseSlow)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if image := row("release-central-db"); image.ConformaReport.Digest != "sha256:central-db" {
			t.Fatalf("verified central-db result should be visible: %+v", image)
		}
		if err := refresh(); err != nil {
			t.Fatal(err)
		}
		if got := f.buildReads.Load(); got != 4 || f.scans.Load() != 0 {
			t.Fatalf("pending preview should reuse verified digests and retry the missing digest; got %d digest reads and %d primary scans", got, f.scans.Load())
		}

		f.snapshot = konflux.BranchSnapshot{Images: map[string]string{
			"quay.io/rhacs-eng/release-main":       "sha256:snapshot-main",
			"quay.io/rhacs-eng/release-central-db": "sha256:central-db",
		}}
		if err := refresh(); err != nil {
			t.Fatal(err)
		}
		if image := row("release-main"); image.ImageDigest != "sha256:snapshot-main" || image.ConformaReport.Digest != "" {
			t.Fatalf("snapshot digest should displace conflicting early evidence: %+v", image)
		}
		if image := row("release-central-db"); image.ConformaReport.Digest != image.ImageDigest || image.ImageDigest != "sha256:central-db" {
			t.Fatalf("matching Conforma report should carry over to the snapshot: %+v", image)
		}
	})
}
