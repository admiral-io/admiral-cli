package run

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentv1 "go.admiral.io/sdk/proto/admiral/api/agent/v1"
	runv1 "go.admiral.io/sdk/proto/admiral/api/run/v1"
)

func planIs(s runv1.PlanPhase_Status) *runv1.Run {
	return &runv1.Run{Id: testRunID, ChangeSetId: csID, Plan: &runv1.PlanPhase{Status: s, PlanDigest: "sha256:1"}}
}

func applyIs(s runv1.ApplyPhase_Status, cs ...*runv1.ComponentApply) *runv1.Run {
	r := planIs(runv1.PlanPhase_SUCCEEDED)
	r.Apply = &runv1.ApplyPhase{Status: s, Components: cs}

	return r
}

// A script reads the exit code, so every end but a plan that waits and an
// apply that worked has to fail the command, and only those that are over
// may end the wait.
func TestEveryStateSaysWhetherItIsOverAndWhetherItFailed(t *testing.T) {
	replaced := planIs(runv1.PlanPhase_SUCCEEDED)
	replaced.ReplacedByRunId = "run-000000000002"

	testCases := []struct {
		run    *runv1.Run
		want   State
		moving bool
		fails  bool
	}{
		{planIs(runv1.PlanPhase_QUEUED), StateQueued, true, false},
		{planIs(runv1.PlanPhase_RUNNING), StatePlanning, true, false},
		{planIs(runv1.PlanPhase_SUCCEEDED), StatePlanned, false, false},
		{planIs(runv1.PlanPhase_FAILED), StatePlanFailed, false, true},
		{planIs(runv1.PlanPhase_CANCELED), StatePlanCanceled, false, true},
		{replaced, StateReplaced, false, true},
		{applyIs(runv1.ApplyPhase_QUEUED), StateApplyQueued, true, false},
		{applyIs(runv1.ApplyPhase_RUNNING), StateApplying, true, false},
		{applyIs(runv1.ApplyPhase_SUCCEEDED), StateApplied, false, false},
		{applyIs(runv1.ApplyPhase_FAILED), StateApplyFailed, false, true},
		{applyIs(runv1.ApplyPhase_CANCELED), StateApplyCanceled, false, true},
		{applyIs(runv1.ApplyPhase_UNKNOWN), StateApplyUnknown, false, true},
		{&runv1.Run{Id: testRunID}, StateUnknown, false, true},
		{planIs(99), StateUnknown, false, true},
	}
	for _, tc := range testCases {
		t.Run(string(tc.want), func(t *testing.T) {
			assert.Equal(t, tc.want, StateOf(tc.run))
			assert.Equal(t, tc.moving, !settled(tc.run))
			assert.Equal(t, tc.fails, Outcome(tc.run) != nil)
		})
	}
}

// An apply that landed nothing holds nothing, and a run with no changeset
// never holds its environment.
func TestAFailedApplyClaimsAHoldOnlyWhenItLeavesOne(t *testing.T) {
	failed := &runv1.ComponentApply{Component: "api", Status: runv1.ComponentApply_FAILED}
	done := &runv1.ComponentApply{Component: "db", Status: runv1.ComponentApply_SUCCEEDED}

	require.ErrorContains(t, Outcome(applyIs(runv1.ApplyPhase_FAILED, done, failed)), "partway; the environment is held")
	assert.NotContains(t, Outcome(applyIs(runv1.ApplyPhase_FAILED, failed)).Error(), "held")

	alone := applyIs(runv1.ApplyPhase_FAILED, done, failed)
	alone.ChangeSetId = ""
	assert.NotContains(t, Outcome(alone).Error(), "held")
}

func TestAPlanSaysWhatFailedAndWhatDrifted(t *testing.T) {
	r := planIs(runv1.PlanPhase_FAILED)
	r.Plan.Components = []*agentv1.ComponentPlan{
		{Component: "api", Status: agentv1.ComponentPlan_FAILED, StatusReason: "chart does not render"},
		{Component: "db", Status: agentv1.ComponentPlan_SUCCEEDED, Drifted: true},
	}
	out := render(t, Print, r)
	assert.Regexp(t, `api\s+(<none>\s+)?failed: chart does not render`, out)
	assert.Regexp(t, `db\s+(<none>\s+)?changed outside Admiral`, out)
}
