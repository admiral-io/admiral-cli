package run

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"go.admiral.io/cli/internal/names"
	"go.admiral.io/cli/internal/output"
	agentv1 "go.admiral.io/sdk/proto/admiral/api/agent/v1"
	environmentv1 "go.admiral.io/sdk/proto/admiral/api/environment/v1"
	runv1 "go.admiral.io/sdk/proto/admiral/api/run/v1"
)

var runTable = output.Table[*runv1.Run]{
	{Header: "ID", Cell: func(r *runv1.Run) string { return r.GetUid() }},
	{Header: "STATUS", Cell: describeStatus},
	{Header: "SOURCE", Cell: source},
	{Header: "CHANGES", Cell: func(r *runv1.Run) string { return changeSummary(r.GetPlan().GetComponents()) }},
	{Header: "AGE", Cell: func(r *runv1.Run) string { return output.FormatAge(r.GetCreatedAt()) }},
	{Header: "ENVIRONMENT", Wide: true, Cell: environment},
	{Header: "CREATED BY", Wide: true, Cell: func(r *runv1.Run) string { return output.FormatActor(r.GetCreatedBy()) }},
}

// environment is the run's project/environment, as a user types it.
func environment(r *runv1.Run) string {
	if p := names.EnvPath(r.GetResourceName()); p != "" {
		return p
	}

	return r.GetEnvironmentId()
}

func source(r *runv1.Run) string {
	if r.GetRevisionId() != "" {
		return r.GetRevisionId()
	}

	return output.FormatEnumKebab(r.GetDesired().GetMode())
}

// changeSummary counts resource changes the way a plan reads:
// +create ~update ±replace -destroy, then the takeovers and the objects left
// in place when there are any. A component the plan deferred reads as what
// it waits for, since its changes are known only once that applies.
func changeSummary(cs []*agentv1.ComponentPlan) string {
	if len(cs) == 1 && cs[0].GetDeferred() != nil {
		return deferredSummary(cs[0])
	}

	var add, change, replace, destroy, takeOver, orphan int

	for _, c := range cs {
		if c.GetDeferred() != nil {
			add++ // it will change something; how much is known at apply
			continue
		}

		for _, rc := range c.GetChanges() {
			switch rc.GetAction() {
			case agentv1.ResourceChange_CREATE:
				add++
			case agentv1.ResourceChange_UPDATE:
				change++
			case agentv1.ResourceChange_REPLACE:
				replace++
			case agentv1.ResourceChange_DESTROY:
				destroy++
			case agentv1.ResourceChange_TAKE_OVER:
				takeOver++
			case agentv1.ResourceChange_ORPHAN:
				orphan++
			}
		}
	}

	if add+change+replace+destroy+takeOver+orphan == 0 {
		return ""
	}

	s := fmt.Sprintf("+%d ~%d ±%d -%d", add, change, replace, destroy)
	if takeOver > 0 {
		s += fmt.Sprintf(", %d to take over", takeOver)
	}

	if orphan > 0 {
		s += fmt.Sprintf(", %d left in place", orphan)
	}

	return s
}

// deferredSummary is "planned after network applies".
func deferredSummary(c *agentv1.ComponentPlan) string {
	var waits []string
	for _, w := range c.GetDeferred().GetPendingInputs() {
		if !slices.Contains(waits, w.GetComponent()) {
			waits = append(waits, w.GetComponent())
		}
	}

	verb := "applies"
	if len(waits) > 1 {
		verb = "apply"
	}

	return "planned after " + strings.Join(waits, " and ") + " " + verb
}

// Print writes a run's detail view, or the run itself under -o json|yaml.
// title is its changeset's, "" when unknown.
func Print(p *output.Printer, r *runv1.Run, title string) error {
	return printRun(p, r, title, nil)
}

// PrintWithDiff is Print with the plan's diff, which diff writes, after the
// run and before the next steps, so the view does not point at 'run diff'.
func PrintWithDiff(p *output.Printer, r *runv1.Run, title string, diff func(w io.Writer)) error {
	return printRun(p, r, title, diff)
}

// ChangeSetLabel is a changeset's id with its title, when known.
func ChangeSetLabel(id, title string) string {
	if title == "" {
		return id
	}

	return fmt.Sprintf("%s %q", id, title)
}

func printRun(p *output.Printer, r *runv1.Run, title string, diff func(w io.Writer)) error {
	d := output.NewDescribe()

	diffShown := diff != nil
	if diffShown {
		d.Trailer(diff)
	}

	d.Field("ID", r.GetUid())
	d.Field("Environment", environment(r))

	if r.GetRevisionId() != "" {
		d.Field("Changeset", ChangeSetLabel(r.GetChangeSetId(), title))
		d.Field("Revision", r.GetRevisionId())
	} else {
		d.Field("Desired", output.FormatEnumKebab(r.GetDesired().GetMode()))
	}

	d.Field("Status", describeStatus(r))
	d.Field("Trigger", output.FormatEnumKebab(r.GetTrigger()))
	d.Field("Created by", output.FormatActorWithID(r.GetCreatedBy()))
	d.Field("Created", output.FormatDescribeTime(r.GetCreatedAt()))

	if r.GetFinishedAt() != nil {
		d.Field("Finished", output.FormatDescribeTime(r.GetFinishedAt()))
	}

	if plan := r.GetPlan(); plan != nil {
		d.Section("Plan", func(b *output.Block) {
			b.Field("Digest", plan.GetPlanDigest())

			if plan.GetStatusReason() != "" {
				b.Field("Message", plan.GetStatusReason())
			}

			if len(plan.GetComponents()) > 0 {
				rows := make([][]string, 0, len(plan.GetComponents()))
				for _, c := range plan.GetComponents() {
					rows = append(rows, []string{c.GetComponent(), changeSummary([]*agentv1.ComponentPlan{c})})
				}

				b.Table([]string{"Component", "Changes"}, rows)
			}

			jobTable(b, plan.GetJobs())
		})
	}

	if len(r.GetApprovals()) > 0 {
		rows := make([][]string, 0, len(r.GetApprovals()))
		for _, a := range r.GetApprovals() {
			rows = append(rows, []string{output.FormatActor(a.GetApprovedBy()), a.GetReason(), output.FormatAge(a.GetApprovedAt())})
		}

		d.Table("Approvals", []string{"By", "Reason", "Age"}, rows)
	}

	if apply := r.GetApply(); apply != nil {
		d.Section("Apply", func(b *output.Block) {
			b.Field("Applied by", output.FormatActorWithID(apply.GetAppliedBy()))

			if apply.Generation != nil {
				b.Field("Generation", strconv.FormatInt(apply.GetGeneration(), 10))
			}

			if apply.GetStatusReason() != "" {
				b.Field("Message", apply.GetStatusReason())
			}

			if apply.GetAcceptedBy() != nil {
				b.Field("Accepted by", output.FormatActorWithID(apply.GetAcceptedBy()))
				b.Field("Accepted reason", apply.GetAcceptedReason())
			}

			if len(apply.GetComponents()) > 0 {
				planned := map[string]*agentv1.ComponentPlan{}
				for _, c := range r.GetPlan().GetComponents() {
					planned[c.GetComponent()] = c
				}

				// What the apply planned itself replaces the deferral it was
				// reviewed as.
				for _, c := range apply.GetPlannedComponents() {
					planned[c.GetComponent()] = c
				}

				rows := make([][]string, 0, len(apply.GetComponents()))
				for _, c := range apply.GetComponents() {
					changes := ""
					if pc := planned[c.GetComponent()]; pc != nil && c.GetStatus() == runv1.ComponentApply_SUCCEEDED {
						changes = changeSummary([]*agentv1.ComponentPlan{pc})
					}

					rows = append(rows, []string{c.GetComponent(), output.FormatEnumKebab(c.GetStatus()), changes, c.GetStatusReason()})
				}

				b.Table([]string{"Component", "Status", "Changes", "Message"}, rows)
			}

			jobTable(b, apply.GetJobs())
		})
	}

	// The counts say how much changes; the diff says what.
	if !diffShown && changeSummary(r.GetPlan().GetComponents()) != "" {
		d.Hint("To see the changes, run: admiral run diff " + r.GetUid())
	}

	switch r.GetStatus() {
	case runv1.Run_PLANNED:
		for _, h := range nextSteps(r) {
			d.Hint(h)
		}
	case runv1.Run_FAILED:
		if r.GetApply() == nil {
			d.Hint("To see why the plan failed, run: admiral run diff " + r.GetUid())
		}

		d.Hint("To see the agent's output, run: admiral run logs " + r.GetUid())
	case runv1.Run_UNKNOWN:
		d.Hint("Its apply never reported, so what it changed is unknown.")
		d.Hint(UnknownHint(r.GetChangeSetId(), r.GetUid()))
	case runv1.Run_UNHEALTHY:
		d.Hint("It wrote everything and nothing is held, but a component did not become healthy.")
		d.Hint(UnhealthyHint(r))
	}

	return p.PrintStatus(r, d)
}

// nextSteps says how to act on a planned run: through its changeset when it
// has one, approving first only when the environment asks for approvals.
func nextSteps(r *runv1.Run) []string {
	verb, target := "admiral run", r.GetUid()
	if r.GetChangeSetId() != "" {
		verb, target = "admiral changeset", r.GetChangeSetId()
	}

	var steps []string
	if n := requiredApprovals(r.GetRequiredApproval()); n > 0 {
		steps = append(steps, fmt.Sprintf(
			"It needs %d approval(s) from someone other than the changeset's author: %s approve %s", n, verb, target))
	}

	return append(steps, fmt.Sprintf("To apply it, run: %s apply %s", verb, target))
}

// requiredApprovals is the most approvals the rule asks of anyone: its own
// count or a group's.
func requiredApprovals(rule *environmentv1.ApprovalRule) int32 {
	n := rule.GetRequiredApprovals()
	for _, g := range rule.GetGroups() {
		n = max(n, g.GetApprovals())
	}

	return n
}

func jobTable(b *output.Block, jobs []*runv1.RunJob) {
	if len(jobs) == 0 {
		return
	}

	rows := make([][]string, 0, len(jobs))
	for _, j := range jobs {
		st := output.FormatEnumKebab(j.GetStatus())
		if j.GetWaitReason() != 0 {
			st += " (" + output.FormatEnumKebab(j.GetWaitReason()) + ")"
		}

		rows = append(rows, []string{j.GetJobId(), j.GetAgentId(), st, fmt.Sprint(len(j.GetComponents()))})
	}

	b.Table([]string{"Job", "Agent", "Status", "Components"}, rows)
}
