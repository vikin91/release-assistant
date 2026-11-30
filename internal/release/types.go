// Package release holds service-independent release observations and assessment.
package release

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// PRCommentLabel is the GitHub label that permits a PR to pass the label gate.
const PRCommentLabel = "allow-release-assistant"

// ImagePublic identifies the public Quay publication for a component.
const ImagePublic = "public"

type (
	// Truth distinguishes absent evidence from a positive or negative observation.
	Truth string
	// Choice records scope independently of write authority.
	Choice string
	// Evidence retains observation provenance and current access failures.
	Evidence struct {
		At         time.Time
		URL, Error string
		Known      bool
		// Historical marks a retained result whose timestamp still describes the original read.
		Historical bool `json:",omitempty"`
		// AttemptAt dates a failed refresh of a retained result.
		AttemptAt time.Time `json:",omitzero"`
	}
	// Target identifies a PR or a tag; SHA is deliberately separate.
	Target struct {
		Repo string
		PR   int
		Tag  string
	}
	// Source describes an explicitly configured repository branch and version stream.
	Source struct{ Name, Repo, Branch, Stream string }
	// Config selects one release context. Runtime timing and credentials live elsewhere.
	Config struct {
		Version, Branch string
		Components      []Source
		PinningPR       int
		// DetectPinningPR requests suggestions while retaining the inactive Settings value.
		DetectPinningPR bool
		ManualPinningPR int
	}
	// PR holds observations about a pull request and its checks.
	PR struct {
		// CommentLabel records whether GitHub reported the label required for labeled mode.
		CommentLabel                                   bool
		Target                                         Target
		SHA, Title, Author, URL, State, Base, MergeSHA string
		Merged, OptOut, Draft, ReviewRequested         bool
		Evidence                                       Evidence
		Checks                                         []Check
		ChecksEvidence                                 Evidence
		// CreatedAt and UpdatedAt are the PR timestamps reported by GitHub.
		CreatedAt, UpdatedAt time.Time
		// MergeState is GitHub's policy verdict for the open PR.
		MergeState string
		// RequiredChecksError describes incomplete discovery of the branch's required checks.
		RequiredChecksError string
		// CheckResultsEvidence describes check runs and commit statuses independently of branch protection.
		CheckResultsEvidence Evidence
	}
	// Check is display evidence, never application-level retry eligibility.
	Check struct {
		Name, Status, Conclusion, URL string
		Required                      Truth
		// CheckRunID identifies a PR check run. Commit statuses have no check-run ID.
		CheckRunID int64
	}
	// ValidationCheck is GitHub's commit-scoped evidence. Workflow metadata can
	// identify the reported trigger separately from an identity-verified Konflux run.
	ValidationCheck struct {
		Check
		ID                                      int64
		App                                     string
		Event, Ref                              string
		WorkflowName, WorkflowURL, WorkflowPath string
		// ConformaReported records whether GitHub published the policy result summary.
		ConformaReported bool
		// ConformaDetails identifies the policy PipelineRun and the GitHub App that reported it.
		ConformaDetails string
		// DetailsURL links to the check provider’s own run.
		DetailsURL string
		AppID      int64
	}
	// Validation separates GitHub check availability from Konflux retry evidence.
	Validation struct {
		SHA          string
		Checks       []ValidationCheck
		Evidence     Evidence
		ScanWorkflow RCScanWorkflow
	}
	// Tag records a release tag and its verified branch membership.
	Tag struct {
		Name, SHA string
		Belongs   Truth
		Evidence  Evidence
	}
	// Pins separates actual branch pins from a proposed PR's values.
	Pins struct {
		Versions, Paths map[string]string
		// Contents preserves formatting when replacing a version.
		Contents map[string]string `json:",omitempty"`
		// Failures records the safe read error for each component version file.
		Failures map[string]string
		Evidence Evidence
	}
	// PinFileMatch records a complete file comparison for one PR revision.
	PinFileMatch struct {
		Head, Base, Reason string
		// Diff is empty until verified and "-" when the PR cannot match a pinning diff.
		Diff string `json:",omitempty"`
	}
	// PinDiscovery records verified comparisons and whether all open PRs were inspected.
	PinDiscovery struct {
		Files    map[int]PinFileMatch
		Evidence Evidence
	}
	// Repository is a partial, revision-bound discovery result.
	Repository struct {
		Source Source
		// Candidate is populated only for the ACS release branch.
		Candidate Candidate
		Head      string
		PRs       []PR
		// PRListEvidence records whether GitHub returned the full list of open PRs for the branch.
		PRListEvidence Evidence
		Tags           []Tag
		// TagsPending prevents an incomplete inventory from proving that tags are absent.
		TagsPending bool

		PinDiscovery PinDiscovery
		Pins         Pins
		// PreviousPins records component versions at the preceding ACS patch tag.
		PreviousPins Pins
		// PinningPins uses the merge commit for a merged PR and its head otherwise.
		PinningPins Pins
		PinningPR   *PR
		// PinningEvidence records the PR metadata request, including failure when no PR is returned.
		PinningEvidence   Evidence
		PreviousPublished Truth
		Evidence          Evidence
	}
	// Image describes an expected reference and registry evidence. Empty references are unresolved.
	Image struct {
		Component, Family, Reference string
		Name                         string
		// BuildJob names the Konflux job that produces this release image.
		BuildJob string
		Present  Truth
		Evidence Evidence
		// CreatedAt is the creation time reported by the image or its platform config.
		CreatedAt       time.Time
		CreatedPlatform string
		// ManifestDigest is the last verified digest served for the reference.
		ManifestDigest string
		// DigestChangedAt is when Release Assistant first observed the current digest replacing another digest.
		DigestChangedAt time.Time
		// PublishingSince starts when publication is underway and this image is still missing.
		PublishingSince time.Time
	}
	// ImageStatus explains one expected image check without hiding partial results.
	ImageStatus struct {
		Image       Image
		SelectedTag string
		Status      Truth
		Reason      string
		Required    bool
	}
	// PinSummary compares selected versions with actual branch pins and a proposed PR.
	PinSummary struct {
		BranchStatus                Truth
		BranchSummary, BranchReason string
		// BranchProblems lists specific missing inputs or failed requests.
		BranchProblems             []string
		PRNumber                   int
		PRURL, PRSummary, PRReason string
		PRStatus                   Truth
		// PRVersionsStatus compares the PR's own pins with the selected versions.
		PRVersionsStatus Truth
		// PROpen identifies a verified open PR targeting the configured ACS branch.
		PROpen bool
		// PRProblems lists version mismatches, missing inputs, or failed PR requests.
		PRProblems []string
	}
	// Inventory binds image observations to the ACS release and confirmed component versions.
	Inventory struct {
		// ReleaseVersion is the normalized ACS version used to compute image names.
		ReleaseVersion string
		Versions       map[string]string
		Images         []Image
		// ReleaseImages records the ACS candidate build, independently of component prerequisites.
		ReleaseImages []Image
		Evidence      Evidence
	}
	// Run exposes stable library-owned run evidence without library types.
	Run struct {
		Job, ID, Status, Outcome, URL string
		Eligible                      bool
		// CheckID can identify a GitHub check even when its PipelineRun identity is unknown.
		CheckID int64
		// LastVerified is display-only evidence for the same check.
		LastVerified BuildObservation
		// Image records an observed build output, separately from retry eligibility.
		Image Image
	}
	// BuildObservation preserves the time and result of an earlier verified read.
	BuildObservation struct {
		Status, Outcome string
		At              time.Time
	}
	// StartFailure records a check's creation failure on the inspected commit.
	// It does not establish that the check belongs to the requested PR or tag.
	StartFailure struct {
		CheckID                        int64
		Job, Cluster, Category, Reason string
		// ExternalID and CheckStartedAt are diagnostic metadata from GitHub.
		ExternalID     string
		CheckStartedAt time.Time
		// Superseded identifies an attempt followed by a newer verified same-job check
		// for this plan target. It does not establish cluster recovery.
		Superseded bool
		// Evidence identifies the source GitHub check and when it was observed.
		Evidence Evidence
	}
	// Advisory is a separately acknowledged finding, never an implicit gate.
	Advisory struct{ ID, Name, Message, URL string }
	// KonfluxDiagnostic describes a planner finding for display.
	KonfluxDiagnostic struct {
		Job, Category, Detail string
		// CheckID is set when the finding relates to a GitHub check run.
		CheckID int64
		IsError bool
	}
	// Proposal binds one exact comment to one planner-approved attempt.
	Proposal struct {
		Target            Target
		SHA, Job, Payload string
		// RunID identifies a verified PipelineRun, PR check, or missing-build trigger.
		RunID string
		// CommentFooter adds attribution to the posted body while leaving Payload copyable as a command.
		CommentFooter string
		// Batchable reports whether CheckPR allows this command in a combined comment.
		Batchable bool
		At        time.Time
	}
	// Plan preserves useful partial retry decisions and uncertainty.
	Plan struct {
		Target               Target
		SHA, Action, Message string
		Runs                 []Run
		Proposals            []Proposal
		Warnings             []string
		Diagnostics          []KonfluxDiagnostic
		Advisories           []Advisory
		StartFailures        []StartFailure
		Evidence             Evidence
		Validation           Validation
		// KonfluxAPIUnavailable records an observation error accompanied by a failed or deferred Konflux endpoint read.
		KonfluxAPIUnavailable bool
	}
	// Choices contains only session release decisions.
	Choices struct {
		PRs          map[Target]Choice
		Tags         map[string]string
		Acknowledged map[string]bool
	}
	// Input is the complete immutable input to pure release assessment.
	Input struct {
		Config       Config
		Choices      Choices
		Repositories []Repository
		Inventory    Inventory
	}
	// Condition explains one readiness predicate and its evidence.
	Condition struct {
		Name     string
		Status   Truth
		Reason   string
		Evidence []Evidence
	}
	// BaselineRecord explains what current tag evidence says about the previous ACS pin.
	BaselineRecord struct {
		Component, PinFile, PinnedVersion string
		NewestTag, NewestSHA              string
		Relation, Reason                  string
		BranchAhead                       bool
		OpenPRs                           int
		Evidence                          []Evidence
	}
	// Assessment contains derived readiness and recommendations.
	Assessment struct {
		Ready      bool
		Conditions []Condition
		// ComponentBaseline compares configured component tags with the preceding patch's pins.
		ComponentBaseline []BaselineRecord
		// PatchMayBeUnnecessary reports a published previous patch, no open ACS PRs, and unchanged component branch tips.
		PatchMayBeUnnecessary bool
		// PinningRecommendation describes a verified pinning change that the user can make.
		PinningRecommendation string
		ProposedTags          map[string]string
		ReleaseGuides         map[string]string
		Images                []ImageStatus
		ImageProblem          string
		Pins                  PinSummary
	}
)

const (
	// PRCheckEvidencePrefix distinguishes PR check evidence from PipelineRun evidence in a proposal.
	PRCheckEvidencePrefix = "check:"
	// PRMissingBuildEvidence identifies a verified start command bound to the proposal's PR, head, and job.
	PRMissingBuildEvidence = "missing-pr-build"
	// Yes is positively established evidence.
	Yes Truth = "yes"
	// No is a positively established negative result.
	No Truth = "no"
	// Included records a selected PR.
	Included Choice = "included"
	// Excluded retains a PR in the inventory without detailed monitoring or retries.
	Excluded Choice = "excluded"
	// Ignored stops detailed reads and all writes.
	Ignored Choice = "ignored"
)

var (
	versionRE = regexp.MustCompile(`^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)
	repoRE    = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	refRE     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)
)

// Version parses final semantic versions only; prereleases are ineligible.
func Version(s string) (major, minor, patch int, ok bool) {
	m := versionRE.FindStringSubmatch(s)
	if m == nil {
		return
	}
	major, e1 := strconv.Atoi(m[1])
	minor, e2 := strconv.Atoi(m[2])
	patch, e3 := strconv.Atoi(m[3])
	return major, minor, patch, e1 == nil && e2 == nil && e3 == nil
}

// ValidRef excludes shell metacharacters and Git ref ambiguity at input boundaries.
func ValidRef(s string) bool {
	return refRE.MatchString(s) && !strings.Contains(s, "..") && !strings.Contains(s, "//") && !strings.HasSuffix(s, "/") && !strings.HasSuffix(s, ".lock")
}

// ValidRepo validates GitHub repository identities.
func ValidRepo(s string) bool { return repoRE.MatchString(s) && !strings.Contains(s, "..") }

// Validate applies identically to CLI and browser configuration.
func (c Config) Validate() error {
	major, minor, _, ok := Version(c.Version)
	if !ok || (major != 4 && major != 5) {
		return fmt.Errorf("ACS version must be a final 4.x or 5.x patch version")
	}
	if major == 4 && minor < 10 {
		return fmt.Errorf("ACS 4.9 and older are not supported")
	}
	if !ValidRef(c.Branch) || c.PinningPR < 0 {
		return fmt.Errorf("an explicit ACS branch and nonnegative pinning PR are required")
	}
	names := map[string]bool{}
	for _, s := range c.Components {
		if names[s.Name] || (s.Name != "fact" && s.Name != "collector" && s.Name != "scanner") {
			return fmt.Errorf("invalid or repeated component %q", s.Name)
		}
		names[s.Name] = true
		if !ValidRepo(s.Repo) || !ValidRef(s.Branch) {
			return fmt.Errorf("invalid repository or branch for %s", s.Name)
		}
		a, b, _, ok := Version(s.Stream + ".0")
		if !ok || fmt.Sprintf("%d.%d", a, b) != s.Stream {
			return fmt.Errorf("%s stream must be major.minor", s.Name)
		}
	}
	if !names["fact"] || !names["collector"] || (major == 4 && !names["scanner"]) || (major == 5 && names["scanner"]) {
		return fmt.Errorf("fact and collector are required; scanner is required only for ACS 4.x")
	}
	return nil
}

// ACS returns the configured StackRox release source.
func (c Config) ACS() Source { return Source{Name: "acs", Repo: "stackrox/stackrox", Branch: c.Branch} }

// PinningTarget identifies the explicitly supplied PR; zero means none was supplied.
func (c Config) PinningTarget() Target {
	if c.PinningPR <= 0 {
		return Target{}
	}
	return Target{Repo: c.ACS().Repo, PR: c.PinningPR}
}

// String gives a stable display and map key representation.
func (t Target) String() string {
	if t.PR > 0 {
		return fmt.Sprintf("%s#%d", t.Repo, t.PR)
	}
	return t.Repo + "@" + t.Tag
}

// Valid verifies that exactly one target kind is specified.
func (t Target) Valid() bool {
	return ValidRepo(t.Repo) && ((t.PR > 0 && t.Tag == "") || (t.PR == 0 && ValidRef(t.Tag)))
}

// Candidates counts open PR comparisons that identified at least one pin file.
func (d PinDiscovery) Candidates() int {
	count := 0
	for _, match := range d.Files {
		if match.Reason != "" {
			count++
		}
	}
	return count
}

// Fresh requires a successful current observation.
func (e Evidence) Fresh() bool { return e.Known && !e.Historical && e.Error == "" && !e.At.IsZero() }

// Selectable reports whether a PR belongs in the active release selection list.
func (p PR) Selectable(choice Choice) bool {
	return !p.Merged && choice != Ignored && (p.State == "open" || p.State == "closed" && choice == Included)
}

// Result classifies a check without granting retry permission.
func (c Check) Result() Truth {
	result := c.Conclusion
	if result == "" {
		result = c.Status
	}
	switch result {
	case "success", "neutral", "skipped":
		return Yes
	case "failure", "error", "cancelled", "timed_out", "action_required", "startup_failure", "stale":
		return No
	default:
		return ""
	}
}

// Running reports whether a check is queued or underway.
func (c Check) Running() bool {
	if c.Conclusion != "" {
		return false
	}
	switch c.Status {
	case "pending", "queued", "in_progress", "requested", "waiting":
		return true
	default:
		return false
	}
}

// StartsMissingPRBuild reports whether the planner verified a start for a missing build.
func (p Proposal) StartsMissingPRBuild() bool { return p.RunID == PRMissingBuildEvidence }

// CommentBody returns the exact text to authorize and post to GitHub.
func (p Proposal) CommentBody() string {
	if p.CommentFooter == "" {
		return p.Payload
	}
	return p.Payload + "\n\n" + p.CommentFooter
}

// BuildStatus reports failures or success for verified runs and identifies active builds separately.
func (p Plan) BuildStatus() (result Truth, running bool) {
	if !p.Evidence.Fresh() || len(p.Runs) == 0 {
		return "", false
	}
	result = Yes
	for _, run := range p.Runs {
		if run.ID == "" {
			result = ""
			continue
		}
		check := Check{Status: run.Status, Conclusion: run.Outcome}
		switch {
		case check.Result() == No:
			return No, false
		case check.Running():
			running = true
			result = ""
		case run.Status != "completed" || run.Outcome != "success":
			result = ""
		}
	}
	return result, running
}

// ChecksStatus requires current evidence and successful required checks.
func (p PR) ChecksStatus() Truth {
	if !p.Evidence.Fresh() || !p.ChecksEvidence.Fresh() {
		return ""
	}
	status := Yes
	for _, check := range p.Checks {
		if check.Required == No {
			continue
		}
		if check.Required == "" {
			status = ""
			continue
		}
		switch check.Result() {
		case No:
			return No
		case "":
			status = ""
		}
	}
	return status
}
