package web

import (
	"strings"
	"testing"

	"release-assistant/internal/app"
	"release-assistant/internal/release"
)

func TestPinningDetails(t *testing.T) {
	for name, tc := range map[string]struct {
		update  func(*release.Repository)
		want    string
		differs bool
	}{
		"matching": {want: "✓ Complete"},
		"different": {
			update: func(repo *release.Repository) { repo.Pins.Versions["collector"] = "3.25.0" },
			want:   "Versions differ", differs: true,
		},
		"stale at a different head": {
			update: func(repo *release.Repository) {
				repo.Head = "new-head"
				repo.Pins.Versions["collector"] = "3.25.0"
			},
			want: "Unverified",
		},
		"failed read": {
			update: func(repo *release.Repository) {
				repo.Pins.Evidence.Error = "pin file missing"
				repo.Pins.Failures = map[string]string{"fact": "Access denied (HTTP 403)."}
			},
			want: "FACT_VERSION: Access denied (HTTP 403).",
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := workflowStatusSnapshot()
			if tc.update != nil {
				tc.update(&s.Repositories[len(s.Config.Components)])
			}
			assessWorkflow(&s)
			body := newBrowser(t, &fakeApplication{snapshot: s}).getBody(t)
			panel := between(t, body, `id="pinning-details"`, "</table>")
			for _, text := range []string{"ACS pinning details", "Component", "Selected tag", "On ACS branch", tc.want} {
				if !strings.Contains(panel, text) {
					t.Errorf("pinning details missing %q", text)
				}
			}
			if strings.Contains(panel, `class="pin-differs"`) != tc.differs || strings.Contains(panel, "In pinning PR") {
				t.Fatalf("unexpected pin comparison %s", panel)
			}
			for _, text := range []string{"Pinning PR number", "Detect pinning PR", "Use as pinning PR"} {
				if strings.Contains(body, text) {
					t.Errorf("found obsolete control %q", text)
				}
			}
		})
	}
}

func TestPinningDetailsShowsOpenMatchAndActualBranchPins(t *testing.T) {
	s := workflowStatusSnapshot()
	s.Repositories[len(s.Config.Components)].Pins.Versions["fact"] = "0.3.12"
	s.PinningPRSearch = app.PinningPRSearch{Checked: true, Updates: []app.PinningPRUpdate{{Number: 42, MatchesSelection: true}}}
	assessWorkflow(&s)
	body := newBrowser(t, &fakeApplication{snapshot: s}).getBody(t)
	panel := between(t, body, `id="pinning-details"`, "</table>")
	for _, want := range []string{"In progress", "Review and merge ", "https://github.com/stackrox/stackrox/pull/42", ">pinning PR #42</a> to apply the selected versions to the ACS release branch.", "<code>0.3.12</code>", "Differs"} {
		if !strings.Contains(panel, want) {
			t.Errorf("pinning details missing %q in %s", want, panel)
		}
	}
	if strings.Contains(panel, "Review changes and create") || strings.Contains(panel, "✓ Complete") {
		t.Fatalf("conflicting pinning instructions in %s", panel)
	}
}
