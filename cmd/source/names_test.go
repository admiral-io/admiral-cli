package source

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	"go.admiral.io/cli/internal/flags"
	"go.admiral.io/cli/internal/iostreams"
	"go.admiral.io/cli/internal/output"
	credentialv1 "go.admiral.io/sdk/proto/admiral/api/credential/v1"
	sourcev1 "go.admiral.io/sdk/proto/admiral/api/source/v1"
)

type searchClient struct {
	sourcev1.SourceAPIClient
	asked []string
}

func (c *searchClient) ListSourceArtifacts(_ context.Context, req *sourcev1.ListSourceArtifactsRequest, _ ...grpc.CallOption) (*sourcev1.ListSourceArtifactsResponse, error) {
	c.asked = append(c.asked, req.GetResourceName())
	return &sourcev1.ListSourceArtifactsResponse{Artifacts: []*sourcev1.SourceArtifact{{Name: "argo-rollouts"}}}, nil
}

func (c *searchClient) ListSourceVersions(_ context.Context, req *sourcev1.ListSourceVersionsRequest, _ ...grpc.CallOption) (*sourcev1.ListSourceVersionsResponse, error) {
	c.asked = append(c.asked, req.GetResourceName()+" "+req.GetArtifact())
	return &sourcev1.ListSourceVersionsResponse{}, nil
}

// search addresses the source by its name, sources/{source}.
func TestSearchAddressesTheSourceByName(t *testing.T) {
	var out bytes.Buffer

	p := &output.Printer{Format: output.FormatName, IO: iostreams.New(strings.NewReader(""), &out, &bytes.Buffer{}, func(string) string { return "" })}
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	c := &searchClient{}
	src := &sourcev1.Source{ResourceName: "sources/argo-helm", Name: "argo-helm", Uid: "src-000000000001"}

	require.NoError(t, printArtifacts(cmd, c, p, src, flags.PagingOptions{}))
	require.NoError(t, printVersions(cmd, c, p, src, "argo-rollouts", flags.PagingOptions{}))
	assert.Equal(t, []string{"sources/argo-helm", "sources/argo-helm argo-rollouts"}, c.asked)
	assert.Equal(t, "argo-rollouts\n", out.String())
}

type credClient struct {
	credentialv1.CredentialAPIClient
	got string
}

func (c *credClient) GetCredential(_ context.Context, req *credentialv1.GetCredentialRequest, _ ...grpc.CallOption) (*credentialv1.GetCredentialResponse, error) {
	c.got = req.GetResourceName()
	if c.got != "credentials/infra-deploy" {
		return nil, errors.New("not found")
	}

	return &credentialv1.GetCredentialResponse{Credential: &credentialv1.Credential{Uid: "cred-000000000001"}}, nil
}

// A source's credential_id holds a uid, so a credential typed by name is
// read by its name for it, and a uid is taken as given.
func TestCredentialUID(t *testing.T) {
	c := &credClient{}
	uid, err := credentialUID(context.Background(), c, "infra-deploy")
	require.NoError(t, err)
	assert.Equal(t, "cred-000000000001", uid)
	assert.Equal(t, "credentials/infra-deploy", c.got)

	c = &credClient{}
	uid, err = credentialUID(context.Background(), c, "cred-7q2k9m4x8p1c")
	require.NoError(t, err)
	assert.Equal(t, "cred-7q2k9m4x8p1c", uid)
	assert.Empty(t, c.got, "a uid needs no read")
}
