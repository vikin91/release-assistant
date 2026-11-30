package web

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"release-assistant/internal/release"
)

type (
	vulnerabilityReview struct {
		release.RCVulnerabilities
		Images               []imageReview
		HoldSummary          holdCVESummary
		Available, Scheduled int
		FoldIndex            int
		Pending, Hold, Open  bool
		Branch, AtTip        bool
		CommitURL            string
	}

	holdCVESummary struct {
		Count  int
		Groups []holdCVEGroup
	}

	holdCVEGroup struct {
		Label      string
		ImageCount int
		Count      int
		Packages   []holdCVEPackage
	}

	holdCVE struct {
		holdCVELink
		Images []string
		Fixes  []holdCVEFix
	}

	holdCVELink struct {
		ID, URL string
	}

	holdCVEFix struct {
		holdPackageVersion
		Score  string
		score  float64
		Images []string
	}

	holdPackageVersion struct {
		Package, Version string
	}

	holdCVEPackage struct {
		holdPackageVersion
		Number, Count int
		Scores        []holdCVEScore
	}

	holdCVEScore struct {
		Label, Images string
		score         float64
		CVEs          []holdCVELink
	}

	imageReview struct {
		release.ImageVulnerabilities
		Rows                                                            []imageFinding
		Critical, ImportantAbove, ImportantBelow, ImportantBelowFixable int
		Summary                                                         string
		MeetsHold                                                       bool
	}

	imageFinding struct {
		release.Vulnerability
		HoldReason string
	}

	findingGroup int

	findingCounts map[string]bool
)

const (
	criticalFindings findingGroup = iota
	fixableImportantAbove
	importantBelow
	importantAt
	importantUnscored
	importantAboveWithoutFix
	moderateFindings
	lowFindings
	unknownFindings
	findingGroupCount
)

// HasVulnerabilityReview reports whether a configured release has an RC to review.
func (p pageModel) HasVulnerabilityReview() bool {
	return p.Configured && len(p.Snapshot.RCVulnerabilities) > 0
}

func (p pageModel) vulnerabilityStatus() tabStatus {
	if !p.HasVulnerabilityReview() {
		return tabStatus{}
	}
	current := p.Snapshot.RCVulnerabilities[0]
	ids := make(map[string]struct{})
	for _, image := range current.Images {
		for _, finding := range image.ReviewFindings() {
			if finding.SuggestsHold() {
				ids[finding.ID] = struct{}{}
			}
		}
	}
	count := len(ids)
	if count == 0 {
		return tabStatus{}
	}
	reason := fmt.Sprintf("%d distinct CVEs meet the internal hold criteria for %s.", count, current.Target.Tag)
	if count == 1 {
		reason = "1 CVE meets the internal hold criteria for " + current.Target.Tag + "."
	}
	return tabStatus{State: tabNeedsAttention, Reason: reason, Count: count}
}

// VulnerabilityReviews prepares tagged and branch-tip evidence for the same disclosure.
func (p pageModel) VulnerabilityReviews() []vulnerabilityReview {
	var reviews []vulnerabilityReview
	for i, rc := range p.Snapshot.RCVulnerabilities {
		review := formatVulnerabilityReview(rc, false)
		review.FoldIndex = i
		review.Open = i == 0 || !p.Snapshot.RCVulnerabilities[0].Complete()
		review.AtTip = i == 0 && rc.SHA != "" && rc.SHA == p.Snapshot.VulnerabilityBranchSHA
		if i == 0 {
			review.HoldSummary = summarizeHoldCVEs(review.Images)
		}
		reviews = append(reviews, review)
	}
	if len(reviews) > 0 && p.Snapshot.VulnerabilityBranchSHA != "" && !reviews[0].AtTip {
		head := p.Snapshot.VulnerabilityBranchSHA
		tip := p.Snapshot.BranchVulnerabilities
		if tip.SHA != head {
			tip = release.RCVulnerabilities{SHA: head, Status: "Waiting for Konflux to check the branch tip."}
		}
		review := formatVulnerabilityReview(tip, true)
		review.FoldIndex = len(reviews)
		review.CommitURL = fmt.Sprintf("https://github.com/%s/commit/%s", reviews[0].Target.Repo, head)
		reviews = slices.Insert(reviews, 0, review)
	}
	return reviews
}

func formatVulnerabilityReview(evidence release.RCVulnerabilities, branch bool) vulnerabilityReview {
	review := vulnerabilityReview{RCVulnerabilities: evidence, Branch: branch}
	review.Pending = branch && len(evidence.Images) == 0 && evidence.Problem == ""
	for _, image := range evidence.Images {
		row := reviewImageFindings(image, branch)
		review.Hold = review.Hold || row.MeetsHold
		review.Pending = review.Pending || image.Status == "Pending"
		if image.Status != "Not scheduled" {
			review.Scheduled++
		}
		if image.Status == "Available" {
			review.Available++
		}
		review.Images = append(review.Images, row)
	}
	slices.SortStableFunc(review.Images, func(a, b imageReview) int {
		if a.MeetsHold == b.MeetsHold {
			return 0
		}
		if a.MeetsHold {
			return -1
		}
		return 1
	})
	return review
}

func summarizeHoldCVEs(images []imageReview) holdCVESummary {
	var entries []holdCVE
	index := make(map[string]int)
	for _, image := range images {
		for _, finding := range image.Rows {
			if !finding.SuggestsHold() {
				continue
			}
			i, exists := index[finding.ID]
			if !exists {
				i = len(entries)
				index[finding.ID] = i
				entries = append(entries, holdCVE{holdCVELink: holdCVELink{ID: finding.ID}})
			}
			entry := &entries[i]
			if !slices.Contains(entry.Images, image.Image) {
				entry.Images = append(entry.Images, image.Image)
			}
			if entry.URL == "" {
				entry.URL = safeURL(finding.URL)
			}
			version := holdPackageVersion{Package: finding.Package, Version: finding.Fixed}
			score := finding.CVSSLabel()
			fixIndex := slices.IndexFunc(entry.Fixes, func(fix holdCVEFix) bool {
				return fix.holdPackageVersion == version && fix.Score == score
			})
			if fixIndex < 0 {
				fixIndex = len(entry.Fixes)
				fix := holdCVEFix{holdPackageVersion: version, Score: score, score: -1}
				if finding.CVSS != nil {
					fix.score = *finding.CVSS
				}
				entry.Fixes = append(entry.Fixes, fix)
			}
			fixImages := &entry.Fixes[fixIndex].Images
			if !slices.Contains(*fixImages, image.Image) {
				*fixImages = append(*fixImages, image.Image)
			}
		}
	}

	summary := holdCVESummary{Count: len(entries)}
	groupIndexes := make(map[string]int)
	for _, entry := range entries {
		slices.Sort(entry.Images)
		imageSet := strings.Join(entry.Images, " + ")
		i, exists := groupIndexes[imageSet]
		if !exists {
			i = len(summary.Groups)
			groupIndexes[imageSet] = i
			label := imageSet
			if len(entry.Images) == 1 {
				label += " only"
			}
			summary.Groups = append(summary.Groups, holdCVEGroup{Label: label, ImageCount: len(entry.Images)})
		}
		group := &summary.Groups[i]
		group.Count++
		group.addFixes(entry)
	}
	for i := range summary.Groups {
		packages := summary.Groups[i].Packages
		for j := range packages {
			slices.SortFunc(packages[j].Scores, func(a, b holdCVEScore) int {
				return cmp.Or(cmp.Compare(b.score, a.score), cmp.Compare(a.Images, b.Images))
			})
			for _, score := range packages[j].Scores {
				slices.SortFunc(score.CVEs, func(a, b holdCVELink) int { return cmp.Compare(a.ID, b.ID) })
			}
		}
		slices.SortFunc(packages, func(a, b holdCVEPackage) int {
			return cmp.Or(cmp.Compare(b.Scores[0].score, a.Scores[0].score),
				cmp.Compare(a.Package, b.Package), cmp.Compare(a.Version, b.Version))
		})
		for j := range packages {
			packages[j].Number = j + 1
		}
	}
	slices.SortFunc(summary.Groups, func(a, b holdCVEGroup) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(b.ImageCount, a.ImageCount), cmp.Compare(a.Label, b.Label))
	})
	return summary
}

// addFixes preserves image-specific fixes within a shared CVE section.
func (group *holdCVEGroup) addFixes(entry holdCVE) {
	counted := make(map[holdPackageVersion]bool, len(entry.Fixes))
	for _, fix := range entry.Fixes {
		i := slices.IndexFunc(group.Packages, func(pkg holdCVEPackage) bool {
			return pkg.holdPackageVersion == fix.holdPackageVersion
		})
		if i < 0 {
			i = len(group.Packages)
			group.Packages = append(group.Packages, holdCVEPackage{holdPackageVersion: fix.holdPackageVersion})
		}
		pkg := &group.Packages[i]
		if !counted[fix.holdPackageVersion] {
			pkg.Count++
			counted[fix.holdPackageVersion] = true
		}
		var images string
		if len(fix.Images) < len(entry.Images) {
			slices.Sort(fix.Images)
			images = strings.Join(fix.Images, ", ")
		}
		j := slices.IndexFunc(pkg.Scores, func(row holdCVEScore) bool {
			return row.Label == fix.Score && row.Images == images
		})
		if j < 0 {
			j = len(pkg.Scores)
			pkg.Scores = append(pkg.Scores, holdCVEScore{Label: fix.Score, score: fix.score, Images: images})
		}
		pkg.Scores[j].CVEs = append(pkg.Scores[j].CVEs, entry.holdCVELink)
	}
}

func groupFinding(finding release.Vulnerability) findingGroup {
	switch strings.ToLower(finding.Severity) {
	case "critical":
		return criticalFindings
	case "important", "high":
		switch {
		case finding.CVSS == nil:
			return importantUnscored
		case *finding.CVSS < release.ImportantHoldCVSS:
			return importantBelow
		case *finding.CVSS == release.ImportantHoldCVSS:
			return importantAt
		case finding.HasFix():
			return fixableImportantAbove
		default:
			return importantAboveWithoutFix
		}
	case "moderate", "medium", "major":
		return moderateFindings
	case "low", "minor":
		return lowFindings
	default:
		return unknownFindings
	}
}

func reviewImageFindings(image release.ImageVulnerabilities, branch bool) imageReview {
	row := imageReview{ImageVulnerabilities: image}
	var counts [findingGroupCount]findingCounts
	var importantRows []imageFinding
	for _, finding := range image.ReviewFindings() {
		group := groupFinding(finding)
		if counts[group] == nil {
			counts[group] = make(findingCounts)
		}
		counts[group][finding.ID] = counts[group][finding.ID] || finding.HasFix()

		meetsHold := finding.SuggestsHold()
		row.MeetsHold = row.MeetsHold || meetsHold
		if group != criticalFindings && group != fixableImportantAbove && (!branch || group != importantUnscored) {
			continue
		}
		reason := "No · no known fix"
		switch {
		case meetsHold && group == criticalFindings:
			reason = "Yes · fixable Critical"
		case meetsHold:
			reason = "Yes · fixable Important above " + release.ImportantHoldCVSSLabel()
		case group == importantUnscored && finding.HasFix():
			reason = "Unknown · CVSS unavailable"
		case finding.HasFix():
			reason = "No · outside the internal hold criteria"
		}
		display := imageFinding{Vulnerability: finding, HoldReason: reason}
		if group == criticalFindings {
			row.Rows = append(row.Rows, display)
		} else {
			importantRows = append(importantRows, display)
		}
	}

	row.Rows = append(row.Rows, importantRows...)
	row.Critical = len(counts[criticalFindings])
	row.ImportantAbove = len(counts[fixableImportantAbove])
	row.ImportantBelow = len(counts[importantBelow])
	row.ImportantBelowFixable = counts[importantBelow].fixable()
	threshold := release.ImportantHoldCVSSLabel()
	var summary []string
	for _, entry := range []struct {
		Group     findingGroup
		Label     string
		ShowFixes bool
	}{
		{importantBelow, "Important below " + threshold, true},
		{importantAt, "Important at " + threshold, true},
		{importantUnscored, "Important without a CVSS score", true},
		{importantAboveWithoutFix, "Important above " + threshold + " without a known fix", false},
		{moderateFindings, "Moderate", true},
		{lowFindings, "Low", false},
		{unknownFindings, "of unknown severity", false},
	} {
		count := counts[entry.Group]
		if len(count) == 0 {
			continue
		}
		text := fmt.Sprintf("%d %s", len(count), entry.Label)
		if entry.ShowFixes {
			if fixable := count.fixable(); fixable > 0 {
				text += fmt.Sprintf(", %d fixable", fixable)
			} else {
				text += ", none fixable"
			}
		}
		summary = append(summary, text+".")
	}
	row.Summary = strings.Join(summary, " ")
	return row
}

func (counts findingCounts) fixable() int {
	total := 0
	for _, fixable := range counts {
		if fixable {
			total++
		}
	}
	return total
}
