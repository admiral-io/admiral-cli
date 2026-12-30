package complete

import (
	"context"
	"strings"

	"github.com/spf13/cobra"

	"go.admiral.io/cli/internal/client"
	"go.admiral.io/cli/internal/filter"
	"go.admiral.io/cli/internal/names"
	"go.admiral.io/cli/internal/resolve"
	sdkclient "go.admiral.io/sdk/client"
	changesetv1 "go.admiral.io/sdk/proto/admiral/api/changeset/v1"
	environmentv1 "go.admiral.io/sdk/proto/admiral/api/environment/v1"
)

// Positions completes each positional with the function at its index, and
// offers nothing past the last one or where the function is nil.
func Positions(fs ...Func) Func {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		if len(args) >= len(fs) || fs[len(args)] == nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}

		return fs[len(args)](cmd, args, toComplete)
	}
}

// ThenEach completes the first positional with first and every later one
// with rest, for a command such as `changeset set <cs> <path>=<value>...`.
func ThenEach(first, rest Func) Func {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		if len(args) == 0 {
			return first(cmd, args, toComplete)
		}

		return rest(cmd, args, toComplete)
	}
}

// ComponentsOf offers the components of the changeset or environment named by the
// first positional, a project/environment or a cs- ID: those live in its environment
// and those its head revision adds. With dotted set, a component is offered
// as "api." with no trailing space, so the path is typed next; once a dot
// is typed nothing more is offered, since value paths are the chart's.
func ComponentsOf(opts *client.Options, dotted bool) Func {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		if len(args) == 0 || (dotted && strings.Contains(toComplete, ".")) {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}

		out, directive := withClient(cmd, opts, toComplete, func(ctx context.Context, c sdkclient.AdmiralClient) ([]Candidate, error) {
			return changeSetComponents(ctx, c, args[0], false)
		})
		if dotted {
			return withSuffix(out, "."), noSpace(directive)
		}

		return out, directive
	}
}

// LeaveOut offers the components a run of the first positional's changeset may
// leave out: those its environment runs and its head revision does not change.
func LeaveOut(opts *client.Options) Func {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		if len(args) == 0 {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}

		return withClient(cmd, opts, toComplete, func(ctx context.Context, c sdkclient.AdmiralClient) ([]Candidate, error) {
			ref, err := openChangeSet(ctx, c, args[0])
			if err != nil || ref == "" {
				return nil, err
			}

			return changeSetComponents(ctx, c, ref, true)
		})
	}
}

// openChangeSet is ref, or the one open changeset of the project/environment
// it names. It is "" when there is not exactly one, which the command refuses.
func openChangeSet(ctx context.Context, c sdkclient.AdmiralClient, ref string) (string, error) {
	project, envName, isPath := strings.Cut(ref, "/")
	if !isPath || strings.HasPrefix(ref, "projects/") {
		return ref, nil
	}

	env, err := resolve.Environment(ctx, c.Environment(), c.Project(), project, envName)
	if err != nil {
		return "", err
	}

	resp, err := c.ChangeSet().ListChangeSets(ctx, &changesetv1.ListChangeSetsRequest{
		Parent:   env,
		Filter:   filter.Enum("status", changesetv1.ChangeSet_OPEN.String()),
		PageSize: 2,
	})
	if err != nil || len(resp.GetChangeSets()) != 1 {
		return "", err
	}

	return resp.GetChangeSets()[0].GetResourceName(), nil
}

// changes is whether e changes its component, rather than being there because
// it reads an output of one that changes.
func changes(e *changesetv1.Entry) bool {
	return e.GetAction() != changesetv1.EntryAction_UPDATE || e.GetReapply() || e.GetVersion() != nil || len(e.GetOps()) > 0
}

// changeSetComponents is the components of ref's environment, with those its
// head revision adds or, with unchanged set, without those it changes.
func changeSetComponents(ctx context.Context, c sdkclient.AdmiralClient, ref string, unchanged bool) ([]Candidate, error) {
	var (
		env   string
		added []string
	)

	seen := map[string]bool{}

	if project, envName, isPath := strings.Cut(ref, "/"); isPath && !strings.HasPrefix(ref, "projects/") {
		name, err := resolve.Environment(ctx, c.Environment(), c.Project(), project, envName)
		if err != nil {
			return nil, err
		}

		env = name
	} else {
		resp, err := c.ChangeSet().GetChangeSet(ctx, &changesetv1.GetChangeSetRequest{ResourceName: names.ChangeSet(ref)})
		if err != nil {
			return nil, err
		}

		env = names.EnvironmentOf(resp.GetChangeSet().GetResourceName())
		for _, e := range resp.GetLatestRevision().GetEntries() {
			if !unchanged {
				added = append(added, e.GetComponent())
			} else if changes(e) {
				seen[e.GetComponent()] = true
			}
		}
	}

	resp, err := c.Environment().ListEnvironmentComponents(ctx, &environmentv1.ListEnvironmentComponentsRequest{
		Parent:   env,
		PageSize: pageSize,
	})
	if err != nil {
		return nil, err
	}

	var out []Candidate

	for _, comp := range resp.GetComponents() {
		if name := comp.GetName(); !seen[name] {
			seen[name] = true
			out = append(out, Candidate{Name: name})
		}
	}

	for _, name := range added {
		if !seen[name] {
			seen[name] = true
			out = append(out, Candidate{Name: name})
		}
	}

	return out, nil
}

// Scopes offers what an agent may be granted to: "org", or "project:",
// "env:" and "group:" with no trailing space, then project names after
// "project:" and project/environment paths after "env:", completed segment by segment as
// Envs does.
func Scopes(opts *client.Options) Func {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		kind, rest, hasKind := strings.Cut(toComplete, ":")
		if !hasKind {
			var out []string

			for _, s := range []string{"org", "project:", "env:", "group:"} {
				if strings.HasPrefix(s, toComplete) {
					out = append(out, s)
				}
			}

			if len(out) == 1 && out[0] == "org" {
				return out, cobra.ShellCompDirectiveNoFileComp
			}

			return out, cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveNoSpace
		}

		var (
			out       []string
			directive cobra.ShellCompDirective
		)

		switch kind {
		case "project":
			out, directive = Projects(opts)(cmd, args, rest)
		case "env":
			out, directive = Envs(opts)(cmd, args, rest)
		default:
			return nil, cobra.ShellCompDirectiveNoFileComp
		}

		for i, s := range out {
			out[i] = kind + ":" + s
		}

		return out, directive
	}
}
