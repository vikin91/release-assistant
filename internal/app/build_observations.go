package app

import "release-assistant/internal/release"

func markRetriedBuilds(previous release.Plan, current *release.Plan) {
	if previous.SHA == "" || previous.SHA != current.SHA {
		return
	}
	byJob := make(map[string]release.Run, len(previous.Runs))
	for _, run := range previous.Runs {
		if run.ID != "" && run.CheckID > byJob[run.Job].CheckID {
			byJob[run.Job] = run
		}
	}
	for i, run := range current.Runs {
		old := byJob[run.Job]
		if run.ID == "" || old.ID == "" || run.CheckID < old.CheckID {
			continue
		}
		current.Runs[i].Retried = old.Retried || run.CheckID > old.CheckID
	}
}

// retainVerifiedBuilds keeps display evidence tied to the same check and commit.
func retainVerifiedBuilds(previous release.Plan, current *release.Plan) {
	if current.SHA == "" || previous.SHA != current.SHA || current.Evidence.Error == "" {
		return
	}
	for i := range current.Runs {
		run := &current.Runs[i]
		if run.ID != "" || run.Status != "unknown" || run.CheckID <= 0 {
			continue
		}
		for _, old := range previous.Runs {
			if old.CheckID != run.CheckID || old.Job != run.Job {
				continue
			}
			if old.ID != "" {
				run.LastVerified = release.BuildObservation{Status: old.Status, Outcome: old.Outcome, At: previous.Evidence.At}
			} else {
				run.LastVerified = old.LastVerified
			}
			break
		}
	}
}
