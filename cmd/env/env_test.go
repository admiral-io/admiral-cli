package env

import (
	"bytes"
	"context"
	"os"
	"testing"
	"time"

	commonv1 "buf.build/gen/go/admiral/common/protocolbuffers/go/admiral/common/v1"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"go.admiral.io/cli/internal/client"
	"go.admiral.io/cli/internal/cmderr"
	"go.admiral.io/cli/internal/credentials"
	changesetv1 "go.admiral.io/sdk/proto/admiral/api/changeset/v1"
	environmentv1 "go.admiral.io/sdk/proto/admiral/api/environment/v1"
	registryv1 "go.admiral.io/sdk/proto/admiral/api/registry/v1"
	runv1 "go.admiral.io/sdk/proto/admiral/api/run/v1"
)

// run executes the env command tree with no stored credential, so anything
// that gets past argument handling fails at client creation (exit 4), which
// tells a usage error apart from a command that was accepted.
func run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	os.Unsetenv(credentials.EnvAPIKey)

	root := NewEnvCmd(&client.Options{ConfigDir: t.TempDir()})

	var out, errOut bytes.Buffer
	root.Cmd.SetOut(&out)
	root.Cmd.SetErr(&errOut)
	root.Cmd.SetArgs(args)
	err := root.Cmd.Execute()

	return out.String() + errOut.String(), err
}

const envID = "env-3k9x2m7qpl0a"

// Missing or extra positionals are usage errors (exit 2) with a hint to
// --help; the full usage block is never printed.
func TestPositionalUsageErrors(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"create"}, "missing argument: create <name>"},
		{[]string{"get"}, "missing argument: get <name>"},
		{[]string{"describe"}, "missing argument: describe <name>"},
		{[]string{"update"}, "missing argument: update <name>"},
		{[]string{"delete"}, "missing argument: delete <name>"},
		{[]string{"list", "a", "b"}, "accepts at most 1 arg(s), received 2"},
	}
	for _, tc := range cases {
		t.Run(tc.args[0], func(t *testing.T) {
			printed, err := run(t, tc.args...)
			require.EqualError(t, err, tc.want)
			require.Equal(t, cmderr.ExitUsage, cmderr.Code(err))
			require.Contains(t, cmderr.Hint(err), "--help")
			require.NotContains(t, printed, "Usage:", "usage block must not be dumped")
		})
	}
}

// An environment is addressed as project/environment or as a name with --project, never
// both, and the rule is enforced by every verb that takes one.
func TestPathAndAppFlagIsUsageError(t *testing.T) {
	for _, verb := range []string{"get", "describe", "delete", "create"} {
		t.Run(verb, func(t *testing.T) {
			_, err := run(t, verb, "shop/prod", "--project", "shop")
			require.EqualError(t, err, "--project cannot be combined with a path")
			require.Equal(t, cmderr.ExitUsage, cmderr.Code(err))
			require.Equal(t, "Give the environment as project/environment or with --project, not both.", cmderr.Hint(err))
		})
	}

	_, err := run(t, "update", "shop/prod", "--project", "shop", "--description", "x")
	require.EqualError(t, err, "--project cannot be combined with a path")
}

func TestMalformedPathIsUsageError(t *testing.T) {
	for _, target := range []string{"/prod", "shop/", "a/b/c"} {
		_, err := run(t, "get", target)
		require.EqualError(t, err, `invalid environment "`+target+`": expected project/environment`)
		require.Equal(t, cmderr.ExitUsage, cmderr.Code(err))
	}
}

// list is scoped by a project named positionally or with --project; the
// missing scope is reported before any client is built.
func TestList_ScopeRules(t *testing.T) {
	_, err := run(t, "list")
	require.EqualError(t, err, "no project specified")
	require.Equal(t, cmderr.ExitUsage, cmderr.Code(err))
	require.Contains(t, cmderr.Hint(err), "admiral env list billing")

	_, err = run(t, "list", "billing", "--project", "other")
	require.EqualError(t, err, "--project cannot be combined with a project argument")
	require.Equal(t, cmderr.ExitUsage, cmderr.Code(err))

	_, err = run(t, "list", "shop/prod")
	require.EqualError(t, err, `invalid project "shop/prod"`)
	require.Equal(t, cmderr.ExitUsage, cmderr.Code(err))
	require.Contains(t, cmderr.Hint(err), "project/environment addresses a single environment")

	// A well-formed scope proceeds to the client.
	for _, args := range [][]string{{"list", "billing"}, {"list", "--project", "billing"}} {
		_, err = run(t, args...)
		require.ErrorIs(t, err, credentials.ErrNotAuthenticated, "%v: should fail at client creation, not usage", args)
	}
}

// A path, a --project-scoped name, or a bare id is accepted as the identity
// and the command proceeds to client creation.
func TestWellFormedTargetsAreAccepted(t *testing.T) {
	for _, verb := range []string{"get", "describe", "delete"} {
		for _, args := range [][]string{{verb, "shop/prod"}, {verb, "prod", "--project", "shop"}, {verb, envID}} {
			if verb == "delete" {
				args = append(args, "--yes") // a piped run cannot confirm
			}

			_, err := run(t, args...)
			require.ErrorIs(t, err, credentials.ErrNotAuthenticated, "%v: should fail at client creation, not usage", args)
		}
	}

	_, err := run(t, "update", envID, "--description", "x")
	require.ErrorIs(t, err, credentials.ErrNotAuthenticated)
	_, err = run(t, "create", "shop/staging")
	require.ErrorIs(t, err, credentials.ErrNotAuthenticated)
}

func TestUpdate_RequiresAtLeastOneField(t *testing.T) {
	_, err := run(t, "update", "shop/prod")
	require.ErrorContains(t, err, "at least one of --name, --description, --label, --agent, --namespace, --approvals, --engine, --backend, --track or --after-merge")
	require.Equal(t, cmderr.ExitUsage, cmderr.Code(err))
}

func TestCreate_RejectsBadLabel(t *testing.T) {
	_, err := run(t, "create", "shop/staging", "--label", "novalue")
	require.ErrorContains(t, err, `invalid label format "novalue"`)
}

// A piped run without --yes is refused before any sign-in or RPC, but
// a malformed target is reported first.
func TestDeleteWithoutYesFailsBeforeNetwork(t *testing.T) {
	_, err := run(t, "delete", "shop/prod")
	require.EqualError(t, err, "--yes required when not running interactively")
	require.Equal(t, cmderr.ExitUsage, cmderr.Code(err))

	_, err = run(t, "delete", "shop/prod", "--project", "shop")
	require.EqualError(t, err, "--project cannot be combined with a path")
}

func TestTargetFlags(t *testing.T) {
	for _, verb := range []string{"create", "update"} {
		_, err := run(t, verb, "shop/prod", "--agent", "prod", "--namespace", "Shop")
		require.EqualError(t, err, `invalid namespace "Shop": at most 63 lowercase letters, digits and hyphens`)
		require.Equal(t, cmderr.ExitUsage, cmderr.Code(err))

		_, err = run(t, verb, "shop/prod", "--agent", "a", "--agent", "b", "--namespace", "shop")
		require.EqualError(t, err, "--namespace needs exactly one --agent, got 2")
		require.Equal(t, cmderr.ExitUsage, cmderr.Code(err))

		_, err = run(t, verb, "shop/prod", "--approvals", "-1")
		require.EqualError(t, err, "--approvals cannot be negative")

		for _, args := range [][]string{
			{verb, "shop/prod", "--agent", "prod-cluster"},
			{verb, "shop/prod", "--agent", "agt-3k9x2m7qpl0a", "--namespace", "shop-prod"},
			{verb, "shop/prod", "--approvals", "2"},
		} {
			_, err = run(t, args...)
			require.ErrorIs(t, err, credentials.ErrNotAuthenticated, "%v: should fail at client creation, not usage", args)
		}
	}

	// Create has no assignment to put a namespace on without --agent.
	_, err := run(t, "create", "shop/prod", "--namespace", "shop")
	require.EqualError(t, err, "--namespace needs exactly one --agent, got 0")
}

// Only the flags given are written, each names its mask path, and an agent
// that stays keeps its assignment and settings. Agents are given as ids so
// no lookup is made.
func TestTargetFlagsApply(t *testing.T) {
	const kept, added = "agt-aaaaaaaaaaaa", "agt-bbbbbbbbbbbb"

	parse := func(e *environmentv1.Environment, args ...string) ([]string, error) {
		cmd := &cobra.Command{Use: "x"}

		var f targetFlags
		f.register(cmd, "", "")
		require.NoError(t, cmd.ParseFlags(args))
		require.NoError(t, f.check(cmd, false))

		return f.apply(context.Background(), cmd, nil, e)
	}
	current := func() *environmentv1.Environment {
		return &environmentv1.Environment{Agents: []*environmentv1.AgentAssignment{{
			AgentId: kept, Id: "asg-111111111111",
			Settings: &environmentv1.AgentAssignment_Kubernetes{Kubernetes: &environmentv1.KubernetesSettings{DefaultNamespace: "shop"}},
		}}}
	}

	e := current()
	paths, err := parse(e)
	require.NoError(t, err)
	require.Empty(t, paths)

	e = current()
	paths, err = parse(e, "--agent", added, "--agent", kept, "--agent", added)
	require.NoError(t, err)
	require.Equal(t, []string{"agents"}, paths)
	require.Len(t, e.Agents, 2, "a repeated agent is assigned once")
	require.Equal(t, added, e.Agents[0].AgentId)
	require.Empty(t, e.Agents[0].Id, "a new assignment gets its id from the server")
	require.Equal(t, "asg-111111111111", e.Agents[1].Id)
	require.Equal(t, "shop", e.Agents[1].GetKubernetes().GetDefaultNamespace())

	e = current()
	paths, err = parse(e, "--namespace", "shop-prod", "--approvals", "2")
	require.NoError(t, err)
	require.Equal(t, []string{"agents", "approval"}, paths)
	require.Equal(t, "shop-prod", e.Agents[0].GetKubernetes().GetDefaultNamespace())
	require.EqualValues(t, 2, e.Approval.RequiredApprovals)

	e = &environmentv1.Environment{}
	_, err = parse(e, "--namespace", "shop")
	require.EqualError(t, err, "--namespace sets the namespace of an environment's one agent; this one has 0")
}

func TestDescribeEnv(t *testing.T) {
	yes := true
	e := &environmentv1.Environment{
		ResourceName: "projects/shop/environments/prod", Name: "prod", Uid: envID, Generation: 7,
		Agents: []*environmentv1.AgentAssignment{{
			AgentId: "agt-aaaaaaaaaaaa", Id: "asg-111111111111",
			Settings: &environmentv1.AgentAssignment_Kubernetes{Kubernetes: &environmentv1.KubernetesSettings{DefaultNamespace: "shop-prod", Prune: &yes}},
		}},
		Approval:  &environmentv1.ApprovalRule{RequiredApprovals: 2},
		Hold:      &environmentv1.Hold{ChangeSetId: "cs-7q2k9m4x8p1c", HeldAt: timestamppb.New(time.Now().Add(-3 * time.Hour))},
		LastApply: &environmentv1.LastApply{ChangeSetId: "cs-1111aaaa2222", RevisionId: "rev-333344445555", AppliedAt: timestamppb.New(time.Now().Add(-time.Hour))},
	}
	sec := envSections{
		agentNames: map[string]string{"agt-aaaaaaaaaaaa": "prod-cluster"},
		comps: []*environmentv1.EnvironmentComponent{
			{
				ResourceName: "projects/shop/environments/prod/components/api", Name: "api", Version: &changesetv1.VersionRef{Reference: "v1.2.0", Digest: "sha256:abcdef0123456789"},
				LastApply: &environmentv1.LastApply{AppliedAt: timestamppb.New(time.Now().Add(-2 * time.Hour))},
			},
			{ResourceName: "projects/shop/environments/prod/components/web", Name: "web", Version: &changesetv1.VersionRef{VersionId: "ver-web", Digest: "sha256:3902c9ddbe75aaaa"}},
			{ResourceName: "projects/shop/environments/prod/components/db", Name: "db", Version: &changesetv1.VersionRef{VersionId: "ver-db", Digest: "sha256:ffffeeeeddddcccc"}},
		},
		tags:         map[string][]string{"ver-web": {"6.8.0"}},
		runs:         []*runv1.Run{{Uid: "run-applyingnow1", ChangeSetId: "cs-5555bbbb6666", Status: runv1.Run_APPLYING}},
		runTitles:    map[string]string{"cs-5555bbbb6666": "admiral-site 9d114fd"},
		moreRuns:     true,
		holdRun:      &runv1.Run{Uid: "run-held00000001"},
		lastApplyRun: &runv1.Run{Apply: &runv1.ApplyPhase{AppliedBy: &commonv1.ActorRef{Id: "usr-s0jg9fam3x0x", DisplayName: "Ada Lovelace"}}},
	}

	var b bytes.Buffer

	d := describeEnv(e, sec)
	require.NoError(t, d.Render(&b))
	out := b.String()
	require.Regexp(t, `Generation:\s+7`, out)
	require.Regexp(t, `Hold:\s+held by cs-7q2k9m4x8p1c \(run-held00000001\) since 3h ago`, out)
	require.Regexp(t, `Last Apply:\s+cs-1111aaaa2222 rev-333344445555 60m ago by Ada Lovelace \(usr-s0jg9fam3x0x\)`, out)
	require.Regexp(t, `Applying:\s+run-applyingnow1 \(cs-5555bbbb6666\)`, out)
	require.Regexp(t, `run-applyingnow1\s+Applying\s+cs-5555bbbb6666\s+admiral-site 9d114fd`, out, "a recent run names its changeset's title")
	require.Regexp(t, `prod-cluster\s+asg-111111111111\s+shop-prod\s+<none>\s+true`, out)
	require.Regexp(t, `Required Approvals:\s+2`, out)
	require.Regexp(t, `api\s+<none>\s+v1.2.0 \(sha256:abcdef012345\)\s+120m ago`, out)
	require.Regexp(t, `web\s+<none>\s+6.8.0 \(sha256:3902c9ddbe75\)`, out, "a version without a tag reference is named by its tag")
	require.Regexp(t, `db\s+<none>\s+sha256:ffffeeeedddd`, out, "an untagged version keeps its digest")
	require.Contains(t, out, "admiral changeset revert cs-7q2k9m4x8p1c")
	require.Contains(t, out, "admiral run accept run-held00000001")
	require.Contains(t, out, "Showing the 5 most recent runs. To list them all, run: admiral run list shop/prod")

	sec.moreRuns = false

	b.Reset()
	require.NoError(t, describeEnv(e, sec).Render(&b))
	require.NotContains(t, b.String(), "most recent runs")
}

func TestValuesArguments(t *testing.T) {
	_, err := run(t, "values", "shop/dev")
	require.EqualError(t, err, "missing argument: values <name> <component>")
	require.Equal(t, cmderr.ExitUsage, cmderr.Code(err))

	_, err = run(t, "values", "shop/dev", "api", "--project", "shop")
	require.EqualError(t, err, "--project cannot be combined with a path")

	for _, args := range [][]string{
		{"values", "shop/dev", "api"},
		{"values", "dev", "api", "--project", "shop", "--effective"},
	} {
		_, err = run(t, args...)
		require.ErrorIs(t, err, credentials.ErrNotAuthenticated, "%v should be accepted", args)
	}

	help, err := run(t, "values", "--help")
	require.NoError(t, err)
	require.NotContains(t, help, "effective")
}

func TestUpdateSaysWhatChanged(t *testing.T) {
	before := &environmentv1.Environment{
		Name: "prod",
		Agents: []*environmentv1.AgentAssignment{{AgentId: "agt-aaaaaaaaaaaa",
			Settings: &environmentv1.AgentAssignment_Kubernetes{Kubernetes: &environmentv1.KubernetesSettings{DefaultNamespace: "shop"}}}},
	}
	after := &environmentv1.Environment{
		Name:     "prod",
		Approval: &environmentv1.ApprovalRule{RequiredApprovals: 1},
		Agents: []*environmentv1.AgentAssignment{{AgentId: "agt-aaaaaaaaaaaa",
			Settings: &environmentv1.AgentAssignment_Kubernetes{Kubernetes: &environmentv1.KubernetesSettings{DefaultNamespace: "shop-prod"}}}},
	}
	require.Equal(t, []string{"approvals: 0 -> 1", "namespace: shop -> shop-prod"}, settingChanges(before, after))
	require.Empty(t, settingChanges(before, before))
}

// The engine and backend reach the environment with their own mask paths,
// and a malformed one is refused before any request.
func TestInfraFlagsApply(t *testing.T) {
	parse := func(e *environmentv1.Environment, args ...string) ([]string, error) {
		cmd := &cobra.Command{Use: "x"}

		var f infraFlags
		f.register(cmd)
		require.NoError(t, cmd.ParseFlags(args))

		return f.apply(cmd, e)
	}

	e := &environmentv1.Environment{}
	paths, err := parse(e, "--engine", "opentofu@1.10.6", "--backend", "gcs", "--backend-config", "bucket=acme-tfstate")
	require.NoError(t, err)
	require.Equal(t, []string{"infra_engine", "infra_backend"}, paths)
	require.Equal(t, registryv1.InfraEngineVersion_OPENTOFU, e.GetInfraEngine().GetEngine())
	require.Equal(t, "1.10.6", e.GetInfraEngine().GetVersion())
	require.Equal(t, "gcs", e.GetInfraBackend().GetType())
	require.Equal(t, "acme-tfstate", e.GetInfraBackend().GetConfig().GetFields()["bucket"].GetStringValue())
	require.Equal(t, "opentofu@1.10.6", engineName(e.GetInfraEngine()))

	paths, err = parse(&environmentv1.Environment{})
	require.NoError(t, err)
	require.Empty(t, paths, "an update without the flags leaves both alone")

	for _, bad := range [][]string{
		{"--engine", "1.10.6"},
		{"--engine", "pulumi@3.0.0"},
		{"--engine", "opentofu@"},
		{"--backend", "gcs", "--backend-config", "bucket"},
		{"--backend-config", "bucket=x"},
	} {
		_, err := parse(&environmentv1.Environment{}, bad...)
		require.Error(t, err, "%v", bad)
		require.Equal(t, cmderr.ExitUsage, cmderr.Code(err), "%v", bad)
	}
}

func TestDescribeShowsTerraformSettings(t *testing.T) {
	render := func(e *environmentv1.Environment) string {
		var b bytes.Buffer
		require.NoError(t, describeEnv(e, envSections{}).Render(&b))

		return b.String()
	}
	require.Regexp(t, `Backend:\s+hosted`, render(&environmentv1.Environment{Name: "prod"}), "no backend means hosted state")

	infra := &environmentv1.Environment{Name: "prod", Agents: []*environmentv1.AgentAssignment{{AgentId: "agt-cccccccccccc", Id: "asg-222222222222"}}}
	require.Regexp(t, `agt-cccccccccccc\s+asg-222222222222\s+<none>`, render(infra), "an infra agent has no Kubernetes settings")

	e := &environmentv1.Environment{Name: "prod",
		InfraEngine: &registryv1.InfraEngineVersion{Engine: registryv1.InfraEngineVersion_TERRAFORM, Version: "1.9.8"},
	}

	var err error

	e.InfraBackend, err = parseBackend("s3", []string{"region=us-east-1", "bucket=acme"})
	require.NoError(t, err)

	out := render(e)
	require.Regexp(t, `Engine:\s+terraform@1.9.8`, out)
	require.Regexp(t, `Backend:\s+s3 bucket=acme region=us-east-1`, out)
}

// A component's version names its chart, not what the environment set on
// it, so describe names the values set (never their contents) and points
// at 'env values' for them.
func TestDescribeNamesTheValuesEachComponentSets(t *testing.T) {
	const under = "projects/shop/environments/prod/components/"

	comps := []*environmentv1.EnvironmentComponent{{ResourceName: under + "api", Name: "api"}, {ResourceName: under + "web", Name: "web"}, {ResourceName: under + "db", Name: "db"}}
	sec := envSections{comps: comps, values: map[string]setValues{
		"api": {paths: []string{"image.tag", "ingress.host", "replicaCount", "resources.limits.memory"}},
		"web": {},
		"db":  {err: status.Error(codes.PermissionDenied, "missing required scope env:read")},
	}}

	var b bytes.Buffer
	require.NoError(t, describeEnv(&environmentv1.Environment{ResourceName: "projects/shop/environments/prod", Name: "prod"}, sec).Render(&b))
	out := b.String()
	require.Regexp(t, `api:\n\s+Values:\s+4 set: image.tag, ingress.host, replicaCount, \+1`, out)
	require.Regexp(t, `web:\n\s+Values:\s+none set`, out)
	require.Regexp(t, `db:\n\s+Values:\s+<unavailable: `, out)
	require.Contains(t, out, "To see a component's values, run: admiral env values shop/prod <component>")
	require.Contains(t, out, cmderr.ScopeHint)

	var paths []string
	leafPaths("", map[string]any{"image": map[string]any{"tag": "35bd16b"}, "args": []any{"a"}, "empty": map[string]any{}}, &paths)
	require.ElementsMatch(t, []string{"image.tag", "args", "empty"}, paths)
}

// --track reaches the environment as its own mask path, pins it with none,
// and refuses a value it cannot read before any request.
func TestTrackFlagApply(t *testing.T) {
	parse := func(e *environmentv1.Environment, args ...string) ([]string, error) {
		cmd := &cobra.Command{Use: "x"}

		var f trackFlag
		f.register(cmd)
		require.NoError(t, cmd.ParseFlags(args))

		return f.apply(cmd, e)
	}

	e := &environmentv1.Environment{}
	paths, err := parse(e, "--track", "branch=main")
	require.NoError(t, err)
	require.Equal(t, []string{"tracking"}, paths)
	require.Equal(t, environmentv1.Tracking_BRANCH, e.GetTracking().GetKind())
	require.Equal(t, "main", e.GetTracking().GetPattern())
	require.Equal(t, "branch=main", trackingName(e.GetTracking()))

	e = &environmentv1.Environment{}
	_, err = parse(e, "--track", "range=>=1.4.0 <2.0.0")
	require.NoError(t, err)
	require.Equal(t, environmentv1.Tracking_RANGE, e.GetTracking().GetKind())
	require.Equal(t, ">=1.4.0 <2.0.0", e.GetTracking().GetPattern())

	e = &environmentv1.Environment{Tracking: &environmentv1.Tracking{Kind: environmentv1.Tracking_TAG, Pattern: "v*"}}
	paths, err = parse(e, "--track", "none")
	require.NoError(t, err)
	require.Equal(t, []string{"tracking"}, paths)
	require.Nil(t, e.GetTracking(), "none pins the environment")
	require.Equal(t, "pinned", trackingName(nil))

	paths, err = parse(&environmentv1.Environment{})
	require.NoError(t, err)
	require.Empty(t, paths, "an update without the flag leaves tracking alone")

	for _, bad := range []string{"main", "branch=", "commit=abc", "tag"} {
		_, err := parse(&environmentv1.Environment{}, "--track", bad)
		require.Error(t, err, bad)
	}

	// --after-merge rides on the policy: set with it, alone on one that
	// tracks, never on a pin.
	e = &environmentv1.Environment{}
	_, err = parse(e, "--track", "branch=main", "--after-merge", "wait")
	require.NoError(t, err)
	require.Equal(t, environmentv1.Tracking_WAIT, e.GetTracking().GetAfterMerge())
	require.Equal(t, "branch=main (wait after merge)", trackingName(e.GetTracking()))
	paths, err = parse(e, "--after-merge", "apply")
	require.NoError(t, err)
	require.Equal(t, []string{"tracking"}, paths)
	require.Equal(t, environmentv1.Tracking_APPLY, e.GetTracking().GetAfterMerge())
	require.Equal(t, "main", e.GetTracking().GetPattern(), "the policy itself is kept")

	_, err = parse(&environmentv1.Environment{}, "--after-merge", "wait")
	require.Error(t, err, "nothing merges into a pin")
	_, err = parse(&environmentv1.Environment{}, "--track", "branch=main", "--after-merge", "later")
	require.Error(t, err)
}
