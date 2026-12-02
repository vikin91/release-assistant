package github

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"release-assistant/internal/release"
)

func TestReadBranchPinsVerifiesOnlyCurrentVersionFiles(t *testing.T) {
	for name, tc := range map[string]struct {
		version       string
		wantFiles     []string
		moving, stale bool
	}{
		"ACS 5.x":              {version: "5.0.1", wantFiles: []string{"FACT_VERSION", "COLLECTOR_VERSION"}},
		"ACS 4.x":              {version: "4.11.1", wantFiles: []string{"FACT_VERSION", "COLLECTOR_VERSION", "SCANNER_VERSION"}},
		"moved while reading":  {version: "5.0.1", wantFiles: []string{"FACT_VERSION", "COLLECTOR_VERSION"}, moving: true},
		"missing version file": {version: "5.0.1", wantFiles: []string{"FACT_VERSION", "COLLECTOR_VERSION"}, stale: true},
	} {
		t.Run(name, func(t *testing.T) {
			var paths []string
			branches := 0
			srv := newFakeServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/repos/stackrox/stackrox/branches/release":
					branches++
					head := "verified-head"
					if tc.moving && branches == 2 {
						head = "new-head"
					}
					fmt.Fprintf(w, `{"commit":{"sha":%q}}`, head)
				case strings.HasPrefix(r.URL.Path, "/repos/stackrox/stackrox/contents/"):
					if r.URL.Query().Get("ref") != "verified-head" {
						t.Errorf("version file was not read at the verified SHA: %s", r.URL)
					}
					path := strings.TrimPrefix(r.URL.Path, "/repos/stackrox/stackrox/contents/")
					paths = append(paths, path)
					if tc.stale && path == "FACT_VERSION" {
						http.NotFound(w, r)
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]string{"encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte("1.2.3\n"))})
				default:
					t.Errorf("unexpected GitHub read: %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			pins, err := New(srv.URL, "", srv.Client()).ReadBranchPins(t.Context(), "release", tc.version)
			if !slices.Equal(paths, tc.wantFiles) || (err != nil) != (tc.moving || tc.stale) {
				t.Fatalf("files=%v, error=%v", paths, err)
			}
			if err == nil && (branches != 2 || !pins.Evidence.Fresh() || pins.Head != "verified-head" ||
				pins.CompareVersions(tc.version, map[string]string{"fact": "v1.2.3", "collector": "1.2.3", "scanner": "1.2.3"}) != release.Yes) {
				t.Fatalf("verified pins missing or compare failed: %+v", pins)
			}
		})
	}
}
