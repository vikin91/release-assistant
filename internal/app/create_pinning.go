package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"release-assistant/internal/apilog"
	"release-assistant/internal/release"
)

type (
	// PinningPreview holds the reviewed request and all currently known blockers.
	PinningPreview struct {
		Request  release.PinningRequest
		ID       string
		Rows     []PinningRow
		Reasons  []string
		Creating bool
		// Created confirms a PR was opened for this preview.
		Created     bool
		inputsReady bool
	}
	// PinningRow shows how one selected component would affect the release branch.
	PinningRow struct {
		Name, Path, Current, Tag string
		Verified                 bool
	}
)

func pinningPreview(x Snapshot, available, creating bool) PinningPreview {
	p := PinningPreview{Creating: creating, Request: release.PinningRequest{
		Repo: x.Config.ACS().Repo, Branch: x.Config.Branch, Version: x.Config.Version,
	}}
	if x.Config.Validate() != nil {
		return p
	}
	switch {
	case !x.Monitoring:
		p.Reasons = append(p.Reasons, "Activate this release to create a pinning PR.")
	case !x.WritesEnabled:
		p.Reasons = append(p.Reasons, "Start Release Assistant with --enable-writes to create a pinning PR.")
	}
	if !available {
		p.Reasons = append(p.Reasons, "The local GitHub CLI (gh) is unavailable.")
	}
	if creating {
		p.Reasons = append(p.Reasons, "Pinning PR creation is in progress.")
	}
	var acs release.Repository
	for _, repo := range x.Repositories {
		if repo.Source.Name == "acs" {
			acs = repo
			break
		}
	}
	p.Request.Head = acs.Head
	pinsReady := acs.HasCurrentPins()
	if !pinsReady {
		switch {
		case acs.Pins.Evidence.Error != "" || (acs.Head == "" && acs.Evidence.Error != ""):
			p.Reasons = append(p.Reasons, "Could not verify the current ACS branch pins.")
		case x.Monitoring:
			p.Reasons = append(p.Reasons, "Loading version files from the ACS release branch…")
		}
	}

	paths := release.PinPaths(x.Config.Version)
	var selections []string
	completeDiff := pinsReady
	for _, row := range []PinningRow{{Name: "Collector"}, {Name: "Fact"}, {Name: "Scanner"}} {
		name := strings.ToLower(row.Name)
		path, required := paths[name]
		if !required {
			continue
		}
		row.Path = path
		row.Current, row.Tag = acs.Pins.Versions[name], x.Choices.Tags[name]
		if row.Tag == "" {
			row.Tag = x.PendingTags[name]
		}
		selections = append(selections, row.Tag)
		version := strings.TrimPrefix(row.Tag, "v")
		row.Verified = slices.ContainsFunc(x.Assessment.Conditions, func(c release.Condition) bool {
			return c.Name == "tag "+name && c.Status == release.Yes
		})
		if !row.Verified {
			completeDiff = false
			p.Reasons = append(p.Reasons, fmt.Sprintf("Select a verified %s tag in Component releases.", row.Name))
		} else if pinsReady {
			before := acs.Pins.Contents[name]
			after, singleLine := release.ReplacementPin(before, version)
			if !singleLine || strings.TrimSpace(before) != row.Current {
				completeDiff = false
				p.Reasons = append(p.Reasons, fmt.Sprintf("The version in %s could not be verified.", path))
			} else if before != after {
				p.Request.Changes = append(p.Request.Changes, release.PinChange{Path: path, Before: before, After: after})
			}
		}
		p.Rows = append(p.Rows, row)
	}

	if !completeDiff {
		p.Request.Changes = nil
	} else if len(p.Request.Changes) == 0 {
		p.Reasons = append(p.Reasons, "The selected tags already match the release branch pins.")
	}
	p.inputsReady = completeDiff && len(p.Request.Changes) != 0
	p.ID = pinningPreviewID(p.Request, selections)
	return p
}

func pinningPreviewID(req release.PinningRequest, selections []string) string {
	// Bind the click to the release head and all selected tags, including unchanged pins.
	data, _ := json.Marshal([]any{req.Repo, req.Branch, req.Version, req.Head, selections, release.PinSignature(req.Changes)})
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func (s *Session) createPinningPR(ctx context.Context, a Action) error {
	s.mu.Lock()
	if a.Generation != s.generation || !s.targetsActiveProfile(a.ProfileID) {
		s.mu.Unlock()
		return fmt.Errorf("the active release changed; reload the page")
	}
	work := s.releaseWork
	cfg := s.config
	preview := s.snapshot(work, true).PinningPreview
	if preview.ID == "" || preview.ID != a.ID {
		s.mu.Unlock()
		return fmt.Errorf("the proposed pins changed; review the updated page")
	}
	if len(preview.Reasons) != 0 {
		s.mu.Unlock()
		return fmt.Errorf("pinning PR creation is blocked; see the reasons below")
	}
	work.creatingPinningPR = true
	ctx = s.dispatcher.WithScope(apilog.WithRelease(ctx, cfg.Version))
	s.mu.Unlock()

	receipt, err := s.dispatcher.CreatePinningPR(ctx, preview.Request, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.releaseWork != work || s.generation != a.Generation {
			return false
		}
		current := s.snapshot(work, true).PinningPreview
		return current.ID == preview.ID && current.inputsReady
	})

	s.mu.Lock()
	work.creatingPinningPR = false
	if receipt.Number > 0 && sameDashboardConfig(work.config, cfg) {
		work.createdPinningPR = receipt
		work.createdPinningPreviewID = preview.ID
		if s.releaseWork == work {
			_ = s.requestPRListRefresh("acs")
		}
	}
	s.drain()
	s.mu.Unlock()
	return err
}
