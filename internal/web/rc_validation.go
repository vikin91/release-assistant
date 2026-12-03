package web

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"release-assistant/internal/release"
)

func formatCheckSyncAge(at time.Time) string {
	age := max(time.Since(at), 0)
	unit, name := time.Second, "second"
	switch {
	case age >= time.Hour:
		unit, name = time.Hour, "hour"
	case age >= time.Minute:
		unit, name = time.Minute, "minute"
	}
	n := age / unit
	if n != 1 {
		name += "s"
	}
	return fmt.Sprintf("%d %s ago", n, name)
}

type rcValidationRow struct {
	Key, Name, WorkflowName, Status, Class, URL, LinkLabel string
	ReviewID, Review, AttemptLabel                         string
	Retry                                                  *rcRetryModel
}

func (rc rcModel) validationStatus() tabStatus {
	status := tabStatus{State: tabComplete, Reason: "No failed, canceled, or running validation checks in the current results."}
	validation := rc.Plan.Plan.Validation
	switch {
	case validation.Evidence.Error != "":
		status = tabStatus{State: tabNeedsAttention, Reason: "Some RC validation evidence is unavailable."}
	case !validation.Evidence.Fresh() || !rc.ValidationObserved:
		status = tabStatus{State: tabInProgress, Reason: "Waiting for RC validation checks."}
	}
	for _, row := range rc.ValidationRows {
		switch {
		case row.Retry != nil:
			status.add(tabActionNeeded, "A failed or canceled RC validation check can be retested.")
		case row.Class == "no":
			status.add(tabNeedsAttention, "An RC validation check failed or was canceled.")
		case row.Class == "unknown":
			status.add(tabInProgress, "RC validation checks are still running.")
		}
	}
	return status
}

func (p *pageModel) prepareRCValidation(plan release.Plan, runs map[string]release.Run, retries map[string]*buildRetryCandidate, imageJobs map[string]bool) {
	final := p.Tab == "acs-release"
	checksByID := make(map[int64]release.ValidationCheck)
	if final {
		for _, check := range plan.Validation.Checks {
			if check.ID > 0 {
				checksByID[check.ID] = check
			}
		}
	}
	// A verified Konflux tag run takes precedence over other runs on the same SHA.
	for _, run := range plan.Runs {
		if imageJobs[run.Job] || run.ID == "" {
			continue
		}
		if _, policy := conformaScenario(run.Job); policy {
			continue
		}
		check := release.Check{Name: run.Job, Status: run.Status, Conclusion: run.Outcome, URL: run.URL}
		p.RC.ValidationObserved = true
		row := p.rcValidationRow(check, "konflux:"+run.ID, "")
		if row.Status == "" {
			continue
		}
		if candidate := retries[run.Job]; rcRetryMatches(candidate, run, plan.SHA) {
			row.Retry = new(p.rcRetry(candidate))
		}
		if final {
			observed := checksByID[run.CheckID]
			p.setCheckReview(&row, run.ExecutionKey(), observed.Attempt, observed.Retried || run.Retried)
		}
		p.RC.ValidationRows = append(p.RC.ValidationRows, row)
	}

	seenKonflux := make(map[string]bool)
	for _, observed := range plan.Validation.Checks {
		if final && observed.Ref != "" && strings.TrimPrefix(observed.Ref, "refs/tags/") != plan.Target.Tag {
			continue
		}
		check := observed.Check
		job, prefixed := strings.CutPrefix(check.Name, "Red Hat Konflux / ")
		if prefixed || strings.Contains(strings.ToLower(observed.App), "konflux") {
			scenario, policy := conformaScenario(job)
			if isDevConformaScenario(scenario) {
				continue
			}
			if seenKonflux[job] || imageJobs[job] || (!policy && runs[job].ID != "") {
				continue
			}
			seenKonflux[job] = true
			check.Name = job
		}
		key := "github:" + strconv.FormatInt(observed.ID, 10) + ":" + check.Name
		row := p.rcValidationRow(check, key, observed.WorkflowURL)
		p.RC.ValidationObserved = true
		if row.Status != "" {
			row.WorkflowName = observed.WorkflowName
			if final {
				p.setCheckReview(&row, observed.ExecutionKey(), observed.Attempt, observed.Retried)
			}
			p.RC.ValidationRows = append(p.RC.ValidationRows, row)
		}
	}
	slices.SortStableFunc(p.RC.ValidationRows, func(a, b rcValidationRow) int {
		if a.Class != b.Class {
			return cmp.Compare(a.Class, b.Class)
		}
		return cmp.Compare(a.Name, b.Name)
	})
}

func (p *pageModel) setCheckReview(row *rcValidationRow, id string, attempt int, retried bool) {
	row.ReviewID = id
	row.Review = p.Snapshot.FinalCheckReviews[id]
	if id != "" {
		row.Key = id
	}
	if attempt > 1 {
		row.AttemptLabel = "Attempt " + strconv.Itoa(attempt)
	} else if retried {
		row.AttemptLabel = "Retried"
	}
}

func conformaScenario(name string) (string, bool) {
	scenario, _, _ := strings.Cut(name, " / ")
	return scenario, strings.HasPrefix(scenario, "acs-conforma-")
}

func isDevConformaScenario(scenario string) bool {
	return scenario == "acs-conforma-dev" || strings.HasPrefix(scenario, "acs-conforma-dev-")
}

func (p pageModel) rcValidationRow(check release.Check, key, workflowURL string) rcValidationRow {
	row := rcValidationRow{
		Key: key, Name: check.Name, LinkLabel: "View check",
		URL: safeURL(check.URL),
	}
	if row.URL == "" {
		if link := safeURL(workflowURL); link != "" {
			row.URL, row.LinkLabel = link, "View workflow run"
		} else {
			row.URL = p.RC.ChecksURL
		}
	}
	switch {
	case check.Conclusion == "cancelled":
		row.Status, row.Class = "Canceled", "no"
	case check.Result() == release.No:
		row.Status, row.Class = "Failed", "no"
	case check.Running():
		row.Status, row.Class = "Running", "unknown"
	}
	return row
}
