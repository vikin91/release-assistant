package dispatch

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"release-assistant/internal/release"
)

type (
	// PinningWriter performs the GitHub writes for one approved pinning PR.
	PinningWriter interface {
		OpenPinningPR(context.Context, release.PinningRequest) (int, error)
	}
	// PinningReader reads the required version files at the current StackRox release branch head.
	PinningReader interface {
		ReadBranchPins(ctx context.Context, branch, version string) (release.Pins, error)
	}
	// PinningReceipt identifies the PR confirmed by GitHub.
	PinningReceipt struct {
		Number int
		URL    string
	}
)

// PinningAvailable reports whether the runtime provides a writer and a live verifier.
func (d *Dispatcher) PinningAvailable() bool {
	_, canRead := d.reader.(PinningReader)
	return canRead && d.options.PinningWriter != nil
}

// CreatePinningPR admits one explicit request and rechecks it before any GitHub write.
func (d *Dispatcher) CreatePinningPR(ctx context.Context, req release.PinningRequest, stillCurrent func() bool) (PinningReceipt, error) {
	if !validPinningRequest(req) {
		return PinningReceipt{}, fmt.Errorf("invalid StackRox pinning request")
	}
	scope, scoped := ctx.Value(scopeKey{}).(uint64)
	d.mu.Lock()
	switch {
	case !scoped || !d.options.EnableWrites || !d.PinningAvailable() || d.stopped || scope != d.scope:
		d.mu.Unlock()
		return PinningReceipt{}, fmt.Errorf("pinning PR creation is unavailable")
	case d.pinningInFlight:
		d.mu.Unlock()
		return PinningReceipt{}, fmt.Errorf("pinning PR creation is already in progress")
	}
	d.pinningInFlight = true
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		d.pinningInFlight = false
		d.mu.Unlock()
	}()

	pins, err := d.reader.(PinningReader).ReadBranchPins(ctx, req.Branch, req.Version)
	if err != nil {
		return PinningReceipt{}, fmt.Errorf("could not recheck the StackRox release branch pins: %w", err)
	}
	if !pins.Evidence.Fresh() || pins.Head != req.Head {
		return PinningReceipt{}, fmt.Errorf("the StackRox release branch pins changed or could not be verified; review the updated pins")
	}
	for component, path := range release.PinPaths(req.Version) {
		if !release.ValidPinVersion(pins.Versions[component]) {
			return PinningReceipt{}, fmt.Errorf("could not verify %s at the StackRox release branch head", path)
		}
		for _, change := range req.Changes {
			if change.Path == path && pins.Contents[component] != change.Before {
				return PinningReceipt{}, fmt.Errorf("the reviewed contents of %s changed; review the updated pins", path)
			}
		}
	}
	if stillCurrent == nil || !stillCurrent() {
		return PinningReceipt{}, fmt.Errorf("the selected tags or pins changed; review the updated page")
	}
	d.mu.Lock()
	allowed := !d.stopped && d.scope == scope && ctx.Err() == nil
	version := d.version
	d.mu.Unlock()
	if !allowed {
		return PinningReceipt{}, fmt.Errorf("the active release changed or the request was canceled")
	}
	number, err := d.options.PinningWriter.OpenPinningPR(ctx, req)
	receipt := PinningReceipt{}
	decision := "pinning-pr"
	result := "Created pinning PR"
	if err == nil && number > 0 {
		receipt = PinningReceipt{
			Number: number, URL: "https://github.com/" + req.Repo + "/pull/" + strconv.Itoa(number),
		}
	} else {
		if err == nil {
			err = fmt.Errorf("GitHub did not confirm the pull request number")
		}
		decision = "pinning-pr-error"
		result = err.Error()
	}
	d.mu.Lock()
	d.logEvent(version, release.Target{Repo: req.Repo}, req.Head, decision, req.Branch, result, "user")
	d.mu.Unlock()
	return receipt, err
}

func validPinningRequest(req release.PinningRequest) bool {
	paths := release.PinPaths(req.Version)
	if req.Repo != "stackrox/stackrox" || !release.ValidRef(req.Branch) || req.Head == "" || len(req.Changes) == 0 || len(req.Changes) > len(paths) {
		return false
	}
	seen := make(map[string]bool, len(req.Changes))
	for _, change := range req.Changes {
		validPath := false
		for _, path := range paths {
			validPath = validPath || change.Path == path
		}
		before, after := strings.TrimSpace(change.Before), strings.TrimSpace(change.After)
		expected, singleLine := release.ReplacementPin(change.Before, strings.TrimPrefix(after, "v"))
		if !validPath || seen[change.Path] || before == after || !singleLine || expected != change.After {
			return false
		}
		if _, _, _, ok := release.Version(after); !ok {
			return false
		}
		seen[change.Path] = true
	}
	return true
}
