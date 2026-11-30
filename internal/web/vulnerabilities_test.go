package web

import (
	"html"
	"net/http/httptest"
	"strings"
	"testing"

	"release-assistant/internal/release"
)

func TestSavedRCVulnerabilitySummaryGroupsCVEsByImagePackageAndScore(t *testing.T) {
	snapshot := workflowStatusSnapshot()
	rc := snapshot.Candidate()
	const id = "CVE-2026-119373"
	const link = "https://access.redhat.com/security/cve/" + id
	finding := release.Vulnerability{
		ID: id, Severity: "Important", CVSS: new(7.8), Package: "sqlite-libs", Fixed: "2", URL: link,
	}
	variant := finding
	variant.Fixed = "3"
	shared := release.Vulnerability{ID: "CVE-2026-123456", Severity: "Critical", Package: "shared", Fixed: "4"}
	solo := release.Vulnerability{ID: "CVE-2026-654321", Severity: "Important", CVSS: new(8.1), Package: "collector", Fixed: "5"}
	sameScore := solo
	sameScore.ID = "CVE-2026-654322"
	lowerScore := solo
	lowerScore.ID, lowerScore.CVSS = "CVE-2026-654323", new(7.5)
	snapshot.RCVulnerabilities = []release.RCVulnerabilities{
		{Target: rc.Target, SHA: rc.SHA, Historical: true, Images: []release.ImageVulnerabilities{
			{Image: "release-fact", Findings: []release.Vulnerability{finding, shared}},
			{Image: "release-collector", Findings: []release.Vulnerability{
				variant, shared, shared, lowerScore, sameScore, solo, {ID: "CVE-2026-999999", Severity: "Critical"},
			}},
		}},
	}

	body := newBrowser(t, &fakeApplication{snapshot: snapshot}).getBody(t)
	summary := between(t, body, `<details class="panel" id="rc-vulnerability-summary" open>`, "</details>")
	fallbackLink := func(id string) string {
		return `<a href="https://www.cve.org/CVERecord?id=` + id + `">` + id + `</a>`
	}
	scanLink := `<a href="` + link + `">` + id + `</a>`
	want := rc.Target.Tag + " — 5 distinct CVEs meet the internal hold criteria\n\n" +
		"<strong>release-collector only (3 CVEs)</strong>\n\n" +
		"<strong>1. collector → 5</strong> (3 CVEs)\n" +
		"   CVSS 8.1 · " + fallbackLink(solo.ID) + ", " + fallbackLink(sameScore.ID) + "\n" +
		"   CVSS 7.5 · " + fallbackLink(lowerScore.ID) + "\n\n" +
		"<strong>release-collector + release-fact (2 CVEs)</strong>\n\n" +
		"<strong>1. sqlite-libs → 2</strong> (1 CVE)\n" +
		"   CVSS 7.8 (release-fact) · " + scanLink + "\n\n" +
		"<strong>2. sqlite-libs → 3</strong> (1 CVE)\n" +
		"   CVSS 7.8 (release-collector) · " + scanLink + "\n\n" +
		"<strong>3. shared → 4</strong> (1 CVE)\n" +
		"   CVSS — · " + fallbackLink(shared.ID)
	if got := html.UnescapeString(between(t, summary, "<pre><code>", "</code></pre>")); got != want {
		t.Errorf("CVE summary:\n%s\nwant:\n%s", got, want)
	}
	if !strings.Contains(summary, `class="copyable-text rerun-command"`) ||
		!strings.Contains(summary, `data-copy-text data-copy-links>Copy CVE summary</button>`) {
		t.Error("CVE summary has no copy control")
	}
	if !strings.Contains(summary, `<summary id="rc-vulnerability-summary-title" class="section-summary">Saved CVE summary</summary>`) {
		t.Error("saved reports should use the saved summary title")
	}
}

func TestRCVulnerabilityReviewShowsPartialEvidenceAndPreviousCandidate(t *testing.T) {
	const workflow = "https://github.com/stackrox/stackrox/actions/runs/42"
	for name, test := range map[string]struct {
		status                 string
		conforma, previousOpen bool
		label                  string
	}{
		"scan running":                     {"Pending", true, true, "Scan pending"},
		"finished without scan report":     {"Unavailable", true, true, "Scan report unavailable"},
		"finished without Conforma report": {"Available", false, true, "No Conforma report found"},
		"all reports available":            {"Available", true, false, "Reports available"},
	} {
		t.Run(name, func(t *testing.T) {
			snapshot := workflowStatusSnapshot()
			rc := snapshot.Candidate()
			previous := release.Target{Repo: rc.Target.Repo, Tag: "5.0.0-rc.0"}
			snapshot.RCVulnerabilities = []release.RCVulnerabilities{
				{Target: rc.Target, SHA: rc.SHA, WorkflowURL: workflow, Images: []release.ImageVulnerabilities{
					{Image: "release-main", Status: test.status},
					{Image: "release-scanner-v4", Status: "Available", ConformaReported: test.conforma, Findings: []release.Vulnerability{
						{ID: "CVE-test-hold", Severity: "Important", CVSS: new(7.8), Fixed: "2"},
						{ID: "CVE-test-other", Severity: "Important", CVSS: new(8.5)},
					}},
				}},
				{Target: previous, SHA: "old", Images: []release.ImageVulnerabilities{{Image: "release-main", Status: "Available", ConformaReported: true}}},
			}
			body := newBrowser(t, &fakeApplication{snapshot: snapshot}).getBody(t)
			section := between(t, body, `id="rc-vulnerabilities"`, "</section>")
			for _, want := range []string{`aria-describedby="new-tab-description" href="` + workflow + `" target="_blank" rel="noreferrer">Scan workflow</a>`, "above 7.0", "Meets hold criteria", test.label, "Other findings", "1 Important above 7.0 without a known fix.", `<strong>fixable Critical CVE or a fixable Important CVE with a CVSS score above 7.0</strong>`, "This is stricter than defined in the release manual.", "Release Assistant does not block any further step of the release."} {
				if !strings.Contains(section, want) {
					t.Errorf("review missing %q", want)
				}
			}
			if !strings.Contains(section, "CVE-test-hold") || strings.Contains(section, "CVE-test-other") {
				t.Fatal("expanded table should include only critical and qualifying Important CVEs")
			}
			previousKey := `data-fold-key="rc-vuln:` + previous.String() + `:old:1:`
			if got := strings.Contains(section, previousKey+`true" open`); got != test.previousOpen {
				t.Errorf("previous expanded = %v, want %v", got, test.previousOpen)
			}
			if !strings.Contains(body, `href="/?tab=rc-vulnerabilities" data-workflow-tab="rc-vulnerabilities"`) {
				t.Fatal("missing vulnerability submenu tab")
			}
		})
	}
}

func TestACSRCAndVulnerabilityViewsAreSeparate(t *testing.T) {
	snapshot := workflowStatusSnapshot()
	application := &fakeApplication{snapshot: snapshot}
	browser := newBrowser(t, application)
	get := func(tab string) string {
		t.Helper()
		w := httptest.NewRecorder()
		browser.handler.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", "http://127.0.0.1:8080/?tab="+tab, nil))
		if w.Code != 200 {
			t.Fatalf("GET %s returned %d", tab, w.Code)
		}
		return w.Body.String()
	}
	original := get("acs-rcs")
	if strings.Contains(original, `id="panel-rc-vulnerabilities"`) || strings.Contains(original, `id="tab-rc-vulnerabilities"`) {
		t.Fatal("vulnerability submenu rendered without an RC observation")
	}
	if body := get("rc-vulnerabilities"); !strings.Contains(body, `data-active-tab="acs-rcs"`) {
		t.Fatal("a missing vulnerability review should fall back to ACS RCs")
	}

	rc := snapshot.Candidate()
	application.snapshot.RCVulnerabilities = []release.RCVulnerabilities{{Target: rc.Target, SHA: rc.SHA}}
	acs := get("acs-rcs")
	panel := activityPanel(t, acs, "acs-rcs")
	if strings.Join(strings.Fields(panel), " ") != strings.Join(strings.Fields(activityPanel(t, original, "acs-rcs")), " ") || strings.Contains(panel, "Vulnerability review") {
		t.Fatal("the ACS RCs panel changed when vulnerability review became available")
	}
	review := get("rc-vulnerabilities")
	if !strings.Contains(review, `data-active-tab="rc-vulnerabilities"`) || !strings.Contains(review, `aria-controls="panel-rc-vulnerabilities" aria-selected="true"`) ||
		!strings.Contains(activityPanel(t, review, "rc-vulnerabilities"), `id="rc-vulnerabilities"`) {
		t.Fatal("the vulnerability URL did not select its own panel")
	}
}

func TestVulnerabilitySidebarWarnsForDistinctHoldCVEsInNewestCandidate(t *testing.T) {
	snapshot := workflowStatusSnapshot()
	rc := snapshot.Candidate()
	repeated := release.Vulnerability{ID: "CVE-repeated", Severity: "Critical", Fixed: "2"}
	snapshot.RCVulnerabilities = []release.RCVulnerabilities{
		{Target: rc.Target, SHA: rc.SHA, Images: []release.ImageVulnerabilities{
			{Image: "release-main", Status: "Available", Findings: []release.Vulnerability{repeated}},
			{Image: "release-roxctl", Status: "Available", Findings: []release.Vulnerability{
				repeated,
				{ID: "CVE-second", Severity: "Important", CVSS: new(7.8), Fixed: "2"},
				{ID: "CVE-at-threshold", Severity: "Important", CVSS: new(7.0), Fixed: "2"},
			}},
			{Image: "release-operator", Status: "Pending"},
		}},
		{Target: release.Target{Repo: rc.Target.Repo, Tag: "5.0.0-rc.0"}, SHA: "old", Images: []release.ImageVulnerabilities{
			{Image: "release-main", Status: "Available", Findings: []release.Vulnerability{
				{ID: "CVE-previous-only", Severity: "Critical", Fixed: "2"},
			}},
		}},
	}

	for _, test := range []struct {
		name   string
		images int
		marker string
		reason string
	}{
		{"partial scans with distinct qualifying CVEs", 3, "⚠︎ 2", "2 distinct CVEs meet"},
		{"one qualifying CVE", 1, "⚠︎ 1", "1 CVE meets"},
		{"only previous RC qualifies", 0, "", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			snapshot.RCVulnerabilities[0].Images = snapshot.RCVulnerabilities[0].Images[:test.images]
			body := newBrowser(t, &fakeApplication{snapshot: snapshot}).getBody(t)
			tab := between(t, body, `id="tab-rc-vulnerabilities"`, "</a>")
			if test.marker == "" {
				if strings.Contains(tab, "needs-attention") {
					t.Fatal("previous RC caused a current sidebar warning")
				}
				return
			}
			if !strings.Contains(tab, `class="tab-status needs-attention" aria-hidden="true">`+test.marker+"</span>") ||
				!strings.Contains(tab, `aria-label="Vulnerability review · Needs attention · `+test.reason) {
				t.Fatalf("sidebar warning or accessible count missing: %s", tab)
			}
		})
	}
}

func TestVulnerabilityImageShowsOnlyColorPillsUntilExpanded(t *testing.T) {
	snapshot := workflowStatusSnapshot()
	rc := snapshot.Candidate()
	repeated := release.Vulnerability{ID: "CVE-important-below", Severity: "Important", CVSS: new(6.9), Fixed: "2"}
	snapshot.RCVulnerabilities = []release.RCVulnerabilities{
		{Target: rc.Target, SHA: rc.SHA, Images: []release.ImageVulnerabilities{
			{Image: "release-main", Status: "Available", Findings: []release.Vulnerability{
				{ID: "CVE-important-fix", Severity: "Important", CVSS: new(7.1), Fixed: "2"},
				{ID: "CVE-critical-open", Severity: "Critical"},
				{ID: "CVE-critical-fix", Severity: "Critical", FixAvailable: true},
				repeated, repeated,
				{ID: "CVE-important-at", Severity: "Important", CVSS: new(7.0), Fixed: "2"},
				{ID: "CVE-important-unscored", Severity: "Important"},
				{ID: "CVE-important-open", Severity: "Important", CVSS: new(8.7)},
				{ID: "CVE-moderate-fix", Severity: "Moderate", Fixed: "2"},
				{ID: "CVE-moderate-open", Severity: "Moderate"},
				{ID: "CVE-low", Severity: "Low"},
			}},
		}},
	}
	body := newBrowser(t, &fakeApplication{snapshot: snapshot}).getBody(t)
	review := between(t, body, `id="rc-vulnerabilities"`, "</section>")
	if !strings.Contains(review, `aria-label="Vulnerability pill legend"`) {
		t.Fatal("missing color legend")
	}
	image := between(t, review, `class="rc-vulnerability-image"`, "</details>")
	header, details, ok := strings.Cut(image, "</summary>")
	if !ok {
		t.Fatal("missing image summary")
	}
	if strings.Contains(header, `" open`) || strings.Count(header, `class="pill `) != 3 ||
		!strings.Contains(header, `vulnerability-critical">2 Critical</span>`) ||
		!strings.Contains(header, `vulnerability-important-above" title="Fixable Important CVEs with CVSS above 7.0">1 Important`) ||
		!strings.Contains(header, `vulnerability-important-below" title="1 Important below 7.0, 1 fixable">1 Important`) {
		t.Fatalf("unexpected collapsed image: %s", header)
	}
	table := between(t, details, `class="rc-vulnerability-table"`, "</table>")
	if strings.Count(table, "<tr>") != 4 || strings.Index(table, "CVE-critical-open") > strings.Index(table, "CVE-important-fix") {
		t.Fatalf("expected three red and orange rows, with Critical first: %s", table)
	}
	for _, want := range []string{"Yes · fixable Critical", "Yes · fixable Important above 7.0", "No · no known fix"} {
		if !strings.Contains(table, want) {
			t.Errorf("table missing %q", want)
		}
	}
	for _, want := range []string{"1 Important below 7.0, 1 fixable.", "1 Important at 7.0, 1 fixable.",
		"1 Important without a CVSS score, none fixable.", "1 Important above 7.0 without a known fix.", "2 Moderate, 1 fixable.", "1 Low."} {
		if !strings.Contains(details, want) || strings.Contains(table, want) {
			t.Errorf("expanded summary has incorrect placement for %q", want)
		}
	}
}

func TestVulnerabilityReviewBranches(t *testing.T) {
	for name, test := range map[string]struct {
		head       string
		images     []release.ImageVulnerabilities
		want, omit []string
	}{
		"verified tip is newest RC": {
			head: "rc", want: []string{"Tip of the branch"}, omit: []string{"<strong>Branch tip</strong>"},
		},
		"new tip is waiting for its scan": {
			head: "branch", want: []string{"<strong>Branch tip</strong>", `class="pill scan-in-progress">Scans in progress</span>`, "Scan pending"},
			omit:   []string{"Tip of the branch", "Reports unavailable"},
			images: []release.ImageVulnerabilities{{Image: "release-main", Status: "Pending"}},
		},
		"partial primary scans and Conforma results": {
			head: "branch",
			want: []string{"Some reports unavailable", "Scan report unavailable", "CVE-roxctl</td>", "CVE-2026-1234 <small", "Conforma only", "Unknown · CVSS unavailable"},
			omit: []string{"Tip of the branch", "Scans in progress", "roxctl only"},
			images: []release.ImageVulnerabilities{
				{Image: "release-main", Status: "Available", Findings: []release.Vulnerability{
					{ID: "CVE-roxctl", Severity: "Important", Fixed: "2"},
				}},
				{Image: "release-operator", Status: "Unavailable", ConformaReport: release.ConformaReport{
					Digest: "sha256:operator",
					Findings: []release.ConformaFinding{
						{ID: "CVE-2026-1234", Rule: "cve.cve_warnings", Message: "CVE-2026-1234 vulnerability of high security level"},
					},
				}},
			},
		},
		"unverified branch head": {
			omit: []string{"Tip of the branch", "<strong>Branch tip</strong>"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			snapshot := workflowStatusSnapshot()
			rc := snapshot.Candidate()
			snapshot.VulnerabilityBranchSHA = test.head
			snapshot.RCVulnerabilities = []release.RCVulnerabilities{{
				Target: rc.Target, SHA: "rc", Images: []release.ImageVulnerabilities{{
					Image: "release-main", Status: "Available", ConformaReported: true, Findings: []release.Vulnerability{
						{ID: "CVE-current", Severity: "Critical", Fixed: "2"},
					},
				}},
			}}
			snapshot.BranchVulnerabilities = release.RCVulnerabilities{SHA: "branch", Images: test.images}
			body := newBrowser(t, &fakeApplication{snapshot: snapshot}).getBody(t)
			section := between(t, body, `id="rc-vulnerabilities"`, "</section>")
			if test.head == "branch" {
				tip := strings.Index(section, "<strong>Branch tip</strong>")
				current := strings.Index(section, "<strong>"+rc.Target.Tag+"</strong>")
				if tip < 0 || current <= tip {
					t.Fatal("Branch tip should appear before the newest RC")
				}
				details := section[strings.LastIndex(section[:tip], "<details"):tip]
				if strings.Contains(details, " open") {
					t.Fatal("Branch tip should start folded")
				}
				if !strings.Contains(section, `:rc:0:true" open`) {
					t.Fatal("newest RC should retain its fold key and start open")
				}
				summary := between(t, body, `id="rc-vulnerability-summary"`, "</details>")
				if !strings.Contains(summary, rc.Target.Tag+" — 1 CVE meets") {
					t.Fatal("CVE summary should use the newest RC")
				}
			}
			for _, label := range test.want {
				if !strings.Contains(section, label) {
					t.Errorf("review is missing %q", label)
				}
			}
			for _, label := range test.omit {
				if strings.Contains(section, label) {
					t.Errorf("review unexpectedly contains %q", label)
				}
			}
		})
	}
}
