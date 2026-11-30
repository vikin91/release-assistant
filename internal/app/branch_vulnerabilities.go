package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"release-assistant/internal/images"
	"release-assistant/internal/konflux"
	"release-assistant/internal/release"
)

type (
	branchVulnerabilityChecks interface {
		ReadBranchVulnerabilityChecks(context.Context, release.Source, string) ([]release.ValidationCheck, error)
	}
	branchSnapshotReader interface {
		ReadBranchSnapshot(context.Context, release.Source, string, release.ValidationCheck) (konflux.BranchSnapshot, error)
	}
	konfluxScanReader interface {
		ReadKonfluxScan(context.Context, string) ([]release.Vulnerability, error)
	}
)

func vulnerabilityBranchSHA(repo release.Repository) string {
	if repo.Evidence.Fresh() && rcImageWaitReason(repo.Candidate) == "" {
		return repo.Head
	}
	return ""
}

func (s *Session) canReadBranchVulnerabilities() bool {
	_, checks := s.discovery.(branchVulnerabilityChecks)
	_, snapshots := s.planner.(branchSnapshotReader)
	_, scans := s.images.(konfluxScanReader)
	return checks && snapshots && scans
}

func (s *Session) refreshBranchVulnerabilities(ctx context.Context, generation, revision uint64, sha string) error {
	checker, checksEnabled := s.discovery.(branchVulnerabilityChecks)
	snapshots, snapshotsEnabled := s.planner.(branchSnapshotReader)
	scanner, scansEnabled := s.images.(konfluxScanReader)
	if !checksEnabled || !snapshotsEnabled || !scansEnabled {
		return nil
	}
	s.mu.Lock()
	repo := s.repos["acs"]
	version := s.config.Version
	prior := s.branchVulnerabilities
	current := generation == s.generation && revision == s.workRevision &&
		sha != "" && sha == vulnerabilityBranchSHA(repo) && sha != repo.Candidate.SHA
	s.mu.Unlock()
	if !current {
		return nil
	}
	if prior.SHA != sha {
		prior = release.RCVulnerabilities{}
	}
	observe := func(review release.RCVulnerabilities) {
		s.mu.Lock()
		defer s.mu.Unlock()
		latest := s.repos["acs"]
		if generation == s.generation && revision == s.workRevision && !canceled(ctx) &&
			sha == vulnerabilityBranchSHA(latest) && sha != latest.Candidate.SHA {
			s.branchVulnerabilities = review
		}
	}
	review := release.RCVulnerabilities{SHA: sha}
	checks, err := checker.ReadBranchVulnerabilityChecks(ctx, repo.Source, sha)
	if err != nil {
		review.Problem = "Unable to read the branch tip checks from GitHub."
		observe(review)
		return err
	}
	snapshot, workflow, err := readBranchSnapshot(ctx, snapshots, repo.Source, sha, checks)
	review.WorkflowURL = workflow
	if err != nil {
		review.Problem = "Unable to verify a Konflux image snapshot for this branch tip. " + err.Error() + "."
		observe(review)
		return err
	}
	if snapshot.Pending {
		review.Status = "Waiting for Konflux to publish the branch tip images and scan reports."
	}
	major, minor, _, _ := release.Version(version)
	line := fmt.Sprintf("%d-%d", major, minor)
	expected := images.ExpectedRCImages(major, repo.Candidate.Target.Tag)
	repositories := make(map[string]string)
	for _, image := range expected {
		repository, _, _ := strings.Cut(image.Reference, ":")
		if image.Family != "konflux" || !strings.HasPrefix(repository, "quay.io/rhacs-eng/release-") {
			continue
		}
		digest := snapshot.Images[repository]
		row := release.ImageVulnerabilities{
			Image: "release-" + image.Name, ImageDigest: digest, Status: "Unavailable",
		}
		if snapshot.Pending || digest != "" {
			row.Status = "Pending"
		}
		name := "Red Hat Konflux / acs-conforma-dev-" + line + " / " + image.Name + "-" + line
		if check, found := latestVulnerabilityCheck(checks, name); found {
			row.ConformaDetails, row.ConformaAppID = check.ConformaDetails, check.AppID
			row.ConformaURL, row.ConformaStatus = check.URL, check.Conclusion
			row.ConformaReported = check.ConformaReported
			if check.Status != "completed" {
				row.ConformaStatus = "pending"
			}
		}
		if image.Name == "operator-bundle" {
			row.Status = "Not scheduled"
		}
		repositories[row.Image] = repository
		review.Images = append(review.Images, row)
	}
	slices.SortFunc(review.Images, func(a, b release.ImageVulnerabilities) int { return strings.Compare(a.Image, b.Image) })
	if snapshot.Pending {
		observe(review)
		return nil
	}

	rows := slices.Clone(review.Images)
	var work sync.WaitGroup
	for i := range rows {
		row := &rows[i]
		oldIndex := slices.IndexFunc(prior.Images, func(old release.ImageVulnerabilities) bool {
			return old.Image == row.Image && old.ImageDigest == row.ImageDigest
		})
		var old release.ImageVulnerabilities
		if oldIndex >= 0 {
			old = prior.Images[oldIndex]
		}
		if row.ImageDigest == "" {
			continue
		}
		if row.Status == "Pending" && old.Status == "Available" {
			row.Status, row.Findings = old.Status, old.Findings
		}
		if old.ConformaReport.Digest == row.ImageDigest && old.ConformaReport.RunURL == row.ConformaDetails {
			row.ConformaReport = old.ConformaReport
		}
	}
	review.Images = rows
	observe(review)

	review.Images = slices.Clone(rows)
	for i := range review.Images {
		row := &review.Images[i]
		if row.ImageDigest == "" {
			continue
		}
		repository := repositories[row.Image]
		if row.Status == "Pending" {
			work.Go(func() {
				var err error
				row.Findings, err = scanner.ReadKonfluxScan(ctx, repository+"@"+row.ImageDigest)
				row.Status = "Available"
				if err != nil {
					row.Status = "Unavailable"
				}
			})
		}
	}
	work.Wait()
	observe(review)

	if reader := s.options.Conforma; reader != nil {
		review.Images = slices.Clone(review.Images)
		for i := range review.Images {
			row := &review.Images[i]
			if row.ImageDigest == "" || row.ConformaStatus == "pending" || row.ConformaDetails == "" || row.ConformaReport.Digest != "" {
				continue
			}
			work.Go(func() {
				row.ConformaReport = reader.ReadConformaReport(ctx, row.ConformaAppID, row.ConformaDetails, repositories[row.Image], row.ImageDigest)
				row.ConformaReported = row.ConformaReported || row.ConformaReport.Digest == row.ImageDigest
			})
		}
		work.Wait()
		observe(review)
	}
	return nil
}

func readBranchSnapshot(ctx context.Context, reader branchSnapshotReader, source release.Source, sha string, checks []release.ValidationCheck) (konflux.BranchSnapshot, string, error) {
	var runErr error
	for _, check := range checks {
		if check.App != "red-hat-konflux" || check.Name != "Red Hat Konflux / create-custom-snapshot" {
			continue
		}
		snapshot, err := reader.ReadBranchSnapshot(ctx, source, sha, check)
		if err == nil {
			return snapshot, check.DetailsURL, nil
		}
		if runErr == nil {
			runErr = err
		}
	}
	if runErr == nil {
		runErr = errors.New("no Konflux snapshot check found")
	}
	return konflux.BranchSnapshot{}, "", runErr
}

func latestVulnerabilityCheck(checks []release.ValidationCheck, name string) (release.ValidationCheck, bool) {
	var latest release.ValidationCheck
	for _, check := range checks {
		if check.App == "red-hat-konflux" && check.Name == name && check.ID > latest.ID {
			latest = check
		}
	}
	return latest, latest.ID > 0
}
