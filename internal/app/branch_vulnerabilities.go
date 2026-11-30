package app

import (
	"context"
	"errors"
	"slices"
	"strings"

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
	konfluxScanReader interface {
		ReadKonfluxScan(context.Context, string) ([]release.Vulnerability, error)
	}
	branchScanSource struct {
		repository string
		build      release.ValidationCheck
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
	snapshot, workflow, snapshotErr := readBranchSnapshot(ctx, snapshots, repo.Source, sha, checks)
	review.WorkflowURL = workflow
	if snapshotErr != nil {
		review.Status = "Unable to verify a Konflux image snapshot for this branch tip. " + snapshotErr.Error() + "."
	} else if snapshot.Pending {
		review.Status = "Waiting for Konflux to publish the complete branch tip image snapshot."
	}

	buildReader, _ := s.planner.(branchImageDigestReader)
	major, _, _, _ := release.Version(version)
	scans := make(map[string]branchScanSource)
	for _, image := range images.ExpectedRCImages(major, repo.Candidate.Target.Tag) {
		repository, _, _ := strings.Cut(image.Reference, ":")
		if image.Family != "konflux" || !strings.HasPrefix(repository, "quay.io/rhacs-eng/release-") {
			continue
		}
		row := release.ImageVulnerabilities{
			Image: "release-" + image.Name, ImageDigest: snapshot.Images[repository], Status: "Unavailable",
		}
		var scan branchScanSource
		switch {
		case image.Name == "operator-bundle":
			row.Status = "Not scheduled"
		case row.ImageDigest != "":
			row.Status = "Pending"
			scan.repository = repository
		case snapshot.Pending || snapshotErr != nil:
			if snapshot.Pending {
				row.Status = "Pending"
			}
			check, found := latestVulnerabilityCheck(checks, "Red Hat Konflux / "+image.BuildJob)
			if buildReader != nil && found && check.Status == "completed" && check.Conclusion == "success" {
				row.Status = "Pending"
				scan = branchScanSource{repository: repository, build: check}
			}
		}

		if scan.repository != "" {
			if i := slices.IndexFunc(prior.Images, func(old release.ImageVulnerabilities) bool {
				return old.Image == row.Image && old.Status == "Available" && old.ImageDigest != "" &&
					(old.ImageDigest == row.ImageDigest || scan.build.ID != 0 && old.BuildCheckID == scan.build.ID)
			}); i >= 0 {
				row.Status, row.Findings = prior.Images[i].Status, prior.Images[i].Findings
				row.BuildCheckID, row.ImageDigest = scan.build.ID, prior.Images[i].ImageDigest
			} else {
				scans[row.Image] = scan
			}
		}
		review.Images = append(review.Images, row)
	}
	slices.SortFunc(review.Images, func(a, b release.ImageVulnerabilities) int { return strings.Compare(a.Image, b.Image) })
	observe(review)

	type update struct {
		index int
		image release.ImageVulnerabilities
	}
	updates := make(chan update, len(scans))
	for i, row := range review.Images {
		scan, ok := scans[row.Image]
		if !ok {
			continue
		}
		go func() {
			if row.ImageDigest == "" {
				digest, err := buildReader.ReadBranchImageDigest(ctx, repo.Source, sha, scan.build, scan.repository)
				if err != nil || digest == "" {
					updates <- update{index: i, image: row}
					return
				}
				row.BuildCheckID, row.ImageDigest = scan.build.ID, digest
			}
			findings, err := scanner.ReadKonfluxScan(ctx, scan.repository+"@"+row.ImageDigest)
			row.Status, row.Findings = "Available", findings
			if err != nil {
				row.Status = "Unavailable"
			}
			updates <- update{index: i, image: row}
		}()
	}

	for range len(scans) {
		result := <-updates
		if result.image.ImageDigest == "" {
			continue
		}
		review.Images = slices.Clone(review.Images)
		review.Images[result.index] = result.image
		observe(review)
	}
	return snapshotErr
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
