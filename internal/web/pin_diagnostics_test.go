package web

import (
	"strings"
	"testing"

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
