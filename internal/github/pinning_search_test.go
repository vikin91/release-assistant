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
			srv := newFakeServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("search attempted %s %s", r.Method, r.URL)
				}
				var body any
				switch r.URL.Path {
				case "/repos/stackrox/stackrox/pulls":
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
					if !strings.HasPrefix(r.URL.Path, "/repos/example/stackrox/contents/") ||
						!slices.Contains([]string{"first-head", "second-head"}, r.URL.Query().Get("ref")) {
						t.Errorf("unexpected GitHub read: %s", r.URL)
						http.NotFound(w, r)
						return
					}
					body = map[string]string{"encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte("1.2.3\n"))}
				}
				if err := json.NewEncoder(w).Encode(body); err != nil {
					t.Error(err)
				}
			}))
			defer srv.Close()
			matches, err := New(srv.URL, "", srv.Client()).FindPinningPRs(t.Context(), source, tc.version)
			if (err != nil) != (tc.moved || tc.filesError) {
				t.Fatalf("unexpected search error %v", err)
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
	srv := newFakeServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/stackrox/stackrox/pulls" {
			t.Errorf("unexpected GitHub read: %s", r.URL)
		}
		fmt.Fprint(w, `[]`)
	}))
	defer srv.Close()
	matches, err := New(srv.URL, "", srv.Client()).FindPinningPRs(t.Context(), (release.Config{Branch: "release-5.0"}).ACS(), "5.0.1")
	if err != nil || len(matches) != 0 {
		t.Fatalf("matches=%v, error=%v", matches, err)
	}
}
