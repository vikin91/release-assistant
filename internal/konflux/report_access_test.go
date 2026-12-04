package konflux

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"release-assistant/internal/release"
)

func TestReadBranchSnapshotRequiresExactPush(t *testing.T) {
	const (
		host = "api.stone-prd-rh01.pg1f.p1.openshiftapps.com"
		run  = "create-custom-snapshot-example"
		ns   = "rh-acs-tenant"
	)
	for name, test := range map[string]struct {
		ref, outcome string
		pending      bool
		wantErr      bool
	}{
		"matching branch push":   {"refs/heads/release-4.10", "True", false, false},
		"matching in-flight run": {"release-4.10", "Unknown", true, false},
		"tag on the same commit": {"refs/tags/4.10.12-rc.2", "True", false, true},
		"failed run":             {"release-4.10", "False", false, true},
	} {
		t.Run(name, func(t *testing.T) {
			transport := roundTrip(func(req *http.Request) (*http.Response, error) {
				var body string
				switch req.URL.Path {
				case "/apis/tekton.dev/v1/namespaces/" + ns + "/pipelineruns/" + run:
					body = fmt.Sprintf(`{"metadata":{"name":%q,"namespace":%q,"annotations":{
						"pipelinesascode.tekton.dev/repo-url":"https://github.com/stackrox/stackrox",
						"pipelinesascode.tekton.dev/branch":%q,"pipelinesascode.tekton.dev/event-type":"push",
						"pipelinesascode.tekton.dev/sha":"head","pipelinesascode.tekton.dev/check-run-id":"42"}},
						"status":{"conditions":[{"type":"Succeeded","status":%q}],"results":[{"name":"SNAPSHOT_NAME","value":"snapshot"}]}}`,
						run, ns, test.ref, test.outcome)
				case "/apis/appstudio.redhat.com/v1alpha1/namespaces/" + ns + "/snapshots/snapshot":
					if test.wantErr || test.pending {
						t.Fatal("snapshot read should follow verification of a completed branch push")
					}
					body = fmt.Sprintf(`{"metadata":{"name":"snapshot","namespace":%q,"labels":{
						"acs-style-snapshot":"true","created-by-pipelinerun":%q,"pac.test.appstudio.openshift.io/sha":"head",
						"pac.test.appstudio.openshift.io/url-org":"stackrox","pac.test.appstudio.openshift.io/url-repository":"stackrox"}},
						"spec":{"components":[{"containerImage":"quay.io/rhacs-eng/release-main@sha256:verified"}]}}`, ns, run)
				default:
					t.Fatalf("unexpected API path %s", req.URL.Path)
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
			})
			credentials := &ocCredentials{}
			credentials.current.Store(&ocLogin{host: host, token: "fixture-token"})
			adapter := New(Config{
				oc: credentials, lookups: Lookups{konfluxLookup{appID: 42, host: host, namespace: ns}: {}},
				HTTPClient: &http.Client{Transport: transport},
			})
			source := release.Source{Repo: "stackrox/stackrox", Branch: "release-4.10"}
			check := release.ValidationCheck{
				ID: 42, AppID: 42,
				DetailsURL: "https://konflux-ui.apps." + strings.TrimPrefix(host, "api.") + "/ns/" + ns + "/pipelinerun/" + run,
			}
			snapshot, err := adapter.ReadBranchSnapshot(t.Context(), source, "head", check)
			if (err != nil) != test.wantErr || snapshot.Pending != test.pending {
				t.Fatalf("snapshot pending=%v, error=%v", snapshot.Pending, err)
			}
			if err == nil && !test.pending && snapshot.Images["quay.io/rhacs-eng/release-main"] != "sha256:verified" {
				t.Fatalf("missing digest from verified snapshot: %+v", snapshot)
			}
		})
	}
}

func TestArchivedStepLogIgnoresOtherSteps(t *testing.T) {
	log := "step-reduce :-\n{\"components\":[]}\n\nstep-report-json :-\n{\"result\":\"wanted\"}\n\nstep-summary :-\nignore"
	got, err := archivedStepLog([]byte(log), "step-report-json")
	if err != nil || string(got) != `{"result":"wanted"}` {
		t.Fatalf("step log = %q, err = %v", got, err)
	}
}

func TestReadBranchImageDigestRequiresMatchingSuccessfulRun(t *testing.T) {
	const (
		host       = "api.stone-prd-rh01.pg1f.p1.openshiftapps.com"
		ns         = "rh-acs-tenant"
		repository = "quay.io/rhacs-eng/release-main"
	)
	digest := "sha256:" + strings.Repeat("a", 64)
	for name, test := range map[string]struct {
		job, branch, revision, outcome, imageURL, outputPrefix string
		checkID                                                int64
		wantDigest                                             bool
	}{
		"successful push": {
			"main-on-push", "release-4.10", "head", "True", repository + ":commit-tag", "IMAGE_", 42, true,
		},
		"successful archived retag": {
			"retag-main", "refs/heads/release-4.10", "head", "True", repository + "@" + digest, "RESULTING_", 42, true,
		},
		"tag on same commit": {
			"main-on-push", "refs/tags/4.10.12-rc.2", "head", "True", repository + ":commit-tag", "IMAGE_", 42, false,
		},
		"wrong commit": {
			"main-on-push", "release-4.10", "other", "True", repository + ":commit-tag", "IMAGE_", 42, false,
		},
		"wrong check attempt": {
			"main-on-push", "release-4.10", "head", "True", repository + ":commit-tag", "IMAGE_", 43, false,
		},
		"wrong image repository": {
			"main-on-push", "release-4.10", "head", "True", repository + "-other:commit-tag", "IMAGE_", 42, false,
		},
		"wrong URL digest": {
			"main-on-push", "release-4.10", "head", "True", repository + "@sha256:" + strings.Repeat("b", 64), "IMAGE_", 42, false,
		},
		"failed push with outputs": {
			"main-on-push", "release-4.10", "head", "False", repository + ":commit-tag", "IMAGE_", 42, false,
		},
	} {
		t.Run(name, func(t *testing.T) {
			run := test.job + "-example"
			transport := roundTrip(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path != "/apis/tekton.dev/v1/namespaces/"+ns+"/pipelineruns/"+run {
					t.Fatalf("unexpected API path %s", req.URL.Path)
				}
				if req.URL.Host == host && test.job == "retag-main" {
					return &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody, Request: req}, nil
				}
				wantHost := host
				if test.job == "retag-main" {
					wantHost = kubeArchiveHost
				}
				if req.URL.Host != wantHost {
					t.Fatalf("unexpected PipelineRun host %s, want %s", req.URL.Host, wantHost)
				}
				body := fmt.Sprintf(`{"metadata":{"name":%q,"namespace":%q,"annotations":{
					"pipelinesascode.tekton.dev/repo-url":"https://github.com/stackrox/stackrox",
					"pipelinesascode.tekton.dev/branch":%q,"pipelinesascode.tekton.dev/event-type":"push",
					"pipelinesascode.tekton.dev/sha":%q,"pipelinesascode.tekton.dev/check-run-id":"%d"}},
					"status":{"conditions":[{"type":"Succeeded","status":%q}],"results":[{"name":%q,"value":%q},{"name":%q,"value":%q}]}}`,
					run, ns, test.branch, test.revision, test.checkID, test.outcome,
					test.outputPrefix+"URL", test.imageURL, test.outputPrefix+"DIGEST", digest)
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
			})
			credentials := &ocCredentials{}
			credentials.current.Store(&ocLogin{host: host, token: "fixture-token"})
			adapter := New(Config{
				oc: credentials, lookups: Lookups{konfluxLookup{appID: 42, host: host, namespace: ns}: {}},
				HTTPClient: &http.Client{Transport: transport},
			})
			source := release.Source{Repo: "stackrox/stackrox", Branch: "release-4.10"}
			check := release.ValidationCheck{
				ID: 42, AppID: 42, Check: release.Check{Name: "Red Hat Konflux / " + test.job},
				DetailsURL: "https://konflux-ui.apps." + strings.TrimPrefix(host, "api.") + "/ns/" + ns + "/pipelinerun/" + run,
			}
			got, err := adapter.ReadBranchImageDigest(t.Context(), source, "head", check, repository)
			if test.wantDigest && (err != nil || got != digest) || !test.wantDigest && (err == nil || got != "") {
				t.Fatalf("got digest %q, err=%v, want verified digest=%v", got, err, test.wantDigest)
			}
		})
	}
}
