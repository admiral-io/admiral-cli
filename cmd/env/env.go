package env

import (
	"github.com/spf13/cobra"

	"go.admiral.io/cli/internal/client"
	"go.admiral.io/cli/internal/flags"
)

type EnvCmd struct {
	Cmd *cobra.Command
}

func NewEnvCmd(opts *client.Options) *EnvCmd {
	root := &EnvCmd{}

	cmd := &cobra.Command{
		Use:   "env",
		Short: "Manage environments",
		Long: `Manage deployment environments within a project.

Commands address an environment by its path, project/environment, or by name or ID
with --project for the scope. A path and --project are never combined.`,
		Aliases:       []string{"environment", "environments"},
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	flags.Group(cmd)

	cmd.AddCommand(
		newCreateCmd(opts),
		newListCmd(opts),
		newGetCmd(opts),
		newDescribeCmd(opts),
		newValuesCmd(opts),
		newPlanCmd(opts),
		newUpdateCmd(opts),
		newDeleteCmd(opts),
	)

	root.Cmd = cmd

	return root
}
