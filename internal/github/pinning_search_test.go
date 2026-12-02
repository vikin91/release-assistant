package github

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"release-assistant/internal/app"
	"release-assistant/internal/release"
)

func TestFindPinningPRs(t *testing.T) {
	for name, tc := range map[string]struct {
		version           string
		want              []int
		moved, filesError bool
	}{
		"ACS 5 finds Fact changes":                {version: "5.0.1", want: []int{42}},
		"ACS 4 also finds renamed Scanner files":  {version: "4.11.1", want: []int{42, 43}},
		"moving head is not verified":             {version: "5.0.1", moved: true},
		"partial search preserves verified match": {version: "5.0.1", filesError: true, want: []int{42}},
	} {
		t.Run(name, func(t *testing.T) {
			source := (release.Config{Branch: "release-example"}).ACS()
			pr := func(number int, head string) prResponse {
				item := prResponse{Number: number, Title: "Update component versions", State: "open", ChangedFiles: new(1)}
				item.Base.Ref, item.Base.SHA = source.Branch, "branch-head"
				item.Head.SHA, item.Head.Ref, item.Head.Repo.FullName = head, "dev/pins", "example/stackrox"
				return item
			}
			listReads := 0
			srv := newFakeServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("search attempted %s %s", r.Method, r.URL)
				}
				var body any
				switch r.URL.Path {
				case "/repos/stackrox/stackrox/branches/" + source.Branch:
					body = map[string]any{"commit": map[string]string{"sha": "branch-head"}}
				case "/repos/stackrox/stackrox/pulls":
					listReads++
					if r.URL.Query().Get("base") != source.Branch || r.URL.Query().Get("state") != "open" {
						t.Errorf("search request was not scoped to the open release PRs: %s", r.URL)
					}
					body = []prResponse{pr(42, "first-head"), pr(43, "second-head")}
				case "/repos/stackrox/stackrox/pulls/42/files":
					body = []map[string]string{{"filename": "FACT_VERSION"}}
				case "/repos/stackrox/stackrox/pulls/43/files":
					if tc.filesError {
						http.Error(w, "unavailable", http.StatusForbidden)
						return
					}
					body = []map[string]string{{"filename": "old-scanner-version", "previous_filename": "SCANNER_VERSION"}}
				case "/repos/stackrox/stackrox/pulls/42":
					head := "first-head"
					if tc.moved {
						head = "new-head"
					}
					body = pr(42, head)
				case "/repos/stackrox/stackrox/pulls/43":
					body = pr(43, "second-head")
				default:
					branch := strings.HasPrefix(r.URL.Path, "/repos/stackrox/stackrox/contents/") && r.URL.Query().Get("ref") == "branch-head"
					pull := strings.HasPrefix(r.URL.Path, "/repos/example/stackrox/contents/") &&
						slices.Contains([]string{"first-head", "second-head"}, r.URL.Query().Get("ref"))
					if !branch && !pull {
						t.Errorf("unexpected GitHub read: %s", r.URL)
						http.NotFound(w, r)
						return
					}
					pin := "1.2.3\n"
					if branch {
						pin = "1.2.2\n"
					}
					body = map[string]string{"encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte(pin))}
				}
				if err := json.NewEncoder(w).Encode(body); err != nil {
					t.Error(err)
				}
			}))
			defer srv.Close()
			var matches []release.PinningPRMatch
			var searchErr error
			repo, err := New(srv.URL, "", srv.Client()).Discover(t.Context(), app.DiscoveryRequest{
				Source: source, Version: tc.version, Scope: app.ReadPRs | app.ReadPins,
				PinningSearch: func(found []release.PinningPRMatch, err error) { matches, searchErr = found, err },
			})
			if err != nil || listReads != 1 || !repo.PRListEvidence.Fresh() || len(repo.PRs) != 2 ||
				!repo.HasCurrentPins() || repo.Pins.Versions["fact"] != "1.2.2" {
				t.Fatalf("ordinary repo observations are incomplete: %+v, error %v, list reads %d", repo, err, listReads)
			}
			if tc.moved && repo.PRs[0].SHA != "new-head" {
				t.Fatalf("ordinary PR list did not get the newer head: %+v", repo.PRs[0])
			}
			if (searchErr != nil) != (tc.moved || tc.filesError) {
				t.Fatalf("unexpected search error %v", searchErr)
			}
			var numbers []int
			for _, match := range matches {
				numbers = append(numbers, match.Number)
				if match.Head == "" || match.Pins.Head != match.Head || !match.Pins.Evidence.Fresh() {
					t.Errorf("match has no verified pins: %+v", match)
				}
			}
			if !slices.Equal(numbers, tc.want) {
				t.Fatalf("search matches = %v, want %v", numbers, tc.want)
			}
		})
	}
}

func TestFindPinningPRsCompletesWithNoOpenPRs(t *testing.T) {
	source := (release.Config{Branch: "release-5.0"}).ACS()
	srv := newFakeServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/stackrox/stackrox/pulls":
			fmt.Fprint(w, `[]`)
		case "/repos/stackrox/stackrox/branches/" + source.Branch:
			fmt.Fprint(w, `{"commit":{"sha":"branch-head"}}`)
		default:
			t.Errorf("unexpected GitHub read: %s", r.URL)
		}
	}))
	defer srv.Close()
	checked := false
	_, err := New(srv.URL, "", srv.Client()).Discover(t.Context(), app.DiscoveryRequest{
		Source: source, Version: "5.0.1", Scope: app.ReadPRs,
		PinningSearch: func(matches []release.PinningPRMatch, err error) {
			checked = true
			if err != nil || len(matches) != 0 {
				t.Fatalf("matches=%v, error=%v", matches, err)
			}
		},
	})
	if err != nil || !checked {
		t.Fatalf("empty search not completed: %v", err)
	}
}
