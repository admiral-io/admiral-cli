package run

import (
	"context"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"go.admiral.io/cli/internal/cmderr"
	"go.admiral.io/cli/internal/names"
	"go.admiral.io/cli/internal/output"
	agentv1 "go.admiral.io/sdk/proto/admiral/api/agent/v1"
	runv1 "go.admiral.io/sdk/proto/admiral/api/run/v1"
)

// DefaultWaitTimeout caps a wait for a run to settle.
const DefaultWaitTimeout = 15 * time.Minute

// The poll starts at pollFirst and grows by half up to pollMax.
var (
	pollFirst = time.Second
	pollMax   = 10 * time.Second
)

// Settled reports whether a run waits on people or has ended: nothing more
// happens to it without someone acting.
func Settled(s runv1.Run_Status) bool {
	switch s {
	case runv1.Run_PREPARING, runv1.Run_QUEUED, runv1.Run_PLANNING,
		runv1.Run_APPLYING, runv1.Run_STATUS_UNSPECIFIED:
		return false
	}

	return true
}

// settled is Settled, and for a planned run also that its plan is readable:
// the status can turn planned a moment before the plan it names is recorded.
func settled(r *runv1.Run) bool {
	if r.GetStatus() == runv1.Run_PLANNED && r.GetPlan().GetPlanDigest() == "" {
		return false
	}

	return Settled(r.GetStatus())
}

type errWaitElapsed struct{ last *runv1.Run }

func (errWaitElapsed) Error() string { return "wait elapsed" }

// errWaitBroken is a poll that failed: the wait ended, not the run.
type errWaitBroken struct {
	last *runv1.Run
	err  error
}

func (e errWaitBroken) Error() string { return e.err.Error() }
func (e errWaitBroken) Unwrap() error { return e.err }

// errNotEnrolled ends a wait on an agent that has never enrolled: nothing
// enrolls it unless someone installs it, so waiting longer rarely helps.
type errNotEnrolled struct{ last *runv1.Run }

func (errNotEnrolled) Error() string { return "agent not enrolled" }

// Progress is where a command writes what it does while the user waits:
// its prompt and the lines a wait prints. It remembers whether it wrote, so
// the record that follows is set apart by a blank line, as the next group.
type Progress struct {
	w     io.Writer
	wrote bool
}

// NewProgress writes to w; started is true when the group began before it,
// as with a prompt the user just answered.
func NewProgress(w io.Writer, started bool) *Progress { return &Progress{w: w, wrote: started} }

func (p *Progress) Write(b []byte) (int, error) {
	p.wrote = p.wrote || len(b) > 0
	return p.w.Write(b)
}

// End sets what follows apart from anything written, with a blank line.
func (p *Progress) End() {
	if p.wrote {
		output.Writef(p.w, "\n")
		p.wrote = false
	}
}

// Wait polls until the run settles or timeout elapses, writing a line to
// progress whenever its status moves. With stopUnenrolled it ends early on an
// agent that has never enrolled; without it, it waits through an install. A
// canceled context ends the wait, not the run.
func Wait(ctx context.Context, c runv1.RunAPIClient, cur *runv1.Run, timeout time.Duration, stopUnenrolled bool, progress io.Writer) (*runv1.Run, error) {
	if !Settled(cur.GetStatus()) {
		output.Writef(progress, "Run %s is %s\n", cur.GetUid(), progressStatus(cur))
	}

	deadline := time.Now().Add(timeout)
	delay := pollFirst

	for !settled(cur) {
		if stopUnenrolled && notEnrolled(cur) {
			return cur, errNotEnrolled{last: cur}
		}

		remaining := time.Until(deadline)
		if remaining <= 0 {
			return cur, errWaitElapsed{last: cur}
		}

		t := time.NewTimer(min(delay, remaining))
		select {
		case <-ctx.Done():
			t.Stop()
			return cur, ctx.Err()
		case <-t.C:
		}

		resp, err := c.GetRun(ctx, &runv1.GetRunRequest{ResourceName: runName(cur)})
		if err != nil {
			if ctx.Err() != nil {
				return cur, err
			}

			return cur, errWaitBroken{last: cur, err: err}
		}

		next := resp.GetRun()
		if progressStatus(next) != progressStatus(cur) && !Settled(next.GetStatus()) {
			output.Writef(progress, "Run %s is %s\n", next.GetUid(), progressStatus(next))
		}

		cur = next
		delay = min(delay*3/2, pollMax)
	}

	return cur, nil
}

// WaitError says why a wait ended before the run settled: exit 124 when it
// elapsed, exit 1 when the agent has never enrolled. The run stays where it
// is; any other error passes through.
func WaitError(err error, r *runv1.Run) error {
	switch e := err.(type) {
	case errWaitElapsed:
		return &cmderr.Error{
			Err:  fmt.Errorf("run %s is still %s; it continues on the server", e.last.GetUid(), describeStatus(e.last)),
			Code: cmderr.ExitTimeout,
			Hint: "To wait again, run: admiral run describe " + r.GetUid() + " --wait",
		}
	case errWaitBroken:
		return &cmderr.Error{
			Err:  fmt.Errorf("lost track of run %s while it was %s: %w", e.last.GetUid(), describeStatus(e.last), e.err),
			Code: cmderr.ExitError,
			Hint: "The run continues on the server. To check on it, run: admiral run describe " + r.GetUid() + " --wait",
		}
	case errNotEnrolled:
		agent, key := "its agent", "admiral agent enrollment-key <agent>"
		if id := notEnrolledAgent(e.last); id != "" {
			agent, key = "agent "+id, "admiral agent enrollment-key "+id
		}

		return &cmderr.Error{
			Err:  fmt.Errorf("run %s is queued: %s has never enrolled", r.GetUid(), agent),
			Code: cmderr.ExitError,
			Hint: "Install the agent with its enrollment key; the run starts once it enrolls.\n" +
				"To issue a new key, run: " + key + "\n" +
				"To follow the run, run: admiral run describe " + r.GetUid() + " --wait",
		}
	}

	return err
}

func notEnrolled(r *runv1.Run) bool {
	return r.GetStatus() == runv1.Run_QUEUED && r.GetWaitReason() == agentv1.WaitReason_AGENT_NOT_ENROLLED
}

// notEnrolledAgent is the agent a not-enrolled run waits on, from its jobs.
func notEnrolledAgent(r *runv1.Run) string {
	for _, j := range append(r.GetPlan().GetJobs(), r.GetApply().GetJobs()...) {
		if j.GetWaitReason() == agentv1.WaitReason_AGENT_NOT_ENROLLED {
			return j.GetAgentId()
		}
	}

	return ""
}

// Outcome is the exit status of a settled run. A run still moving
// (--no-wait) is not a failure.
func Outcome(r *runv1.Run) error {
	switch r.GetStatus() {
	case runv1.Run_FAILED:
		msg := r.GetApply().GetStatusReason()
		if r.GetApply() == nil {
			msg = r.GetPlan().GetStatusReason()
		}

		return cmderr.Reported(fmt.Errorf("run %s failed: %s", r.GetUid(), msg))
	case runv1.Run_PARTIAL:
		return cmderr.Reported(&cmderr.Error{
			Err:  fmt.Errorf("run %s applied partway; the environment is held", r.GetUid()),
			Code: cmderr.ExitError,
			Hint: HoldHint(r.GetChangeSetId(), r.GetUid()),
		})
	case runv1.Run_UNKNOWN:
		return cmderr.Reported(&cmderr.Error{
			Err:  fmt.Errorf("run %s's apply never reported, so what it changed is unknown; the environment is held", r.GetUid()),
			Code: cmderr.ExitError,
			Hint: UnknownHint(r.GetChangeSetId(), r.GetUid()),
		})
	case runv1.Run_UNHEALTHY:
		return cmderr.Reported(&cmderr.Error{
			Err: fmt.Errorf("run %s wrote everything, and %s did not become healthy; the environment is not held",
				r.GetUid(), strings.Join(unhealthy(r), ", ")),
			Code: cmderr.ExitError,
			Hint: UnhealthyHint(r),
		})
	case runv1.Run_SUPERSEDED:
		return cmderr.Reported(fmt.Errorf("run %s was superseded by a newer plan", r.GetUid()))
	}

	return nil
}

// unhealthy names the components of r's apply that did not become healthy.
func unhealthy(r *runv1.Run) []string {
	var out []string

	for _, c := range r.GetApply().GetComponents() {
		if c.GetStatus() == runv1.ComponentApply_UNHEALTHY {
			out = append(out, c.GetComponent())
		}
	}

	return out
}

// UnhealthyHint is how to go on from an apply that wrote everything but left
// a component unhealthy. Nothing is held, so the usual next step is a new
// changeset with the fix; putting the component back is a revert of it alone.
func UnhealthyHint(r *runv1.Run) string {
	hint := "To see why, run: admiral run logs " + r.GetUid() + "\n" +
		"To fix it forward, put the fix in a new changeset"
	if cs := r.GetChangeSetId(); cs != "" {
		for _, c := range unhealthy(r) {
			hint += "\nTo put " + c + " back, run: admiral changeset revert " + cs + " --component " + c
		}
	}

	return hint
}

// UnknownHint is how to get out of an apply whose outcome is unknown: plan
// first, which diffs against what is really there, then finish or undo it.
func UnknownHint(changeSetID, runID string) string {
	if changeSetID == "" {
		return acceptHint(runID)
	}

	return "To see what landed and finish it, run: admiral changeset plan " + changeSetID + ", then apply it\n" +
		undoHint(changeSetID, runID)
}

var changeSetIDPattern = regexp.MustCompile(`cs-[0-9a-z]{12}`)

// HoldHint is how to release an environment a partial apply holds: apply
// the changeset again, change it first, or undo it. Accepting what landed is
// break-glass.
func HoldHint(changeSetID, runID string) string {
	if changeSetID == "" {
		return acceptHint(runID)
	}

	return "To finish it, run: admiral changeset plan " + changeSetID + ", then apply it\n" +
		"To change it first, run: admiral changeset set " + changeSetID + " <component>.<path>=<value>, then plan and apply it\n" +
		undoHint(changeSetID, runID)
}

func undoHint(changeSetID, runID string) string {
	return "To undo it, run: admiral changeset revert " + changeSetID + "\n" + acceptHint(runID)
}

func acceptHint(runID string) string {
	if runID == "" {
		runID = "<run>"
	}

	return "As break-glass, an organization admin accepts what landed: admiral run accept " + runID + " --reason ..."
}

// waitWords says why a queued run waits, for the progress line.
var waitWords = map[agentv1.WaitReason]string{
	agentv1.WaitReason_NO_AGENT_ASSIGNED:     "waiting: the environment has no agent",
	agentv1.WaitReason_AGENT_NOT_GRANTED:     "waiting: the agent is not granted to this environment",
	agentv1.WaitReason_AGENT_OFFLINE:         "waiting: the agent is offline",
	agentv1.WaitReason_AGENT_AT_CAPACITY:     "waiting for the agent to finish other work",
	agentv1.WaitReason_AGENT_TOO_OLD:         "waiting: the agent is too old for this job",
	agentv1.WaitReason_ENVIRONMENT_BUSY:      "waiting: another apply holds the environment",
	agentv1.WaitReason_AGENT_NOT_ENROLLED:    "waiting: the agent has not enrolled",
	agentv1.WaitReason_ENGINE_MISSING:        "waiting: the agent does not have the Terraform or OpenTofu version this job needs",
	agentv1.WaitReason_COMPONENT_NOT_ALLOWED: "waiting: the agent no longer allows a component of this job",
}

// progressStatus is the run's status as the progress line says it. A
// reason that needs no one to act reads as waiting for an agent.
func progressStatus(r *runv1.Run) string {
	if r.GetStatus() != runv1.Run_QUEUED {
		return output.FormatEnumKebab(r.GetStatus())
	}

	if w, ok := waitWords[r.GetWaitReason()]; ok {
		return w
	}

	return "waiting for an agent"
}

func describeStatus(r *runv1.Run) string {
	s := output.FormatEnumKebab(r.GetStatus())
	if r.GetStatus() == runv1.Run_QUEUED && r.GetWaitReason() != 0 {
		s += " (" + output.FormatEnumKebab(r.GetWaitReason()) + ")"
	}

	return s
}

// Refusal gives an approve or apply the platform refused a hint that says
// what would unblock it: approvals, a changeset behind its environment, or
// a partial apply holding the environment. verb and target address the plan, as "admiral changeset" and
// a changeset, or "admiral run" and a run.
func Refusal(err error, verb, target string) error {
	msg := status.Convert(err).Message()
	switch {
	case status.Code(err) == codes.FailedPrecondition && strings.Contains(msg, "is behind"):
		if cs := changeSetIDPattern.FindString(msg); cs != "" {
			return cmderr.WithHint(err, "Rebase it onto the environment as it is now, then plan it again: 'admiral changeset rebase "+cs+" --plan'.")
		}
	case status.Code(err) == codes.FailedPrecondition && strings.Contains(msg, "holds the environment"):
		return cmderr.WithHint(err, HoldHint(changeSetIDPattern.FindString(msg), ""))
	case status.Code(err) == codes.PermissionDenied && strings.Contains(msg, "author"):
		return cmderr.WithHint(err, "The changeset's author never counts toward its approvals; someone else must run '"+
			verb+" approve "+target+"'.")
	case status.Code(err) == codes.FailedPrecondition && strings.Contains(msg, "approval"):
		return cmderr.WithHint(err, "Someone other than the changeset's author must run '"+verb+" approve "+target+"' first.")
	}

	return err
}

// runName is r's name, or one built from its uid when the server left the
// name out.
func runName(r *runv1.Run) string {
	if r.GetResourceName() != "" {
		return r.GetResourceName()
	}

	return names.Run(r.GetUid())
}
