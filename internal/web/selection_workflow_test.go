package web

import (
	"html"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"release-assistant/internal/app"
	"release-assistant/internal/dispatch"
	"release-assistant/internal/release"
)

var renderedFormRE = regexp.MustCompile(`(?s)<form\b[^>]*>.*?</form>`)

func TestComponentTagDetailsShowChangesSinceSelection(t *testing.T) {
	observed := time.Now()
	compareURL := "https://github.com/acme/fact/compare/tag-sha...branch-sha"
	for name, tc := range map[string]struct {
		details   app.ComponentTagDetails
		tag       string
		want      []string
		wantCount string
	}{
		"verified range": {
			details: app.ComponentTagDetails{Range: release.CommitRange{
				Ahead: 2, CompareURL: compareURL,
				PRs:              []release.CandidatePR{{Number: 11, Title: "Fix the issue", URL: "https://github.com/acme/fact/pull/11"}},
				CommitsWithoutPR: []release.CandidateCommit{{Subject: "Update metadata", URL: "https://github.com/acme/fact/commit/branch-sha"}},
			}},
			tag: "3.25.1", want: []string{"#11 Fix the issue", "Update metadata"}, wantCount: ">2 commits</a> are on top of the selected tag.",
		},
		"verified empty range": {
			details: app.ComponentTagDetails{Range: release.CommitRange{CompareURL: compareURL}},
			tag:     "3.25.1", want: []string{"No merged PRs in this comparison."}, wantCount: ">0 commits</a> are on top of the selected tag.",
		},
		"loading merged PRs": {
			details: app.ComponentTagDetails{Range: release.CommitRange{Ahead: 1, CompareURL: compareURL}, PRsLoading: true},
			tag:     "3.25.1", want: []string{"Loading merged PRs…"}, wantCount: ">1 commit</a> is on top of the selected tag.",
		},
		"partially available range": {
			details: app.ComponentTagDetails{Range: release.CommitRange{Ahead: 1, CompareURL: compareURL}, RangeError: "GitHub unavailable"},
			tag:     "3.25.1", want: []string{"PR list unavailable.", "Some PR links are unavailable."}, wantCount: ">1 commit</a> is on top of the selected tag.",
		},
		"unavailable range": {tag: "3.25.1", want: []string{"PR list unavailable."}, wantCount: "Commit count unavailable."},
		"discovery fails before selection": {
			details: app.ComponentTagDetails{DiscoveryError: "GitHub is rate limited", NextRetry: observed.Add(time.Minute)},
			want:    []string{"Discovery error: GitHub is rate limited"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			source := validACS5Config().Components[0]
			nextPR := release.Target{Repo: source.Repo, PR: 22}
			application := &fakeApplication{snapshot: app.Snapshot{
				Config:              validACS5Config(),
				Choices:             release.Choices{Tags: map[string]string{source.Name: tc.tag}, PRs: map[release.Target]release.Choice{nextPR: release.Included}},
				Assessment:          release.Assessment{ReleaseGuides: map[string]string{source.Name: "https://example.com/guide"}},
				ComponentTagDetails: map[string]app.ComponentTagDetails{source.Name: tc.details},
				Repositories:        []release.Repository{{Source: source, PRs: []release.PR{{Target: nextPR, Title: "Future tag fix"}}, Tags: []release.Tag{{Name: "3.25.1", SHA: "tag-sha", Evidence: release.Evidence{Known: true, At: observed}}}}},
			}}
			key := "tag-repo-details:" + source.Name + ":" + source.Repo
			if tc.tag != "" {
				key = "tag-evidence:" + source.Name + ":" + source.Repo + "@" + tc.tag
			}
			body := newBrowser(t, application).getBody(t)
			details := between(t, body, `data-fold-key="`+key+`"`, "</details>")
			for _, want := range append(tc.want, "Fact release guide") {
				if !strings.Contains(details, want) {
					t.Errorf("details missing %q", want)
				}
			}
			if tc.tag != "" && (!strings.Contains(details, "PRs merged since the selected tag") || !strings.Contains(details, "Last observed "+formatTime(observed))) {
				t.Error("missing comparison heading or tag observation")
			}
			if tc.wantCount != "" {
				beforeDetails, _, _ := strings.Cut(body, `data-fold-key="`+key+`"`)
				if !strings.Contains(beforeDetails, tc.wantCount) {
					t.Errorf("missing count outside the fold: %q", tc.wantCount)
				}
			}
			if strings.Contains(details, "Next retry") != !tc.details.NextRetry.IsZero() {
				t.Error("retry time visibility must follow scheduling evidence")
			}
			if tc.details.PRsLoading && (strings.Contains(details, "No merged PRs") || strings.Contains(details, "PR list unavailable")) {
				t.Error("a pending lookup must only show the loading status")
			}
			for _, unwanted := range []string{"Future tag fix", "Coverage unverified", "Tag commit", "check the log", "ACS pin"} {
				if strings.Contains(details, unwanted) {
					t.Errorf("details contain %q", unwanted)
				}
			}
		})
	}
}

func TestSelectedTagWorkflowRendersSummaryAlternativesAndEvidence(t *testing.T) {
	observed := release.Evidence{Known: true, At: time.Now()}
	application := &fakeApplication{snapshot: app.Snapshot{
		Config: validACS5Config(), Generation: 23, WritesEnabled: true,
		Choices: release.Choices{
			Tags: map[string]string{"fact": "3.25.1", "collector": "3.25.4"},
			PRs:  map[release.Target]release.Choice{{Repo: "acme/fact", PR: 11}: release.Included},
		},
		Assessment: release.Assessment{ProposedTags: map[string]string{"fact": "3.25.2"}, Conditions: []release.Condition{{
			Name: "tag fact", Status: release.Yes, Reason: "Tag belongs to the configured branch",
		}}},
		Plans: []release.Plan{
			{Target: release.Target{Repo: "acme/fact", Tag: "3.25.1"}, SHA: "fact-current-sha",
				Validation: release.Validation{SHA: "fact-current-sha", Evidence: observed,
					Checks: []release.ValidationCheck{
						{App: "github-actions", Event: "push", Ref: "3.25.1", WorkflowName: "Build image", WorkflowURL: "https://github.com/acme/fact/actions/runs/101", Check: release.Check{Name: "Fact tag smoke test", Conclusion: "success"}},
						{App: "github-actions", Event: "push", Ref: "3.25.1", WorkflowName: "Build image", WorkflowURL: "https://github.com/acme/fact/actions/runs/101"},
						{App: "github-actions", Event: "push", Ref: "3.25.1", WorkflowName: "Test Konflux builds", WorkflowURL: "https://github.com/acme/fact/actions/runs/102"},
						{App: "github-actions", Event: "push", Ref: "3.25.1", WorkflowPath: ".github/workflows/konflux-tests.yml@refs/tags/3.25.1", WorkflowURL: "https://github.com/acme/fact/actions/runs/103"},
						{App: "github-actions", Event: "push", Ref: "3.25.1", WorkflowPath: ".github/workflows/build.yml@refs/heads/3.25.1", WorkflowURL: "https://github.com/acme/fact/actions/runs/104"},
						{App: "github-actions", Event: "push", Ref: "release-3.25", WorkflowURL: "https://github.com/acme/fact/actions/runs/105"},
						{App: "github-actions", Event: "pull_request", Ref: "3.25.1", WorkflowURL: "https://github.com/acme/fact/actions/runs/106"},
						{App: "github-actions", Event: "push", Ref: "3.25.1", WorkflowURL: "https://github.com/acme/collector/actions/runs/107"},
					}}},
			{Target: release.Target{Repo: "acme/collector", Tag: "3.25.4"}, SHA: "another-sha",
				Validation: release.Validation{SHA: "another-sha", Evidence: observed,
					Checks: []release.ValidationCheck{{App: "github-actions", Event: "push", Ref: "3.25.4", WorkflowURL: "https://github.com/acme/collector/actions/runs/108", Check: release.Check{Name: "Collector test for another commit"}}}}},
		},
		Repositories: []release.Repository{
			{Source: release.Source{Name: "fact", Repo: "acme/fact", Branch: "release-3.25", Stream: "3.25"}, Tags: []release.Tag{
				{Name: "3.25.1", SHA: "fact-current-sha", Belongs: release.Yes, Evidence: observed},
				{Name: "3.25.2", SHA: "fact-next-sha", Belongs: release.Yes, Evidence: observed},
			}, PRs: []release.PR{{Target: release.Target{Repo: "acme/fact", PR: 11}, SHA: "pr-head", MergeSHA: "merge-1", Merged: true}}},
			{Source: release.Source{Name: "collector", Repo: "acme/collector", Branch: "release-3.25", Stream: "3.25"}, Tags: []release.Tag{
				{Name: "3.25.4", SHA: "collector-current-sha", Belongs: release.Yes, Evidence: observed},
			}},
		},
	}}
	b := newBrowser(t, application)
	body := b.getBody(t)

	tagDetails := between(t, body, `<div id="tag-selection">`, `<section class="panel" id="component-images-panel">`)
	for _, want := range []string{
		"Component tags", "2 of 2 selected</span>",
		`href="https://github.com/acme/fact/commit/fact-current-sha" target="_blank" rel="noreferrer"><code>3.25.1</code></a>`,
		`href="https://github.com/acme/collector/commit/collector-current-sha" target="_blank" rel="noreferrer"><code>3.25.4</code></a>`,
		"<strong>Selected</strong>",
	} {
		if !strings.Contains(tagDetails, want) {
			t.Errorf("tag selection missing %q", want)
		}
	}
	for _, verdict := range []string{"Missing an included merge", "Covers included changes", "Tag needs review", "Included PR not merged into branch"} {
		if strings.Contains(tagDetails, verdict) {
			t.Errorf("selected tag section shows a coverage verdict %q", verdict)
		}
	}
	if !strings.Contains(body, `<div id="tag-selection">`) {
		t.Fatal("selected tag status must not automatically fold the section")
	}
	factRebuild := between(t, tagDetails, `data-fold-key="tag-rebuild:fact:acme/fact@3.25.1">`, "</details>")
	factRow := tagRowContaining(tagDetails, "fact-current-sha")
	between(t, between(t, factRow, "<summary>Change tag</summary>", "<summary>Details</summary>"), "How to rebuild existing tag", "</details>")
	for _, want := range []string{
		"<summary>How to rebuild existing tag</summary>",
		`href="https://github.com/acme/fact/commit/fact-current-sha"`,
		"<code>/test tag:3.25.1</code>",
		`href="https://github.com/acme/fact/actions/runs/101"`,
		"<code>gh run rerun 101 --repo acme/fact</code>",
		`type="button" data-copy-text`,
	} {
		if !strings.Contains(factRebuild, want) {
			t.Errorf("manual Fact rebuild missing %q", want)
		}
	}
	if strings.Count(factRebuild, "gh run rerun 101 --repo acme/fact") != 1 || strings.Contains(factRebuild, "<form") || len(application.actions) != 0 {
		t.Fatal("manual rebuild should render one command per workflow and perform no actions")
	}
	collectorRebuild := between(t, tagDetails, `data-fold-key="tag-rebuild:collector:acme/collector@3.25.4">`, "</details>")
	for _, want := range []string{"/test tag:3.25.4", "/actions?query=event%3Apush+branch%3A3.25.4", "gh run rerun RUN_ID --repo acme/collector"} {
		if !strings.Contains(html.UnescapeString(collectorRebuild), want) {
			t.Errorf("manual Collector rebuild fallback missing %q", want)
		}
	}
	for _, id := range []string{"102", "103", "104", "105", "106", "107", "108"} {
		if strings.Contains(tagDetails, "/actions/runs/"+id) {
			t.Errorf("manual rebuild exposed unrelated workflow run %s", id)
		}
	}
	for _, forbidden := range []string{"GitHub checks for the selected tag", "Fact tag smoke test", "Collector test for another commit", "Confirm fact 3.25.1", "Confirm collector 3.25.4"} {
		if strings.Contains(tagDetails, forbidden) {
			t.Errorf("tag selection unexpectedly displays %q", forbidden)
		}
	}
	if !strings.Contains(tagDetails, `<table class="tag-options"`) || !strings.Contains(tagDetails, "Switch to fact 3.25.2") ||
		!strings.Contains(tagDetails, "Newer tag available <code>3.25.2</code>") || application.snapshot.Choices.Tags["fact"] != "3.25.1" {
		t.Fatal("tag alternatives should be available through an explicit switch action")
	}
	var switchForm string
	for _, form := range renderedFormRE.FindAllString(tagDetails, -1) {
		if strings.Contains(form, "Switch to fact 3.25.2") {
			switchForm = form
			break
		}
	}
	if switchForm == "" {
		t.Fatal("alternative tag switch form missing")
	}
	values := url.Values{}
	for _, field := range []string{"kind", "generation", "component", "tag", "sha", "tab"} {
		values.Set(field, formInputValue(t, switchForm, field))
	}
	if values.Get("kind") != "tag" || values.Get("generation") != "23" || values.Get("component") != "fact" || values.Get("tag") != "3.25.2" || values.Get("sha") != "fact-next-sha" {
		t.Fatalf("switch form changed alternative tag identity: %v", values)
	}
	if response := b.post(values); response.Code != 303 || response.Header().Get("Location") != "/?tab=component-releases" {
		t.Fatalf("rendered tag switch rejected: status=%d body=%s", response.Code, response.Body.String())
	}
	if len(application.actions) != 1 {
		t.Fatalf("switch action not recorded: %+v", application.actions)
	}
	switchAction := application.actions[0]
	if switchAction.Kind != "tag" || switchAction.Generation != 23 || switchAction.Component != "fact" || switchAction.Tag != "3.25.2" || switchAction.SHA != "fact-next-sha" {
		t.Fatalf("switch action=%+v", switchAction)
	}
	current := tagRowContaining(tagDetails, "fact-current-sha")
	if current == "" {
		t.Fatal("selected Fact tag row missing")
	}
	details := between(t, current, `data-fold-key="tag-evidence:fact:acme/fact@3.25.1"`, "</details>")
	if !strings.Contains(details, "PRs merged since the selected tag") || strings.Contains(details, "merge-1") {
		t.Fatal("selected tag details must show changes since the selected tag")
	}
	var tagGrantForm string
	for _, form := range renderedFormRE.FindAllString(details, -1) {
		if formInputValue(t, form, "kind") == "grant" {
			tagGrantForm = form
			break
		}
	}
	if tagGrantForm == "" || !strings.Contains(tagGrantForm, `data-autosubmit`) || strings.Contains(tagGrantForm, "Save RW setting") {
		t.Fatal("selected tag grant should autosubmit without a visible save button")
	}
	if formInputValue(t, tagGrantForm, "repo") != "acme/fact" || formInputValue(t, tagGrantForm, "tag") != "3.25.1" || formInputValue(t, tagGrantForm, "sha") != "fact-current-sha" || formInputValue(t, tagGrantForm, "generation") != "23" || formInputValue(t, tagGrantForm, "csrf") != b.csrf {
		t.Fatal("tag grant form lost repository/tag/SHA identity, generation, or CSRF token")
	}
	if !strings.Contains(body, "<code>3.25.1</code>") || !strings.Contains(body, "Unverified") || strings.Contains(body, "Release prerequisites met") {
		t.Fatal("the workflow reported readiness without independent readiness evidence")
	}
	if strings.Contains(activityPanel(t, body, "component-releases"), "Choose component tags") {
		t.Fatal("recommendations should not repeat the completed tag-selection task")
	}
	nav := regexp.MustCompile(`(?s)<nav\b[^>]*aria-label="Release work"[^>]*>.*?</nav>`).FindString(body)
	if nav == "" {
		t.Fatal("release sections navigation missing")
	}
	if !strings.Contains(nav, `href="/?tab=component-releases"`) || !strings.Contains(nav, `href="/?tab=component-prs"`) {
		t.Fatal("release navigation should link to Tags and PRs")
	}
}

func TestPRChoiceControlsSubmitOneExplicitDecisionAndKeepGrantSeparate(t *testing.T) {
	excluded := release.Target{Repo: "acme/fact", PR: 17}
	undecided := release.Target{Repo: "acme/fact", PR: 18}
	application := &fakeApplication{snapshot: app.Snapshot{
		Config: validACS5Config(), Generation: 31, WritesEnabled: true,
		Choices: release.Choices{PRs: map[release.Target]release.Choice{excluded: release.Excluded}},
		Repositories: []release.Repository{{Source: release.Source{Name: "fact", Repo: "acme/fact", Branch: "release-3.25"}, PRs: []release.PR{
			{Target: excluded, SHA: "excluded-head-sha", Title: "Excluded PR", State: "open", Base: "release-3.25", Evidence: release.Evidence{Known: true, At: time.Now(), Historical: true, Error: "not returned by latest discovery"}},
			{Target: undecided, SHA: "undecided-head-sha", Title: "Undecided PR", State: "open", Evidence: release.Evidence{Known: true, At: time.Now()}},
		}}},
		Authority: []dispatch.View{{Target: excluded, SHA: "excluded-head-sha", Granted: true}},
	}}
	b := newBrowser(t, application)
	body := b.getBody(t)
	card := prCardContaining(body, "Excluded PR")
	if card == "" {
		t.Fatal("excluded PR card missing")
	}
	forms := renderedFormRE.FindAllString(card, -1)
	var choiceForm, grantForm, refreshForm string
	for _, form := range forms {
		switch formInputValue(t, form, "kind") {
		case "choice":
			if choiceForm != "" {
				t.Fatal("PR card has more than one choice form")
			}
			choiceForm = form
		case "grant":
			grantForm = form
		case "refresh-pr":
			refreshForm = form
		}
	}
	if choiceForm == "" || grantForm == "" {
		t.Fatal("PR card must expose separate choice and write-authority forms")
	}
	buttons := regexp.MustCompile(`<button\b[^>]*name="choice"[^>]*>`).FindAllString(choiceForm, -1)
	if len(buttons) != 3 {
		t.Fatalf("choice form has %d decision buttons, want 3", len(buttons))
	}
	wantButtons := map[string]string{"included": "Include", "excluded": "Exclude", "ignored": "Ignore &amp; hide"}
	for value, label := range wantButtons {
		if !strings.Contains(choiceForm, `name="choice" value="`+value+`"`) || !strings.Contains(choiceForm, ">"+label+"</button>") {
			t.Errorf("choice form lacks %q decision labeled %q", value, html.UnescapeString(label))
		}
	}
	if strings.Contains(card, "Save inclusion") || strings.Contains(card, "Undecided") || strings.Contains(card, `type="checkbox" name="choice"`) {
		t.Fatal("choice card contains obsolete checkbox or undecided controls")
	}
	if !strings.Contains(choiceForm, `value="excluded" aria-pressed="true"`) || strings.Contains(choiceForm, `value="included" aria-pressed="true"`) || strings.Contains(choiceForm, `value="ignored" aria-pressed="true"`) {
		t.Fatal("excluded choice should be the only active pressed decision")
	}
	undecidedCard := prCardContaining(body, "Undecided PR")
	if undecidedCard == "" || strings.Contains(undecidedCard, `aria-pressed="true"`) {
		t.Fatal("missing choice should remain undecided with no pressed decision")
	}
	if !strings.Contains(grantForm, `data-autosubmit`) || strings.Contains(grantForm, "Save RW setting") {
		t.Fatal("grant form should autosubmit without a visible save button")
	}
	if formInputValue(t, grantForm, "repo") != excluded.Repo || formInputValue(t, grantForm, "pr") != "17" || formInputValue(t, grantForm, "sha") != "excluded-head-sha" || formInputValue(t, grantForm, "generation") != "31" || formInputValue(t, grantForm, "csrf") != b.csrf {
		t.Fatal("grant form lost its PR identity, generation, or CSRF token")
	}
	if !strings.Contains(grantForm, `name="enabled" value="false"`) || !strings.Contains(grantForm, `name="enabled" value="true"`) {
		t.Fatal("grant form must submit the unchecked false value and checked true value")
	}

	for _, decision := range []struct {
		name  string
		value string
	}{
		{name: "include", value: "included"},
		{name: "exclude", value: "excluded"},
		{name: "ignore", value: "ignored"},
	} {
		t.Run(decision.name, func(t *testing.T) {
			values := url.Values{}
			for _, field := range []string{"kind", "generation", "repo", "pr", "sha"} {
				values.Set(field, formInputValue(t, choiceForm, field))
			}
			values.Set("choice", decision.value)
			if response := b.post(values); response.Code != 303 {
				t.Fatalf("rendered choice rejected: status=%d body=%s", response.Code, response.Body.String())
			}
			got := application.actions[len(application.actions)-1]
			if got.Kind != "choice" || got.Target != excluded || got.SHA != "excluded-head-sha" || got.Generation != 31 || string(got.Choice) != decision.value {
				t.Fatalf("choice action=%+v", got)
			}
		})
	}
	if len(application.actions) != 3 {
		t.Fatalf("choice submissions should not apply grant actions: %+v", application.actions)
	}
	if !strings.Contains(refreshForm, "Refresh PR") || !strings.Contains(card, "refresh failed") || !strings.Contains(grantForm, " disabled>") {
		t.Fatal("historical PR should show a failed refresh, offer a read-only refresh, and disable automatic posting permission")
	}
	values := url.Values{}
	for _, field := range []string{"kind", "tab", "generation", "repo", "pr", "sha"} {
		values.Set(field, formInputValue(t, refreshForm, field))
	}
	if response := b.post(values); response.Code != 303 {
		t.Fatalf("rendered refresh rejected: status=%d body=%s", response.Code, response.Body.String())
	}
	if got := application.actions[3]; got.Kind != "refresh-pr" || got.Target != excluded || got.SHA != "excluded-head-sha" {
		t.Fatalf("refresh action = %+v", got)
	}
}

func (b browser) getBody(t *testing.T) string {
	t.Helper()
	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(t.Context(), "GET", "http://127.0.0.1:8080/", nil)
	r.Host = "127.0.0.1:8080"
	b.handler.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("GET status=%d body=%s", w.Code, w.Body.String())
	}
	return w.Body.String()
}

func between(t *testing.T, text, start, end string) string {
	t.Helper()
	_, remainder, ok := strings.Cut(text, start)
	if !ok {
		t.Fatalf("opening marker %q missing", start)
	}
	content, _, ok := strings.Cut(remainder, end)
	if !ok {
		t.Fatalf("closing marker %q missing", end)
	}
	return content
}

func formInputValue(t *testing.T, form, name string) string {
	t.Helper()
	return inputValue(t, form, name)
}

func prCardContaining(body, title string) string {
	for _, card := range regexp.MustCompile(`(?s)<article class="pr-card"[^>]*>.*?</article>`).FindAllString(body, -1) {
		if strings.Contains(card, title) {
			return card
		}
	}
	return ""
}

func tagRowContaining(body, marker string) string {
	for _, row := range regexp.MustCompile(`(?s)<article class="component-tag-row"[^>]*>.*?</article>`).FindAllString(body, -1) {
		if strings.Contains(row, marker) {
			return row
		}
	}
	return ""
}
