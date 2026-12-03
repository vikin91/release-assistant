package app

import (
	"context"
	"errors"
	"slices"
	"sync"

	"release-assistant/internal/dispatch"
	"release-assistant/internal/release"
)

func (s *Session) planKonflux(ctx context.Context, target release.Target) (release.Plan, error) {
	result, err := s.planner.PlanRetries(ctx, target)
	return result.KonfluxPlan(), err
}

func (s *Session) readRCPlan(ctx context.Context, target release.Target) (release.Plan, error) {
	var validation release.Validation
	var validationErr error
	var read sync.WaitGroup
	if reader, ok := s.discovery.(TagCheckReader); ok {
		read.Go(func() { validation, validationErr = reader.ReadTagChecks(ctx, target) })
	}
	plan, err := s.planKonflux(ctx, target)
	read.Wait()
	if validation.SHA != "" && plan.SHA != "" && validation.SHA != plan.SHA {
		// A moved tag invalidates both the proposed retries and the combined view.
		err := errors.New("the ACS tag resolved to different commits during this refresh")
		return release.Plan{Target: target, Evidence: release.Evidence{At: plan.Evidence.At, Error: err.Error()}}, err
	}
	if plan.SHA == "" && validation.SHA != "" {
		plan.SHA = validation.SHA
		plan.Proposals = nil
	}
	plan.Validation = validation
	return plan, errors.Join(err, validationErr)
}

func (s *Session) clearRCPlan() {
	target := s.repos["acs"].Candidate.Target
	if _, ok := s.plans[target]; ok {
		delete(s.plans, target)
		s.dispatcher.ObserveIdentity(dispatch.Identity{Target: target})
	}
}

func (s *Session) observeRCPlan(target release.Target, plan release.Plan) {
	s.revalidateRCPlan()
	sha := s.repos["acs"].Candidate.SHA
	if s.rcReady() && plan.SHA != "" && plan.SHA == sha {
		identity := release.Evidence{At: plan.Evidence.At, URL: plan.Evidence.URL, Known: true}
		s.dispatcher.ObserveIdentity(dispatch.Identity{
			Target: target, SHA: plan.SHA, Open: true, Evidence: identity,
		})
	} else if s.plans[target].SHA != "" {
		s.dispatcher.ObserveIdentity(dispatch.Identity{Target: target})
	}
	s.observeACSTagPlan(target, sha, plan)
}

func (s *Session) observeACSTagPlan(target release.Target, sha string, plan release.Plan) {
	plan.Target = target
	previous := s.plans[target]
	if final, finalSHA := s.repos["acs"].FinalRelease(); target == final && sha == finalSHA && sha != "" {
		markRetriedBuilds(previous, &plan)
	}
	s.recordCheckChange(target, plan.Validation.SHA, rcCheckActivity(previous.Validation), rcCheckActivity(plan.Validation))
	retainVerifiedBuilds(previous, &plan)
	retainSupersededStartFailures(previous, &plan)
	// A tag check can return partial evidence. Only a verified run can offer a retry.
	plan.Proposals = slices.DeleteFunc(slices.Clone(plan.Proposals), func(proposal release.Proposal) bool {
		if plan.SHA == "" || proposal.RunID == "" || proposal.Target != target || proposal.SHA != plan.SHA {
			return true
		}
		return !slices.ContainsFunc(plan.Runs, func(run release.Run) bool {
			return run.Eligible && run.ID == proposal.RunID && run.Job == proposal.Job
		})
	})
	s.recordStartFailures(previous, plan)
	s.plans[target] = plan
	displayPlan := plan
	if displayPlan.SHA == "" {
		displayPlan.SHA = sha
	}
	s.observeDashboardPlan(displayPlan)
	s.dispatcher.ObservePlan(plan)
}

// Candidate returns the ACS tag observation independently of build prerequisites.
func (s Snapshot) Candidate() release.Candidate {
	for _, repo := range s.Repositories {
		if repo.Source.Name == "acs" {
			return repo.Candidate
		}
	}
	return release.Candidate{}
}

// rcBranchPins returns only evidence tied to the current ACS head.
func (s *Session) rcBranchPins() release.Pins {
	acs := s.repos["acs"]
	if !acs.HasCurrentPins() {
		return release.Pins{}
	}
	return acs.Pins
}

func (s *Session) rcRetriesReady() bool {
	return s.rcReady() && s.rcBranchPins().CompareVersions(s.config.Version, s.choices.Tags) == release.Yes
}

func (s *Session) revalidateRCPlan() {
	target := s.repos["acs"].Candidate.Target
	if target.Valid() {
		s.dispatcher.RequireRCPins(target, s.config.Branch, s.config.Version, s.choices.Tags, s.rcBranchPins())
		if !s.rcReady() {
			s.dispatcher.ObserveIdentity(dispatch.Identity{Target: target})
		}
	}
}
