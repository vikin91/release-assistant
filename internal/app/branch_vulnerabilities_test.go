package app

import (
	"context"
	"errors"
	"slices"
	"strings"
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
	conformaReads     atomic.Int64
}

func (f *earlyBranchFixture) ReadBranchVulnerabilityChecks(ctx context.Context, source release.Source, sha string) ([]release.ValidationCheck, error) {
	checks, err := f.branchVulnerabilityFixture.ReadBranchVulnerabilityChecks(ctx, source, sha)
	if err != nil {
		return nil, err
	}
	for i, job := range []string{"main-on-push", "retag-fact", "operator-on-push"} {
		checks = append(checks, release.ValidationCheck{
			ID: int64(10 + i), App: "red-hat-konflux",
			Check: release.Check{Name: "Red Hat Konflux / " + job, Status: "completed", Conclusion: "success"},
		})
	}
	return append(checks, release.ValidationCheck{
		ID: 20, App: "red-hat-konflux", ConformaDetails: "https://example.com/policy/main",
		Check: release.Check{Name: "Red Hat Konflux / acs-conforma-dev-5-0 / main-5-0", Status: "completed", Conclusion: "failure"},
	}), nil
}

func (f *earlyBranchFixture) ReadBranchImageDigest(_ context.Context, _ release.Source, _ string, _ release.ValidationCheck, repository string) (string, error) {
	f.buildReads.Add(1)
	if repository == "quay.io/rhacs-eng/release-operator" {
		return "", errors.New("unverified build")
	}
	return "sha256:" + strings.TrimPrefix(repository, "quay.io/rhacs-eng/release-"), nil
}

func (f *earlyBranchFixture) ReadKonfluxScan(ctx context.Context, reference string) ([]release.Vulnerability, error) {
	f.scans.Add(1)
	finding := release.Vulnerability{ID: "CVE-fixture", Severity: "Important", Package: "sqlite-libs", Installed: "1", Fixed: "2"}
	switch reference {
	case "quay.io/rhacs-eng/release-main@sha256:main":
		return []release.Vulnerability{finding}, nil
	case "quay.io/rhacs-eng/release-fact@sha256:fact":
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-f.releaseSlowReport:
		}
		return []release.Vulnerability{finding}, nil
	case "quay.io/rhacs-eng/release-main@sha256:snapshot-main":
		finding.Fixed = "3"
		return []release.Vulnerability{finding}, nil
	default:
		return nil, errors.New("unexpected image identity")
	}
}

func (f *earlyBranchFixture) ReadConformaReport(context.Context, int64, string, string, string) release.ConformaReport {
	f.conformaReads.Add(1)
	return release.ConformaReport{}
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
		if main.ImageDigest != "sha256:main" || main.Status != "Available" || len(main.Findings) != 1 ||
			main.Findings[0].Package != "sqlite-libs" || main.Findings[0].Installed != "1" || main.Findings[0].Fixed != "2" {
			t.Fatalf("verified main report should be visible before other reads finish: %+v", main)
		}
		for _, name := range []string{"release-fact", "release-operator"} {
			if image := row(name); image.Status != "Pending" || len(image.Findings) != 0 {
				t.Fatalf("unverified result must remain pending: %+v", image)
			}
		}
		close(releaseSlow)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if image := row("release-fact"); image.Status != "Available" || image.ImageDigest != "sha256:fact" {
			t.Fatalf("verified retag report should be visible without a Conforma check: %+v", image)
		}
		if err := refresh(); err != nil {
			t.Fatal(err)
		}
		if builds, scans := f.buildReads.Load(), f.scans.Load(); builds != 4 || scans != 2 {
			t.Fatalf("pending preview should reuse completed reports; got %d digest reads and %d scan reads", builds, scans)
		}

		f.snapshot = konflux.BranchSnapshot{Images: map[string]string{
			"quay.io/rhacs-eng/release-main": "sha256:snapshot-main",
			"quay.io/rhacs-eng/release-fact": "sha256:fact",
		}}
		if err := refresh(); err != nil {
			t.Fatal(err)
		}
		if image := row("release-main"); image.ImageDigest != "sha256:snapshot-main" || len(image.Findings) != 1 || image.Findings[0].Fixed != "3" {
			t.Fatalf("snapshot digest should displace conflicting early evidence: %+v", image)
		}
		if image := row("release-fact"); image.ImageDigest != "sha256:fact" || len(image.Findings) != 1 || f.scans.Load() != 3 {
			t.Fatalf("matching report should carry over to the snapshot: %+v, scan reads: %d", image, f.scans.Load())
		}
		if s := f.conformaReads.Load(); s != 0 {
			t.Fatalf("branch preview read %d Conforma logs", s)
		}
	})
}
