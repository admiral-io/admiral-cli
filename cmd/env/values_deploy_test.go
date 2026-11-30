package env

import (
	"bytes"
	"context"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gopkg.in/yaml.v3"

	"go.admiral.io/cli/internal/client"
	"go.admiral.io/cli/internal/credentials"
	"go.admiral.io/cli/internal/output"
	environmentv1 "go.admiral.io/sdk/proto/admiral/api/environment/v1"
)

// valuesServer serves one live component, admiral/prod's admiral-platform.
type valuesServer struct {
	environmentv1.UnimplementedEnvironmentAPIServer

	got []string
}

func (s *valuesServer) GetEnvironment(_ context.Context, req *environmentv1.GetEnvironmentRequest) (*environmentv1.GetEnvironmentResponse, error) {
	if req.GetResourceName() != "projects/admiral/environments/prod" {
		return nil, status.Error(codes.NotFound, "environment not found")
	}

	return &environmentv1.GetEnvironmentResponse{Environment: &environmentv1.Environment{ResourceName: req.GetResourceName()}}, nil
}

func (s *valuesServer) GetEnvironmentComponentValues(_ context.Context, req *environmentv1.GetEnvironmentComponentValuesRequest) (*environmentv1.GetEnvironmentComponentValuesResponse, error) {
	s.got = append(s.got, req.GetResourceName())
	if req.GetResourceName() != "projects/admiral/environments/prod/components/admiral-platform" {
		return nil, status.Error(codes.NotFound, "component not found")
	}

	return &environmentv1.GetEnvironmentComponentValuesResponse{TreeJson: `{"image":{"tag":"35bd16b"}}`}, nil
}

// runValues runs `admiral env values ARGS` against a valuesServer as the
// deploy script (admiral-platform/.github/scripts/admiral-deploy.sh) does.
func runValues(t *testing.T, args ...string) (*valuesServer, string, error) {
	t.Helper()

	lis, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)

	srv := &valuesServer{}
	g := grpc.NewServer()
	environmentv1.RegisterEnvironmentAPIServer(g, srv)

	go func() { _ = g.Serve(lis) }()

	t.Cleanup(g.Stop)
	t.Setenv(credentials.EnvAPIKey, "admp_ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopq1ZqpkG")
	t.Setenv("ADMIRAL_NO_INPUT", "1")

	opts := &client.Options{ServerAddr: lis.Addr().String(), PlainText: true, ConfigDir: t.TempDir(), OutputFormat: output.FormatTable}
	cmd := NewEnvCmd(opts).Cmd

	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(append([]string{"values"}, args...))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	err = cmd.ExecuteContext(ctx)

	return srv, out.String(), err
}

func TestDeployReadsTheLiveImageTag(t *testing.T) {
	srv, out, err := runValues(t, "admiral/prod", "admiral-platform")
	require.NoError(t, err)
	require.Equal(t, []string{"projects/admiral/environments/prod/components/admiral-platform"}, srv.got)

	var values struct {
		Image struct {
			Tag string `yaml:"tag"`
		} `yaml:"image"`
	}

	require.NoError(t, yaml.Unmarshal([]byte(out), &values), out)
	require.Equal(t, "35bd16b", values.Image.Tag, "the script reads .image.tag from stdout")
}

// The script reads a failure as "not deployed yet".
func TestDeployValuesOfAnAbsentComponentFails(t *testing.T) {
	_, out, err := runValues(t, "admiral/prod", "admiral-web")
	require.Error(t, err)
	require.Empty(t, out)
}
