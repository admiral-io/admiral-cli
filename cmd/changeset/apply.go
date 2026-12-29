package changeset

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	runcmd "go.admiral.io/cli/cmd/run"
	"go.admiral.io/cli/internal/client"
	"go.admiral.io/cli/internal/cmderr"
	"go.admiral.io/cli/internal/complete"
	"go.admiral.io/cli/internal/flags"
	"go.admiral.io/cli/internal/input"
	"go.admiral.io/cli/internal/names"
	"go.admiral.io/cli/internal/output"
	sdkclient "go.admiral.io/sdk/client"
	agentv1 "go.admiral.io/sdk/proto/admiral/api/agent/v1"
	changesetv1 "go.admiral.io/sdk/proto/admiral/api/changeset/v1"
	runv1 "go.admiral.io/sdk/proto/admiral/api/run/v1"
)

func newApproveCmd(opts *client.Options) *cobra.Command {
	var (
		reason string
		yes    bool
		full   bool
	)

	cmd := &cobra.Command{
		Use:               "approve <changeset>",
		ValidArgsFunction: complete.First(complete.Envs(opts)),
		Short:             "Approve a changeset's latest plan",
		Long: `Approve the plan of a changeset's latest run. The plan is shown first and
the command asks before approving; --yes skips the question, not the
plan. The approval names the plan's digest, so a newer plan is not
approved by it. The changeset's author cannot approve it.`,
		Example: `  admiral changeset approve shop/prod

  # With a reason, without the question
  admiral changeset approve cs-7f2a1c9d0e3b --reason "reviewed in #412" --yes`,
		Args: flags.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref, err := parseChangeSet(args[0])
			if err != nil {
				return err
			}

			if err := input.RequireInteractiveOrYes(cmd, yes); err != nil {
				return err
			}

			c, csName, err := dial(cmd, opts, ref)
			if err != nil {
				return err
			}
			defer c.Close() //nolint:errcheck

			csID := names.Last(csName)

			cs, r, err := latestPlan(cmd.Context(), c, csName)
			if err != nil {
				return err
			}

			if err := showPlan(cmd.Context(), cmd.ErrOrStderr(), c, cs, r, full); err != nil {
				return err
			}

			if err := input.Confirm(cmd, yes, "Approve this plan"); err != nil {
				return err
			}

			if _, err := c.Run().ApproveRun(cmd.Context(), &runv1.ApproveRunRequest{
				ResourceName: runName(r), PlanDigest: r.GetPlan().GetPlanDigest(), Reason: reason,
			}); err != nil {
				return runcmd.Refusal(err, "admiral changeset", csID)
			}

			output.Confirmed(cmd.ErrOrStderr(), "changeset", csID, "approved ("+r.GetId()+")")

			return nil
		},
	}
	cmd.Flags().StringVar(&reason, "reason", "", "why, recorded with the approval")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "skip the confirmation prompt")
	cmd.Flags().BoolVar(&full, "full", false, "show each changed resource whole, as YAML, with its changed lines marked")

	return cmd
}

func newApplyCmd(opts *client.Options) *cobra.Command {
	var (
		yes bool
		po  planOptions
	)

	cmd := &cobra.Command{
		Use:               "apply <changeset>",
		ValidArgsFunction: complete.First(complete.Envs(opts)),
		Short:             "Apply a changeset's latest plan",
		Long: `Apply the plan of a changeset's latest run, once its required approvals
are in. The plan is shown first and the command asks before applying;
--yes skips the question and nothing else: approvals, a changeset that has
fallen behind and the environment's lock are checked either way.

The command waits for the apply to end unless --no-wait, and exits 1 when
it failed, was canceled, or left a component unhealthy.`,
		Example: `  admiral changeset apply shop/dev

  # From a script
  admiral changeset apply cs-7f2a1c9d0e3b --yes`,
		Args: flags.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref, err := parseChangeSet(args[0])
			if err != nil {
				return err
			}

			if po.waitTimeout <= 0 {
				return cmderr.Usage("--wait-timeout must be positive")
			}

			if err := input.RequireInteractiveOrYes(cmd, yes); err != nil {
				return err
			}

			c, csName, err := dial(cmd, opts, ref)
			if err != nil {
				return err
			}
			defer c.Close() //nolint:errcheck

			csID := names.Last(csName)

			cs, r, err := latestPlan(cmd.Context(), c, csName)
			if err != nil {
				return err
			}

			if err := showPlan(cmd.Context(), cmd.ErrOrStderr(), c, cs, r, po.full); err != nil {
				return err
			}

			// The plan is one group; the prompt and the wait are the next.
			output.Writef(cmd.ErrOrStderr(), "\n")

			if err := input.Confirm(cmd, yes, "Apply this plan"); err != nil {
				return err
			}

			resp, err := c.Run().ApplyRun(cmd.Context(), &runv1.ApplyRunRequest{
				ResourceName: runName(r), PlanDigest: r.GetPlan().GetPlanDigest(),
			})
			if err != nil {
				return runcmd.Refusal(err, "admiral changeset", csID)
			}

			r = resp.GetRun()
			p := output.NewPrinter(cmd, opts.OutputFormat)

			progress := runcmd.NewProgress(p.Err(), !yes)
			if !po.noWait {
				done, err := runcmd.Wait(cmd.Context(), c.Run(), r, po.waitTimeout, true, progress)
				if err != nil {
					return runcmd.WaitError(err, r)
				}

				r = done
			}

			progress.End()

			if err := runcmd.Print(p, r, cs.GetTitle()); err != nil {
				return err
			}

			return runcmd.Outcome(r)
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "skip the confirmation prompt")
	waitFlagsFor(cmd, &po, "the apply")

	return cmd
}

// latestPlan is the changeset and its latest run, which must hold a plan
// waiting to be approved or applied.
func latestPlan(ctx context.Context, c sdkclient.AdmiralClient, csName string) (*changesetv1.ChangeSet, *runv1.Run, error) {
	csID := names.Last(csName)

	resp, err := c.ChangeSet().GetChangeSet(ctx, &changesetv1.GetChangeSetRequest{ResourceName: csName})
	if err != nil {
		return nil, nil, err
	}

	cs := resp.GetChangeSet()
	if cs.GetStatus() == changesetv1.ChangeSet_CLOSED {
		if cs.GetOutcome() == changesetv1.ChangeSet_NO_CHANGES {
			return nil, nil, fmt.Errorf("%s is closed: its plan found nothing to change", csID)
		}

		return nil, nil, fmt.Errorf("%s is closed (%s)", csID, output.FormatEnumKebab(cs.GetOutcome()))
	}

	if cs.GetBehind() {
		return nil, nil, cmderr.WithHint(fmt.Errorf("%s is behind: its environment moved since it was planned", csID),
			"Rebase it, then plan it again: 'admiral changeset rebase "+csID+" --plan'.")
	}

	if cs.GetLatestRunId() == "" {
		return nil, nil, cmderr.WithHint(fmt.Errorf("%s has not been planned", csID),
			"To plan it, run: admiral changeset plan "+csID)
	}

	run, err := c.Run().GetRun(ctx, &runv1.GetRunRequest{ResourceName: names.Run(cs.GetLatestRunId())})
	if err != nil {
		return nil, nil, err
	}

	r := run.GetRun()
	switch runcmd.StateOf(r) {
	case runcmd.StatePlanned:
		if stale(cs, r) {
			return nil, nil, cmderr.WithHint(fmt.Errorf("%s was edited after its latest plan (%s)", csID, r.GetId()),
				"To plan it as it is now, run: admiral changeset plan "+csID)
		}

		return cs, r, nil
	case runcmd.StateQueued, runcmd.StatePlanning:
		return nil, nil, cmderr.WithHint(fmt.Errorf("%s is still planning (%s)", csID, r.GetId()),
			"Wait for it: 'admiral run describe "+r.GetId()+" --wait'.")
	case runcmd.StatePlanFailed:
		return nil, nil, cmderr.WithHint(fmt.Errorf("%s's latest plan failed: %s", csID, r.GetPlan().GetStatusReason()),
			"Fix the changeset and plan again: 'admiral changeset plan "+csID+"'.")
	default:
		return nil, nil, fmt.Errorf("%s's latest run %s is %s, not waiting on a plan", csID, r.GetId(), runcmd.StateOf(r))
	}
}

// stale is whether cs was edited after r planned it, so r's plan can no longer
// be applied. The run does not say so until a newer one replaces it.
func stale(cs *changesetv1.ChangeSet, r *runv1.Run) bool {
	return r.GetRevisionId() != "" && cs.GetLatestRevisionId() != "" && r.GetRevisionId() != cs.GetLatestRevisionId()
}

// showPlan writes what is about to be approved or applied: which
// changeset, whose, and its diff, shortened unless full. It goes to stderr
// with the question; stdout stays the answer.
func showPlan(ctx context.Context, w io.Writer, c sdkclient.AdmiralClient, cs *changesetv1.ChangeSet, r *runv1.Run, full bool) error {
	diff, err := c.Run().GetRunPlanDiff(ctx, &runv1.GetRunPlanDiffRequest{ResourceName: runName(r) + "/planDiff"})
	if err != nil {
		return err
	}

	output.Writef(w, "%s  %q  by %s  (%s)\n\n", cs.GetId(), cs.GetTitle(), output.FormatActor(cs.GetCreatedBy()), r.GetId())
	writePlan(w, diff.GetDiff(), r, full)

	return nil
}

// writePlan writes a plan's diff in brief, or each resource whole.
func writePlan(w io.Writer, d *agentv1.PlanDiff, r *runv1.Run, full bool) {
	if full {
		runcmd.WriteFullDiff(w, d, r.GetPlan())
		return
	}

	runcmd.WriteBriefDiff(w, d, r.GetPlan(), r.GetId())
}
