package component

import (
	"github.com/spf13/cobra"

	"go.admiral.io/cli/internal/client"
	"go.admiral.io/cli/internal/complete"
	"go.admiral.io/cli/internal/flags"
	"go.admiral.io/cli/internal/output"
	registryv1 "go.admiral.io/sdk/proto/admiral/api/registry/v1"
)

func newGetCmd(opts *client.Options) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "get <name>",
		Short: "Get a component, its tags and where its versions come from",
		Example: `  admiral component get cloud-sql
  admiral component get cmp-7q2k9m4x8p1c

  # The full object, tags with their digests
  admiral component get cloud-sql -o yaml`,
		Args:              flags.ExactArgs(1),
		ValidArgsFunction: complete.First(complete.Components(opts)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := client.CreateClient(cmd.Context(), opts)
			if err != nil {
				return err
			}
			defer c.Close() //nolint:errcheck

			resp, err := c.Registry().GetComponent(cmd.Context(), &registryv1.GetComponentRequest{ResourceName: componentName(args[0])})
			if err != nil {
				return err
			}

			p := output.NewPrinter(cmd, opts.OutputFormat)
			names := sourceNames(cmd, c.Source(), resp.Component)

			return p.PrintOne(resp.Component, resp.GetComponent().GetName(), componentTableWith(names).Render(p, resp.Component))
		},
	}

	return cmd
}
