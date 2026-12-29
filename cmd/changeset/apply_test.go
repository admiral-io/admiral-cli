package changeset

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	"go.admiral.io/cli/internal/cmderr"
	agentv1 "go.admiral.io/sdk/proto/admiral/api/agent/v1"
	changesetv1 "go.admiral.io/sdk/proto/admiral/api/changeset/v1"
	runv1 "go.admiral.io/sdk/proto/admiral/api/run/v1"
)

const runID = "run-m89nt2241g09"

func latestWith(t *testing.T, cs *changesetv1.ChangeSet, r *runv1.Run) (*runv1.Run, error) {
	t.Helper()

	c := &fakeClient{cs: &changeSetClient{got: cs}, runs: &runClient{run: r}}
	_, got, err := latestPlan(context.Background(), c, csID)

	return got, err
}

func TestLatestPlanIsThePlannedRun(t *testing.T) {
	r, err := latestWith(t, &changesetv1.ChangeSet{Id: csID, LatestRunId: runID},
		&runv1.Run{Id: runID, Plan: &runv1.PlanPhase{Status: runv1.PlanPhase_SUCCEEDED}})
	require.NoError(t, err)
	require.Equal(t, runID, r.GetId())
}

// Each state that cannot be approved or applied says what to do instead.
func TestLatestPlanRefusesWhatIsNotWaitingOnAPlan(t *testing.T) {
	_, err := latestWith(t, &changesetv1.ChangeSet{Id: csID}, nil)
	require.EqualError(t, err, csID+" has not been planned")
	require.Contains(t, cmderr.Hint(err), "admiral changeset plan "+csID)

	cases := []struct {
		run  *runv1.Run
		want string
		hint string
	}{
		{&runv1.Run{Id: runID, Plan: &runv1.PlanPhase{Status: runv1.PlanPhase_RUNNING}}, "is still planning", "admiral run describe " + runID + " --wait"},
		{&runv1.Run{Id: runID, Plan: &runv1.PlanPhase{Status: runv1.PlanPhase_FAILED}}, "latest plan failed", "admiral changeset plan " + csID},
		{&runv1.Run{Id: runID, Apply: &runv1.ApplyPhase{Status: runv1.ApplyPhase_SUCCEEDED}}, "is applied, not waiting on a plan", ""},
	}
	for _, tc := range cases {
		_, err := latestWith(t, &changesetv1.ChangeSet{Id: csID, LatestRunId: runID}, tc.run)
		require.ErrorContains(t, err, tc.want)

		if tc.hint != "" {
			require.Contains(t, cmderr.Hint(err), tc.hint)
		}
	}
}

// An edit after the plan makes the plan stale before a newer run replaces it.
func TestLatestPlanRefusesAPlanFromBeforeTheLastEdit(t *testing.T) {
	_, err := latestWith(t, &changesetv1.ChangeSet{Id: csID, LatestRunId: runID, LatestRevisionId: "rev-2"},
		&runv1.Run{Id: runID, RevisionId: "rev-1", Plan: &runv1.PlanPhase{Status: runv1.PlanPhase_SUCCEEDED}})
	require.EqualError(t, err, csID+" was edited after its latest plan ("+runID+")")
	require.Contains(t, cmderr.Hint(err), "admiral changeset plan "+csID)
}

// A closed changeset has nothing left to apply, and says how it ended.
func TestLatestPlanRefusesAClosedChangeset(t *testing.T) {
	closed := func(o changesetv1.ChangeSet_Outcome) error {
		_, err := latestWith(t, &changesetv1.ChangeSet{Id: csID, LatestRunId: runID, Status: changesetv1.ChangeSet_CLOSED, Outcome: o},
			&runv1.Run{Id: runID, Plan: &runv1.PlanPhase{Status: runv1.PlanPhase_SUCCEEDED}})

		return err
	}

	require.EqualError(t, closed(changesetv1.ChangeSet_NO_CHANGES), csID+" is closed: its plan found nothing to change")
	require.EqualError(t, closed(changesetv1.ChangeSet_DISCARDED), csID+" is closed (discarded)")
}

// What is shown before the question names the changeset, its author and
// the run, then the diff resource by resource.
func TestShowPlan(t *testing.T) {
	c := &fakeClient{runs: &runClient{diff: &agentv1.PlanDiff{Resources: []*agentv1.ResourceDiff{{
		Component: "hello", Action: agentv1.ResourceChange_UPDATE,
		Resource: &agentv1.ResourceRef{Ref: &agentv1.ResourceRef_Kubernetes{Kubernetes: &agentv1.KubernetesResourceRef{
			ApiVersion: "apps/v1", Kind: "Deployment", Name: "hello", Namespace: "shop-dev",
		}}},
		Before: structpb.NewStructValue(&structpb.Struct{Fields: map[string]*structpb.Value{"replicas": structpb.NewNumberValue(1)}}),
		After:  structpb.NewStructValue(&structpb.Struct{Fields: map[string]*structpb.Value{"replicas": structpb.NewNumberValue(2)}}),
	}}}}}

	var w bytes.Buffer

	err := showPlan(context.Background(), &w, c,
		&changesetv1.ChangeSet{Id: csID, Title: "First deploy"}, &runv1.Run{Id: runID}, false)
	require.NoError(t, err)
	require.Contains(t, w.String(), csID+`  "First deploy"`)
	require.Contains(t, w.String(), "("+runID+")")
	require.Contains(t, w.String(), "~ hello: apps/v1 Deployment shop-dev/hello (update)\n    replicas: 1 -> 2\n")

	// --full shows the resource whole, its changed line marked.
	w.Reset()
	require.NoError(t, showPlan(context.Background(), &w, c,
		&changesetv1.ChangeSet{Id: csID, Title: "First deploy"}, &runv1.Run{Id: runID}, true))
	require.Contains(t, w.String(), "~ hello: apps/v1 Deployment shop-dev/hello (update)\n  - replicas: 1\n  + replicas: 2\n")
}

// Both verbs check their argument and whether they can ask before any
// sign-in; --yes is what a script passes.
func TestApproveAndApplyCheckBeforeTheNetwork(t *testing.T) {
	for _, verb := range []string{"approve", "apply"} {
		_, err := run(t, verb, "nope")
		requireUsage(t, err, `invalid changeset "nope"`)

		_, err = run(t, verb, "shop/dev")
		requireUsage(t, err, "--yes required when not running interactively")

		for _, ref := range []string{csID, "shop/dev"} {
			_, err = run(t, verb, ref, "--yes")
			requireAccepted(t, err, verb, ref)
		}
	}

	_, err := run(t, "apply", csID, "--yes", "--wait-timeout", "0s")
	requireUsage(t, err, "--wait-timeout must be positive")
}
