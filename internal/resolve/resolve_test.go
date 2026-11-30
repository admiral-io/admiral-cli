package resolve

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"go.admiral.io/cli/internal/cmderr"
	environmentv1 "go.admiral.io/sdk/proto/admiral/api/environment/v1"
	projectv1 "go.admiral.io/sdk/proto/admiral/api/project/v1"
)

type projectClient struct {
	projectv1.ProjectAPIClient
	projects []*projectv1.Project
	filter   string
	got      []string
	err      error
}

func (m *projectClient) GetProject(_ context.Context, req *projectv1.GetProjectRequest, _ ...grpc.CallOption) (*projectv1.GetProjectResponse, error) {
	m.got = append(m.got, req.GetResourceName())
	if m.err != nil {
		return nil, m.err
	}

	for _, p := range m.projects {
		if p.GetResourceName() == req.GetResourceName() {
			return &projectv1.GetProjectResponse{Project: p}, nil
		}
	}

	return nil, status.Error(codes.NotFound, "project not found")
}

func (m *projectClient) ListProjects(_ context.Context, req *projectv1.ListProjectsRequest, _ ...grpc.CallOption) (*projectv1.ListProjectsResponse, error) {
	m.filter = req.Filter
	return &projectv1.ListProjectsResponse{Projects: m.projects}, m.err
}

type envClient struct {
	environmentv1.EnvironmentAPIClient
	envs   []*environmentv1.Environment
	parent string
	filter string
	got    []string
}

func (m *envClient) GetEnvironment(_ context.Context, req *environmentv1.GetEnvironmentRequest, _ ...grpc.CallOption) (*environmentv1.GetEnvironmentResponse, error) {
	m.got = append(m.got, req.GetResourceName())
	for _, e := range m.envs {
		if e.GetResourceName() == req.GetResourceName() {
			return &environmentv1.GetEnvironmentResponse{Environment: e}, nil
		}
	}

	return nil, status.Error(codes.NotFound, "environment not found")
}

func (m *envClient) ListEnvironments(_ context.Context, req *environmentv1.ListEnvironmentsRequest, _ ...grpc.CallOption) (*environmentv1.ListEnvironmentsResponse, error) {
	m.parent, m.filter = req.GetParent(), req.GetFilter()
	return &environmentv1.ListEnvironmentsResponse{Environments: m.envs}, nil
}

const (
	projectUID = "prj-7q2k9m4x8p1c"
	envUID     = "env-3h8w1n6r0t5z"
)

var noCalls = &projectClient{err: errors.New("must not be called")}

func TestIsID(t *testing.T) {
	require.True(t, IsID("prj", projectUID))
	require.False(t, IsID("env", projectUID), "another kind's id is a name")
	require.False(t, IsID("prj", "shop"))
	require.False(t, IsID("prj", "prj-7Q2K9M4X8P1C"))
	require.False(t, IsID("prj", projectUID+"x"))
}

func TestProject_NameIsReadByName(t *testing.T) {
	c := &projectClient{projects: []*projectv1.Project{{Uid: projectUID, ResourceName: "projects/shop", Name: "shop"}}}
	name, err := Project(context.Background(), c, "shop")
	require.NoError(t, err)
	require.Equal(t, "projects/shop", name)

	name, err = Project(context.Background(), c, "projects/shop")
	require.NoError(t, err)
	require.Equal(t, "projects/shop", name, "a full name passes through")
	require.Equal(t, []string{"projects/shop", "projects/shop"}, c.got)
	require.Empty(t, c.filter, "a name needs no list")
}

// A typo is a NotFoundError with its remedy, not the server's bare NotFound.
func TestProject_NameTypoNamesTheRemedy(t *testing.T) {
	_, err := Project(context.Background(), &projectClient{}, "shpo")
	require.EqualError(t, err, `project "shpo" not found`)
	require.Equal(t, "To see projects, run: admiral project list", cmderr.Hint(err))

	var nf *NotFoundError
	require.ErrorAs(t, err, &nf)
}

func TestProject_UIDIsLookedUp(t *testing.T) {
	c := &projectClient{projects: []*projectv1.Project{{Uid: projectUID, ResourceName: "projects/shop", Name: "shop"}}}
	name, err := Project(context.Background(), c, projectUID)
	require.NoError(t, err)
	require.Equal(t, "projects/shop", name)
	require.Equal(t, `uid = "prj-7q2k9m4x8p1c"`, c.filter)
}

func TestProject_Empty(t *testing.T) {
	_, err := Project(context.Background(), &projectClient{}, "")
	require.EqualError(t, err, "no project specified")
	require.Equal(t, cmderr.ExitUsage, cmderr.Code(err))
	require.Equal(t, "Pass --project.", cmderr.Hint(err))
}

func TestProject_UIDNotFound(t *testing.T) {
	_, err := Project(context.Background(), &projectClient{}, projectUID)
	require.EqualError(t, err, `project "prj-7q2k9m4x8p1c" not found`)
	require.Equal(t, "To see projects, run: admiral project list", cmderr.Hint(err))
	require.Equal(t, cmderr.ExitError, cmderr.Code(err))

	var nf *NotFoundError
	require.ErrorAs(t, err, &nf)
}

func TestEnvironment_UIDNeedsNoProject(t *testing.T) {
	envs := &envClient{envs: []*environmentv1.Environment{{Uid: envUID, ResourceName: "projects/shop/environments/prod", Name: "prod"}}}
	name, err := Environment(context.Background(), envs, noCalls, "", envUID)
	require.NoError(t, err)
	require.Equal(t, "projects/shop/environments/prod", name)
	require.Equal(t, "projects/-", envs.parent, "a uid is looked up across projects")
	require.Equal(t, `uid = "env-3h8w1n6r0t5z"`, envs.filter)
}

func TestEnvironment_NameNeedsProject(t *testing.T) {
	_, err := Environment(context.Background(), &envClient{}, &projectClient{}, "", "prod")
	require.EqualError(t, err, "no project specified")
	require.Equal(t, cmderr.ExitUsage, cmderr.Code(err))
	require.Equal(t, "Pass --project or give the environment as project/environment.", cmderr.Hint(err))
}

func TestEnvironment_NameIsReadByName(t *testing.T) {
	envs := &envClient{envs: []*environmentv1.Environment{{Uid: envUID, ResourceName: "projects/shop/environments/prod", Name: "prod"}}}
	name, err := Environment(context.Background(), envs, noCalls, "shop", "prod")
	require.NoError(t, err)
	require.Equal(t, "projects/shop/environments/prod", name)
	require.Equal(t, []string{"projects/shop/environments/prod"}, envs.got)

	projects := &projectClient{projects: []*projectv1.Project{{Uid: projectUID, ResourceName: "projects/shop", Name: "shop"}}}
	name, err = Environment(context.Background(), envs, projects, projectUID, "prod")
	require.NoError(t, err)
	require.Equal(t, "projects/shop/environments/prod", name, "the project may be a uid")
}

func TestEnvironment_NameTypoNamesTheRemedy(t *testing.T) {
	_, err := Environment(context.Background(), &envClient{}, noCalls, "shop", "prd")
	require.EqualError(t, err, `environment "prd" not found in project "shop"`)
	require.Equal(t, "To see environments, run: admiral env list --project shop", cmderr.Hint(err))
}
