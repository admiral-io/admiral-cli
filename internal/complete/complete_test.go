package complete

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"go.admiral.io/cli/internal/client"
	sdkclient "go.admiral.io/sdk/client"
	environmentv1 "go.admiral.io/sdk/proto/admiral/api/environment/v1"
	projectv1 "go.admiral.io/sdk/proto/admiral/api/project/v1"
	registryv1 "go.admiral.io/sdk/proto/admiral/api/registry/v1"
)

type fakeClient struct {
	sdkclient.AdmiralClient
	apps *appClient
	envs *envClient
	regs *registryClient
	css  *changeSetClient
}

func (f *fakeClient) Project() projectv1.ProjectAPIClient             { return f.apps }
func (f *fakeClient) Environment() environmentv1.EnvironmentAPIClient { return f.envs }
func (f *fakeClient) Registry() registryv1.RegistryAPIClient          { return f.regs }
func (f *fakeClient) Close() error                                    { return nil }

// registryClient serves one page of components and answers GetComponent
// by name from the same list, recording the name it was asked for.
type registryClient struct {
	registryv1.RegistryAPIClient
	components []*registryv1.Component
	got        string
}

func (m *registryClient) ListComponents(_ context.Context, _ *registryv1.ListComponentsRequest, _ ...grpc.CallOption) (*registryv1.ListComponentsResponse, error) {
	return &registryv1.ListComponentsResponse{Components: m.components}, nil
}

func (m *registryClient) GetComponent(_ context.Context, req *registryv1.GetComponentRequest, _ ...grpc.CallOption) (*registryv1.GetComponentResponse, error) {
	m.got = req.GetResourceName()
	for _, c := range m.components {
		if c.ResourceName == req.GetResourceName() {
			return &registryv1.GetComponentResponse{Component: c}, nil
		}
	}

	return nil, errors.New("not found")
}

// envClient serves one page of environments and records the project
// it was asked for, so a test can check the scope.
type envClient struct {
	environmentv1.EnvironmentAPIClient
	envs   []*environmentv1.Environment
	parent string
}

func (m *envClient) GetEnvironment(_ context.Context, req *environmentv1.GetEnvironmentRequest, _ ...grpc.CallOption) (*environmentv1.GetEnvironmentResponse, error) {
	for _, e := range m.envs {
		if e.GetResourceName() == req.GetResourceName() {
			return &environmentv1.GetEnvironmentResponse{Environment: e}, nil
		}
	}

	return nil, status.Error(codes.NotFound, "environment not found")
}

func (m *envClient) ListEnvironments(_ context.Context, req *environmentv1.ListEnvironmentsRequest, _ ...grpc.CallOption) (*environmentv1.ListEnvironmentsResponse, error) {
	m.parent = req.GetParent()

	var out []*environmentv1.Environment

	for _, e := range m.envs {
		if strings.HasPrefix(e.GetResourceName(), m.parent+"/") {
			out = append(out, e)
		}
	}

	if len(out) == 0 {
		return nil, errors.New("project not found")
	}

	return &environmentv1.ListEnvironmentsResponse{Environments: out}, nil
}

type appClient struct {
	projectv1.ProjectAPIClient
	pages [][]*projectv1.Project // one entry per page
	calls int
	err   error
}

func (m *appClient) GetProject(_ context.Context, req *projectv1.GetProjectRequest, _ ...grpc.CallOption) (*projectv1.GetProjectResponse, error) {
	for _, page := range m.pages {
		for _, p := range page {
			if p.GetResourceName() == req.GetResourceName() {
				return &projectv1.GetProjectResponse{Project: p}, nil
			}
		}
	}

	return nil, status.Error(codes.NotFound, "project not found")
}

func (m *appClient) ListProjects(_ context.Context, req *projectv1.ListProjectsRequest, _ ...grpc.CallOption) (*projectv1.ListProjectsResponse, error) {
	if m.err != nil {
		return nil, m.err
	}

	i := 0
	if req.PageToken != "" {
		_, _ = fmt.Sscanf(req.PageToken, "p%d", &i)
	}

	m.calls++

	resp := &projectv1.ListProjectsResponse{Projects: m.pages[i]}
	if i+1 < len(m.pages) {
		resp.NextPageToken = fmt.Sprintf("p%d", i+1)
	}

	return resp, nil
}

func useClient(t *testing.T, apps *appClient, err error) {
	t.Helper()
	useClients(t, apps, &envClient{}, err)
}

func useClients(t *testing.T, apps *appClient, envs *envClient, err error) {
	t.Helper()
	useAll(t, &fakeClient{apps: apps, envs: envs}, err)
}

func useRegistry(t *testing.T, regs *registryClient) {
	t.Helper()
	useAll(t, &fakeClient{regs: regs}, nil)
}

func useAll(t *testing.T, fake *fakeClient, err error) {
	t.Helper()

	prev := newClient
	newClient = func(context.Context, *client.Options) (sdkclient.AdmiralClient, error) {
		if err != nil {
			return nil, err
		}

		return fake, nil
	}

	t.Cleanup(func() { newClient = prev })
}

// registryWithTwo is two components, one of them tagged.
func registryWithTwo() *registryClient {
	return &registryClient{components: []*registryv1.Component{
		{ResourceName: "components/cloud-sql", Name: "cloud-sql", Description: "Managed Postgres", Tags: []*registryv1.Tag{
			{ResourceName: "components/cloud-sql/tags/v1.2.0", Name: "v1.2.0"}, {ResourceName: "components/cloud-sql/tags/latest", Name: "latest"},
		}},
		{ResourceName: "components/cloud-run", Name: "cloud-run"},
	}}
}

// scopedCmd is a command with --project registered and, when app is not
// empty, already parsed from the line.
func scopedCmd(t *testing.T, app string) *cobra.Command {
	t.Helper()

	cmd := &cobra.Command{Use: "x"}
	cmd.Flags().String("project", "", "")

	if app != "" {
		require.NoError(t, cmd.Flags().Set("project", app))
	}

	return cmd
}

// shopWithEnvs is one project, shop (id app-1), with two environments.
func shopWithEnvs() (*appClient, *envClient) {
	apps := &appClient{pages: [][]*projectv1.Project{{
		{Uid: "prj-000000000001", ResourceName: "projects/shop", Name: "shop", Description: "Storefront"},
		{Uid: "prj-000000000002", ResourceName: "projects/shipping", Name: "shipping"},
	}}}
	envs := &envClient{envs: []*environmentv1.Environment{
		{ResourceName: "projects/shop/environments/prod", Name: "prod", Description: "Production"},
		{ResourceName: "projects/shop/environments/staging", Name: "staging"},
	}}

	return apps, envs
}

func app(name, desc string) *projectv1.Project {
	return &projectv1.Project{ResourceName: "projects/" + name, Name: name, Description: desc}
}

func TestFilter(t *testing.T) {
	items := []Candidate{{"billing-api", "Billing"}, {"billing-worker", ""}, {"shop", "Storefront"}}
	require.Equal(t, []string{"billing-api\tBilling", "billing-worker"}, Filter(items, "bill"))
	require.Equal(t, []string{"billing-api\tBilling", "billing-worker", "shop\tStorefront"}, Filter(items, ""))
	require.Nil(t, Filter(items, "zzz"))
}

func TestApps_OffersMatchingNames(t *testing.T) {
	useClient(t, &appClient{pages: [][]*projectv1.Project{{app("billing-api", "Billing"), app("shop", "")}}}, nil)

	got, directive := Projects(&client.Options{})(&cobra.Command{}, nil, "bil")
	require.Equal(t, []string{"billing-api\tBilling"}, got)
	require.Equal(t, cobra.ShellCompDirectiveNoFileComp, directive)
}

func TestApps_FollowsPages(t *testing.T) {
	ac := &appClient{pages: [][]*projectv1.Project{{app("a", "")}, {app("b", "")}, {app("c", "")}}}
	useClient(t, ac, nil)

	got, _ := Projects(&client.Options{})(&cobra.Command{}, nil, "")
	require.Equal(t, []string{"a", "b", "c"}, got)
	require.Equal(t, 3, ac.calls)
}

// Not being logged in, or the server being down, must be silent: no
// candidates and no file completion fallback.
func TestApps_FailuresAreSilent(t *testing.T) {
	useClient(t, nil, errors.New("not authenticated"))

	got, directive := Projects(&client.Options{})(&cobra.Command{}, nil, "")
	require.Nil(t, got)
	require.Equal(t, cobra.ShellCompDirectiveError, directive)

	useClient(t, &appClient{err: errors.New("unavailable")}, nil)

	got, directive = Projects(&client.Options{})(&cobra.Command{}, nil, "")
	require.Nil(t, got)
	require.Equal(t, cobra.ShellCompDirectiveError, directive)
}

func TestFirst_OnlyCompletesFirstPositional(t *testing.T) {
	called := false
	f := First(func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
		called = true
		return []string{"x"}, cobra.ShellCompDirectiveNoFileComp
	})
	got, directive := f(&cobra.Command{}, []string{"already"}, "")

	require.False(t, called)
	require.Nil(t, got)
	require.Equal(t, cobra.ShellCompDirectiveNoFileComp, directive)

	got, _ = f(&cobra.Command{}, nil, "")

	require.True(t, called)
	require.Equal(t, []string{"x"}, got)
}

func TestFlag_PanicsOnUnknownFlag(t *testing.T) {
	require.Panics(t, func() { Flag(&cobra.Command{}, "nope", First(nil)) })
}

func TestEnvs_BareNameCompletesInsideAppFlag(t *testing.T) {
	apps, envs := shopWithEnvs()
	useClients(t, apps, envs, nil)
	got, directive := Envs(&client.Options{})(scopedCmd(t, "shop"), nil, "pr")
	require.Equal(t, []string{"prod\tProduction"}, got)
	require.Equal(t, cobra.ShellCompDirectiveNoFileComp, directive)
	require.Equal(t, "projects/shop", envs.parent)
}

// With no scope on the line, the only thing to offer is the first segment
// of the path, and the shell must not add a space after it.
func TestEnvs_NoScopeOffersAppPrefixes(t *testing.T) {
	apps, envs := shopWithEnvs()
	useClients(t, apps, envs, nil)
	got, directive := Envs(&client.Options{})(scopedCmd(t, ""), nil, "sh")
	require.Equal(t, []string{"shop/\tStorefront", "shipping/"}, got)
	require.Equal(t, cobra.ShellCompDirectiveNoFileComp|cobra.ShellCompDirectiveNoSpace, directive)
}

func TestEnvs_PathCompletesSecondSegment(t *testing.T) {
	apps, envs := shopWithEnvs()
	useClients(t, apps, envs, nil)
	got, directive := Envs(&client.Options{})(scopedCmd(t, ""), nil, "shop/st")
	require.Equal(t, []string{"shop/staging"}, got)
	require.Equal(t, cobra.ShellCompDirectiveNoFileComp, directive)
	require.Equal(t, "projects/shop", envs.parent)

	got, _ = Envs(&client.Options{})(scopedCmd(t, ""), nil, "shop/")
	require.Equal(t, []string{"shop/prod\tProduction", "shop/staging"}, got)
}

// A command without an --project flag (changeset copy --env) still completes.
func TestEnvs_NoAppFlagRegistered(t *testing.T) {
	apps, envs := shopWithEnvs()
	useClients(t, apps, envs, nil)

	got, _ := Envs(&client.Options{})(&cobra.Command{}, nil, "shop/p")
	require.Equal(t, []string{"shop/prod\tProduction"}, got)
}

func TestEnvs_UnknownAppIsSilent(t *testing.T) {
	apps, envs := shopWithEnvs()
	useClients(t, apps, envs, nil)
	got, directive := Envs(&client.Options{})(scopedCmd(t, ""), nil, "nope/")
	require.Nil(t, got)
	require.Equal(t, cobra.ShellCompDirectiveError, directive)
}

// A new environment's name cannot be completed; only its project can.
func TestNewEnv_OffersOnlyAppPrefixes(t *testing.T) {
	apps, envs := shopWithEnvs()
	useClients(t, apps, envs, nil)
	got, directive := NewEnv(&client.Options{})(scopedCmd(t, ""), nil, "sh")
	require.Equal(t, []string{"shop/\tStorefront", "shipping/"}, got)
	require.Equal(t, cobra.ShellCompDirectiveNoFileComp|cobra.ShellCompDirectiveNoSpace, directive)

	got, directive = NewEnv(&client.Options{})(scopedCmd(t, ""), nil, "shop/")
	require.Nil(t, got)
	require.Equal(t, cobra.ShellCompDirectiveNoFileComp, directive)

	got, directive = NewEnv(&client.Options{})(scopedCmd(t, "shop"), nil, "")
	require.Nil(t, got)
	require.Equal(t, cobra.ShellCompDirectiveNoFileComp, directive)
}

func TestStatic_FiltersByPrefix(t *testing.T) {
	got, directive := Static("plan", "apply")(&cobra.Command{}, nil, "a")
	require.Equal(t, []string{"apply"}, got)
	require.Equal(t, cobra.ShellCompDirectiveNoFileComp, directive)

	got, _ = Static("plan", "apply")(&cobra.Command{}, nil, "")
	require.Equal(t, []string{"plan", "apply"}, got)
}

func TestComponents_OffersMatchingNames(t *testing.T) {
	useRegistry(t, registryWithTwo())

	got, directive := Components(&client.Options{})(&cobra.Command{}, nil, "cloud-s")
	require.Equal(t, []string{"cloud-sql\tManaged Postgres"}, got)
	require.Equal(t, cobra.ShellCompDirectiveNoFileComp, directive)
}

// Before the colon a reference completes to "name:" with no trailing space,
// so the next Tab completes the tag.
func TestRefs_NamePrefixEndsInColon(t *testing.T) {
	useRegistry(t, registryWithTwo())

	got, directive := Refs(&client.Options{})(&cobra.Command{}, nil, "cloud-")
	require.Equal(t, []string{"cloud-sql:\tManaged Postgres", "cloud-run:"}, got)
	require.Equal(t, cobra.ShellCompDirectiveNoFileComp|cobra.ShellCompDirectiveNoSpace, directive)
}

func TestRefs_AfterColonOffersTags(t *testing.T) {
	regs := registryWithTwo()
	useRegistry(t, regs)

	got, directive := Refs(&client.Options{})(&cobra.Command{}, nil, "cloud-sql:")
	require.Equal(t, []string{"cloud-sql:v1.2.0", "cloud-sql:latest"}, got)
	require.Equal(t, cobra.ShellCompDirectiveNoFileComp, directive)
	require.Equal(t, "components/cloud-sql", regs.got, "one read of the named component, not a list")

	got, _ = Refs(&client.Options{})(&cobra.Command{}, nil, "cloud-sql:la")
	require.Equal(t, []string{"cloud-sql:latest"}, got)
}

func TestRefs_UnknownComponentIsSilent(t *testing.T) {
	useRegistry(t, registryWithTwo())

	got, directive := Refs(&client.Options{})(&cobra.Command{}, nil, "nope:")
	require.Nil(t, got)
	require.Equal(t, cobra.ShellCompDirectiveError, directive)
}

// Nobody tab-completes a digest.
func TestRefs_DigestFormOffersNothing(t *testing.T) {
	useRegistry(t, registryWithTwo())

	got, directive := Refs(&client.Options{})(&cobra.Command{}, nil, "cloud-sql@sha256:3f")
	require.Nil(t, got)
	require.Equal(t, cobra.ShellCompDirectiveNoFileComp, directive)
}
