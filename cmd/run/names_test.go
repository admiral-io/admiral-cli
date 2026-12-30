package run

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	"go.admiral.io/cli/internal/names"
	agentv1 "go.admiral.io/sdk/proto/admiral/api/agent/v1"
	changesetv1 "go.admiral.io/sdk/proto/admiral/api/changeset/v1"
	runv1 "go.admiral.io/sdk/proto/admiral/api/run/v1"
)

func TestRunIDAcceptsAUIDOrAName(t *testing.T) {
	id, err := runID(testRunID)
	require.NoError(t, err)
	require.Equal(t, testRunID, id)

	id, err = runID("projects/shop/environments/prod/runs/" + testRunID)
	require.NoError(t, err)
	require.Equal(t, testRunID, id)

	for _, bad := range []string{"prod", "cs-7f2a1c9d0e3b", "projects/shop/environments/prod/changesets/" + testRunID} {
		_, err := runID(bad)
		require.Error(t, err, bad)
	}
}

func TestListRequestScopesByParentAndFiltersAIP160(t *testing.T) {
	req := listRequest(names.AnyEnvironment, "")
	require.Equal(t, "projects/-/environments/-", req.GetParent(), "no environment lists across every one")
	require.Empty(t, req.GetFilter())

	req = listRequest("projects/shop/environments/prod", "cs-7f2a1c9d0e3b")
	require.Equal(t, "projects/shop/environments/prod", req.GetParent())
	require.Equal(t, `change_set_id = "cs-7f2a1c9d0e3b"`, req.GetFilter())

	req = listRequest(names.AnyEnvironment, "projects/shop/environments/prod/changesets/cs-7f2a1c9d0e3b")
	require.Equal(t, `change_set_id = "cs-7f2a1c9d0e3b"`, req.GetFilter(), "a changeset's name filters by its uid")
}

type namedRuns struct {
	runv1.RunAPIClient
	got []string
}

func (s *namedRuns) GetRun(_ context.Context, req *runv1.GetRunRequest, _ ...grpc.CallOption) (*runv1.GetRunResponse, error) {
	s.got = append(s.got, req.GetResourceName())
	return &runv1.GetRunResponse{Run: &runv1.Run{Id: testRunID, Plan: &runv1.PlanPhase{Status: runv1.PlanPhase_SUCCEEDED, PlanDigest: "sha256:1"}}}, nil
}

func TestWaitPollsTheRunByName(t *testing.T) {
	noPollDelay(t)

	stub := &namedRuns{}
	start := &runv1.Run{ResourceName: "projects/shop/environments/prod/runs/" + testRunID, Id: testRunID, Plan: &runv1.PlanPhase{Status: runv1.PlanPhase_RUNNING}}
	_, err := Wait(context.Background(), stub, start, DefaultWaitTimeout, false, &bytes.Buffer{})
	require.NoError(t, err)
	require.Equal(t, []string{"projects/shop/environments/prod/runs/" + testRunID}, stub.got)

	stub = &namedRuns{}
	_, err = Wait(context.Background(), stub, &runv1.Run{Id: testRunID, Plan: &runv1.PlanPhase{Status: runv1.PlanPhase_RUNNING}}, DefaultWaitTimeout, false, &bytes.Buffer{})
	require.NoError(t, err)
	require.Equal(t, []string{"projects/-/environments/-/runs/" + testRunID}, stub.got, "a run without a name is read by uid")
}

type namedChangeSets struct {
	changesetv1.ChangeSetAPIClient
	got []string
}

func (s *namedChangeSets) GetChangeSet(_ context.Context, req *changesetv1.GetChangeSetRequest, _ ...grpc.CallOption) (*changesetv1.GetChangeSetResponse, error) {
	s.got = append(s.got, req.GetResourceName())
	return &changesetv1.GetChangeSetResponse{ChangeSet: &changesetv1.ChangeSet{Title: "Bump web"}}, nil
}

func TestChangeSetTitlesReadsByName(t *testing.T) {
	c := &namedChangeSets{}
	titles := ChangeSetTitles(context.Background(), c, csID, csID, "")
	require.Equal(t, map[string]string{csID: "Bump web"}, titles)
	require.Equal(t, []string{"projects/-/environments/-/changesets/" + csID}, c.got)
}

type namedJobs struct {
	agentv1.JobAPIClient
	got string
}

func (s *namedJobs) GetJobLog(_ context.Context, req *agentv1.GetJobLogRequest, _ ...grpc.CallOption) (*agentv1.GetJobLogResponse, error) {
	s.got = req.GetResourceName()
	return &agentv1.GetJobLogResponse{Chunk: []byte("hi\n"), Complete: true}, nil
}

func TestStreamLogReadsTheJobUnderItsRun(t *testing.T) {
	c := &namedJobs{}

	var out bytes.Buffer

	run := &runv1.Run{ResourceName: "projects/shop/environments/prod/runs/" + testRunID}
	require.NoError(t, streamLog(context.Background(), c, runName(run)+"/jobs/job-1", false, &out))
	require.Equal(t, "projects/shop/environments/prod/runs/"+testRunID+"/jobs/job-1", c.got)
	require.Equal(t, "hi\n", out.String())
}

func TestRunTableShowsTheEnvironmentPath(t *testing.T) {
	require.Equal(t, "shop/prod", environment(&runv1.Run{ResourceName: "projects/shop/environments/prod/runs/" + testRunID, EnvironmentId: "env-1"}))
	require.Equal(t, "env-1", environment(&runv1.Run{EnvironmentId: "env-1"}))
}
