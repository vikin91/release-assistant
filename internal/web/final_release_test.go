package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"release-assistant/internal/app"
	"release-assistant/internal/release"
)

func TestACSReleaseShowsEvidenceOnlyForTheVerifiedFinalTag(t *testing.T) {
	config := validACS5Config()
	final := release.Target{Repo: config.ACS().Repo, Tag: config.Version}
	evidence := release.Evidence{Known: true, At: time.Now()}
	application := &fakeApplication{snapshot: app.Snapshot{
		Config: config, Generation: 7, CanReviewFinalChecks: true,
		FinalCheckReviews:   map[string]string{"check:12": "external"},
		FinalChecksSyncedAt: time.Now().Add(-75 * time.Second),
		Repositories: []release.Repository{{Source: config.ACS(), Candidate: release.Candidate{
			Target: release.Target{Repo: final.Repo, Tag: final.Tag + "-rc.4"}, SHA: "candidate-commit", Evidence: evidence,
		}}},
		Plans: []release.Plan{{Target: final, SHA: "final-commit", Validation: release.Validation{
			SHA: "final-commit", Evidence: evidence, Checks: []release.ValidationCheck{
				{ID: 12, Ref: "5.0.1", Attempt: 2, Check: release.Check{Name: "Final tag smoke test", Status: "completed", Conclusion: "failure"}},
				{ID: 13, Ref: "5.0.1", Retried: true, Check: release.Check{Name: "Final tag build check", Status: "in_progress"}},
				{ID: 14, Ref: "5.0.1", Check: release.Check{Name: "Passing rerun", Status: "completed", Conclusion: "success"}},
				{Ref: "5.0.1-rc.4", Check: release.Check{Name: "RC smoke test", Status: "completed", Conclusion: "failure"}},
			},
		}}},
		FinalImages: []release.Image{{
			Component: "acs", Family: "ci", Name: "main", Reference: "quay.io/rhacs-eng/release-main:5.0.1",
			Present: release.Yes, Evidence: evidence,
		}},
	}}
	browser := newBrowser(t, application)
	panel := func() string {
		return activityPanel(t, browser.getBody(t), "acs-release")
	}
	missing := panel()
	for _, text := range []string{"ACS Release 5.0.1", `<button type="submit">Fetch tags</button>`, "Data about images and CI check appears when the final tag 5.0.1 is found on release branch."} {
		if !strings.Contains(missing, text) {
			t.Errorf("missing tag page lacks %q", text)
		}
	}
	for _, text := range []string{"5.0.1 images", "5.0.1 validation", "Final tag smoke test", "Refresh images"} {
		if strings.Contains(missing, text) {
			t.Errorf("missing tag page shows %q", text)
		}
	}
	application.snapshot.Repositories[0].FinalTag = release.Tag{Name: final.Tag, SHA: "final-commit", Belongs: release.Yes, Evidence: evidence}
	body := browser.getBody(t)
	rcLink := strings.Index(body, `id="tab-acs-rcs"`)
	finalLink := strings.Index(body, `id="tab-acs-release"`)
	if rcLink < 0 || finalLink < rcLink {
		t.Fatal("ACS Release should follow ACS RCs in the sidebar")
	}
	found := activityPanel(t, body, "acs-release")
	for _, text := range []string{"ACS 5.0.1 images", "ACS 5.0.1 validation", "quay.io/rhacs-eng/release-main:5.0.1", "Final tag smoke test", "/commit/final-commit/checks"} {
		if !strings.Contains(found, text) {
			t.Errorf("final tag page lacks %q", text)
		}
	}
	images := between(t, found, `id="final-release-images-panel"`, "</section>")
	commit := strings.Index(images, "Open 5.0.1 commit")
	fetch := strings.Index(images, ">Fetch tags</button>")
	summary := strings.Index(images, "images are available.")
	if commit < 0 || fetch <= commit || summary <= fetch || strings.Count(found, ">Fetch tags</button>") != 1 {
		t.Fatal("expected one Fetch tags button between the commit link and image availability summary")
	}
	for _, text := range []string{"Cut RC", "Refresh RC", "candidate-commit", "RC smoke test", "Passing rerun"} {
		if strings.Contains(found, text) {
			t.Errorf("final tag page shows RC content %q", text)
		}
	}
	if strings.Contains(activityPanel(t, body, "acs-rcs"), "Final tag smoke test") {
		t.Fatal("final validation leaked into the RC panel")
	}
	validation := between(t, found, `id="final-release-validation"`, "</section>")
	for _, text := range []string{
		"Passing checks are hidden.", "Review decisions are local notes", "Each retry starts a new review at To do.",
		"<option value=\"external\" selected>External issue</option>", ">Attempt 2</span>", ">Retried</span>",
		"Last synced with GitHub <time", ">1 minute ago</time>",
	} {
		if !strings.Contains(validation, text) {
			t.Errorf("final validation lacks %q", text)
		}
	}
	application.snapshot.FinalChecksSyncedAt = time.Time{}
	if current := panel(); !strings.Contains(current, "Waiting for the first successful GitHub check sync.") ||
		strings.Contains(current, "Last synced with GitHub") {
		t.Fatal("the validation table claims a sync before GitHub returns its first result")
	}
	response := browser.post(url.Values{"kind": {"fetch-acs-tags"}, "tab": {"acs-release"}, "generation": {"7"}})
	if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/?tab=acs-release" ||
		len(application.actions) != 1 || application.actions[0].Kind != "fetch-acs-tags" {
		t.Fatalf("Fetch tags returned %d, Location %q, actions %+v", response.Code, response.Header().Get("Location"), application.actions)
	}
	form := formContaining(t, images, `name="kind" value="refresh-images"`)
	response = browser.post(url.Values{
		"kind": {"refresh-images"}, "tab": {formInputValue(t, form, "tab")},
		"generation": {formInputValue(t, form, "generation")}, "repo": {formInputValue(t, form, "repo")},
		"tag": {formInputValue(t, form, "tag")}, "sha": {formInputValue(t, form, "sha")},
	})
	if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/?tab=acs-release#final-release-images-panel" ||
		len(application.actions) != 2 || application.actions[1].Kind != "refresh-images" ||
		application.actions[1].Target != final || application.actions[1].SHA != "final-commit" {
		t.Fatalf("Refresh images returned %d, Location %q, actions %+v", response.Code, response.Header().Get("Location"), application.actions)
	}
	form = formContaining(t, validation, `name="id" value="check:12"`)
	values := url.Values{"review": {"flake"}}
	for _, field := range []string{"kind", "tab", "csrf", "generation", "repo", "tag", "sha", "id"} {
		values.Set(field, formInputValue(t, form, field))
	}
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "http://127.0.0.1:8080/action", strings.NewReader(values.Encode()))
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Origin", "http://127.0.0.1:8080")
	request.Header.Set("Cookie", browser.cookie)
	response = httptest.NewRecorder()
	browser.handler.ServeHTTP(response, request)
	if response.Code != http.StatusNoContent || len(application.actions) != 3 {
		t.Fatalf("check review returned %d, actions %+v", response.Code, application.actions)
	}
	action := application.actions[2]
	if action.Kind != "review-final-check" || action.Target != final || action.SHA != "final-commit" ||
		action.ID != "check:12" || action.CheckReview != "flake" {
		t.Fatalf("incorrect check review action %+v", action)
	}
}
