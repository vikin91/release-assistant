package github

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"release-assistant/internal/release"
)

func TestReadComponentTagRange(t *testing.T) {
	for name, tc := range map[string]struct {
		comparison string
		numbers    []int
		ahead      int
		known      bool
		direct     bool
		wantError  bool
	}{
		"only PRs merged into the branch within the range": {
			comparison: `{"status":"ahead","ahead_by":3,"commits":[{"sha":"first"},{"sha":"second"},{"sha":"head","commit":{"message":"Direct change\nDescription"}}]}`,
			numbers:    []int{11, 14},
			ahead:      3,
			known:      true,
			direct:     true,
		},
		"comparison is incomplete": {
			comparison: `{"status":"ahead","ahead_by":2,"commits":[{"sha":"first"}]}`,
			numbers:    []int{11},
			ahead:      2,
			known:      true,
			wantError:  true,
		},
		"tag and branch differ in ref name only": {comparison: `{"status":"identical","ahead_by":0}`, known: true},
		"tag and branch diverged":                {comparison: `{"status":"diverged","ahead_by":2}`, wantError: true},
	} {
		t.Run(name, func(t *testing.T) {
			announced := false
			client := New("https://api.github.test", "", &http.Client{Transport: fakeTransport{handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				path := strings.TrimPrefix(r.URL.Path, "/repos/acme/collector")
				if strings.HasSuffix(path, "/pulls") && !announced {
					t.Error("PR lookup started before the comparison was published")
				}
				switch path {
				case "/compare/selected...head":
					fmt.Fprint(w, tc.comparison)
				case "/commits/first/pulls":
					fmt.Fprint(w, `[
						{"number":11,"merge_commit_sha":"first","base":{"ref":"release-3.24"},"merged_at":"2026-11-17T12:00:00Z"},
						{"number":12,"merge_commit_sha":"later","base":{"ref":"release-3.24"},"merged_at":"2026-11-18T12:00:00Z"},
						{"number":13,"merge_commit_sha":"first","base":{"ref":"release-3.25"},"merged_at":"2026-11-17T12:00:00Z"}
					]`)
				case "/commits/second/pulls":
					fmt.Fprint(w, `[
						{"number":11,"merge_commit_sha":"first","base":{"ref":"release-3.24"},"merged_at":"2026-11-17T12:00:00Z"},
						{"number":14,"merge_commit_sha":"second","base":{"ref":"release-3.24"},"merged_at":"2026-11-17T12:00:00Z"},
						{"number":15,"merge_commit_sha":"second","base":{"ref":"release-3.24"}}
					]`)
				case "/commits/head/pulls":
					fmt.Fprint(w, `[]`)
				default:
					t.Errorf("unexpected request %s", r.URL)
					w.WriteHeader(http.StatusNotFound)
				}
			})}})
			source := release.Source{Name: "collector", Repo: "acme/collector", Branch: "release-3.24", Stream: "3.24"}
			result, err := client.ReadComponentTagRange(t.Context(), source, "selected", "head", func(progress release.CommitRange) {
				announced = true
				if progress.Ahead != tc.ahead || progress.CompareURL == "" || len(progress.PRs) != 0 {
					t.Errorf("unexpected comparison progress: %+v", progress)
				}
			})
			if announced != (tc.ahead > 0) {
				t.Errorf("comparison progress announced = %t with %d verified commits", announced, tc.ahead)
			}
			var numbers []int
			for _, pr := range result.PRs {
				numbers = append(numbers, pr.Number)
			}
			if (err != nil) != tc.wantError || !slices.Equal(numbers, tc.numbers) {
				t.Fatalf("PR numbers = %v, error = %v", numbers, err)
			}
			if result.Ahead != tc.ahead || (result.CompareURL != "") != tc.known {
				t.Fatalf("comparison evidence = %+v", result)
			}
			wantDirect := []release.CandidateCommit(nil)
			if tc.direct {
				wantDirect = []release.CandidateCommit{{SHA: "head", Subject: "Direct change", URL: "https://github.com/acme/collector/commit/head"}}
			}
			if !slices.Equal(result.CommitsWithoutPR, wantDirect) {
				t.Fatalf("commits without PR = %+v, want %+v", result.CommitsWithoutPR, wantDirect)
			}
		})
	}
}
