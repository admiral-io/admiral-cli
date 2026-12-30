package run

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/types/known/timestamppb"

	"go.admiral.io/cli/internal/names"
	"go.admiral.io/cli/internal/output"
	agentv1 "go.admiral.io/sdk/proto/admiral/api/agent/v1"
	changesetv1 "go.admiral.io/sdk/proto/admiral/api/changeset/v1"
	environmentv1 "go.admiral.io/sdk/proto/admiral/api/environment/v1"
	runv1 "go.admiral.io/sdk/proto/admiral/api/run/v1"
)

var runTable = output.Table[*runv1.Run]{
	{Header: "ID", Cell: func(r *runv1.Run) string { return r.GetId() }},
	{Header: "STATUS", Cell: describeStatus},
	{Header: "SOURCE", Cell: source},
	{Header: "CHANGES", Cell: applySummary},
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
	return r.GetRevisionId()
}

// applySummary counts what applying r's plan would change, which is nothing
// of a component left out.
func applySummary(r *runv1.Run) string {
	var cs []*agentv1.ComponentPlan

	for _, c := range r.GetPlan().GetComponents() {
		if !slices.Contains(r.GetLeftOut(), c.GetComponent()) {
			cs = append(cs, c)
		}
	}

	return changeSummary(cs)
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
	waits := waitsFor(c)

	verb := "applies"
	if len(waits) > 1 {
		verb = "apply"
	}

	return "planned after " + strings.Join(waits, " and ") + " " + verb
}

// waitsFor names the components a deferred one waits for.
func waitsFor(c *agentv1.ComponentPlan) []string {
	var out []string

	for _, w := range c.GetDeferred().GetPendingInputs() {
		if !slices.Contains(out, w.GetComponent()) {
			out = append(out, w.GetComponent())
		}
	}

	return out
}

// Print writes a run's detail view, or the run itself under -o json|yaml.
// title is its changeset's, "" when unknown.
func Print(p *output.Printer, r *runv1.Run, title string) error {
	return printRun(p, r, title, nil, "")
}

// PrintFor is Print for a run whose changeset was read, so it does not offer to
// apply a plan the changeset has moved past.
func PrintFor(p *output.Printer, r *runv1.Run, cs *changesetv1.ChangeSet) error {
	return printRun(p, r, cs.GetTitle(), nil, NotApplicable(cs, r))
}

// NotApplicable says why r's plan can no longer be applied to cs and what to do
// instead, or nothing when it can.
func NotApplicable(cs *changesetv1.ChangeSet, r *runv1.Run) string {
	switch {
	case cs.GetStatus() == changesetv1.ChangeSet_CLOSED && cs.GetOutcome() == changesetv1.ChangeSet_NO_CHANGES:
		return "It found nothing to change, so its changeset is closed."
	case cs.GetStatus() == changesetv1.ChangeSet_CLOSED:
		return "Its changeset is closed (" + output.FormatEnumKebab(cs.GetOutcome()) + "), so there is nothing to apply."
	case cs.GetBehind():
		return RebaseHint(cs.GetId())
	case Stale(cs, r):
		return "The changeset was edited after this plan. To plan it as it is now, run: admiral changeset plan " + cs.GetId()
	}

	return ""
}

// RebaseHint is how to go on with a changeset that is behind, which is neither
// planned nor applied until it is rebased.
func RebaseHint(changeSetID string) string {
	return "Its environment moved. To rebase and plan it, run: admiral changeset rebase " + changeSetID + " --plan"
}

// Stale is whether cs was edited after r planned it, so r's plan can no longer
// be applied. The run does not say so until a newer one replaces it.
func Stale(cs *changesetv1.ChangeSet, r *runv1.Run) bool {
	return r.GetRevisionId() != "" && cs.GetLatestRevisionId() != "" && r.GetRevisionId() != cs.GetLatestRevisionId()
}

// PrintWithDiff is PrintFor with the plan's diff, which diff writes, after the
// run and before the next steps, so the view does not point at 'run diff'.
func PrintWithDiff(p *output.Printer, r *runv1.Run, cs *changesetv1.ChangeSet, diff func(w io.Writer)) error {
	return printRun(p, r, cs.GetTitle(), diff, NotApplicable(cs, r))
}

// ChangeSetLabel is a changeset's id with its title, when known.
func ChangeSetLabel(id, title string) string {
	if title == "" {
		return id
	}

	return fmt.Sprintf("%s %q", id, title)
}

func printRun(p *output.Printer, r *runv1.Run, title string, diff func(w io.Writer), instead string) error {
	d := output.NewDescribe()

	diffShown := diff != nil
	if diffShown {
		d.Trailer(diff)
	}

	d.Field("ID", r.GetId())
	d.Field("Environment", environment(r))

	if !planOnly(r) {
		d.Field("Changeset", ChangeSetLabel(r.GetChangeSetId(), title))
		d.Field("Revision", r.GetRevisionId())
	}

	d.Field("Status", describeStatus(r))
	d.Field("Created by", output.FormatActorWithID(r.GetCreatedBy()))
	d.Field("Created", output.FormatDescribeTime(r.GetCreatedAt()))

	if at := finishedAt(r); at != nil {
		d.Field("Finished", output.FormatDescribeTime(at))
	}

	if id := r.GetReplacedByRunId(); id != "" {
		d.Field("Replaced by", id)
	}

	if plan := r.GetPlan(); plan != nil {
		d.Section("Plan", func(b *output.Block) {
			b.Field("Digest", plan.GetPlanDigest())

			if plan.GetStatusReason() != "" {
				b.Field("Message", plan.GetStatusReason())
			}

			if len(plan.GetComponents()) > 0 {
				b.Table(planTable(plan.GetComponents(), r.GetLeftOut()))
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

	if r.GetApply() != nil {
		d.Section("Apply", func(b *output.Block) { applySection(b, r) })
	}

	for _, h := range hints(r, diffShown, instead) {
		d.Hint(h)
	}

	return p.PrintStatus(r, d)
}

func applySection(b *output.Block, r *runv1.Run) {
	apply := r.GetApply()
	b.Field("Applied by", output.FormatActorWithID(apply.GetAppliedBy()))

	if apply.Generation != nil {
		b.Field("Generation", strconv.FormatInt(apply.GetGeneration(), 10))
	}

	if apply.GetStatusReason() != "" {
		b.Field("Message", apply.GetStatusReason())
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

			rows = append(rows, []string{c.GetComponent(), componentStatus(c), changes, cmp.Or(c.GetStatusReason(), c.GetHealth().GetStatusReason())})
		}

		b.Table([]string{"Component", "Status", "Changes", "Message"}, rows)
	}

	jobTable(b, apply.GetJobs())
}

// hints are what to do next, from where r stands. instead replaces the steps of
// a plan whose changeset has moved past it.
func hints(r *runv1.Run, diffShown bool, instead string) []string {
	var out []string

	// The counts say how much changes; the diff says what.
	if !diffShown && changeSummary(r.GetPlan().GetComponents()) != "" {
		out = append(out, "To see the changes, run: admiral run diff "+r.GetId())
	}

	logs := "To see the agent's output, run: admiral run logs " + r.GetId()

	switch StateOf(r) {
	case StatePlanned:
		if instead != "" {
			return append(out, instead)
		}

		return append(out, nextSteps(r)...)
	case StatePlanFailed:
		out = append(out, "To see why the plan failed, run: admiral run diff "+r.GetId(), logs)
		if instead != "" {
			return append(out, instead)
		}

		if h := leaveOutHint(r); h != "" {
			out = append(out, h)
		}
	case StateApplyFailed, StateApplyCanceled:
		return append(out, logs)
	case StateApplyUnknown:
		out = append(out, "Its apply never reported, so what it changed is unknown.")
		if h := UnknownHint(r.GetChangeSetId(), r.GetId()); h != "" {
			out = append(out, h)
		}
	case StateUnhealthy:
		return append(out, "It applied everything and nothing is held, but a component did not become healthy.", UnhealthyHint(r))
	case StateUnknown, StateQueued, StatePlanning, StatePlanCanceled, StateReplaced, StateApplyQueued, StateApplying, StateApplied:
	}

	return out
}

// leaveOutHint is how to plan again without a component that failed, or
// nothing when none did. The run does not say which components the changeset
// changes, and those cannot be left out, so it names only the ones r left out.
func leaveOutHint(r *runv1.Run) string {
	failed := slices.ContainsFunc(r.GetPlan().GetComponents(), func(c *agentv1.ComponentPlan) bool {
		return c.GetStatus() == agentv1.ComponentPlan_FAILED && !slices.Contains(r.GetLeftOut(), c.GetComponent())
	})
	if !failed {
		return ""
	}

	what, cmd := "a component that the changeset does not change", "admiral changeset plan "+r.GetChangeSetId()
	if planOnly(r) {
		what, cmd = "a component", "admiral env plan "+environment(r)
	}

	for _, name := range r.GetLeftOut() {
		cmd += " --leave-out " + name
	}

	return "To leave out " + what + ", run: " + cmd + " --leave-out <component>"
}

// planTable is one row per component of a plan. The message column shows only
// when a component was left out, could not be planned, or was changed by hand.
func planTable(cs []*agentv1.ComponentPlan, leftOut []string) ([]string, [][]string) {
	notes := false
	rows := make([][]string, 0, len(cs))

	for _, c := range cs {
		var note []string

		changes := changeSummary([]*agentv1.ComponentPlan{c})

		if slices.Contains(leftOut, c.GetComponent()) {
			note = append(note, "left out")

			// This run never plans it once what it waits for applies.
			if c.GetDeferred() != nil {
				changes = "not known without " + strings.Join(waitsFor(c), " and ")
			}
		}

		switch {
		case c.GetStatus() == agentv1.ComponentPlan_FAILED:
			note = append(note, "failed"+because(c.GetStatusReason()))
		case c.GetDrifted():
			note = append(note, "changed outside Admiral")
		}

		notes = notes || len(note) > 0
		rows = append(rows, []string{c.GetComponent(), changes, strings.Join(note, ", ")})
	}

	if notes {
		return []string{"Component", "Changes", "Message"}, rows
	}

	for i := range rows {
		rows[i] = rows[i][:2]
	}

	return []string{"Component", "Changes"}, rows
}

// componentStatus is how one component's apply went, naming the health of
// one that applied and did not become healthy.
func componentStatus(c *runv1.ComponentApply) string {
	s := output.FormatEnumKebab(c.GetStatus())
	if c.GetHealth().GetStatus() == environmentv1.EnvironmentComponent_Health_UNHEALTHY {
		s += " (unhealthy)"
	}

	return s
}

// finishedAt is when the run last stopped: its apply's end, or its plan's
// when it was never applied.
func finishedAt(r *runv1.Run) *timestamppb.Timestamp {
	if r.GetApply() != nil {
		return r.GetApply().GetFinishedAt()
	}

	return r.GetPlan().GetFinishedAt()
}

// nextSteps says how to act on a planned run: through its changeset,
// approving first only when the environment asks for approvals.
func nextSteps(r *runv1.Run) []string {
	if planOnly(r) {
		return putBackHints(r)
	}

	const verb = "admiral changeset"

	target := r.GetChangeSetId()

	var steps []string
	if n := requiredApprovals(r.GetRequiredApproval()); n > 0 {
		steps = append(steps, fmt.Sprintf(
			"It needs %d approval(s) from someone other than the changeset's author: %s approve %s", n, verb, target))
	}

	return append(steps, ApplyHint(r, verb+" apply "+target))
}

// putBackHints says what r, a plan with no changeset, found. Only a component
// changed outside Admiral that a plan would change is offered a reapply: any
// other would change something else, or nothing.
func putBackHints(r *runv1.Run) []string {
	var out, putBack, unread, unchanged, moved []string

	for _, c := range r.GetPlan().GetComponents() {
		name, changes := c.GetComponent(), changeSummary([]*agentv1.ComponentPlan{c}) != ""

		switch {
		case c.GetStatus() == agentv1.ComponentPlan_FAILED:
			unread = append(unread, name)
		case c.GetDeferred() != nil:
			out = append(out, "Not checked: "+name+" is "+deferredSummary(c))
		case c.GetDrifted() && changes:
			putBack = append(putBack, name)
		case c.GetDrifted():
			unchanged = append(unchanged, name)
		case changes:
			moved = append(moved, name)
		}
	}

	for _, l := range []struct {
		says  string
		names []string
	}{
		{"Not checked, because it could not be planned: ", unread},
		{"Would change, but not counted as changed outside Admiral: ", moved},
		{"Changed outside Admiral, but a reapply would change no resource: ", unchanged},
	} {
		if len(l.names) > 0 {
			out = append(out, l.says+strings.Join(l.names, ", "))
		}
	}

	switch {
	case len(putBack) > 0:
		out = append(out, "This run only shows what differs. To put it back, reapply it in a changeset:\n"+
			"  admiral changeset create "+environment(r)+" --title \"Put back "+strings.Join(putBack, ", ")+"\"\n"+
			"  admiral changeset reapply <changeset> "+strings.Join(putBack, " ")+" --plan")
	case len(moved)+len(unchanged) == 0:
		out = append(out, "No resource that was checked differs from what Admiral last applied.")
	}

	return out
}

// ChangesNothing is whether applying r's plan would change no resource.
func ChangesNothing(r *runv1.Run) bool {
	return applySummary(r) == ""
}

// ApplyHint offers command to apply r's plan. A plan that changes no resource
// can still be worth applying, and only the server knows.
func ApplyHint(r *runv1.Run, command string) string {
	if ChangesNothing(r) {
		return "It changes no resources, but there can still be something to record. To apply it, run: " + command
	}

	return "To apply it, run: " + command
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
