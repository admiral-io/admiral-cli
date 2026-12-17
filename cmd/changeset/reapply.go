package changeset

import (
	"context"
	"strconv"

	"github.com/spf13/cobra"

	"go.admiral.io/cli/internal/client"
	"go.admiral.io/cli/internal/cmderr"
	"go.admiral.io/cli/internal/complete"
	"go.admiral.io/cli/internal/flags"
	"go.admiral.io/cli/internal/names"
	sdkclient "go.admiral.io/sdk/client"
	changesetv1 "go.admiral.io/sdk/proto/admiral/api/changeset/v1"
	environmentv1 "go.admiral.io/sdk/proto/admiral/api/environment/v1"
)

func newReapplyCmd(opts *client.Options) *cobra.Command {
	var (
		ifRev int32
		po    planOptions
	)

	cmd := &cobra.Command{
		Use:               "reapply <changeset> [component...]",
		ValidArgsFunction: complete.ThenEach(complete.Envs(opts), complete.ComponentsOf(opts, false)),
		Short:             "Apply components again as the environment last applied them",
		Long: `Apply components again as the environment last applied them: the same
version, values, settings and dependencies. Use it to undo a change made
outside Admiral, such as a kubectl edit or a change in a cloud console. It is
planned, approved and applied like any other change, and may sit beside
other changes in the same changeset.

With no component named, every component the environment runs is
reapplied. A reapplied component takes no other change in the same
changeset.`,
		Example: `  # Put back everything shop/prod runs
  admiral changeset create shop/prod --title "Reapply prod"
  admiral changeset reapply shop/prod --plan

  # Put back one component
  admiral changeset reapply cs-7f2a1c9d0e3b users-db`,
		Args: flags.RangeArgs(1, 1+maxEdits),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref, err := parseChangeSet(args[0])
			if err != nil {
				return err
			}

			for _, name := range args[1:] {
				if err := componentName(name); err != nil {
					return err
				}
			}

			if len(args) > 1 {
				return edits(cmd, opts, ref, ifRevision(cmd, ifRev), po, reapplyEdits(args[1:])...)
			}

			if err := po.check(cmd); err != nil {
				return err
			}

			c, csName, err := dial(cmd, opts, ref)
			if err != nil {
				return err
			}
			defer c.Close() //nolint:errcheck

			running, err := runningComponents(cmd.Context(), c, csName)
			if err != nil {
				return err
			}

			switch {
			case len(running) == 0:
				return cmderr.Usage("the environment runs no components to reapply")
			case len(running) > maxEdits:
				return cmderr.UsageHint("Name the components to reapply, at most "+strconv.Itoa(maxEdits)+" at a time.",
					"the environment runs %d components; the limit is %d", len(running), maxEdits)
			}

			return send(cmd, opts, c, csName, ifRevision(cmd, ifRev), po, reapplyEdits(running)...)
		},
	}

	revisionFlag(cmd, &ifRev)
	planFlags(cmd, &po)

	return cmd
}

func reapplyEdits(components []string) []*changesetv1.Edit {
	out := make([]*changesetv1.Edit, 0, len(components))
	for _, name := range components {
		out = append(out, &changesetv1.Edit{Edit: &changesetv1.Edit_ReapplyComponent{
			ReapplyComponent: &changesetv1.ReapplyComponent{Component: name},
		}})
	}

	return out
}

// runningComponents is every component the changeset's environment runs.
func runningComponents(ctx context.Context, c sdkclient.AdmiralClient, csName string) ([]string, error) {
	cs, err := c.ChangeSet().GetChangeSet(ctx, &changesetv1.GetChangeSetRequest{ResourceName: csName})
	if err != nil {
		return nil, err
	}

	req := &environmentv1.ListEnvironmentComponentsRequest{
		Parent:   names.EnvironmentOf(cs.GetChangeSet().GetResourceName()),
		PageSize: maxEdits,
	}

	var out []string

	for {
		resp, err := c.Environment().ListEnvironmentComponents(ctx, req)
		if err != nil {
			return nil, err
		}

		for _, comp := range resp.GetComponents() {
			out = append(out, comp.GetName())
		}

		if resp.GetNextPageToken() == "" {
			return out, nil
		}

		req.PageToken = resp.GetNextPageToken()
	}
}
