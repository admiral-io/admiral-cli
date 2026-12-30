package env

import (
	"bytes"
	"context"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	"go.admiral.io/cli/internal/client"
	"go.admiral.io/cli/internal/cmderr"
	"go.admiral.io/cli/internal/output"
	agentv1 "go.admiral.io/sdk/proto/admiral/api/agent/v1"
	runv1 "go.admiral.io/sdk/proto/admiral/api/run/v1"
)

type planRuns struct {
	runv1.RunAPIClient
	got  *runv1.CreateRunRequest
	plan *runv1.PlanPhase
}

func (f *planRuns) CreateRun(_ context.Context, req *runv1.CreateRunRequest, _ ...grpc.CallOption) (*runv1.CreateRunResponse, error) {
	f.got = req

	return &runv1.CreateRunResponse{Run: &runv1.Run{
		Id: "run-000000000001", ResourceName: req.GetParent() + "/runs/run-000000000001", LeftOut: req.GetRun().GetLeftOut(), Plan: f.plan,
	}}, nil
}

func (f *planRuns) GetRunPlanDiff(context.Context, *runv1.GetRunPlanDiffRequest, ...grpc.CallOption) (*runv1.GetRunPlanDiffResponse, error) {
	return &runv1.GetRunPlanDiffResponse{Diff: &agentv1.PlanDiff{Resources: []*agentv1.ResourceDiff{{
		Component: "db", Action: agentv1.ResourceChange_UPDATE,
		Resource: &agentv1.ResourceRef{Ref: &agentv1.ResourceRef_Kubernetes{Kubernetes: &agentv1.KubernetesResourceRef{
			ApiVersion: "v1", Kind: "ConfigMap", Namespace: "shop", Name: "db",
		}}},
	}}}}, nil
}

func plan(t *testing.T, runs *planRuns, po planOptions) (string, error) {
	t.Helper()

	var out bytes.Buffer

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	cmd.SetOut(&out)
	cmd.SetErr(&out)

	if po.waitTimeout == 0 {
		po.waitTimeout = 1
	}

	err := planEnvironment(cmd, &client.Options{OutputFormat: output.FormatTable}, runs, "projects/shop/environments/prod", "shop/prod", po)

	return out.String(), err
}

func TestPlanArguments(t *testing.T) {
	_, err := run(t, "plan")
	require.EqualError(t, err, "missing argument: plan <name>")

	_, err = run(t, "plan", "shop/prod", "--project", "shop")
	require.EqualError(t, err, "--project cannot be combined with a path")

	_, err = run(t, "plan", "shop/prod", "--wait-timeout", "0s")
	require.EqualError(t, err, "--wait-timeout must be positive")
	require.Equal(t, cmderr.ExitUsage, cmderr.Code(err))
}

func TestPlanNamesNoChangesetAndShowsWhatDiffers(t *testing.T) {
	runs := &planRuns{plan: &runv1.PlanPhase{Status: runv1.PlanPhase_SUCCEEDED, PlanDigest: "sha256:1", Components: []*agentv1.ComponentPlan{{
		Component: "db", Status: agentv1.ComponentPlan_SUCCEEDED, Drifted: true,
		Changes: []*agentv1.ResourceChange{{Action: agentv1.ResourceChange_UPDATE}},
	}}}}

	out, err := plan(t, runs, planOptions{leaveOut: []string{"redis"}})
	require.NoError(t, err, "a difference is not a failure")
	require.Equal(t, "projects/shop/environments/prod", runs.got.GetParent())
	require.Empty(t, runs.got.GetRun().GetChangeSetId())
	require.Empty(t, runs.got.GetRun().GetRevisionId())
	require.Equal(t, []string{"redis"}, runs.got.GetRun().GetLeftOut())
	require.Contains(t, out, "Planning shop/prod in run-000000000001")
	require.Contains(t, out, "~ db: v1 ConfigMap shop/db")
	require.Contains(t, out, "admiral changeset reapply <changeset> db --plan")
	require.NotContains(t, out, "To apply it")
}

func TestAPlanThatFailsExitsOne(t *testing.T) {
	runs := &planRuns{plan: &runv1.PlanPhase{Status: runv1.PlanPhase_FAILED, Components: []*agentv1.ComponentPlan{
		{Component: "db", Status: agentv1.ComponentPlan_FAILED, StatusReason: "no such chart"},
	}}}

	out, err := plan(t, runs, planOptions{})
	require.Equal(t, cmderr.ExitError, cmderr.Code(err))
	require.Contains(t, out, "admiral env plan shop/prod --leave-out <component>")
}
