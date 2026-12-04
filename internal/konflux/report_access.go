package konflux

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"release-assistant/internal/release"
)

const maxPolicyLog = 8 << 20

var (
	runPathPattern      = regexp.MustCompile(`^/ns/([a-z0-9-]{1,63})/pipelinerun/([a-z0-9-]{1,120})$`)
	resourceNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,252}$`)
	imageDigestPattern  = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
)

type (
	runAccess struct {
		health                  *healthProbe
		token, api, archive     string
		cluster, namespace, run string
	}

	runMetadata struct {
		Name, Namespace string
		Annotations     map[string]string
		Labels          map[string]string
	}

	branchPushRun struct {
		Metadata runMetadata
		Status   struct {
			Results    []struct{ Name, Value string }
			Conditions []struct{ Type, Status string }
		}
	}

	// BranchSnapshot carries the image digests selected by the exact branch push.
	BranchSnapshot struct {
		Images  map[string]string
		Pending bool
	}
)

func (a *Adapter) openRun(ctx context.Context, appID int64, location string) (runAccess, error) {
	u, err := url.Parse(location)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" ||
		u.RawQuery != "" || u.Fragment != "" || !strings.HasPrefix(u.Hostname(), "konflux-ui.apps.") {
		return runAccess{}, errors.New("invalid Konflux PipelineRun link")
	}
	path := runPathPattern.FindStringSubmatch(u.Path)
	if path == nil {
		return runAccess{}, errors.New("invalid Konflux PipelineRun path")
	}
	cluster := strings.TrimPrefix(u.Hostname(), "konflux-ui.apps.")
	host, namespace := "api."+cluster, path[1]
	if a.oc == nil || !a.health.lookups.allows(ctx, appID, host, namespace) {
		return runAccess{}, errors.New("report access is unavailable for this Konflux tenant")
	}
	login := a.oc.current.Load()
	if login == nil || login.host != host {
		return runAccess{}, errors.New("sign in to Konflux to read reports")
	}
	if login.port != "" {
		host = net.JoinHostPort(host, login.port)
	}
	return runAccess{
		health: &a.health, token: login.token, api: "https://" + host,
		archive: "https://tekton-results-tekton-results.apps." + cluster + "/apis/results.tekton.dev/v1alpha2/parents/",
		cluster: cluster, namespace: namespace, run: path[2],
	}, nil
}

func (a runAccess) live(ctx context.Context, apiPath, resource string, dest any) (int, error) {
	return a.health.read(ctx, a.api+apiPath+"/namespaces/"+a.namespace+"/"+resource, a.token, "application/json", dest)
}

func (a runAccess) archived(ctx context.Context, kind, filter string) ([]byte, string, error) {
	filter = fmt.Sprintf(`data_type in ["tekton.dev/v1.%[1]s", "tekton.dev/v1beta1.%[1]s"] && %s`, kind, filter)
	query := url.Values{"filter": {filter}, "page_size": {"10"}}
	var reply struct {
		Records []struct {
			Name string
			Data struct{ Value []byte }
		}
		Next string `json:"next_page_token"`
	}
	if _, err := a.health.read(ctx, a.archive+a.namespace+"/results/-/records?"+query.Encode(), a.token, "application/json", &reply); err != nil {
		return nil, "", err
	}
	if len(reply.Records) != 1 || reply.Next != "" {
		return nil, "", errors.New("expected one matching record in the Konflux archive")
	}
	record := reply.Records[0]
	path := strings.Split(record.Name, "/")
	if len(path) != 5 || path[0] != a.namespace || path[1] != "results" || path[3] != "records" ||
		!resourceNamePattern.MatchString(path[2]) || !resourceNamePattern.MatchString(path[4]) {
		return nil, "", errors.New("invalid Konflux archive path")
	}
	return record.Data.Value, strings.Replace(record.Name, "/records/", "/logs/", 1), nil
}

func (a *Adapter) readBranchPushRun(ctx context.Context, source release.Source, sha string, check release.ValidationCheck) (runAccess, branchPushRun, error) {
	var run branchPushRun
	access, err := a.openRun(ctx, check.AppID, check.DetailsURL)
	if err != nil {
		return access, run, err
	}
	code, err := access.live(ctx, "/apis/tekton.dev/v1", "pipelineruns/"+access.run, &run)
	if code == http.StatusNotFound && access.cluster == kubeArchiveCluster {
		address := "https://" + kubeArchiveHost + pipelineRunPrefix + access.namespace + "/pipelineruns/" + access.run
		_, err = access.health.read(ctx, address, access.token, "application/json", &run)
		if err != nil {
			err = fmt.Errorf("KubeArchive: %w", err)
		}
	} else if code == http.StatusNotFound {
		var data []byte
		data, _, err = access.archived(ctx, "PipelineRun", "data.metadata.name == "+strconv.Quote(access.run))
		if err == nil {
			err = json.Unmarshal(data, &run)
		}
	}
	if err != nil {
		return access, run, fmt.Errorf("read Konflux PipelineRun: %w", err)
	}
	const pac = "pipelinesascode.tekton.dev/"
	annotations := run.Metadata.Annotations
	ref := annotations[pac+"branch"]
	repository := "https://github.com/" + source.Repo
	if run.Metadata.Name != access.run || run.Metadata.Namespace != access.namespace ||
		annotations[pac+"event-type"] != "push" || strings.TrimPrefix(ref, "refs/heads/") != source.Branch ||
		strings.TrimSuffix(annotations[pac+"repo-url"], ".git") != repository || annotations[pac+"sha"] != sha ||
		check.ID <= 0 || annotations[pac+"check-run-id"] != strconv.FormatInt(check.ID, 10) {
		return access, run, errors.New("PipelineRun does not match the release branch push")
	}
	return access, run, nil
}

func (r branchPushRun) outcome() string {
	for _, condition := range r.Status.Conditions {
		if condition.Type == "Succeeded" {
			return condition.Status
		}
	}
	return ""
}

// ReadBranchImageDigest requires a successful branch push that published the expected image.
func (a *Adapter) ReadBranchImageDigest(ctx context.Context, source release.Source, sha string, check release.ValidationCheck, repository string) (string, error) {
	_, run, err := a.readBranchPushRun(ctx, source, sha, check)
	if err != nil {
		return "", err
	}
	if run.outcome() != "True" {
		return "", errors.New("image build did not complete successfully")
	}
	urlResult, digestResult := "IMAGE_URL", "IMAGE_DIGEST"
	if strings.HasPrefix(check.Name, "Red Hat Konflux / retag-") {
		urlResult, digestResult = "RESULTING_URL", "RESULTING_DIGEST"
	}
	var imageURL, digest string
	for _, result := range run.Status.Results {
		switch result.Name {
		case urlResult:
			if imageURL != "" {
				return "", errors.New("image build published multiple output URLs")
			}
			imageURL = result.Value
		case digestResult:
			if digest != "" {
				return "", errors.New("image build published multiple output digests")
			}
			digest = result.Value
		}
	}
	tag, tagged := strings.CutPrefix(imageURL, repository+":")
	if !imageDigestPattern.MatchString(digest) || imageURL != repository+"@"+digest && (!tagged || tag == "" || strings.ContainsAny(tag, ":@/")) {
		return "", errors.New("image build did not publish the expected image and digest")
	}
	return digest, nil
}

// ReadBranchSnapshot verifies the snapshot creator against the GitHub check and branch push.
func (a *Adapter) ReadBranchSnapshot(ctx context.Context, source release.Source, sha string, check release.ValidationCheck) (BranchSnapshot, error) {
	access, run, err := a.readBranchPushRun(ctx, source, sha, check)
	if err != nil {
		return BranchSnapshot{}, err
	}
	outcome := run.outcome()
	if outcome == "Unknown" || outcome == "" && (check.Status == "queued" || check.Status == "in_progress") {
		return BranchSnapshot{Pending: true}, nil
	}
	if outcome != "True" {
		return BranchSnapshot{}, errors.New("snapshot build did not complete successfully")
	}
	var name string
	for _, result := range run.Status.Results {
		if result.Name == "SNAPSHOT_NAME" {
			name = result.Value
		}
	}
	if !resourceNamePattern.MatchString(name) {
		return BranchSnapshot{}, errors.New("snapshot build did not publish a snapshot")
	}
	var snapshot struct {
		Metadata runMetadata
		Spec     struct {
			Components []struct {
				Image string `json:"containerImage"`
			}
		}
	}
	if _, err := access.live(ctx, "/apis/appstudio.redhat.com/v1alpha1", "snapshots/"+name, &snapshot); err != nil {
		return BranchSnapshot{}, fmt.Errorf("read Konflux snapshot: %w", err)
	}
	const sourcePrefix = "pac.test.appstudio.openshift.io/"
	labels := snapshot.Metadata.Labels
	org, repo, _ := strings.Cut(source.Repo, "/")
	if snapshot.Metadata.Name != name || snapshot.Metadata.Namespace != access.namespace ||
		labels["created-by-pipelinerun"] != access.run || labels["acs-style-snapshot"] != "true" ||
		labels[sourcePrefix+"sha"] != sha || labels[sourcePrefix+"url-org"] != org || labels[sourcePrefix+"url-repository"] != repo {
		return BranchSnapshot{}, errors.New("snapshot does not match the release branch push")
	}
	images := make(map[string]string, len(snapshot.Spec.Components))
	for _, component := range snapshot.Spec.Components {
		repository, digest, ok := strings.Cut(component.Image, "@")
		if !ok || digest == "" {
			continue
		}
		if previous, found := images[repository]; found && previous != digest {
			return BranchSnapshot{}, errors.New("snapshot has conflicting digests for an image")
		}
		images[repository] = digest
	}
	return BranchSnapshot{Images: images}, nil
}

// ReadTaskStepLog isolates one step in live or archived Konflux logs.
func (a *Adapter) ReadTaskStepLog(ctx context.Context, appID int64, location, taskName, step string) ([]byte, error) {
	access, err := a.openRun(ctx, appID, location)
	if err != nil {
		return nil, err
	}
	if !resourceNamePattern.MatchString(taskName) || !resourceNamePattern.MatchString(step) {
		return nil, errors.New("invalid Konflux task or step name")
	}
	taskRun := access.run + "-" + taskName
	container := "step-" + step
	var task struct {
		Status struct{ PodName string }
	}
	code, err := access.live(ctx, "/apis/tekton.dev/v1", "taskruns/"+taskRun, &task)
	if err == nil && task.Status.PodName == taskRun+"-pod" {
		log, err := access.readLog(ctx, access.api+"/api/v1/namespaces/"+access.namespace+"/pods/"+task.Status.PodName+"/log?container="+container)
		if err == nil || ctx.Err() != nil {
			return log, err
		}
	} else if err != nil && code != http.StatusNotFound {
		return nil, err
	}
	filter := `data.metadata.labels["tekton.dev/pipelineRun"] == ` + strconv.Quote(access.run) +
		` && data.metadata.labels["tekton.dev/pipelineTask"] == ` + strconv.Quote(taskName)
	data, path, err := access.archived(ctx, "TaskRun", filter)
	if err != nil {
		return nil, err
	}
	var record struct{ Metadata runMetadata }
	if json.Unmarshal(data, &record) != nil || record.Metadata.Name != taskRun ||
		record.Metadata.Namespace != access.namespace ||
		record.Metadata.Labels["tekton.dev/pipelineRun"] != access.run || record.Metadata.Labels["tekton.dev/pipelineTask"] != taskName {
		return nil, errors.New("archived task does not match the Konflux run")
	}
	log, err := access.readLog(ctx, access.archive+path)
	if err != nil {
		return nil, err
	}
	return archivedStepLog(log, container)
}

func (a runAccess) readLog(ctx context.Context, address string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	resp, err := a.health.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("log read returned HTTP %d", resp.StatusCode)
	}
	log, err := io.ReadAll(io.LimitReader(resp.Body, maxPolicyLog+1))
	if err != nil || len(log) > maxPolicyLog {
		return nil, errors.New("could not read complete Konflux log")
	}
	return log, nil
}

func archivedStepLog(log []byte, container string) ([]byte, error) {
	header := []byte(container + " :-\n")
	_, body, found := bytes.Cut(log, append([]byte("\n"), header...))
	if rest, first := bytes.CutPrefix(log, header); first {
		body, found = rest, true
	}
	if !found {
		return nil, errors.New("task step was not found in the Konflux archive log")
	}
	body, _, _ = bytes.Cut(body, []byte("\nstep-"))
	return bytes.TrimSpace(body), nil
}
