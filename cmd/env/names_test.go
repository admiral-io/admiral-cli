package env

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"gopkg.in/yaml.v3"

	sdkclient "go.admiral.io/sdk/client"
	agentv1 "go.admiral.io/sdk/proto/admiral/api/agent/v1"
	changesetv1 "go.admiral.io/sdk/proto/admiral/api/changeset/v1"
	environmentv1 "go.admiral.io/sdk/proto/admiral/api/environment/v1"
	runv1 "go.admiral.io/sdk/proto/admiral/api/run/v1"
)

const prodName = "projects/shop/environments/prod"

// The deploy script reads `admiral env values shop/prod api` with yq, so
// the request must name the live component and stdout must be YAML.
func TestValuesNamesTheComponentAndPrintsYAML(t *testing.T) {
	require.Equal(t, "projects/shop/environments/prod/components/api", componentName(prodName, "api"))

	resp := &environmentv1.GetEnvironmentComponentValuesResponse{
		TreeJson:  `{"image":{"tag":"35bd16b"},"replicaCount":2}`,
		LastApply: &environmentv1.LastApply{ChangeSetId: "cs-1111aaaa2222", RevisionId: "rev-333344445555"},
	}
	text, err := valuesText("shop/prod", "api", resp, false)
	require.NoError(t, err)
	require.Contains(t, string(text), "# environment: shop/prod\n# component: api\n# applied by: cs-1111aaaa2222 rev-333344445555\n")

	var tree struct {
		Image struct {
			Tag string `yaml:"tag"`
		} `yaml:"image"`
	}
	require.NoError(t, yaml.Unmarshal(text, &tree))
	require.Equal(t, "35bd16b", tree.Image.Tag)
}

func TestCreateAndRenameRequests(t *testing.T) {
	req := createRequest("projects/shop", "prod", &environmentv1.Environment{Description: "Production"})
	require.Equal(t, "projects/shop", req.GetParent())
	require.Equal(t, "prod", req.GetEnvironment().GetName(), "the short name rides in the body")
	require.Empty(t, req.GetEnvironment().GetResourceName(), "the server names a new environment")

	ren := renameRequest(&environmentv1.Environment{ResourceName: prodName, Etag: "W/1"}, "production")
	require.Equal(t, prodName, ren.GetResourceName())
	require.Equal(t, "production", ren.GetNewName())
	require.Equal(t, "W/1", ren.GetEtag())
}

// recorder answers every read describe makes and keeps what it was asked.
type recorder struct {
	sdkclient.AdmiralClient
	runs      *runRecorder
	changeSet *changeSetRecorder
	agents    *agentRecorder
	envs      *envRecorder
}

func (r *recorder) Run() runv1.RunAPIClient                         { return r.runs }
func (r *recorder) ChangeSet() changesetv1.ChangeSetAPIClient       { return r.changeSet }
func (r *recorder) Agent() agentv1.AgentAPIClient                   { return r.agents }
func (r *recorder) Environment() environmentv1.EnvironmentAPIClient { return r.envs }

type runRecorder struct {
	runv1.RunAPIClient
	list *runv1.ListRunsRequest
	got  []string
}

func (s *runRecorder) ListRuns(_ context.Context, req *runv1.ListRunsRequest, _ ...grpc.CallOption) (*runv1.ListRunsResponse, error) {
	s.list = req
	return &runv1.ListRunsResponse{}, nil
}

func (s *runRecorder) GetRun(_ context.Context, req *runv1.GetRunRequest, _ ...grpc.CallOption) (*runv1.GetRunResponse, error) {
	s.got = append(s.got, req.GetResourceName())
	return &runv1.GetRunResponse{Run: &runv1.Run{}}, nil
}

type changeSetRecorder struct {
	changesetv1.ChangeSetAPIClient
	list *changesetv1.ListChangeSetsRequest
	got  []string
}

func (s *changeSetRecorder) ListChangeSets(_ context.Context, req *changesetv1.ListChangeSetsRequest, _ ...grpc.CallOption) (*changesetv1.ListChangeSetsResponse, error) {
	s.list = req
	return &changesetv1.ListChangeSetsResponse{}, nil
}

func (s *changeSetRecorder) GetChangeSet(_ context.Context, req *changesetv1.GetChangeSetRequest, _ ...grpc.CallOption) (*changesetv1.GetChangeSetResponse, error) {
	s.got = append(s.got, req.GetResourceName())
	return &changesetv1.GetChangeSetResponse{ChangeSet: &changesetv1.ChangeSet{LatestRunId: "run-222222222222"}}, nil
}

type agentRecorder struct {
	agentv1.AgentAPIClient
	filter string
	got    []string
}

func (s *agentRecorder) ListAgents(_ context.Context, req *agentv1.ListAgentsRequest, _ ...grpc.CallOption) (*agentv1.ListAgentsResponse, error) {
	s.filter = req.GetFilter()
	return &agentv1.ListAgentsResponse{Agents: []*agentv1.Agent{{Uid: "agt-aaaaaaaaaaaa", ResourceName: "agents/prod-cluster", Name: "prod-cluster"}}}, nil
}

func (s *agentRecorder) GetAgent(_ context.Context, req *agentv1.GetAgentRequest, _ ...grpc.CallOption) (*agentv1.GetAgentResponse, error) {
	s.got = append(s.got, req.GetResourceName())
	return &agentv1.GetAgentResponse{Agent: &agentv1.Agent{Uid: "agt-bbbbbbbbbbbb", ResourceName: req.GetResourceName()}}, nil
}

type envRecorder struct {
	environmentv1.EnvironmentAPIClient
	got []string
}

func (s *envRecorder) GetEnvironmentComponentValues(_ context.Context, req *environmentv1.GetEnvironmentComponentValuesRequest, _ ...grpc.CallOption) (*environmentv1.GetEnvironmentComponentValuesResponse, error) {
	s.got = append(s.got, req.GetResourceName())
	return &environmentv1.GetEnvironmentComponentValuesResponse{TreeJson: `{"a":1}`}, nil
}

func newRecorder() *recorder {
	return &recorder{runs: &runRecorder{}, changeSet: &changeSetRecorder{}, agents: &agentRecorder{}, envs: &envRecorder{}}
}

func TestDescribeReadsByNameAndParent(t *testing.T) {
	ctx := context.Background()
	c := newRecorder()

	_, _, err := listRecentRuns(ctx, c, prodName)
	require.NoError(t, err)
	require.Equal(t, prodName, c.runs.list.GetParent(), "the environment is the parent, not a filter")
	require.Empty(t, c.runs.list.GetFilter())

	_, err = listOpenChangeSets(ctx, c, prodName)
	require.NoError(t, err)
	require.Equal(t, prodName, c.changeSet.list.GetParent())
	require.Equal(t, "status = OPEN", c.changeSet.list.GetFilter())

	got := agentNames(ctx, c, []*environmentv1.AgentAssignment{{AgentId: "agt-aaaaaaaaaaaa"}, {AgentId: "agt-cccccccccccc"}})
	require.Equal(t, `(uid = "agt-aaaaaaaaaaaa" OR uid = "agt-cccccccccccc")`, c.agents.filter)
	require.Equal(t, map[string]string{"agt-aaaaaaaaaaaa": "prod-cluster"}, got, "an agent is shown by its name")

	v := componentValues(ctx, c, []*environmentv1.EnvironmentComponent{{ResourceName: prodName + "/components/api", Name: "api"}})
	require.Equal(t, []string{prodName + "/components/api"}, c.envs.got)
	require.Equal(t, []string{"a"}, v["api"].paths, "values are keyed by the component's name")

	runOr(ctx, c, "run-111111111111", "cs-1111aaaa2222")
	runOr(ctx, c, "", "cs-1111aaaa2222")
	require.Equal(t, []string{"projects/-/environments/-/runs/run-111111111111", "projects/-/environments/-/runs/run-222222222222"}, c.runs.got)
	require.Equal(t, []string{"projects/-/environments/-/changesets/cs-1111aaaa2222"}, c.changeSet.got)
}

// An assignment holds the agent's uid, so a name is read for it and a uid
// passes through.
func TestAgentUID(t *testing.T) {
	c := newRecorder()

	uid, err := agentUID(context.Background(), c.agents, "agt-aaaaaaaaaaaa")
	require.NoError(t, err)
	require.Equal(t, "agt-aaaaaaaaaaaa", uid)
	require.Empty(t, c.agents.got)

	uid, err = agentUID(context.Background(), c.agents, "prod-cluster")
	require.NoError(t, err)
	require.Equal(t, "agt-bbbbbbbbbbbb", uid)
	require.Equal(t, []string{"agents/prod-cluster"}, c.agents.got)
}
