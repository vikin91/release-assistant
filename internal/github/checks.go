package github

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"release-assistant/internal/release"
)

type (
	commitCheckRun struct {
		ID         int64  `json:"id"`
		Name       string `json:"name"`
		Status     string `json:"status"`
		Conclusion string `json:"conclusion"`
		URL        string `json:"html_url"`
		HeadSHA    string `json:"head_sha"`
		DetailsURL string `json:"details_url"`
		Output     struct{ Title, Summary, Text string }
		App        struct {
			ID   int64  `json:"id"`
			Slug string `json:"slug"`
		} `json:"app"`
		Suite struct {
			ID int64 `json:"id"`
		} `json:"check_suite"`
	}
	commitStatus struct {
		ID          int64  `json:"id"`
		Context     string `json:"context"`
		State       string `json:"state"`
		URL         string `json:"target_url"`
		Description string `json:"description"`
		Creator     struct {
			ID    int64  `json:"id"`
			Login string `json:"login"`
		} `json:"creator"`
	}
	workflowRun struct {
		ID         int64  `json:"id"`
		Name       string `json:"name"`
		Path       string `json:"path"`
		WorkflowID int64  `json:"workflow_id"`
		SuiteID    int64  `json:"check_suite_id"`
		SHA        string `json:"head_sha"`
		Event      string `json:"event"`
		Ref        string `json:"head_branch"`
		Attempt    int    `json:"run_attempt"`
		Status     string
	}
)

func (run commitCheckRun) check(token string) release.Check {
	check := release.Check{Name: run.Name, Status: run.Status, Conclusion: run.Conclusion, URL: run.URL}
	if check.Result() == release.No {
		check.Diagnostic = safeGitHubText(cmp.Or(strings.TrimSpace(run.Output.Summary), run.Output.Title), token)
	}
	return check
}

func (status commitStatus) check(token string) release.Check {
	check := release.Check{Name: status.Context, Status: status.State, URL: status.URL}
	if check.Result() == release.No {
		check.Diagnostic = safeGitHubText(status.Description, token)
	}
	return check
}

func (c *Client) readCommitCheckRuns(ctx context.Context, repo, sha string) ([]commitCheckRun, error) {
	return c.listCommitCheckRuns(ctx, repo, sha, "latest")
}

func (c *Client) listCommitCheckRuns(ctx context.Context, repo, sha, filter string) ([]commitCheckRun, error) {
	var runs []commitCheckRun
	for page := 1; page <= maxPages; page++ {
		var response struct {
			Total int              `json:"total_count"`
			Runs  []commitCheckRun `json:"check_runs"`
		}
		endpoint := fmt.Sprintf("%s/commits/%s/check-runs?filter=%s&per_page=100&page=%d",
			repoPath(repo), segment(sha), filter, page)
		if err := c.get(ctx, endpoint, &response); err != nil {
			return runs, err
		}
		runs = append(runs, response.Runs...)
		if page*100 >= response.Total {
			return runs, nil
		}
	}
	return runs, fmt.Errorf("GitHub check run pagination limit reached")
}

func (c *Client) readCommitStatuses(ctx context.Context, repo, sha string) ([]commitStatus, error) {
	var statuses []commitStatus
	err := c.pages(ctx, repoPath(repo)+"/commits/"+segment(sha)+"/statuses", func(raw json.RawMessage) error {
		var status commitStatus
		if err := json.Unmarshal(raw, &status); err != nil {
			return fmt.Errorf("malformed commit status")
		}
		statuses = append(statuses, status)
		return nil
	})
	return statuses, err
}

func (c *Client) readCommitWorkflows(ctx context.Context, repo, sha string) (map[int64]workflowRun, error) {
	workflows := make(map[int64]workflowRun)
	// Search filters on the Actions REST endpoint cap results at 1,000 runs.
	for page := 1; page <= 10; page++ {
		var response struct {
			Total int           `json:"total_count"`
			Runs  []workflowRun `json:"workflow_runs"`
		}
		endpoint := fmt.Sprintf("%s/actions/runs?head_sha=%s&per_page=100&page=%d", repoPath(repo), url.QueryEscape(sha), page)
		if err := c.get(ctx, endpoint, &response); err != nil {
			return workflows, err
		}
		for _, run := range response.Runs {
			if run.SHA == sha && run.SuiteID > 0 && run.ID > workflows[run.SuiteID].ID {
				workflows[run.SuiteID] = run
			}
		}
		if page*100 >= response.Total && response.Total < 1000 {
			return workflows, nil
		}
	}
	return workflows, fmt.Errorf("GitHub workflow run search limit reached")
}

// ReadTagChecks reads the tagged commit's checks and joins Actions runs by check suite.
// Commit statuses without a verified workflow remain useful as commit-scoped evidence.
func (c *Client) ReadTagChecks(ctx context.Context, target release.Target) (release.Validation, error) {
	result := release.Validation{Evidence: release.Evidence{At: time.Now()}}
	if target.Tag == "" || !target.Valid() {
		result.Evidence.Error = "The tagged commit could not be identified."
		return result, errors.New(result.Evidence.Error)
	}
	var commit struct {
		SHA string `json:"sha"`
	}
	if err := c.get(ctx, repoPath(target.Repo)+"/commits/"+segment("refs/tags/"+target.Tag), &commit); err != nil {
		result.Evidence.Error = "Tag: " + requestProblem(err)
		return result, err
	}
	sha := commit.SHA
	if !release.ValidRef(sha) {
		result.Evidence.Error = "GitHub did not return the tagged commit."
		return result, errors.New(result.Evidence.Error)
	}
	result.SHA = sha
	base := "https://github.com/" + target.Repo
	result.Evidence.URL = base + "/commit/" + segment(sha) + "/checks"
	_, _, _, finalTag := release.Version(target.Tag)
	finalTag = finalTag && target.Repo == "stackrox/stackrox"
	filter := "latest"
	if finalTag {
		filter = "all"
	}
	runs, checkErr := c.listCommitCheckRuns(ctx, target.Repo, sha, filter)
	statuses, statusErr := c.readCommitStatuses(ctx, target.Repo, sha)
	var workflows map[int64]workflowRun
	var workflowErr error
	if slices.ContainsFunc(runs, func(run commitCheckRun) bool { return run.App.Slug == "github-actions" && run.Suite.ID > 0 }) {
		workflows, workflowErr = c.readCommitWorkflows(ctx, target.Repo, sha)
	}
	for _, resultError := range []struct {
		source string
		err    error
	}{{"Check runs", checkErr}, {"Commit statuses", statusErr}, {"Workflow triggers", workflowErr}} {
		if resultError.err != nil {
			result.Evidence.Error = strings.TrimSpace(result.Evidence.Error + " " + resultError.source + ": " + requestProblem(resultError.err))
		}
	}
	result.Evidence.Known = result.Evidence.Error == ""
	result.Checks = c.validationChecks(runs, statuses, workflows, sha, base, result.Evidence.URL)
	if finalTag {
		c.attachWorkflowAttempts(ctx, target, result.Checks, workflows)
	}
	for _, workflow := range workflows {
		path, _, _ := strings.Cut(workflow.Path, "@")
		if path == ".github/workflows/scan-image-vulnerabilities.yaml" && workflow.Event == "push" &&
			workflow.Ref == target.Tag && workflow.SHA == sha && workflow.ID > result.ScanWorkflow.ID {
			result.ScanWorkflow = release.RCScanWorkflow{ID: workflow.ID, Status: workflow.Status}
		}
	}
	return result, errors.Join(checkErr, statusErr, workflowErr)
}

func (c *Client) validationChecks(runs []commitCheckRun, statuses []commitStatus, workflows map[int64]workflowRun, sha, base, checksURL string) []release.ValidationCheck {
	type checkKey struct {
		name, app, event, ref string
		scope, appID          int64
	}
	latest := make(map[checkKey]release.ValidationCheck, len(runs))
	earlierFailures := make(map[checkKey]int64)
	names := make(map[string]bool, len(runs))
	for _, run := range runs {
		if run.Name == "" || (run.HeadSHA != "" && run.HeadSHA != sha) {
			continue
		}
		names[run.Name] = true
		check := release.ValidationCheck{Check: run.check(c.token), App: run.App.Slug, ID: run.ID, AppID: run.App.ID, DetailsURL: run.DetailsURL}
		if strings.Contains(check.App, "konflux") && strings.HasPrefix(run.Name, "Red Hat Konflux / acs-conforma-") {
			check.ConformaDetails = run.DetailsURL
			check.ConformaReported = strings.Contains(run.Output.Text, "/logs/verify") &&
				(strings.Contains(run.Output.Text, "success(es)") || strings.Contains(run.Output.Text, "failure(s)") || strings.Contains(run.Output.Text, "warning(s)"))
		}
		key := checkKey{name: run.Name, app: check.App, scope: run.Suite.ID, appID: run.App.ID}
		if workflow := workflows[run.Suite.ID]; check.App == "github-actions" && workflow.ID > 0 {
			check.Event, check.Ref = workflow.Event, workflow.Ref
			check.WorkflowName = workflow.Name
			check.WorkflowPath = workflow.Path
			check.WorkflowURL = base + "/actions/runs/" + strconv.FormatInt(workflow.ID, 10)
			key.event, key.ref = workflow.Event, workflow.Ref
			key.scope = cmp.Or(workflow.WorkflowID, run.Suite.ID)
		}
		if check.URL == "" && check.WorkflowURL == "" && run.ID > 0 {
			check.URL = checksURL + "?check_run_id=" + strconv.FormatInt(run.ID, 10)
		}
		if old, ok := latest[key]; !ok || old.ID < check.ID {
			latest[key] = check
		}
		if run.Suite.ID > 0 && check.Result() == release.No &&
			(earlierFailures[key] == 0 || check.ID < earlierFailures[key]) {
			earlierFailures[key] = check.ID
		}
	}
	checks := make([]release.ValidationCheck, 0, len(latest)+len(statuses))
	for key, check := range latest {
		check.Retried = earlierFailures[key] > 0 && earlierFailures[key] < check.ID
		checks = append(checks, check)
	}
	for _, status := range statuses {
		if status.Context == "" || names[status.Context] {
			continue
		}
		names[status.Context] = true
		checks = append(checks, release.ValidationCheck{Check: status.check(c.token), StatusID: status.ID})
	}
	slices.SortFunc(checks, func(a, b release.ValidationCheck) int {
		if a.Name != b.Name {
			return cmp.Compare(a.Name, b.Name)
		}
		return cmp.Compare(b.ID, a.ID)
	})
	return checks
}
