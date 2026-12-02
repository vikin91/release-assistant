package web

import (
	"errors"
	"html"
	"net/http"
	"net/url"
	"os/exec"
	"strings"
	"testing"

	"release-assistant/internal/app"
	"release-assistant/internal/release"
)

func TestPinningFailurePageShowsManualCommandAndPermissions(t *testing.T) {
	cfg := validACS5Config()
	req := release.PinningRequest{Repo: cfg.ACS().Repo, Branch: cfg.Branch, Version: cfg.Version, Head: "reviewed-head",
		Changes: []release.PinChange{{Path: "FACT_VERSION", Before: "0.3.76\r\n", After: "0.3.77\r\n"}}}
	fake := &fakeApplication{
		snapshot: app.Snapshot{Config: cfg, PinningPreview: app.PinningPreview{Request: req, ID: "reviewed"}},
		err:      errors.New("could not create GitHub branch: gh: Not Found (HTTP 404) (GitHub request ID A012:BC34)"),
	}
	b := newBrowser(t, fake)
	w := b.post(url.Values{"kind": {"create-pinning-pr"}, "tab": {"create-pinning-pr"}, "id": {"reviewed"}, "generation": {"0"}})
	body := html.UnescapeString(w.Body.String())
	if w.Code != http.StatusConflict || len(fake.actions) != 1 {
		t.Fatalf("status = %d, actions = %v", w.Code, fake.actions)
	}
	for _, want := range []string{
		fake.err.Error(), "Manual steps to create a pinning PR", "Contents: write", "Pull requests: write",
		"data-copy-text>Copy command", "branch='" + req.HeadBranch() + "'", "git fetch origin 'release-5.0'",
		"test \"$(git rev-parse FETCH_HEAD)\" = 'reviewed-head'", "printf '%s\\r\\n' '0.3.77' > 'FACT_VERSION'",
		"git commit -m '" + req.Title() + "' -- 'FACT_VERSION'", "git push origin \"HEAD:refs/heads/$branch\"",
		"gh pr create --repo 'stackrox/stackrox' --base 'release-5.0' --head \"$branch\"",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("pinning page missing %q", want)
		}
	}
}

func TestFindPinningPRShowsManualUpdate(t *testing.T) {
	cfg := validACS5Config()
	downgrade := release.PinChange{Path: "COLLECTOR_VERSION", Before: "3.25.14\n", After: "3.25.13\n"}
	pr := app.PinningPRUpdate{
		Number: 42, Title: "Component pins <script>", HeadRepo: "example/stackrox", HeadRef: "dev/pins",
		Downgrades: []release.PinChange{downgrade},
		Request: release.PinningRequest{
			Repo: cfg.ACS().Repo, Version: cfg.Version, Branch: cfg.Branch, Head: "reviewed-pr-head",
			Changes: []release.PinChange{{Path: "FACT_VERSION", Before: "0.3.76\n", After: "0.3.77\n"}, downgrade},
		},
	}
	fake := &fakeApplication{snapshot: app.Snapshot{
		Config: cfg, Monitoring: true, Generation: 7,
		PinningPRSearch: app.PinningPRSearch{Available: true, Checked: true, Updates: []app.PinningPRUpdate{pr}},
	}}
	b := newBrowser(t, fake)
	w := b.post(url.Values{"kind": {"find-pinning-pr"}, "tab": {"create-pinning-pr"}, "generation": {"7"}})
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/?tab=create-pinning-pr#pinning-pr-search" ||
		len(fake.actions) != 1 || fake.actions[0].Kind != "find-pinning-pr" || fake.actions[0].Generation != 7 {
		t.Fatalf("status = %d, location = %q, actions = %v", w.Code, w.Header().Get("Location"), fake.actions)
	}
	body := b.getBody(t)
	panel := activityPanel(t, body, "create-pinning-pr")
	actions := between(t, panel, `id="pinning-pr-search"`, "</div>")
	if !strings.Contains(actions, "Create pinning PR</button>") ||
		!strings.Contains(actions, "Find existing pinning PR</button>") ||
		len(renderedFormRE.FindAllString(actions, -1)) != 2 {
		t.Fatal("creation and search must have separate forms in the same control row")
	}
	actionRow := strings.Index(panel, `id="pinning-pr-search"`)
	manualUpdate := strings.Index(panel, `id="update-pinning-pr-42"`)
	manualCreate := strings.Index(panel, `id="manual-pinning-heading"`)
	if actionRow < 0 || manualUpdate <= actionRow || manualCreate <= manualUpdate {
		t.Fatal("manual update steps must appear between the action row and the manual creation steps")
	}
	warning := strings.Index(panel, "This update would downgrade the following pins.")
	if warning <= manualUpdate || warning >= strings.Index(panel, "Copy update command") {
		t.Fatal("the downgrade warning must precede the update command")
	}
	for _, want := range []string{
		"Find existing pinning PR", `href="https://github.com/stackrox/stackrox/pull/42"`,
		"#42 Component pins &lt;script&gt;", "Manual steps to update existing pinning PR #42",
		"Copy update command", "In this PR", "<code>0.3.76</code>", "<code>0.3.77</code>",
		"<code>COLLECTOR_VERSION</code> from <code>3.25.14</code> to <code>3.25.13</code>",
		`href="/?tab=component-releases" data-open-section>Component releases</a> before running the command.`,
	} {
		if !strings.Contains(panel, want) {
			t.Errorf("pinning page missing %q", want)
		}
	}
	if strings.Contains(activityPanel(t, body, "acs-prs"), "Manual steps to update existing pinning PR") {
		t.Fatal("search results appeared in the ACS PR view")
	}

	command := manualPinningUpdateCommand(pr)
	for _, want := range []string{
		"cdrox &&\nbranch='dev/pins' &&\n",
		"git fetch 'https://github.com/example/stackrox.git' \"refs/heads/$branch\" &&\n",
		"test \"$(git rev-parse FETCH_HEAD)\" = 'reviewed-pr-head' &&\ngit switch --detach FETCH_HEAD &&\n",
		"printf '%s\\n' '0.3.77' > 'FACT_VERSION' &&\n",
		"git commit -m '" + pr.Request.Title() + "' -- 'FACT_VERSION' 'COLLECTOR_VERSION' &&\n",
		"git push 'https://github.com/example/stackrox.git' \"HEAD:refs/heads/$branch\"",
	} {
		if !strings.Contains(command, want) {
			t.Errorf("manual update missing %q", want)
		}
	}
	check := exec.CommandContext(t.Context(), "/bin/sh", "-n")
	check.Stdin = strings.NewReader(command)
	if output, err := check.CombinedOutput(); err != nil {
		t.Fatalf("invalid shell syntax: %v\n%s", err, output)
	}
	pr.HeadRepo = pr.Request.Repo
	sameRepo := manualPinningUpdateCommand(pr)
	if !strings.Contains(sameRepo, "git fetch origin ") || !strings.Contains(sameRepo, "git push origin ") ||
		strings.Contains(sameRepo, "gh api") {
		t.Fatalf("same-repo update must use origin and a single fetched-head check: %s", sameRepo)
	}
}

func TestPinningPRSearchDistinguishesNoMatchesFromFailure(t *testing.T) {
	for name, problem := range map[string]string{"complete": "", "incomplete": "GitHub unavailable"} {
		t.Run(name, func(t *testing.T) {
			snapshot := app.Snapshot{Config: validACS5Config(), Monitoring: true,
				PinningPRSearch: app.PinningPRSearch{Available: true, Checked: true, Problem: problem}}
			panel := activityPanel(t, newBrowser(t, &fakeApplication{snapshot: snapshot}).getBody(t), "create-pinning-pr")
			if strings.Contains(panel, "No open PRs") != (problem == "") ||
				strings.Contains(panel, "Search incomplete.") != (problem != "") {
				t.Fatal("search status does not distinguish an empty result from a failed read")
			}
		})
	}
}
