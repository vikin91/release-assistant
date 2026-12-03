package app

import (
	"slices"
	"time"

	"release-assistant/internal/release"
)

// retainDiscoveryFailure keeps last values while retaining independently successful PR reads.
func retainDiscoveryFailure(previous, latest release.Repository, cause error) release.Repository {
	retained := cloneRepository(previous)
	evidence := latest.Evidence
	if evidence.At.IsZero() {
		evidence.At = time.Now()
	}
	evidence.Known = false
	if evidence.Error == "" {
		evidence.Error = cause.Error()
	}
	retained.Evidence = evidence
	retained.PRListEvidence = latest.PRListEvidence
	if previous.Source.Name == "acs" || latest.Source.Name == "acs" {
		retained.Candidate = latest.Candidate
		retained.FinalTag = latest.FinalTag
		if retained.FinalTag.Evidence.At.IsZero() {
			retained.FinalTag.Evidence = evidence
		}
		if retained.Candidate.Evidence.At.IsZero() {
			retained.Candidate.Evidence = evidence
		}
	}
	retained.Pins.Evidence = evidence
	retained.Pins.Failures = nil
	if latest.Pins.Evidence.Error != "" {
		retained.Pins.Evidence = latest.Pins.Evidence
		retained.Pins.Evidence.Known = false
	}
	for i := range retained.PRs {
		retained.PRs[i].Evidence.Known = false
		retained.PRs[i].Evidence.Error = evidence.Error
		retained.PRs[i].ChecksEvidence.Known = false
		retained.PRs[i].CheckResultsEvidence.Known = false
	}
	for _, pr := range latest.PRs {
		index := slices.IndexFunc(retained.PRs, func(previous release.PR) bool { return previous.Target == pr.Target })
		if index < 0 {
			retained.PRs = append(retained.PRs, pr)
		} else {
			retained.PRs[index] = pr
		}
	}
	for i := range retained.Tags {
		retained.Tags[i].Evidence.Known = false
	}
	return retained
}
