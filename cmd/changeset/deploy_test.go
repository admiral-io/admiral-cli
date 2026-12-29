package changeset

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"go.admiral.io/cli/internal/client"
	"go.admiral.io/cli/internal/credentials"
	"go.admiral.io/cli/internal/names"
	"go.admiral.io/cli/internal/output"
	agentv1 "go.admiral.io/sdk/proto/admiral/api/agent/v1"
	changesetv1 "go.admiral.io/sdk/proto/admiral/api/changeset/v1"
	environmentv1 "go.admiral.io/sdk/proto/admiral/api/environment/v1"
	registryv1 "go.admiral.io/sdk/proto/admiral/api/registry/v1"
	runv1 "go.admiral.io/sdk/proto/admiral/api/run/v1"
)

// The deploy script (admiral-platform/.github/scripts/admiral-deploy.sh)
// drives Admiral's own releases with these command lines. Each test runs one
// over gRPC and pins the names and filters it sends and what it prints.

const (
	deployCS     = "cs-d3pl0y000001"
	deployCSName = "projects/admiral/environments/prod/changesets/" + deployCS
	deployRun    = "run-d3pl0y000001"
	deployRunNm  = "projects/admiral/environments/prod/runs/" + deployRun
	deployDigest = "sha256:3f9a0000000000000000000000000000000000000000000000000000000000aa"
)

// deployServer answers the changeset and run RPCs the deploy script makes
// and records every request.
type deployServer struct {
	changesetv1.UnimplementedChangeSetAPIServer
	runv1.UnimplementedRunAPIServer
	environmentv1.UnimplementedEnvironmentAPIServer
	registryv1.UnimplementedRegistryAPIServer

	// live is the registry component id each live component runs.
	live map[string]string

	mu   sync.Mutex
	reqs map[string][]proto.Message
}

func (s *deployServer) record(method string, m proto.Message) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.reqs == nil {
		s.reqs = map[string][]proto.Message{}
	}

	s.reqs[method] = append(s.reqs[method], proto.Clone(m))
}

func (s *deployServer) got(t *testing.T, method string) []proto.Message {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.reqs[method]
}

// as is m as a T, failing the test otherwise.
func as[T proto.Message](t *testing.T, m proto.Message) T {
	t.Helper()

	v, ok := m.(T)
	require.True(t, ok, "got %T", m)

	return v
}

// first is the first request the server got for method.
func first[T proto.Message](t *testing.T, s *deployServer, method string) T {
	t.Helper()

	reqs := s.got(t, method)
	require.NotEmpty(t, reqs, method)

	return as[T](t, reqs[0])
}

func deployChangeSet() *changesetv1.ChangeSet {
	return &changesetv1.ChangeSet{
		Id: deployCS, ResourceName: deployCSName, Title: "admiral-platform 35bd16b",
		Status: changesetv1.ChangeSet_OPEN, LatestRevisionId: "rev-2", LatestRunId: deployRun,
	}
}

func plannedRun() *runv1.Run {
	return &runv1.Run{
		Id: deployRun, ResourceName: deployRunNm, ChangeSetId: deployCS,
		Plan: &runv1.PlanPhase{Status: runv1.PlanPhase_SUCCEEDED, PlanDigest: deployDigest},
	}
}

func (s *deployServer) GetEnvironment(_ context.Context, req *environmentv1.GetEnvironmentRequest) (*environmentv1.GetEnvironmentResponse, error) {
	s.record("GetEnvironment", req)
	return &environmentv1.GetEnvironmentResponse{Environment: &environmentv1.Environment{ResourceName: req.GetResourceName()}}, nil
}

func (s *deployServer) GetEnvironmentComponent(_ context.Context, req *environmentv1.GetEnvironmentComponentRequest) (*environmentv1.GetEnvironmentComponentResponse, error) {
	s.record("GetEnvironmentComponent", req)

	cmp, ok := s.live[names.Last(req.GetResourceName())]
	if !ok {
		return nil, status.Error(codes.NotFound, "no live component")
	}

	return &environmentv1.GetEnvironmentComponentResponse{Component: &environmentv1.EnvironmentComponent{
		ResourceName: req.GetResourceName(), Version: &changesetv1.VersionRef{ComponentId: cmp},
	}}, nil
}

func (s *deployServer) GetComponent(_ context.Context, req *registryv1.GetComponentRequest) (*registryv1.GetComponentResponse, error) {
	s.record("GetComponent", req)

	return &registryv1.GetComponentResponse{Component: &registryv1.Component{
		Id: "cmp-" + names.Last(req.GetResourceName()), ResourceName: req.GetResourceName(),
	}}, nil
}

func (s *deployServer) ListChangeSets(_ context.Context, req *changesetv1.ListChangeSetsRequest) (*changesetv1.ListChangeSetsResponse, error) {
	s.record("ListChangeSets", req)
	return &changesetv1.ListChangeSetsResponse{ChangeSets: []*changesetv1.ChangeSet{deployChangeSet()}}, nil
}

func (s *deployServer) CreateChangeSet(_ context.Context, req *changesetv1.CreateChangeSetRequest) (*changesetv1.CreateChangeSetResponse, error) {
	s.record("CreateChangeSet", req)
	return &changesetv1.CreateChangeSetResponse{ChangeSet: deployChangeSet()}, nil
}

func (s *deployServer) DiscardChangeSet(_ context.Context, req *changesetv1.DiscardChangeSetRequest) (*changesetv1.DiscardChangeSetResponse, error) {
	s.record("DiscardChangeSet", req)
	return &changesetv1.DiscardChangeSetResponse{}, nil
}

func (s *deployServer) EditChangeSet(_ context.Context, req *changesetv1.EditChangeSetRequest) (*changesetv1.EditChangeSetResponse, error) {
	s.record("EditChangeSet", req)

	return &changesetv1.EditChangeSetResponse{
		ChangeSet: deployChangeSet(),
		Revision:  &changesetv1.Revision{Id: "rev-d3pl0y000002", Number: 2},
	}, nil
}

func (s *deployServer) GetChangeSet(_ context.Context, req *changesetv1.GetChangeSetRequest) (*changesetv1.GetChangeSetResponse, error) {
	s.record("GetChangeSet", req)

	return &changesetv1.GetChangeSetResponse{
		ChangeSet:      deployChangeSet(),
		LatestRevision: &changesetv1.Revision{Id: "rev-d3pl0y000002", Number: 2},
	}, nil
}

func (s *deployServer) GetComponentValues(_ context.Context, req *changesetv1.GetComponentValuesRequest) (*changesetv1.GetComponentValuesResponse, error) {
	s.record("GetComponentValues", req)

	return &changesetv1.GetComponentValuesResponse{
		TreeJson: `{"image":{"tag":"cea12b5"}}`, LatestRevisionNumber: 2, BaseDigest: deployDigest,
	}, nil
}

func (s *deployServer) CreateRun(_ context.Context, req *runv1.CreateRunRequest) (*runv1.CreateRunResponse, error) {
	s.record("CreateRun", req)
	return &runv1.CreateRunResponse{Run: plannedRun()}, nil
}

func (s *deployServer) GetRun(_ context.Context, req *runv1.GetRunRequest) (*runv1.GetRunResponse, error) {
	s.record("GetRun", req)
	return &runv1.GetRunResponse{Run: plannedRun()}, nil
}

func (s *deployServer) GetRunPlanDiff(_ context.Context, req *runv1.GetRunPlanDiffRequest) (*runv1.GetRunPlanDiffResponse, error) {
	s.record("GetRunPlanDiff", req)
	return &runv1.GetRunPlanDiffResponse{Diff: &agentv1.PlanDiff{}}, nil
}

func (s *deployServer) ApplyRun(_ context.Context, req *runv1.ApplyRunRequest) (*runv1.ApplyRunResponse, error) {
	s.record("ApplyRun", req)

	r := plannedRun()
	r.Apply = &runv1.ApplyPhase{Status: runv1.ApplyPhase_SUCCEEDED}

	return &runv1.ApplyRunResponse{Run: r}, nil
}

func startDeployServer(t *testing.T) (*deployServer, string) {
	t.Helper()

	lis, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)

	srv := &deployServer{}
	g := grpc.NewServer()
	changesetv1.RegisterChangeSetAPIServer(g, srv)
	runv1.RegisterRunAPIServer(g, srv)
	environmentv1.RegisterEnvironmentAPIServer(g, srv)
	registryv1.RegisterRegistryAPIServer(g, srv)

	go func() { _ = g.Serve(lis) }()

	t.Cleanup(g.Stop)

	return srv, lis.Addr().String()
}

// runDeploy runs one changeset command line against addr, as the script
// would with -o set, and returns its stdout.
func runDeploy(t *testing.T, addr string, format output.Format, args ...string) string {
	t.Helper()
	t.Setenv(credentials.EnvAPIKey, "admp_ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopq1ZqpkG")
	t.Setenv("ADMIRAL_NO_INPUT", "1")

	opts := &client.Options{ServerAddr: addr, PlainText: true, ConfigDir: t.TempDir(), OutputFormat: format}
	cmd := NewChangeSetCmd(opts).Cmd

	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(args)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	require.NoError(t, cmd.ExecuteContext(ctx), "stderr: %s", errOut.String())

	return out.String()
}

func deployErr(t *testing.T, addr string, args ...string) error {
	t.Helper()
	t.Setenv(credentials.EnvAPIKey, "admp_ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopq1ZqpkG")
	t.Setenv("ADMIRAL_NO_INPUT", "1")

	opts := &client.Options{ServerAddr: addr, PlainText: true, ConfigDir: t.TempDir(), OutputFormat: output.FormatTable}
	cmd := NewChangeSetCmd(opts).Cmd

	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	return cmd.ExecuteContext(ctx)
}

func writeFile(t *testing.T, name, data string) string {
	t.Helper()

	p := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(p, []byte(data), 0o600))

	return p
}

func TestDeployListsOpenChangeSetsAsJSON(t *testing.T) {
	srv, addr := startDeployServer(t)

	out := runDeploy(t, addr, output.FormatJSON, "list", "admiral/prod", "--status", "open", "--all")

	reqs := srv.got(t, "ListChangeSets")
	require.Len(t, reqs, 1)

	req := as[*changesetv1.ListChangeSetsRequest](t, reqs[0])
	assert.Equal(t, "projects/admiral/environments/prod", req.GetParent())
	assert.Equal(t, "status = OPEN", req.GetFilter())

	// The script selects by title and passes .id to discard.
	var css []map[string]any

	require.NoError(t, json.Unmarshal([]byte(out), &css))
	require.Len(t, css, 1)
	assert.Equal(t, deployCS, css[0]["id"])
	assert.Equal(t, "admiral-platform 35bd16b", css[0]["title"])
}

func TestListWithNoEnvironmentReadsAcrossEveryOne(t *testing.T) {
	srv, addr := startDeployServer(t)

	runDeploy(t, addr, output.FormatJSON, "list", "--status", "open")

	req := as[*changesetv1.ListChangeSetsRequest](t, srv.got(t, "ListChangeSets")[0])
	assert.Equal(t, "projects/-/environments/-", req.GetParent())
	assert.Equal(t, "status = OPEN", req.GetFilter())
}

func TestDeployDiscardsByUIDOrName(t *testing.T) {
	for _, ref := range []string{deployCS, deployCSName} {
		srv, addr := startDeployServer(t)

		runDeploy(t, addr, output.FormatTable, "discard", ref, "--reason", "stale", "--yes")

		reqs := srv.got(t, "DiscardChangeSet")
		require.Len(t, reqs, 1, ref)

		want := deployCSName
		if ref == deployCS {
			want = "projects/-/environments/-/changesets/" + deployCS
		}

		got := as[*changesetv1.DiscardChangeSetRequest](t, reqs[0])
		assert.Equal(t, want, got.GetResourceName(), ref)
		assert.Equal(t, "stale", got.GetReason())
	}
}

func TestDeployCreatePrintsTheUID(t *testing.T) {
	srv, addr := startDeployServer(t)

	out := runDeploy(t, addr, output.FormatName, "create", "admiral/prod", "--title", "admiral-platform 35bd16b")
	assert.Equal(t, deployCS+"\n", out)

	req := first[*changesetv1.CreateChangeSetRequest](t, srv, "CreateChangeSet")
	assert.Equal(t, "projects/admiral/environments/prod", req.GetParent())
	assert.Equal(t, "admiral-platform 35bd16b", req.GetChangeSet().GetTitle())
}

func TestDeployAddsThePublishedChart(t *testing.T) {
	srv, addr := startDeployServer(t)
	values := writeFile(t, "values.yaml", "replicas: 2\n")

	runDeploy(t, addr, output.FormatTable, "add", deployCS, "admiral-platform@"+deployDigest,
		"--values", values, "--set-string", "image.tag=35bd16b", "--plan")

	edit := first[*changesetv1.EditChangeSetRequest](t, srv, "EditChangeSet")
	assert.Equal(t, "projects/-/environments/-/changesets/"+deployCS, edit.GetResourceName())

	add := edit.GetEdits()[0].GetAddComponent()
	assert.Equal(t, "admiral-platform", add.GetName())
	assert.Equal(t, "components/admiral-platform", add.GetVersion().GetResourceName())
	assert.Equal(t, deployDigest, add.GetVersion().GetReference())

	set := edit.GetEdits()[1].GetSetValue()
	assert.Equal(t, "admiral-platform", set.GetComponent())
	assert.Equal(t, []string{"image", "tag"}, keys(set.GetPath().GetSegments()))

	run := first[*runv1.CreateRunRequest](t, srv, "CreateRun")
	assert.Equal(t, "projects/admiral/environments/prod", run.GetParent())
	assert.Equal(t, deployCS, run.GetRun().GetChangeSetId())
	assert.Equal(t, "rev-d3pl0y000002", run.GetRun().GetRevisionId())

	diff := first[*runv1.GetRunPlanDiffRequest](t, srv, "GetRunPlanDiff")
	assert.Equal(t, deployRunNm+"/planDiff", diff.GetResourceName())
}

func TestDeployAddsOverTheLiveComponent(t *testing.T) {
	srv, addr := startDeployServer(t)
	srv.live = map[string]string{"admiral-platform": "cmp-admiral-platform"}
	values := writeFile(t, "values.yaml", "replicas: 2\n")

	runDeploy(t, addr, output.FormatTable, "add", deployCS, "admiral-platform@"+deployDigest,
		"--values", values, "--set-string", "image.tag=35bd16b")

	live := first[*environmentv1.GetEnvironmentComponentRequest](t, srv, "GetEnvironmentComponent")
	assert.Equal(t, "projects/admiral/environments/prod/components/admiral-platform", live.GetResourceName())

	edits := srv.got(t, "EditChangeSet")
	require.Len(t, edits, 1, "the version, the values and the tag are one revision")

	edit := as[*changesetv1.EditChangeSetRequest](t, edits[0])
	assert.Equal(t, int32(2), edit.GetIfRevision(), "a whole-tree replace is guarded by the revision add read")

	es := edit.GetEdits()
	require.Len(t, es, 3)

	to := es[0].GetSetVersion()
	assert.Equal(t, "admiral-platform", to.GetComponent())
	assert.Equal(t, deployDigest, to.GetReference())

	vals := es[1].GetReplaceValues()
	assert.Equal(t, "admiral-platform", vals.GetComponent())
	assert.JSONEq(t, `{"replicas":2}`, vals.GetTreeJson())

	assert.Equal(t, []string{"image", "tag"}, keys(es[2].GetSetValue().GetPath().GetSegments()))
}

// Without --values a live component's values are cleared, as a first add
// starts with none.
func TestDeployAddsOverTheLiveComponentWithNoValues(t *testing.T) {
	srv, addr := startDeployServer(t)
	srv.live = map[string]string{"admiral-platform": "cmp-admiral-platform"}

	runDeploy(t, addr, output.FormatTable, "add", deployCS, "admiral-platform:v2")

	es := first[*changesetv1.EditChangeSetRequest](t, srv, "EditChangeSet").GetEdits()
	require.Len(t, es, 2)
	assert.Equal(t, "v2", es[0].GetSetVersion().GetReference())
	assert.JSONEq(t, `{}`, es[1].GetReplaceValues().GetTreeJson())
}

// A version only moves within one registry component, so a name that runs
// another one is refused rather than resolved against the wrong chart.
func TestDeployRefusesANameThatRunsAnotherComponent(t *testing.T) {
	srv, addr := startDeployServer(t)
	srv.live = map[string]string{"api": "cmp-other-chart"}

	err := deployErr(t, addr, "add", deployCS, "admiral-platform@"+deployDigest, "--name", "api")
	require.ErrorContains(t, err, `"api" runs another registry component`)
	assert.Empty(t, srv.got(t, "EditChangeSet"))
}

func TestDeploySetsTheVersionAndTheImageTag(t *testing.T) {
	srv, addr := startDeployServer(t)

	runDeploy(t, addr, output.FormatTable, "set", deployCS, "admiral-platform", "--to", deployDigest)
	runDeploy(t, addr, output.FormatTable, "set", deployCS, "--set-string", "admiral-platform.image.tag=35bd16b", "--plan")

	edits := srv.got(t, "EditChangeSet")
	require.Len(t, edits, 2)

	to := as[*changesetv1.EditChangeSetRequest](t, edits[0])
	assert.Equal(t, "projects/-/environments/-/changesets/"+deployCS, to.GetResourceName())
	assert.Equal(t, "admiral-platform", to.GetEdits()[0].GetSetVersion().GetComponent())
	assert.Equal(t, deployDigest, to.GetEdits()[0].GetSetVersion().GetReference())

	tag := as[*changesetv1.EditChangeSetRequest](t, edits[1]).GetEdits()[0].GetSetValue()
	assert.Equal(t, []string{"image", "tag"}, keys(tag.GetPath().GetSegments()))
	assert.Equal(t, `"35bd16b"`, tag.GetValueJson())
}

func TestDeployDownloadsAndUploadsValues(t *testing.T) {
	srv, addr := startDeployServer(t)

	out := runDeploy(t, addr, output.FormatTable, "values", deployCS, "admiral-platform")

	get := first[*changesetv1.GetComponentValuesRequest](t, srv, "GetComponentValues")
	assert.Equal(t, "projects/-/environments/-/changesets/"+deployCS+"/components/admiral-platform", get.GetResourceName())

	// The script keeps the header lines and appends its own values file.
	var header []string

	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "#") {
			header = append(header, l)
		}
	}

	assert.Contains(t, header, "# changeset: "+deployCS)
	assert.Contains(t, header, "# component: admiral-platform")
	assert.Contains(t, header, "# revision: 2")

	upload := writeFile(t, "upload.yaml", strings.Join(header, "\n")+"\nreplicas: 3\n")
	runDeploy(t, addr, output.FormatTable, "values", deployCS, "admiral-platform", "--values", upload)

	edit := first[*changesetv1.EditChangeSetRequest](t, srv, "EditChangeSet")
	assert.Equal(t, "projects/-/environments/-/changesets/"+deployCS, edit.GetResourceName())
	assert.Equal(t, int32(2), edit.GetIfRevision())
	assert.Equal(t, "admiral-platform", edit.GetEdits()[0].GetReplaceValues().GetComponent())
}

func TestDeployPlansAndApplies(t *testing.T) {
	srv, addr := startDeployServer(t)

	runDeploy(t, addr, output.FormatTable, "plan", deployCS)

	get := first[*changesetv1.GetChangeSetRequest](t, srv, "GetChangeSet")
	assert.Equal(t, "projects/-/environments/-/changesets/"+deployCS, get.GetResourceName())
	assert.Equal(t, "projects/admiral/environments/prod", first[*runv1.CreateRunRequest](t, srv, "CreateRun").GetParent())

	runDeploy(t, addr, output.FormatTable, "apply", deployCS, "--yes", "--wait-timeout", "15m")

	runReq := first[*runv1.GetRunRequest](t, srv, "GetRun")
	assert.Equal(t, "projects/-/environments/-/runs/"+deployRun, runReq.GetResourceName())

	apply := first[*runv1.ApplyRunRequest](t, srv, "ApplyRun")
	assert.Equal(t, deployRunNm, apply.GetResourceName())
	assert.Equal(t, deployDigest, apply.GetPlanDigest())
}
