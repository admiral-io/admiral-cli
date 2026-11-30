package component

import (
	"context"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	changesetv1 "go.admiral.io/sdk/proto/admiral/api/changeset/v1"
	environmentv1 "go.admiral.io/sdk/proto/admiral/api/environment/v1"
	registryv1 "go.admiral.io/sdk/proto/admiral/api/registry/v1"
	sourcev1 "go.admiral.io/sdk/proto/admiral/api/source/v1"
)

// The deploy script reads publish -o name as NAME@DIGEST and splits it on
// @, so the name is the short name, never components/NAME.
func TestPublishedRefIsNameAtDigest(t *testing.T) {
	comp := &registryv1.Component{ResourceName: "components/admiral-platform", Name: "admiral-platform"}
	ver := &registryv1.Version{Digest: "sha256:3f9a"}
	assert.Equal(t, "admiral-platform@sha256:3f9a", publishedRef(comp, ver))
}

func TestComponentName(t *testing.T) {
	assert.Equal(t, "components/cloud-sql", componentName("cloud-sql"))
	assert.Equal(t, "components/cmp-7q2k9m4x8p1c", componentName("cmp-7q2k9m4x8p1c"))
	assert.Equal(t, "components/cloud-sql", componentName("components/cloud-sql"))
}

func TestVersionFilterIsAnUnprefixedEnum(t *testing.T) {
	assert.Equal(t, "", versionFilter(""))
	assert.Equal(t, "status = PUBLISHED", versionFilter("published"))
	assert.Equal(t, "status = REVOKED", versionFilter("revoked"))
}

type liveClient struct {
	environmentv1.EnvironmentAPIClient
	req *environmentv1.ListEnvironmentComponentsRequest
}

func (c *liveClient) ListEnvironmentComponents(_ context.Context, req *environmentv1.ListEnvironmentComponentsRequest, _ ...grpc.CallOption) (*environmentv1.ListEnvironmentComponentsResponse, error) {
	c.req = req

	return &environmentv1.ListEnvironmentComponentsResponse{
		Components: []*environmentv1.EnvironmentComponent{
			{ResourceName: "projects/shop/environments/staging/components/api", Name: "api", Version: &changesetv1.VersionRef{VersionId: "ver-1"}},
			{ResourceName: "projects/shop/environments/prod/components/api", Name: "api", Version: &changesetv1.VersionRef{VersionId: "ver-1"}},
		},
		UnreadableEnvironments: 1,
	}, nil
}

// Where a component runs is one list across every environment, filtered
// by the component's uid, and each environment is named as typed.
func TestRunningVersionsListsAcrossEnvironments(t *testing.T) {
	c := &liveClient{}
	runs, unreadable, err := runningVersions(context.Background(), c, "cmp-1")
	require.NoError(t, err)
	assert.Equal(t, "projects/-/environments/-", c.req.GetParent())
	assert.Equal(t, `version.component_id = "cmp-1"`, c.req.GetFilter())
	assert.Equal(t, map[string][]string{"ver-1": {"shop/prod", "shop/staging"}}, runs)
	assert.Equal(t, int32(1), unreadable)
}

type sourcesByUID struct {
	sourcev1.SourceAPIClient
	filter string
}

func (c *sourcesByUID) ListSources(_ context.Context, req *sourcev1.ListSourcesRequest, _ ...grpc.CallOption) (*sourcev1.ListSourcesResponse, error) {
	c.filter = req.GetFilter()
	return &sourcev1.ListSourcesResponse{Sources: []*sourcev1.Source{{Uid: "src-1", ResourceName: "sources/argo-helm", Name: "argo-helm"}}}, nil
}

// A table names an origin's source by its name, read by uid in one call.
func TestSourceNamesReadsByUID(t *testing.T) {
	c := &sourcesByUID{}
	comps := []*registryv1.Component{
		{Origin: sourceOrigin("src-1", "a")}, {Origin: sourceOrigin("src-2", "b")}, {Origin: sourceOrigin("src-1", "c")}, {Origin: publishedOrigin},
	}
	got := sourceNames(&cobra.Command{}, c, comps...)
	assert.Equal(t, `(uid = "src-1" OR uid = "src-2")`, c.filter)
	assert.Equal(t, map[string]string{"src-1": "argo-helm"}, got)

	c = &sourcesByUID{}
	assert.Empty(t, sourceNames(&cobra.Command{}, c, &registryv1.Component{Origin: publishedOrigin}))
	assert.Empty(t, c.filter, "no origin through a source reads nothing")
}
