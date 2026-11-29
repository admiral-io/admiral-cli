package env

import (
	"github.com/spf13/cobra"

	"go.admiral.io/cli/internal/client"
	"go.admiral.io/cli/internal/complete"
	"go.admiral.io/cli/internal/flags"
	"go.admiral.io/cli/internal/names"
	"go.admiral.io/cli/internal/output"
	"go.admiral.io/cli/internal/resolve"
	environmentv1 "go.admiral.io/sdk/proto/admiral/api/environment/v1"
)

func newCreateCmd(opts *client.Options) *cobra.Command {
	var (
		appName     string
		description string
		labelStrs   []string
		target      targetFlags
		infra       infraFlags
		track       trackFlag
	)

	cmd := &cobra.Command{
		Use:   "create <name>",
		Short: "Create an environment",
		Example: `  # Create an environment
  admiral env create billing/staging

  # Create with a description and labels
  admiral env create billing/prod --description "US East production" --label tier=1

  # By name, scoped with --project
  admiral env create staging --project billing

  # Deploy through an agent, into a namespace of your choosing
  admiral env create billing/prod --agent prod --namespace billing

  # Applies need two approvals
  admiral env create billing/prod --agent prod --approvals 2

  # Terraform components on an infra agent, with state in a GCS bucket
  admiral env create network/prod --agent infra-prod \
    --engine opentofu@1.10.6 --backend gcs --backend-config bucket=acme-tfstate`,
		Args:              flags.ExactArgs(1),
		ValidArgsFunction: complete.First(complete.NewEnv(opts)),
		RunE: func(cmd *cobra.Command, args []string) error {
			app, name, err := flags.EnvTarget(cmd, appName, args[0])
			if err != nil {
				return err
			}

			labels, err := flags.ParseLabels(labelStrs)
			if err != nil {
				return err
			}

			if err := target.check(cmd, true); err != nil {
				return err
			}

			c, err := client.CreateClient(cmd.Context(), opts)
			if err != nil {
				return err
			}
			defer c.Close() //nolint:errcheck

			project, err := resolve.Project(cmd.Context(), c.Project(), app)
			if err != nil {
				return err
			}

			e := &environmentv1.Environment{Description: description, Labels: labels}
			if _, err := target.apply(cmd.Context(), cmd, c.Agent(), e); err != nil {
				return err
			}

			if _, err := infra.apply(cmd, e); err != nil {
				return err
			}

			if _, err := track.apply(cmd, e); err != nil {
				return err
			}

			req := createRequest(project, name, e)

			resp, err := c.Environment().CreateEnvironment(cmd.Context(), req)
			if err != nil {
				return err
			}

			p := output.NewPrinter(cmd, opts.OutputFormat)

			return p.PrintOne(resp.Environment, names.Last(resp.Environment.GetName()), envTable.Render(p, resp.Environment))
		},
	}

	flags.Project(cmd, &appName, opts)
	cmd.Flags().StringVar(&description, "description", "", "environment description")
	flags.Label(cmd, &labelStrs, "label to attach (key=value, repeatable)")
	target.register(cmd, "agent to deploy through, by name or agt- id (repeatable)",
		"the Kubernetes namespace components render into unless they name one (needs one --agent; default <project>-<env>)")
	infra.register(cmd)
	track.register(cmd)

	return cmd
}

// createRequest creates e as project/slug: the slug is the environment id,
// and e carries no name of its own.
func createRequest(project, slug string, e *environmentv1.Environment) *environmentv1.CreateEnvironmentRequest {
	return &environmentv1.CreateEnvironmentRequest{Parent: project, EnvironmentId: slug, Environment: e}
}
