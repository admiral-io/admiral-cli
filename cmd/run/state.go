package run

import (
	"slices"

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

// planOnly is whether r plans its environment with no changeset, which shows
// what differs from what was last applied and is never applied.
func planOnly(r *runv1.Run) bool { return r.GetChangeSetId() == "" }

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

// Applying is whether r's apply is on its way, waiting for its agent included.
func Applying(r *runv1.Run) bool {
	s := StateOf(r)
	return s == StateApplyQueued || s == StateApplying
}

// Failed is whether r's plan or apply ended without doing what it was for.
func Failed(r *runv1.Run) bool {
	switch StateOf(r) {
	case StatePlanFailed, StatePlanCanceled, StateApplyFailed, StateApplyCanceled, StateApplyUnknown:
		return true
	default:
		return false
	}
}

// reached is whether r's apply got to a component before it stopped, which
// holds the environment of a changeset. One that failed counts: it may be
// half written.
func reached(r *runv1.Run) bool {
	return slices.ContainsFunc(r.GetApply().GetComponents(), func(c *runv1.ComponentApply) bool {
		return c.GetStatus() != runv1.ComponentApply_NOT_APPLIED && c.GetStatus() != runv1.ComponentApply_QUEUED
	})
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
