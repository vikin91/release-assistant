package images

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestReadKonfluxScanChecksSubjectAndReportDigest(t *testing.T) {
	const prefix = "/v2/rhacs-eng/release-main"
	const report = `{"roxctl_new":[{"cve":"CVE-fixture","severity":"IMPORTANT_VULNERABILITY_SEVERITY","fixedBy":"2","components":[{"component":"sqlite","version":"1"}]},{"cve":"CVE-unknown","severity":"","components":[{"component":"openssl","version":"1"}]}]}`
	digest := func(body string) string { return fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(body))) }
	layer := digest(report)
	image := `{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"` + layer + `","size":1},"layers":[]}`
	subject := digest(image)
	for name, test := range map[string]struct {
		reportSubject, reportBody string
		wantErr                   bool
	}{
		"verified scan":      {subject, report, false},
		"wrong subject":      {layer, report, true},
		"wrong report bytes": {subject, `{"roxctl_new":[]}`, true},
	} {
		t.Run(name, func(t *testing.T) {
			artifact := fmt.Sprintf(`{"schemaVersion":2,"artifactType":%q,"subject":{"digest":%q},"layers":[{"mediaType":%q,"digest":%q,"size":%d}]}`,
				roxReportType, test.reportSubject, roxReportType, layer, len(report))
			artifactDigest := digest(artifact)
			transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
				var body string
				switch request.URL.Path {
				case prefix + "/manifests/" + subject:
					body = image
				case prefix + "/referrers/" + subject:
					if request.URL.Query().Get("artifactType") != roxReportType {
						t.Fatalf("artifact filter was not encoded correctly: %s", request.URL)
					}
					body = fmt.Sprintf(`{"schemaVersion":2,"manifests":[{"artifactType":%q,"digest":%q}]}`, roxReportType, artifactDigest)
				case prefix + "/manifests/" + artifactDigest:
					body = artifact
				case prefix + "/blobs/" + layer:
					body = test.reportBody
				default:
					t.Fatalf("unexpected registry request: %s", request.URL)
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Request: request}, nil
			})
			scanner := New(&http.Client{Transport: transport}, "", "")
			findings, err := scanner.ReadKonfluxScan(t.Context(), "quay.io/rhacs-eng/release-main@"+subject)
			if (err != nil) != test.wantErr {
				t.Fatalf("scan error = %v, want error %v", err, test.wantErr)
			}
			if !test.wantErr && (len(findings) != 2 || findings[0].Package != "sqlite" || findings[0].Fixed != "2" ||
				findings[0].CVSS != nil || findings[0].ConformaOnly || findings[1].Severity != "Unknown") {
				t.Fatalf("not an unscored primary finding: %+v", findings)
			}
		})
	}
}

func TestVerifyKonfluxImageDigestReadsOnlyVerifiedManifest(t *testing.T) {
	const repository = "quay.io/rhacs-eng/release-main"
	layer := "sha256:" + strings.Repeat("b", 64)
	image := `{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"` + layer + `","size":1},"layers":[]}`
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(image)))
	registry := New(&http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		if !strings.HasPrefix(request.URL.Path, "/v2/rhacs-eng/release-main/manifests/") {
			t.Fatalf("unexpected request during manifest verification: %s", request.URL)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(image)), Request: request}, nil
	})}, "", "")
	if err := registry.VerifyKonfluxImageDigest(t.Context(), repository+"@"+digest); err != nil {
		t.Fatal(err)
	}
	if err := registry.VerifyKonfluxImageDigest(t.Context(), repository+"@"+layer); err == nil {
		t.Fatal("digest mismatch must fail verification")
	}
}
