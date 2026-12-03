package github

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"release-assistant/internal/release"
)

func (c *Client) attachWorkflowAttempts(
	ctx context.Context,
	target release.Target,
	checks []release.ValidationCheck,
	workflows map[int64]workflowRun,
) {
	tag := target.Tag
	retried := make(map[string]workflowRun)
	for _, workflow := range workflows {
		if workflow.Attempt > 1 && strings.TrimPrefix(workflow.Ref, "refs/tags/") == tag {
			retried[strconv.FormatInt(workflow.ID, 10)] = workflow
		}
	}
	byRun := make(map[workflowRun]map[int64]*release.ValidationCheck)
	for i := range checks {
		check := &checks[i]
		_, runID, _ := strings.Cut(check.WorkflowURL, "/actions/runs/")
		workflow, ok := retried[runID]
		if !ok || !check.Reviewable() {
			continue
		}
		if byRun[workflow] == nil {
			byRun[workflow] = make(map[int64]*release.ValidationCheck)
		}
		byRun[workflow][check.ID] = check
	}
	for workflow, remaining := range byRun {
		// Partial workflow reruns leave some jobs on an earlier attempt.
		for page := 1; page <= maxPages && len(remaining) > 0; page++ {
			var response struct {
				Total int `json:"total_count"`
				Jobs  []struct {
					CheckURL string `json:"check_run_url"`
				}
			}
			endpoint := fmt.Sprintf("%s/actions/runs/%d/attempts/%d/jobs?per_page=100&page=%d",
				repoPath(target.Repo), workflow.ID, workflow.Attempt, page)
			if err := c.get(ctx, endpoint, &response); err != nil {
				break // The check result is still usable without an attempt number.
			}
			for _, job := range response.Jobs {
				_, id, _ := strings.Cut(job.CheckURL, "/check-runs/")
				checkID, _ := strconv.ParseInt(id, 10, 64)
				if check := remaining[checkID]; check != nil {
					check.Attempt = workflow.Attempt
					delete(remaining, checkID)
				}
			}
			if page*100 >= response.Total {
				break
			}
		}
	}
}
