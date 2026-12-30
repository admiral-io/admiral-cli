package complete

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	"go.admiral.io/cli/internal/client"
	changesetv1 "go.admiral.io/sdk/proto/admiral/api/changeset/v1"
	environmentv1 "go.admiral.io/sdk/proto/admiral/api/environment/v1"
)

func (f *fakeClient) ChangeSet() changesetv1.ChangeSetAPIClient { return f.css }

// changeSetClient answers GetChangeSet with one change set in env-1 whose
// head revision adds "worker".
type changeSetClient struct {
	changesetv1.ChangeSetAPIClient
	entries []*changesetv1.Entry
	open    []*changesetv1.ChangeSet
}

func (m *changeSetClient) ListChangeSets(_ context.Context, req *changesetv1.ListChangeSetsRequest, _ ...grpc.CallOption) (*changesetv1.ListChangeSetsResponse, error) {
	if req.GetParent() != "projects/shop/environments/prod" || req.GetFilter() != "status = OPEN" {
		return nil, errors.New("unexpected list")
	}

	return &changesetv1.ListChangeSetsResponse{ChangeSets: m.open}, nil
}

func (m *changeSetClient) GetChangeSet(_ context.Context, req *changesetv1.GetChangeSetRequest, _ ...grpc.CallOption) (*changesetv1.GetChangeSetResponse, error) {
	if !strings.HasSuffix(req.GetResourceName(), "/changesets/cs-000000000001") {
		return nil, errors.New("not found")
	}

	if m.entries == nil {
		m.entries = []*changesetv1.Entry{{Component: "worker"}, {Component: "api"}}
	}

	return &changesetv1.GetChangeSetResponse{
		ChangeSet:      &changesetv1.ChangeSet{ResourceName: "projects/shop/environments/prod/changesets/cs-000000000001", Id: "cs-000000000001"},
		LatestRevision: &changesetv1.Revision{Entries: m.entries},
	}, nil
}

// ListEnvironmentComponents serves api and web as live in env-1.
func (m *envClient) ListEnvironmentComponents(_ context.Context, req *environmentv1.ListEnvironmentComponentsRequest, _ ...grpc.CallOption) (*environmentv1.ListEnvironmentComponentsResponse, error) {
	if req.GetParent() != "projects/shop/environments/prod" {
		return &environmentv1.ListEnvironmentComponentsResponse{}, nil
	}

	return &environmentv1.ListEnvironmentComponentsResponse{Components: []*environmentv1.EnvironmentComponent{
		{ResourceName: "projects/shop/environments/prod/components/api", Name: "api"},
		{ResourceName: "projects/shop/environments/prod/components/web", Name: "web"},
	}}, nil
}

func useShop(t *testing.T) {
	t.Helper()

	apps, envs := shopWithEnvs()
	useAll(t, &fakeClient{apps: apps, envs: envs, css: &changeSetClient{}}, nil)
}

func TestPositions_CompletesEachArgumentWithItsOwnFunction(t *testing.T) {
	offer := func(v string) Func {
		return func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
			return []string{v}, cobra.ShellCompDirectiveNoFileComp
		}
	}

	f := Positions(offer("first"), nil, offer("third"))
	for _, tc := range []struct {
		args []string
		want []string
	}{
		{nil, []string{"first"}},
		{[]string{"a"}, nil},
		{[]string{"a", "b"}, []string{"third"}},
		{[]string{"a", "b", "c"}, nil},
	} {
		got, directive := f(&cobra.Command{}, tc.args, "")
		require.Equal(t, tc.want, got, "args %v", tc.args)
		require.Equal(t, cobra.ShellCompDirectiveNoFileComp, directive)
	}
}

func TestThenEach_RepeatsTheSecondFunction(t *testing.T) {
	f := ThenEach(Static("shop/"), Static("api."))
	got, _ := f(&cobra.Command{}, nil, "")
	require.Equal(t, []string{"shop/"}, got)
	got, _ = f(&cobra.Command{}, []string{"shop/prod", "api.replicas=2"}, "")
	require.Equal(t, []string{"api."}, got)
}

func TestComponentsOf_AnEnvironmentOffersItsLiveComponents(t *testing.T) {
	useShop(t)

	got, directive := ComponentsOf(&client.Options{}, false)(&cobra.Command{}, []string{"shop/prod"}, "")
	require.Equal(t, []string{"api", "web"}, got)
	require.Equal(t, cobra.ShellCompDirectiveNoFileComp, directive)
}

func TestComponentsOf_AChangeSetAddsWhatItsHeadAdds(t *testing.T) {
	useShop(t)

	got, _ := ComponentsOf(&client.Options{}, false)(&cobra.Command{}, []string{"cs-000000000001"}, "")
	require.Equal(t, []string{"api", "web", "worker"}, got)
}

// The server refuses to leave out a component the changeset changes, and takes
// one that is there only because it reads an output of one that does.
func TestLeaveOut_OffersWhatTheChangeSetDoesNotChange(t *testing.T) {
	apps, envs := shopWithEnvs()
	update := changesetv1.EntryAction_UPDATE

	for name, tc := range map[string]struct {
		api  *changesetv1.Entry
		want []string
	}{
		"values":     {&changesetv1.Entry{Component: "api", Action: update, Ops: []*changesetv1.ValueOp{{}}}, []string{"web"}},
		"version":    {&changesetv1.Entry{Component: "api", Action: update, Version: &changesetv1.VersionRef{}}, []string{"web"}},
		"reapply":    {&changesetv1.Entry{Component: "api", Action: update, Reapply: true}, []string{"web"}},
		"delete":     {&changesetv1.Entry{Component: "api", Action: changesetv1.EntryAction_DELETE}, []string{"web"}},
		"only reads": {&changesetv1.Entry{Component: "api", Action: update, Consumes: []string{"worker"}}, []string{"api", "web"}},
	} {
		t.Run(name, func(t *testing.T) {
			added := &changesetv1.Entry{Component: "worker", Action: changesetv1.EntryAction_CREATE}
			useAll(t, &fakeClient{apps: apps, envs: envs, css: &changeSetClient{entries: []*changesetv1.Entry{added, tc.api}}}, nil)

			got, _ := LeaveOut(&client.Options{})(&cobra.Command{}, []string{"cs-000000000001"}, "")
			require.Equal(t, tc.want, got)
		})
	}
}

// An environment names its one open changeset, as it does for the command.
func TestLeaveOut_AnEnvironmentNamesItsOpenChangeSet(t *testing.T) {
	apps, envs := shopWithEnvs()
	open := &changesetv1.ChangeSet{ResourceName: "projects/shop/environments/prod/changesets/cs-000000000001"}

	for _, tc := range []struct {
		open []*changesetv1.ChangeSet
		want []string
	}{
		{nil, nil},
		{[]*changesetv1.ChangeSet{open}, []string{"web"}},
		{[]*changesetv1.ChangeSet{open, {}}, nil},
	} {
		useAll(t, &fakeClient{apps: apps, envs: envs, css: &changeSetClient{open: tc.open}}, nil)

		got, _ := LeaveOut(&client.Options{})(&cobra.Command{}, []string{"shop/prod"}, "")
		require.ElementsMatch(t, tc.want, got, "%d open", len(tc.open))
	}
}

// A set path is typed component first, so the component is offered with
// its dot and no space, and nothing is offered once the dot is there.
func TestComponentsOf_DottedOffersThePathStart(t *testing.T) {
	useShop(t)

	f := ComponentsOf(&client.Options{}, true)
	got, directive := f(&cobra.Command{}, []string{"shop/prod"}, "a")
	require.Equal(t, []string{"api."}, got)
	require.Equal(t, cobra.ShellCompDirectiveNoFileComp|cobra.ShellCompDirectiveNoSpace, directive)

	got, _ = f(&cobra.Command{}, []string{"shop/prod"}, "api.rep")
	require.Nil(t, got)
}

func TestScopes(t *testing.T) {
	useShop(t)

	f := Scopes(&client.Options{})

	got, directive := f(&cobra.Command{}, nil, "")
	require.Equal(t, []string{"org", "project:", "env:", "group:"}, got)
	require.Equal(t, cobra.ShellCompDirectiveNoFileComp|cobra.ShellCompDirectiveNoSpace, directive)

	got, directive = f(&cobra.Command{}, nil, "o")
	require.Equal(t, []string{"org"}, got)
	require.Equal(t, cobra.ShellCompDirectiveNoFileComp, directive, "org takes a space")

	got, _ = f(&cobra.Command{}, nil, "project:sh")
	require.Equal(t, []string{"project:shop\tStorefront", "project:shipping"}, got)

	got, directive = f(&cobra.Command{}, nil, "env:sho")
	require.Equal(t, []string{"env:shop/\tStorefront"}, got)
	require.Equal(t, cobra.ShellCompDirectiveNoFileComp|cobra.ShellCompDirectiveNoSpace, directive)

	got, _ = f(&cobra.Command{}, nil, "env:shop/p")
	require.Equal(t, []string{"env:shop/prod\tProduction"}, got)
}
