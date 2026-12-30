package run

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"go.admiral.io/cli/internal/client"
	"go.admiral.io/cli/internal/cmderr"
	"go.admiral.io/cli/internal/complete"
	"go.admiral.io/cli/internal/filter"
	"go.admiral.io/cli/internal/flags"
	"go.admiral.io/cli/internal/input"
	"go.admiral.io/cli/internal/names"
	"go.admiral.io/cli/internal/output"
	"go.admiral.io/cli/internal/resolve"
	sdkclient "go.admiral.io/sdk/client"
	agentv1 "go.admiral.io/sdk/proto/admiral/api/agent/v1"
	changesetv1 "go.admiral.io/sdk/proto/admiral/api/changeset/v1"
	runv1 "go.admiral.io/sdk/proto/admiral/api/run/v1"
)

// runID checks s is a run id or a run's full name and returns the id,
// the form messages show.
func runID(s string) (string, error) {
	if !resolve.IsID("run", names.Last(s)) || (strings.Contains(s, "/") && names.Segment(s, "runs") == "") {
		return "", cmderr.Usage("%q is not a run ID (run-xxxxxxxxxxxx)", s)
	}

	return names.Last(s), nil
}

// waitOptions are --wait and --wait-timeout on a verb that can wait for the
// run to settle.
type waitOptions struct {
	wait    bool
	timeout time.Duration
	// follow keeps waiting while the agent enrolls: the user asked to follow
	// this run, often right after installing its agent.
	follow bool
}

func (w *waitOptions) register(cmd *cobra.Command, def bool, what string) {
	cmd.Flags().BoolVar(&w.wait, "wait", def, "wait until "+what)
	cmd.Flags().DurationVar(&w.timeout, "wait-timeout", DefaultWaitTimeout, "how long to wait; exits 124 when it elapses")
}

// finish prints r, after waiting for it to settle when asked. The exit
// code is the run's outcome.
func (w waitOptions) finish(cmd *cobra.Command, opts *client.Options, c sdkclient.AdmiralClient, r *runv1.Run) error {
	p := output.NewPrinter(cmd, opts.OutputFormat)
	if w.wait {
		progress := NewProgress(p.Err(), false)

		var err error
		if r, err = Wait(cmd.Context(), c.Run(), r, w.timeout, !w.follow, progress); err != nil {
			return WaitError(err, r)
		}

		progress.End()
	}

	if err := printTitled(cmd, p, c, r); err != nil {
		return err
	}

	return Outcome(r)
}

// printTitled is Print with the run's changeset read first. One that cannot be
// read is shown by its id alone.
func printTitled(cmd *cobra.Command, p *output.Printer, c sdkclient.AdmiralClient, r *runv1.Run) error {
	if p.Format != output.FormatTable && p.Format != output.FormatWide {
		return Print(p, r, "")
	}

	if r.GetChangeSetId() == "" {
		return Print(p, r, "")
	}

	got, err := c.ChangeSet().GetChangeSet(cmd.Context(), &changesetv1.GetChangeSetRequest{ResourceName: names.ChangeSet(r.GetChangeSetId())})
	if err != nil {
		return Print(p, r, "")
	}

	return PrintFor(p, r, got.GetChangeSet())
}

// ChangeSetTitles reads each distinct changeset for its title. One that
// cannot be read is left out, so the caller shows its id alone.
func ChangeSetTitles(ctx context.Context, c changesetv1.ChangeSetAPIClient, ids ...string) map[string]string {
	titles := make(map[string]string, len(ids))
	for _, id := range ids {
		if _, seen := titles[id]; seen || id == "" {
			continue
		}

		resp, err := c.GetChangeSet(ctx, &changesetv1.GetChangeSetRequest{ResourceName: names.ChangeSet(id)})
		if err != nil {
			continue
		}

		titles[id] = resp.GetChangeSet().GetTitle()
	}

	return titles
}

func getRun(ctx context.Context, c runv1.RunAPIClient, id string) (*runv1.Run, error) {
	resp, err := c.GetRun(ctx, &runv1.GetRunRequest{ResourceName: names.Run(id)})
	return resp.GetRun(), err
}

func newListCmd(opts *client.Options) *cobra.Command {
	var (
		changeSet string
		paging    flags.PagingOptions
	)

	cmd := &cobra.Command{
		Use:               "list [project/environment]",
		ValidArgsFunction: complete.First(complete.Envs(opts)),
		Short:             "List runs, newest first",
		Long: `List runs, newest first: an environment's when one is named, as project/environment,
or every run you can see.`,
		Example: `  admiral run list checkout/prod
  admiral run list --changeset cs-7f2a1c9d0e3b`,
		Args: flags.RangeArgs(0, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			env := ""
			if len(args) == 1 {
				env = args[0]
			}

			c, err := client.CreateClient(cmd.Context(), opts)
			if err != nil {
				return err
			}
			defer c.Close() //nolint:errcheck // best-effort cleanup

			parent := names.AnyEnvironment

			if env != "" {
				project, envName, err := flags.EnvTarget(cmd, "", env)
				if err != nil {
					return err
				}

				if parent, err = resolve.Environment(cmd.Context(), c.Environment(), c.Project(), project, envName); err != nil {
					return err
				}
			}

			runs, next, err := flags.Pages(paging, func(token string) ([]*runv1.Run, string, error) {
				req := listRequest(parent, changeSet)
				req.PageSize, req.PageToken = paging.PageSize, token

				resp, err := c.Run().ListRuns(cmd.Context(), req)
				if err != nil {
					return nil, "", err
				}

				return resp.GetRuns(), resp.GetNextPageToken(), nil
			})
			if err != nil {
				return err
			}

			p := output.NewPrinter(cmd, opts.OutputFormat)

			return p.PrintList(output.List{
				Kind: "runs", Items: output.Messages(runs), NextPageToken: next,
				Name: func(i int) string { return runs[i].GetId() },
			}, runTable.Render(p, runs...))
		},
	}
	cmd.Flags().StringVar(&changeSet, "changeset", "", "runs of one changeset")
	flags.Paging(cmd, &paging)

	return cmd
}

// listRequest lists the runs under parent, an environment or the `-`
// wildcard, narrowed to one changeset (a cs- id or its name) when given.
func listRequest(parent, changeSet string) *runv1.ListRunsRequest {
	req := &runv1.ListRunsRequest{Parent: parent}
	if changeSet != "" {
		req.Filter = filter.Eq("change_set_id", names.Last(changeSet))
	}

	return req
}

func newGetCmd(opts *client.Options) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "get <run>",
		Short: "Get a run",
		Long: `Print the one-line summary of a run. Use 'describe' for its plan, approvals
and apply, and '-o json' for the raw record.`,
		Args: flags.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := runID(args[0])
			if err != nil {
				return err
			}

			c, err := client.CreateClient(cmd.Context(), opts)
			if err != nil {
				return err
			}
			defer c.Close() //nolint:errcheck // best-effort cleanup

			r, err := getRun(cmd.Context(), c.Run(), id)
			if err != nil {
				return err
			}

			p := output.NewPrinter(cmd, opts.OutputFormat)

			return p.PrintOne(r, r.GetId(), runTable.Render(p, r))
		},
	}

	return cmd
}

func newDescribeCmd(opts *client.Options) *cobra.Command {
	w := waitOptions{follow: true}
	cmd := &cobra.Command{
		Use:   "describe <run>",
		Short: "Show everything about a run: its plan, approvals and apply",
		Long: `Show everything about a run. With --wait, poll until it settles: planned and
waiting for people, or ended. Exits 1 when it failed, was canceled, never
reported, left a component unhealthy or was replaced by a newer run.`,
		Args: flags.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := runID(args[0])
			if err != nil {
				return err
			}

			c, err := client.CreateClient(cmd.Context(), opts)
			if err != nil {
				return err
			}
			defer c.Close() //nolint:errcheck // best-effort cleanup

			r, err := getRun(cmd.Context(), c.Run(), id)
			if err != nil {
				return err
			}

			if !w.wait {
				return printTitled(cmd, output.NewPrinter(cmd, opts.OutputFormat), c, r)
			}

			return w.finish(cmd, opts, c, r)
		},
	}
	w.register(cmd, false, "the run settles")

	return cmd
}

func newApproveCmd(opts *client.Options) *cobra.Command {
	var reason string

	cmd := &cobra.Command{
		Use:   "approve <run>",
		Short: "Approve a run's plan",
		Long: `Approve the plan a run holds now. The approval names the plan's digest,
so a newer plan of the same run is not approved by it.`,
		Args: flags.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := runID(args[0])
			if err != nil {
				return err
			}

			c, err := client.CreateClient(cmd.Context(), opts)
			if err != nil {
				return err
			}
			defer c.Close() //nolint:errcheck // best-effort cleanup

			r, err := getRun(cmd.Context(), c.Run(), id)
			if err != nil {
				return err
			}

			if _, err := c.Run().ApproveRun(cmd.Context(), &runv1.ApproveRunRequest{
				ResourceName: runName(r), PlanDigest: r.GetPlan().GetPlanDigest(), Reason: reason,
			}); err != nil {
				return Refusal(err, "admiral run", id)
			}

			fmt.Fprintf(cmd.OutOrStdout(), "run %s approved\n", id)

			return nil
		},
	}
	cmd.Flags().StringVar(&reason, "reason", "", "why, recorded with the approval")

	return cmd
}

func newApplyCmd(opts *client.Options) *cobra.Command {
	var w waitOptions

	cmd := &cobra.Command{
		Use:   "apply <run>",
		Short: "Apply a planned run",
		Long: `Apply the plan a run holds now, once its required approvals are in. The
command waits for the apply to end unless --wait=false; exits 1 when it
failed, was canceled, or left a component unhealthy.`,
		Args: flags.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := runID(args[0])
			if err != nil {
				return err
			}

			c, err := client.CreateClient(cmd.Context(), opts)
			if err != nil {
				return err
			}
			defer c.Close() //nolint:errcheck // best-effort cleanup

			r, err := getRun(cmd.Context(), c.Run(), id)
			if err != nil {
				return err
			}

			resp, err := c.Run().ApplyRun(cmd.Context(), &runv1.ApplyRunRequest{ResourceName: runName(r), PlanDigest: r.GetPlan().GetPlanDigest()})
			if err != nil {
				return Refusal(err, "admiral run", id)
			}

			return w.finish(cmd, opts, c, resp.GetRun())
		},
	}
	w.register(cmd, true, "the apply ends")

	return cmd
}

func newAcceptCmd(opts *client.Options) *cobra.Command {
	var (
		reason string
		yes    bool
	)

	cmd := &cobra.Command{
		Use:   "accept <run>",
		Short: "Accept a partial apply as the environment's state (break-glass)",
		Long: `Accept a run that applied partway, recording the live state as it is. The
environment is released, with the components that applied recorded as live
and the rest as they were.

This is break-glass, for when nothing can be applied: the target is gone, or
someone repaired it by hand. It takes an organization admin. Otherwise finish the
changeset: plan and apply it again, edit it, or revert it.

The command asks first; --yes skips the question.`,
		Example: `  admiral run accept run-7f2a1c9d0e3b --reason "the cluster was rebuilt by hand"`,
		Args:    flags.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := runID(args[0])
			if err != nil {
				return err
			}

			if err := input.RequireInteractiveOrYes(cmd, yes); err != nil {
				return err
			}

			c, err := client.CreateClient(cmd.Context(), opts)
			if err != nil {
				return err
			}
			defer c.Close() //nolint:errcheck // best-effort cleanup

			if err := input.Confirm(cmd, yes, "Accept what "+id+" applied as the environment's state"); err != nil {
				return err
			}

			resp, err := c.Run().AcceptRun(cmd.Context(), &runv1.AcceptRunRequest{ResourceName: names.Run(id), Reason: reason})
			if err != nil {
				return err
			}

			return printTitled(cmd, output.NewPrinter(cmd, opts.OutputFormat), c, resp.GetRun())
		},
	}
	cmd.Flags().StringVar(&reason, "reason", "", "why, recorded with the acceptance")
	_ = cmd.MarkFlagRequired("reason")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "skip the confirmation prompt")

	return cmd
}

func newCancelCmd(opts *client.Options) *cobra.Command {
	return &cobra.Command{
		Use:   "cancel <run>",
		Short: "Cancel a run",
		Long: `Cancel a run. A plan stops. An apply already running stops at its next
component, and what it applied stays applied, which can hold the environment.`,
		Args: flags.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := runID(args[0])
			if err != nil {
				return err
			}

			c, err := client.CreateClient(cmd.Context(), opts)
			if err != nil {
				return err
			}
			defer c.Close() //nolint:errcheck // best-effort cleanup

			if _, err := c.Run().CancelRun(cmd.Context(), &runv1.CancelRunRequest{ResourceName: names.Run(id)}); err != nil {
				return err
			}

			fmt.Fprintf(cmd.OutOrStdout(), "run %s canceled\n", id)

			return nil
		},
	}
}

func newDiffCmd(opts *client.Options) *cobra.Command {
	var full bool

	cmd := &cobra.Command{
		Use:   "diff <run>",
		Short: "Show what a run's plan changes, resource by resource",
		Long: `Show what a run's plan changes, resource by resource: each changed value
at its path, before and after.

--full shows each changed resource whole, as YAML, with the lines the plan
changes marked - and +. It is the object as the apply leaves it, the
cluster's defaults included. Sensitive values are never shown. Resources
the plan leaves alone are not in it.`,
		Example: `  admiral run diff run-7zd93c9p4qer

  # Each changed resource whole
  admiral run diff run-7zd93c9p4qer --full`,
		Args: flags.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := runID(args[0])
			if err != nil {
				return err
			}

			c, err := client.CreateClient(cmd.Context(), opts)
			if err != nil {
				return err
			}
			defer c.Close() //nolint:errcheck // best-effort cleanup

			resp, err := c.Run().GetRunPlanDiff(cmd.Context(), &runv1.GetRunPlanDiffRequest{ResourceName: names.Run(id) + "/planDiff"})
			if err != nil {
				return err
			}

			p := output.NewPrinter(cmd, opts.OutputFormat)
			if !opts.OutputFormat.IsTable() {
				return p.PrintResource(resp, nil)
			}

			r, err := getRun(cmd.Context(), c.Run(), id)
			if err != nil {
				return err
			}

			WriteLeftOut(p.Out(), r)

			if full {
				WriteFullDiff(p.Out(), resp.GetDiff(), r.GetPlan())
				return nil
			}

			WriteDiff(p.Out(), resp.GetDiff(), r.GetPlan())

			return nil
		},
	}
	cmd.Flags().BoolVar(&full, "full", false, "show each changed resource whole, as YAML, with its changed lines marked")

	return cmd
}

func newLogsCmd(opts *client.Options) *cobra.Command {
	var follow bool

	cmd := &cobra.Command{
		Use:   "logs <run>",
		Short: "Print the output of a run's jobs",
		Long: `Print what the agents wrote while planning and applying, job by job.
With --follow, keep printing until every job has ended.`,
		Args: flags.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := runID(args[0])
			if err != nil {
				return err
			}

			c, err := client.CreateClient(cmd.Context(), opts)
			if err != nil {
				return err
			}
			defer c.Close() //nolint:errcheck // best-effort cleanup

			r, err := getRun(cmd.Context(), c.Run(), id)
			if err != nil {
				return err
			}

			jobs := append(r.GetPlan().GetJobs(), r.GetApply().GetJobs()...)
			for _, j := range jobs {
				output.Writef(cmd.OutOrStdout(), "==> job %s (%s)\n", j.GetJobId(), strings.Join(j.GetComponents(), ", "))

				if err := streamLog(cmd.Context(), c.Job(), runName(r)+"/jobs/"+j.GetJobId(), follow, cmd.OutOrStdout()); err != nil {
					return err
				}
			}

			return nil
		},
	}
	cmd.Flags().BoolVarP(&follow, "follow", "f", false, "keep printing until every job ends")

	return cmd
}

func streamLog(ctx context.Context, c agentv1.JobAPIClient, job string, follow bool, w io.Writer) error {
	var offset int64
	for {
		resp, err := c.GetJobLog(ctx, &agentv1.GetJobLogRequest{ResourceName: job, Offset: offset})
		if err != nil {
			return err
		}

		if _, err := w.Write(resp.GetChunk()); err != nil {
			return err
		}

		if resp.GetTruncated() {
			output.Writef(w, "[log truncated]\n")
		}

		offset = resp.GetNextOffset()
		if resp.GetComplete() || (!follow && len(resp.GetChunk()) == 0) {
			return nil
		}

		if len(resp.GetChunk()) == 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(2 * time.Second):
			}
		}
	}
}
