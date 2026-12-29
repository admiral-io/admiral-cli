package project

import (
	"strings"

	"github.com/spf13/cobra"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	runcmd "go.admiral.io/cli/cmd/run"
	"go.admiral.io/cli/internal/client"
	"go.admiral.io/cli/internal/cmderr"
	"go.admiral.io/cli/internal/complete"
	"go.admiral.io/cli/internal/flags"
	"go.admiral.io/cli/internal/names"
	"go.admiral.io/cli/internal/output"
	"go.admiral.io/cli/internal/resolve"
	changesetv1 "go.admiral.io/sdk/proto/admiral/api/changeset/v1"
	environmentv1 "go.admiral.io/sdk/proto/admiral/api/environment/v1"
	projectv1 "go.admiral.io/sdk/proto/admiral/api/project/v1"
	runv1 "go.admiral.io/sdk/proto/admiral/api/run/v1"
)

func newDescribeCmd(opts *client.Options) *cobra.Command {
	cmd := &cobra.Command{
		Use:               "describe <name>",
		Short:             "Show everything about a project",
		Long:              "Show the project's identity, each environment with what runs there and its last apply, and its most recent runs.\n\ndescribe is a human view. Use 'project get -o json' for the raw record.",
		Example:           "  # Show a project, its environments, and recent runs\n  admiral project describe billing-api",
		Aliases:           []string{"desc"},
		Args:              flags.ExactArgs(1),
		ValidArgsFunction: complete.First(complete.Projects(opts)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := client.CreateClient(cmd.Context(), opts)
			if err != nil {
				return err
			}
			defer c.Close() //nolint:errcheck

			ctx := cmd.Context()

			name, err := resolve.Project(ctx, c.Project(), args[0])
			if err != nil {
				return err
			}

			resp, err := c.Project().GetProject(ctx, &projectv1.GetProjectRequest{ResourceName: name})
			if err != nil {
				return err
			}

			a := resp.GetProject()
			short := a.GetName()

			envs, envErr := c.Environment().ListEnvironments(ctx, &environmentv1.ListEnvironmentsRequest{Parent: a.GetResourceName(), PageSize: 100})

			// The project's runs and components, across its environments.
			runs, runErr := c.Run().ListRuns(ctx, &runv1.ListRunsRequest{Parent: names.Environment(short, names.Any), PageSize: 5})

			var comps []*environmentv1.EnvironmentComponent

			compResp, compErr := c.Environment().ListEnvironmentComponents(ctx, &environmentv1.ListEnvironmentComponentsRequest{
				Parent: names.Environment(short, names.Any), PageSize: 100,
			})
			if compErr == nil {
				comps = compResp.GetComponents()
			}

			refs := make([]*changesetv1.VersionRef, 0, len(comps))
			for _, comp := range comps {
				refs = append(refs, comp.GetVersion())
			}

			tags := resolve.VersionTags(ctx, c.Registry(), refs)

			d := output.NewDescribe()
			d.Field("Name", short)
			d.Field("ID", a.GetId())
			d.Field("Description", a.Description)
			d.Fields("Labels", output.LabelLines(a.Labels))
			d.Field("Created", output.FormatDescribeTime(a.CreatedAt))
			d.Field("Created By", output.FormatActorWithID(a.CreatedBy))

			if envErr != nil {
				d.Unavailable("Environments", cmderr.Format(envErr))
			} else {
				d.Table("Environments", []string{"Name", "Components", "Last Apply", "Status"},
					environmentRows(envs.Environments, comps, compErr, tags, runs.GetRuns()))
			}

			if runErr != nil {
				d.Unavailable("Recent Runs", cmderr.Format(runErr))
			} else {
				runRows := make([][]string, 0, len(runs.GetRuns()))
				for _, r := range runs.GetRuns() {
					runRows = append(runRows, []string{r.GetId(), names.Segment(r.GetResourceName(), "environments"), string(runcmd.StateOf(r)),
						output.OrEmpty(r.GetChangeSetId()), output.FormatAge(r.GetCreatedAt())})
				}

				d.Table("Recent Runs", []string{"ID", "Env", "Status", "Changeset", "Age"}, runRows)
			}

			if status.Code(envErr) == codes.PermissionDenied || status.Code(runErr) == codes.PermissionDenied {
				d.Hint(cmderr.ScopeHint)
			}

			p := output.NewPrinter(cmd, opts.OutputFormat)

			return p.PrintDescribe(d, "admiral project get "+short)
		},
	}

	return cmd
}

// environmentRows is one row per environment: what runs there, the apply
// that last changed it, and whether it is applying or held. A component
// list that could not be read leaves the Components cell unavailable.
func environmentRows(envs []*environmentv1.Environment, comps []*environmentv1.EnvironmentComponent, compErr error,
	tags map[string][]string, runs []*runv1.Run,
) [][]string {
	byEnv := map[string][]string{}

	for _, c := range comps {
		env := names.EnvironmentOf(c.GetResourceName())
		byEnv[env] = append(byEnv[env], c.GetName()+" "+resolve.VersionLabel(c.GetVersion(), tags))
	}

	applying := map[string]bool{}

	for _, r := range runs {
		if runcmd.StateOf(r) == runcmd.StateApplying {
			applying[names.EnvironmentOf(r.GetResourceName())] = true
		}
	}

	rows := make([][]string, 0, len(envs))
	for _, e := range envs {
		components := strings.Join(byEnv[e.GetResourceName()], ", ")
		if compErr != nil {
			components = "<unavailable>"
		}

		last := ""
		if la := e.GetLastApply(); la != nil {
			last = la.GetChangeSetId() + " " + output.FormatAge(la.GetAppliedAt()) + " ago"
		}

		state := "never applied"

		switch {
		case e.GetHold() != nil:
			state = "held by " + e.GetHold().GetChangeSetId()
		case applying[e.GetResourceName()]:
			state = "applying"
		case e.GetLastApply() != nil:
			state = "applied"
		}

		rows = append(rows, []string{e.GetName(), components, last, state})
	}

	return rows
}
