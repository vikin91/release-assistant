package konflux

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
)

const (
	kubeArchiveCluster = "stone-prd-rh01.pg1f.p1.openshiftapps.com"
	kubeArchiveHost    = "kubearchive-api-server-product-kubearchive.apps." + kubeArchiveCluster
	pipelineRunPrefix  = "/apis/tekton.dev/v1/namespaces/"
	archiveQueryPrefix = "/apis/results.tekton.dev/v1alpha2/parents/"
	pipelineRunFilter  = `data_type in ["tekton.dev/v1.PipelineRun", "tekton.dev/v1beta1.PipelineRun"] && data.metadata.name == "`
)

var pipelineRunAPIPath = regexp.MustCompile(`^` + pipelineRunPrefix + `[a-z0-9-]+/pipelineruns/[a-z0-9-]+$`)

// pipelineRunArchiveQuery recognizes Konflux Retest's lookup for a single PipelineRun.
// TaskRun and log queries use their own archive API.
func pipelineRunArchiveQuery(req *http.Request) string {
	if req.Method != http.MethodGet || req.URL.Scheme != "https" ||
		req.URL.Host != "tekton-results-tekton-results.apps."+kubeArchiveCluster {
		return ""
	}
	path, ok := strings.CutPrefix(req.URL.Path, archiveQueryPrefix)
	if !ok {
		return ""
	}
	namespace, ok := strings.CutSuffix(path, "/results/-/records")
	if !ok {
		return ""
	}
	filter, ok := strings.CutPrefix(req.URL.Query().Get("filter"), pipelineRunFilter)
	if !ok {
		return ""
	}
	run, ok := strings.CutSuffix(filter, `"`)
	if !ok || !resourceNamePattern.MatchString(namespace) || !resourceNamePattern.MatchString(run) {
		return ""
	}
	return pipelineRunPrefix + namespace + "/pipelineruns/" + run
}

// readKubeArchiveRecord wraps the archived object in Konflux Retest's HTTP format
// so the library can verify the check ID, revision, and ref on the original object.
func (t *readBackoff) readKubeArchiveRecord(req *http.Request, path string) (*http.Response, error) {
	archive := req.Clone(req.Context())
	archive.Host = kubeArchiveHost
	archive.URL.Host, archive.URL.Path = kubeArchiveHost, path
	archive.URL.RawQuery, archive.URL.RawPath = "", ""
	archive.Header.Set("Accept", "application/json")
	resp, err := t.roundTrip(archive)
	if err != nil || resp.StatusCode != http.StatusOK {
		return resp, err
	}
	defer resp.Body.Close()
	const limit = 8 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if len(data) > limit {
		return nil, errors.New("KubeArchive PipelineRun response exceeds size limit")
	}
	type record struct {
		Data struct {
			Value []byte `json:"value"`
		} `json:"data"`
	}
	var entry record
	entry.Data.Value = data
	body, err := json.Marshal(struct {
		Records []record `json:"records"`
	}{Records: []record{entry}})
	if err != nil {
		return nil, err
	}
	return &http.Response{
		StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(bytes.NewReader(body)), ContentLength: int64(len(body)), Request: req,
	}, nil
}
