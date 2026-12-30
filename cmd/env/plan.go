package env

import (
	"io"
	"time"

	"github.com/spf13/cobra"

	runcmd "go.admiral.io/cli/cmd/run"
	"go.admiral.io/cli/internal/client"
	"go.admiral.io/cli/internal/cmderr"
	"go.admiral.io/cli/internal/complete"
	"go.admiral.io/cli/internal/flags"
	"go.admiral.io/cli/internal/output"
	"go.admiral.io/cli/internal/resolve"
	runv1 "go.admiral.io/sdk/proto/admiral/api/run/v1"
)

type planOptions struct {
	leaveOut    []string
	noWait      bool
	waitTimeout time.Duration
	full        bool
}

func newPlanCmd(opts *client.Options) *cobra.Command {
	var (
		appName string
		po      planOptions
	)

	cmd := &cobra.Command{
		Use:   "plan <name>",
		Short: "Show what differs from what Admiral last applied",
		Long: `Plan an environment with no changeset, to see what differs from what Admiral
last applied, such as a change made by hand.

This starts a run that plans every component the environment runs. It
changes nothing live and cannot be applied. To put a component back, reapply
it in a changeset with 'admiral changeset reapply'.

The command prints the run's ID, waits until the plan is done and prints
the run and its diff, resource by resource. It exits 0 whether or not
anything differs, 1 if the run fails or is canceled or is replaced by a newer
one, and 124 if --wait-timeout elapses; the run continues on the server
either way.

It is refused while a changeset is applying or holds the environment, since
what that changeset has left to do would show as a difference. Open
changesets and their plans are not affected.

A component that cannot be planned fails the plan. --leave-out names one that
does not. The plan still fails when another component needs an output that the
one left out would change or that could not be planned: leave that component
out too. It lasts for this run only.`,
		Example: `  admiral env plan shop/prod

  # Start the run and return
  admiral env plan shop/prod --no-wait

  # Do not fail when users-db cannot be planned
  admiral env plan shop/prod --leave-out users-db`,
		Args:              flags.ExactArgs(1),
		ValidArgsFunction: complete.First(complete.Envs(opts)),
		RunE: func(cmd *cobra.Command, args []string) error {
			appScope, name, err := flags.EnvTarget(cmd, appName, args[0])
			if err != nil {
				return err
			}

			if po.waitTimeout <= 0 {
				return cmderr.Usage("--wait-timeout must be positive")
			}

			c, err := client.CreateClient(cmd.Context(), opts)
			if err != nil {
				return err
			}
			defer c.Close() //nolint:errcheck

			envName, err := resolve.Environment(cmd.Context(), c.Environment(), c.Project(), appScope, name)
			if err != nil {
				return err
			}

			return planEnvironment(cmd, opts, c.Run(), envName, args[0], po)
		},
	}

	flags.Project(cmd, &appName, opts)
	cmd.Flags().StringArrayVar(&po.leaveOut, "leave-out", nil, "a component that does not fail the plan when it cannot be planned (repeatable)")
	complete.Flag(cmd, "leave-out", complete.ComponentsOf(opts, false))
	cmd.Flags().BoolVar(&po.noWait, "no-wait", false, "return once the run is started")
	cmd.Flags().DurationVar(&po.waitTimeout, "wait-timeout", runcmd.PlanWaitTimeout, "how long to wait for the plan; exits 124 when it elapses")
	cmd.Flags().BoolVar(&po.full, "full", false, "show each changed resource whole, as YAML, with its changed lines marked")

	return cmd
}

// planEnvironment starts a run of envName with no revision and, unless
// --no-wait, waits for its plan. typed is the environment as the user gave it.
func planEnvironment(cmd *cobra.Command, opts *client.Options, runs runv1.RunAPIClient, envName, typed string, po planOptions) error {
	resp, err := runs.CreateRun(cmd.Context(), &runv1.CreateRunRequest{
		Parent: envName,
		Run:    &runv1.Run{LeftOut: po.leaveOut},
	})
	if err != nil {
		return err
	}

	r := resp.GetRun()
	p := output.NewPrinter(cmd, opts.OutputFormat)
	progress := runcmd.NewProgress(p.Err(), false)
	output.Writef(progress, "Planning %s in %s\n", typed, r.GetId())

	if !po.noWait {
		if r, err = runcmd.Wait(cmd.Context(), runs, r, po.waitTimeout, true, progress); err != nil {
			return runcmd.WaitError(err, r)
		}
	}

	progress.End()

	if runcmd.StateOf(r) != runcmd.StatePlanned || !opts.OutputFormat.IsTable() {
		if err := runcmd.Print(p, r, ""); err != nil {
			return err
		}

		return runcmd.Outcome(r)
	}

	diff, err := runs.GetRunPlanDiff(cmd.Context(), &runv1.GetRunPlanDiffRequest{ResourceName: runcmd.PlanDiffName(r)})
	if err != nil {
		return err
	}

	return runcmd.PrintWithDiff(p, r, nil, func(w io.Writer) { runcmd.WritePlan(w, diff.GetDiff(), r, po.full) })
}
