package release

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

type (
	// PinChange preserves exact file contents for the proposed PR diff.
	PinChange struct {
		Path, Before, After string
	}
	// PinningPRMatch holds a version-file PR found in an explicit search.
	PinningPRMatch struct {
		Number                         int
		Title, Head, HeadRepo, HeadRef string
		Pins                           Pins
	}
	// PinningRequest binds a creation to the release branch revision shown to the user.
	PinningRequest struct {
		Repo, Branch, Head, Version string
		Changes                     []PinChange
	}
)

// HeadBranch keeps the automated and manual branch names identical for a reviewed diff.
func (r PinningRequest) HeadBranch() string {
	digest := sha256.Sum256([]byte(r.Branch + "\x00" + r.Head + "\x00" + PinSignature(r.Changes)))
	return fmt.Sprintf("release-assistant/pin-%s-%x", strings.TrimPrefix(r.Version, "v"), digest[:4])
}

// Title identifies the release receiving the pin update.
func (r PinningRequest) Title() string {
	return "chore(release): update component pins for " + r.Version
}

// PinPaths defines the version files present in each ACS release series.
func PinPaths(version string) map[string]string {
	paths := map[string]string{"fact": "FACT_VERSION", "collector": "COLLECTOR_VERSION"}
	if major, _, _, ok := Version(version); ok && major == 4 {
		paths["scanner"] = "SCANNER_VERSION"
	}
	return paths
}

// PinSignature ignores file ordering while retaining exact paths and contents.
func PinSignature(changes []PinChange) string {
	ordered := slices.Clone(changes)
	slices.SortFunc(ordered, func(a, b PinChange) int { return strings.Compare(a.Path, b.Path) })
	data, _ := json.Marshal(ordered)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

var pinVersionRE = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+(?:[-+][A-Za-z0-9][A-Za-z0-9.+-]*)?$`)

// ValidPinVersion reports whether a version file contains a release or development version.
func ValidPinVersion(version string) bool {
	return pinVersionRE.MatchString(version)
}

// ReplacementPin preserves the existing newline convention of a single version line.
func ReplacementPin(before, version string) (string, bool) {
	line := strings.TrimSuffix(strings.TrimSuffix(before, "\n"), "\r")
	current := strings.TrimSpace(line)
	if !ValidPinVersion(current) || strings.ContainsAny(line, "\r\n") {
		return "", false
	}
	if strings.HasPrefix(current, "v") {
		version = "v" + version
	}
	return strings.Replace(before, current, version, 1), true
}

// HasCurrentPins reports whether the version files were verified at the observed branch head.
func (r Repository) HasCurrentPins() bool {
	return r.Head != "" && r.Pins.Head == r.Head && r.Pins.Evidence.Fresh()
}

// CompareVersions compares the required pins with selected final component versions.
func (p Pins) CompareVersions(version string, selected map[string]string) Truth {
	if p.Head == "" || !p.Evidence.Fresh() {
		return ""
	}
	status := Yes
	for name := range PinPaths(version) {
		actual, want := p.Versions[name], selected[name]
		if !ValidPinVersion(actual) {
			return ""
		}
		if _, _, _, ok := Version(want); !ok {
			return ""
		}
		if strings.TrimPrefix(actual, "v") != strings.TrimPrefix(want, "v") {
			status = No
		}
	}
	return status
}
