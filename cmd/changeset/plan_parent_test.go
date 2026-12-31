package changeset

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	runcmd "go.admiral.io/cli/cmd/run"
	"go.admiral.io/cli/internal/client"
	"go.admiral.io/cli/internal/output"
	agentv1 "go.admiral.io/sdk/proto/admiral/api/agent/v1"
	changesetv1 "go.admiral.io/sdk/proto/admiral/api/changeset/v1"
	runv1 "go.admiral.io/sdk/proto/admiral/api/run/v1"
)

type createRunClient struct {
	runv1.RunAPIClient
	got      *runv1.CreateRunRequest
	diffRead bool
}

func (m *createRunClient) CreateRun(_ context.Context, req *runv1.CreateRunRequest, _ ...grpc.CallOption) (*runv1.CreateRunResponse, error) {
	m.got = req
	return &runv1.CreateRunResponse{Run: &runv1.Run{Id: "run-000000000001", RevisionId: req.GetRun().GetRevisionId(), Plan: &runv1.PlanPhase{Status: runv1.PlanPhase_SUCCEEDED}}}, nil
}

// A plan is started in the changeset's own environment, never under an
// empty or wildcard parent the API refuses.
func TestPlanRunsInTheChangeSetsEnvironment(t *testing.T) {
	rev := &changesetv1.Revision{Id: "rev-000000000001", Number: 2}
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	runs := &createRunClient{}
	cs := &changesetv1.ChangeSet{Id: csID, ResourceName: "projects/shop/environments/prod/changesets/" + csID}
	require.NoError(t, planRevision(cmd, &client.Options{OutputFormat: output.FormatJSON}, nil, runs, cs, rev, planOptions{noWait: true}))
	require.Equal(t, "projects/shop/environments/prod", runs.got.GetParent())
	require.Equal(t, csID, runs.got.GetRun().GetChangeSetId())
	require.Equal(t, "rev-000000000001", runs.got.GetRun().GetRevisionId())

	runs = &createRunClient{}
	err := planRevision(cmd, &client.Options{OutputFormat: output.FormatJSON}, nil, runs, &changesetv1.ChangeSet{Id: csID}, rev, planOptions{noWait: true})
	require.EqualError(t, err, "the server returned no environment for "+csID)
	require.Nil(t, runs.got)
}

func (m *createRunClient) GetRunPlanDiff(context.Context, *runv1.GetRunPlanDiffRequest, ...grpc.CallOption) (*runv1.GetRunPlanDiffResponse, error) {
	m.diffRead = true
	return &runv1.GetRunPlanDiffResponse{}, nil
}

type movedChangeSets struct {
	changesetv1.ChangeSetAPIClient
	now *changesetv1.ChangeSet
	err error
}

func (m movedChangeSets) GetChangeSet(context.Context, *changesetv1.GetChangeSetRequest, ...grpc.CallOption) (*changesetv1.GetChangeSetResponse, error) {
	if m.err != nil {
		return nil, m.err
	}

	return &changesetv1.GetChangeSetResponse{ChangeSet: m.now}, nil
}

// A changeset can be edited, or its environment can move, while its plan runs.
// The plan is still shown, but it can no longer be applied.
func TestAPlanItsChangesetMovedPastOffersNoApply(t *testing.T) {
	for name, tc := range map[string]struct {
		now  *changesetv1.ChangeSet
		want string
	}{
		"edited":    {&changesetv1.ChangeSet{Id: csID, Status: changesetv1.ChangeSet_OPEN, LatestRevisionId: "rev-000000000002"}, "admiral changeset plan " + csID},
		"behind":    {&changesetv1.ChangeSet{Id: csID, Status: changesetv1.ChangeSet_OPEN, Behind: true}, "admiral changeset rebase " + csID},
		"discarded": {&changesetv1.ChangeSet{Id: csID, Status: changesetv1.ChangeSet_CLOSED, Outcome: changesetv1.ChangeSet_DISCARDED}, "Its changeset is closed (discarded)"},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer

			cmd := &cobra.Command{}
			cmd.SetContext(context.Background())
			cmd.SetOut(&out)
			cmd.SetErr(&out)

			cs := &changesetv1.ChangeSet{Id: csID, ResourceName: "projects/shop/environments/prod/changesets/" + csID}
			runs := &createRunClient{}
			require.NoError(t, planRevision(cmd, &client.Options{OutputFormat: output.FormatTable}, movedChangeSets{now: tc.now}, runs, cs,
				&changesetv1.Revision{Id: "rev-000000000001", Number: 1}, planOptions{noWait: true}))
			require.True(t, runs.diffRead, "the plan's changes are still shown")
			require.Contains(t, out.String(), tc.want)
			require.NotContains(t, out.String(), "changeset apply")
		})
	}
}

// When the changeset cannot be read again, what it said before the plan holds.
func TestAPlanOfABehindChangesetOffersARebaseWhenItCannotBeReadAgain(t *testing.T) {
	var out bytes.Buffer

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	cmd.SetOut(&out)
	cmd.SetErr(&out)

	cs := &changesetv1.ChangeSet{Id: csID, Behind: true, ResourceName: "projects/shop/environments/prod/changesets/" + csID}
	require.NoError(t, planRevision(cmd, &client.Options{OutputFormat: output.FormatTable}, movedChangeSets{err: errors.New("unavailable")}, &createRunClient{}, cs,
		&changesetv1.Revision{Id: "rev-000000000001", Number: 1}, planOptions{noWait: true}))
	require.Contains(t, out.String(), "admiral changeset rebase "+csID)
	require.NotContains(t, out.String(), "changeset apply")
}

type closedChangeSets struct {
	changesetv1.ChangeSetAPIClient
}

func (closedChangeSets) GetChangeSet(context.Context, *changesetv1.GetChangeSetRequest, ...grpc.CallOption) (*changesetv1.GetChangeSetResponse, error) {
	return &changesetv1.GetChangeSetResponse{ChangeSet: &changesetv1.ChangeSet{
		Id: csID, Status: changesetv1.ChangeSet_CLOSED, Outcome: changesetv1.ChangeSet_NO_CHANGES,
	}}, nil
}

// A plan that found nothing can close its changeset, and then there is nothing
// to apply.
func TestAPlanThatClosedItsChangesetOffersNoApply(t *testing.T) {
	var out bytes.Buffer

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	cmd.SetOut(&out)
	cmd.SetErr(&out)

	cs := &changesetv1.ChangeSet{Id: csID, ResourceName: "projects/shop/environments/prod/changesets/" + csID}
	require.NoError(t, planRevision(cmd, &client.Options{OutputFormat: output.FormatTable}, closedChangeSets{}, &createRunClient{}, cs,
		&changesetv1.Revision{Id: "rev-000000000001", Number: 1}, planOptions{noWait: true}))
	require.Contains(t, out.String(), "It found nothing to change, so its changeset is closed.")
	require.NotContains(t, out.String(), "changeset apply")
}

func TestPlanLeavesComponentsOut(t *testing.T) {
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	runs := &createRunClient{}
	cs := &changesetv1.ChangeSet{Id: csID, ResourceName: "projects/shop/environments/prod/changesets/" + csID}
	require.NoError(t, planRevision(cmd, &client.Options{OutputFormat: output.FormatJSON}, nil, runs, cs,
		&changesetv1.Revision{Id: "rev-000000000001", Number: 2}, planOptions{noWait: true, leaveOut: []string{"redis", "db"}}))
	require.Equal(t, []string{"redis", "db"}, runs.got.GetRun().GetLeftOut())
}

// Whoever approves or applies a plan sees which components it does not touch.
func TestTheDiffBeforeAnApplySaysWhatIsLeftOut(t *testing.T) {
	for _, full := range []bool{false, true} {
		var out bytes.Buffer

		runcmd.WritePlan(&out, &agentv1.PlanDiff{}, &runv1.Run{Id: "run-000000000001", ChangeSetId: csID, LeftOut: []string{"redis"}}, full)
		require.Contains(t, out.String(), "Left out of the apply: redis\n")
	}
}
