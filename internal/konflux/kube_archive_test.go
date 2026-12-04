package konflux

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"release-assistant/internal/release"
)

func TestPlanUsesKubeArchiveAfterLivePipelineRun404(t *testing.T) {
	const (
		liveHost = "api." + kubeArchiveCluster
		runPath  = pipelineRunPrefix + "rh-acs-tenant/pipelineruns/fact-on-push-example"
	)
	for name, tc := range map[string]struct {
		live, archive int
		ref, checkID  string
		status        string
		verified      bool
		wantError     bool
	}{
		"should keep a running build on the live API": {
			live: http.StatusOK, status: "in_progress", ref: "refs/tags/0.3.77", checkID: "17", verified: true,
		},
		"should verify the archived tag build and offer a retry": {
			live: http.StatusNotFound, archive: http.StatusOK, ref: "refs/tags/0.3.77", checkID: "17", verified: true,
		},
		"should exclude the archived branch build on the same commit": {
			live: http.StatusNotFound, archive: http.StatusOK, ref: "release-0.3", checkID: "17",
		},
		"should reject an archived run for a different check ID": {
			live: http.StatusNotFound, archive: http.StatusOK, ref: "refs/tags/0.3.77", checkID: "18", wantError: true,
		},
		"should report both live and archived runs missing": {
			live: http.StatusNotFound, archive: http.StatusNotFound, wantError: true,
		},
		"should report an unavailable archive": {
			live: http.StatusNotFound, archive: http.StatusServiceUnavailable, wantError: true,
		},
		"should keep permission errors distinct from missing runs": {
			live: http.StatusForbidden, wantError: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			var hosts []string
			client := &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
				status, body := http.StatusOK, `{"sha":"head"}`
				switch req.URL.Host {
				case "api.github.com":
					if strings.HasSuffix(req.URL.Path, "/check-runs") {
						checkStatus, conclusion := tc.status, ""
						if checkStatus == "" {
							checkStatus, conclusion = "completed", "failure"
						}
						body = fmt.Sprintf(`{"check_runs":[{"id":17,"name":"Red Hat Konflux / fact-on-push","app":{"id":296509},"status":%q,"conclusion":%q,"details_url":"https://konflux-ui.apps.%s/ns/rh-acs-tenant/pipelinerun/fact-on-push-example"}]}`,
							checkStatus, conclusion, kubeArchiveCluster)
					}
				case liveHost, kubeArchiveHost:
					hosts = append(hosts, req.URL.Host)
					if req.Method != http.MethodGet || req.URL.Path != runPath || req.URL.RawQuery != "" ||
						req.Header.Get("Authorization") != "Bearer fixture-token" {
						t.Errorf("unexpected PipelineRun request %s %s", req.Method, req.URL)
					}
					status = tc.live
					if req.URL.Host == kubeArchiveHost {
						status = tc.archive
					}
					body = fmt.Sprintf(`{"metadata":{"uid":"run-uid","name":"fact-on-push-example","namespace":"rh-acs-tenant","annotations":{
						"pipelinesascode.tekton.dev/check-run-id":%q,"pipelinesascode.tekton.dev/branch":%q,
						"pipelinesascode.tekton.dev/sha":"head","pipelinesascode.tekton.dev/event-type":"push",
						"pipelinesascode.tekton.dev/repo-url":"https://github.com/stackrox/fact"}}}`, tc.checkID, tc.ref)
				default:
					t.Errorf("unexpected request to %s", req.URL)
					status = http.StatusNotFound
				}
				return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
			})}
			adapter := New(Config{HTTPClient: client, KonfluxToken: func(context.Context, string) (string, error) {
				return "fixture-token", nil
			}})
			plan, err := adapter.Plan(t.Context(), release.Target{Repo: "stackrox/fact", Tag: "0.3.77"})
			wantHosts := []string{liveHost}
			if tc.archive != 0 {
				wantHosts = append(wantHosts, kubeArchiveHost)
			}
			if !slices.Equal(hosts, wantHosts) || (err != nil) != tc.wantError {
				t.Fatalf("got endpoints %v and error %v, want endpoints %v and error=%v", hosts, err, wantHosts, tc.wantError)
			}
			if got := len(plan.Runs) == 1 && plan.Runs[0].ID == "17"; got != tc.verified {
				t.Fatalf("verified=%v, want %v, runs: %+v", got, tc.verified, plan.Runs)
			}
			wantRetry := tc.verified && tc.status == ""
			if (len(plan.Proposals) != 0) != wantRetry {
				t.Fatalf("want retry=%v, proposals: %+v", wantRetry, plan.Proposals)
			}
			if tc.archive == http.StatusServiceUnavailable && !plan.KonfluxAPIUnavailable {
				t.Fatal("archive outage was not recorded")
			}
		})
	}
}
