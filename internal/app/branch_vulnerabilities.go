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
	branchImageDigestReader interface {
		ReadBranchImageDigest(context.Context, release.Source, string, release.ValidationCheck, string) (string, error)
	}
	konfluxImageDigestVerifier interface {
		VerifyKonfluxImageDigest(context.Context, string) error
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
		review.Status = "Waiting for Konflux to publish the complete branch tip image snapshot."
	}
	major, minor, _, _ := release.Version(version)
	line := fmt.Sprintf("%d-%d", major, minor)
	expected := images.ExpectedRCImages(major, repo.Candidate.Target.Tag)
	repositories := make(map[string]string)
	builds := make(map[string]release.ValidationCheck)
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
		if snapshot.Pending && row.ConformaDetails != "" && row.ConformaStatus != "pending" {
			check, found := latestVulnerabilityCheck(checks, "Red Hat Konflux / "+image.BuildJob)
			if found && check.Status == "completed" && check.Conclusion == "success" {
				builds[row.Image] = check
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
		s.refreshPendingBranchConforma(ctx, repo.Source, review, prior.Images, repositories, builds, observe)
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
				report := reader.ReadConformaReport(ctx, row.ConformaAppID, row.ConformaDetails, repositories[row.Image], row.ImageDigest)
				if report.Digest == row.ImageDigest {
					row.ConformaReport, row.ConformaReported = report, true
				}
			})
		}
		work.Wait()
		observe(review)
	}
	return nil
}

func (s *Session) refreshPendingBranchConforma(
	ctx context.Context,
	source release.Source,
	review release.RCVulnerabilities,
	prior []release.ImageVulnerabilities,
	repositories map[string]string,
	builds map[string]release.ValidationCheck,
	observe func(release.RCVulnerabilities),
) {
	reader := s.options.Conforma
	buildReader, canRead := s.planner.(branchImageDigestReader)
	verifier, canVerify := s.images.(konfluxImageDigestVerifier)
	if reader == nil || !canRead || !canVerify || len(builds) == 0 {
		observe(review)
		return
	}

	type update struct {
		index int
		image release.ImageVulnerabilities
	}
	updates := make(chan update, len(builds))
	sha := review.SHA
	started := 0
	for i, row := range review.Images {
		check, ok := builds[row.Image]
		if !ok {
			continue
		}
		if j := slices.IndexFunc(prior, func(old release.ImageVulnerabilities) bool {
			return old.Image == row.Image && old.BuildCheckID == check.ID && old.ImageDigest != "" &&
				old.ConformaReport.Digest == old.ImageDigest && old.ConformaReport.RunURL == row.ConformaDetails
		}); j >= 0 {
			row.BuildCheckID, row.ImageDigest = check.ID, prior[j].ImageDigest
			row.ConformaReport, row.ConformaReported = prior[j].ConformaReport, true
			review.Images[i] = row
			continue
		}

		repository := repositories[row.Image]
		started++
		go func() {
			digest, err := buildReader.ReadBranchImageDigest(ctx, source, sha, check, repository)
			if err == nil && digest != "" && verifier.VerifyKonfluxImageDigest(ctx, repository+"@"+digest) == nil {
				report := reader.ReadConformaReport(ctx, row.ConformaAppID, row.ConformaDetails, repository, digest)
				if report.Digest == digest {
					row.BuildCheckID, row.ImageDigest = check.ID, digest
					row.ConformaReport, row.ConformaReported = report, true
				}
			}
			updates <- update{index: i, image: row}
		}()
	}

	observe(review)
	for range started {
		result := <-updates
		if result.image.ImageDigest == "" {
			continue
		}
		review.Images = slices.Clone(review.Images)
		review.Images[result.index] = result.image
		observe(review)
	}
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
