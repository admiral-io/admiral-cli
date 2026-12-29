package run

import (
	agentv1 "go.admiral.io/sdk/proto/admiral/api/agent/v1"
	environmentv1 "go.admiral.io/sdk/proto/admiral/api/environment/v1"
	runv1 "go.admiral.io/sdk/proto/admiral/api/run/v1"
)

// State is where a run stands in one word, read from its plan's status and
// its apply's, which the API reports apart.
type State string

const (
	StateUnknown       State = "unknown"
	StateQueued        State = "queued"
	StatePlanning      State = "planning"
	StatePlanned       State = "planned"
	StatePlanFailed    State = "plan-failed"
	StatePlanCanceled  State = "plan-canceled"
	StateReplaced      State = "replaced"
	StateApplyQueued   State = "apply-queued"
	StateApplying      State = "applying"
	StateApplied       State = "applied"
	StateUnhealthy     State = "applied-unhealthy"
	StateApplyFailed   State = "apply-failed"
	StateApplyCanceled State = "apply-canceled"
	StateApplyUnknown  State = "apply-unknown"
)

// StateOf reads r's state. A status this version does not know is unknown,
// never a success.
func StateOf(r *runv1.Run) State {
	if r.GetApply() != nil {
		return applyState(r)
	}

	if r.GetReplacedByRunId() != "" {
		return StateReplaced
	}

	switch r.GetPlan().GetStatus() {
	case runv1.PlanPhase_QUEUED:
		return StateQueued
	case runv1.PlanPhase_RUNNING:
		return StatePlanning
	case runv1.PlanPhase_SUCCEEDED:
		return StatePlanned
	case runv1.PlanPhase_FAILED:
		return StatePlanFailed
	case runv1.PlanPhase_CANCELED:
		return StatePlanCanceled
	case runv1.PlanPhase_STATUS_UNSPECIFIED:
	}

	return StateUnknown
}

func applyState(r *runv1.Run) State {
	switch r.GetApply().GetStatus() {
	case runv1.ApplyPhase_QUEUED:
		return StateApplyQueued
	case runv1.ApplyPhase_RUNNING:
		return StateApplying
	case runv1.ApplyPhase_SUCCEEDED:
		if len(unhealthy(r)) > 0 {
			return StateUnhealthy
		}

		return StateApplied
	case runv1.ApplyPhase_FAILED:
		return StateApplyFailed
	case runv1.ApplyPhase_CANCELED:
		return StateApplyCanceled
	case runv1.ApplyPhase_UNKNOWN:
		return StateApplyUnknown
	case runv1.ApplyPhase_STATUS_UNSPECIFIED:
	}

	return StateUnknown
}

// moving is whether the run goes on without anyone acting.
func (s State) moving() bool {
	return s.queued() || s == StatePlanning || s == StateApplying
}

func (s State) queued() bool { return s == StateQueued || s == StateApplyQueued }

// waitReason is why the phase the run is in still waits for an agent.
func waitReason(r *runv1.Run) agentv1.WaitReason {
	if r.GetApply() != nil {
		return r.GetApply().GetWaitReason()
	}

	return r.GetPlan().GetWaitReason()
}

// landed is whether r's apply is known to have changed something before it
// stopped, which holds the environment of a changeset.
func landed(r *runv1.Run) bool {
	for _, c := range r.GetApply().GetComponents() {
		if c.GetStatus() == runv1.ComponentApply_SUCCEEDED {
			return true
		}
	}

	return false
}

// unhealthy names the components of r's apply that did not become healthy.
func unhealthy(r *runv1.Run) []string {
	var out []string

	for _, c := range r.GetApply().GetComponents() {
		if c.GetHealth().GetStatus() == environmentv1.EnvironmentComponent_Health_UNHEALTHY {
			out = append(out, c.GetComponent())
		}
	}

	return out
}
