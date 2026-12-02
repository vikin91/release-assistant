package dispatch

import (
	"context"
	"maps"
	"time"

	"release-assistant/internal/release"
)

type rcPinRequirement struct {
	branch, version string
	selected        map[string]string
	problem         string
	observedAt      time.Time
}

// RequireRCPins ties RC retry authorization to the branch and selected versions.
func (d *Dispatcher) RequireRCPins(target release.Target, branch, version string, selected map[string]string, pins release.Pins) {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.state(target)
	problem := rcPinProblem(pins.CompareVersions(version, selected))
	previous := s.rcPins
	if previous != nil && previous.branch == branch && previous.version == version &&
		previous.problem == problem && maps.Equal(previous.selected, selected) {
		if pins.Evidence.At.After(previous.observedAt) {
			s.rcPinFailure = ""
			previous.observedAt = pins.Evidence.At
		}
		return
	}
	s.rcPins = &rcPinRequirement{branch, version, maps.Clone(selected), problem, pins.Evidence.At}
	s.rcPinFailure = ""
	s.epoch++
	clear(s.approved)
}

func rcPinProblem(status release.Truth) string {
	switch status {
	case release.Yes:
		return ""
	case release.No:
		return "ACS release branch pins differ from the selected component versions."
	default:
		return "Waiting for verified ACS release branch pins and selected component versions."
	}
}

func (d *Dispatcher) verifyRCPins(ctx context.Context, requirement *rcPinRequirement) string {
	if requirement == nil {
		return ""
	}
	reader, ok := d.reader.(PinningReader)
	if !ok {
		return rcPinProblem("")
	}
	pins, err := reader.ReadBranchPins(ctx, requirement.branch, requirement.version)
	if err != nil {
		return rcPinProblem("")
	}
	return rcPinProblem(pins.CompareVersions(requirement.version, requirement.selected))
}
