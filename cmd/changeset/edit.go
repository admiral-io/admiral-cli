package changeset

import (
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"

	commonv1 "buf.build/gen/go/admiral/common/protocolbuffers/go/admiral/common/v1"
	"github.com/spf13/cobra"

	"go.admiral.io/cli/internal/client"
	"go.admiral.io/cli/internal/cmderr"
	"go.admiral.io/cli/internal/names"
	"go.admiral.io/cli/internal/output"
	"go.admiral.io/cli/internal/valuesfile"
	sdkclient "go.admiral.io/sdk/client"
	changesetv1 "go.admiral.io/sdk/proto/admiral/api/changeset/v1"
)

// maxEdits is the API's cap on edits in one request.
const maxEdits = 100

var (
	changeSetIDPattern = regexp.MustCompile(`^cs-[0-9a-z]{12}$`)
	// changeSetNamePattern is a changeset's full name; either segment may be -.
	changeSetNamePattern = regexp.MustCompile(`^projects/[a-z0-9-]+/environments/[a-z0-9-]+/changesets/cs-[0-9a-z]{12}$`)
	// componentPattern is 53 at most, Helm's limit on a release name,
	// which a component's name becomes.
	componentPattern = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,51}[a-z0-9])?$`)
	namespacePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
)

// maxExtraNamespaces is the API's cap on a component's extra namespaces.
const maxExtraNamespaces = 16

func componentName(s string) error {
	if !componentPattern.MatchString(s) {
		return cmderr.Usage("invalid component name %q: at most 53 lowercase letters, digits and hyphens, starting with a letter", s)
	}

	return nil
}

// placementEdit replaces a component's settings. An empty namespace is
// the environment's default.
func placementEdit(comp, namespace string, extra []string) (*changesetv1.Edit, error) {
	if err := componentName(comp); err != nil {
		return nil, err
	}

	if namespace != "" && !namespacePattern.MatchString(namespace) {
		return nil, cmderr.Usage("invalid namespace %q: at most 63 lowercase letters, digits and hyphens", namespace)
	}

	if len(extra) > maxExtraNamespaces {
		return nil, cmderr.Usage("%d extra namespaces; the limit is %d", len(extra), maxExtraNamespaces)
	}

	seen := make(map[string]bool, len(extra))
	for _, ns := range extra {
		if !namespacePattern.MatchString(ns) {
			return nil, cmderr.Usage("invalid extra namespace %q: at most 63 lowercase letters, digits and hyphens", ns)
		}

		if seen[ns] {
			return nil, cmderr.Usage("extra namespace %q given twice", ns)
		}

		seen[ns] = true
	}

	return &changesetv1.Edit{Edit: &changesetv1.Edit_SetSettings{SetSettings: &changesetv1.SetSettings{
		Component: comp,
		Settings: &changesetv1.ComponentSettings{Kind: commonv1.AgentKind_KUBERNETES, Settings: &changesetv1.ComponentSettings_Kubernetes{
			Kubernetes: &changesetv1.KubernetesComponentSettings{
				Namespace:       namespace,
				ExtraNamespaces: extra,
			},
		}},
	}}}, nil
}

// revisionFlag registers --if-revision; ifRevision reads it back as nil
// when it was not passed, since revision 0 is a real precondition.
func revisionFlag(cmd *cobra.Command, dest *int32) {
	cmd.Flags().Int32Var(dest, "if-revision", 0, "refuse unless the changeset's head is this revision")
}

func ifRevision(cmd *cobra.Command, n int32) *int32 {
	if !cmd.Flags().Changed("if-revision") {
		return nil
	}

	return &n
}

// edits sends one EditChangeSet, so each command is one revision, and
// prints what it cut. With --plan the answer is the run that plans the
// revision instead, and the revision is only confirmed on stderr.
func edits(cmd *cobra.Command, opts *client.Options, ref changeSetRef, ifRev *int32, po planOptions, es ...*changesetv1.Edit) error {
	if len(es) > maxEdits {
		return cmderr.Usage("%d edits in one command; the limit is %d", len(es), maxEdits)
	}

	if err := po.check(cmd); err != nil {
		return err
	}

	c, csName, err := dial(cmd, opts, ref)
	if err != nil {
		return err
	}
	defer c.Close() //nolint:errcheck

	return send(cmd, opts, c, csName, ifRev, po, es...)
}

// send is edits once the changeset is known.
func send(cmd *cobra.Command, opts *client.Options, c sdkclient.AdmiralClient, csName string, ifRev *int32, po planOptions, es ...*changesetv1.Edit) error {
	resp, err := c.ChangeSet().EditChangeSet(cmd.Context(), &changesetv1.EditChangeSetRequest{
		ResourceName: csName,
		IfRevision:   ifRev,
		Edits:        es,
	})
	if err != nil {
		return err
	}

	csID := names.Last(csName)

	p := output.NewPrinter(cmd, opts.OutputFormat)
	printWarnings(p.Err(), resp.Warnings, resp.Revision.GetViolations())
	output.Confirmed(p.Err(), "changeset", csID, "revision "+strconv.Itoa(int(resp.Revision.GetNumber())))

	if po.plan {
		return planRevision(cmd, opts, c.ChangeSet(), c.Run(), resp.ChangeSet, resp.Revision, po)
	}

	return p.PrintOne(resp.Revision, revisionName(csID, resp.Revision), revisionTable.Render(p, resp.Revision))
}

// printWarnings goes to stderr: a violation is accepted and stored, so it
// is news, not a failure.
func printWarnings(w io.Writer, warnings []string, violations []*changesetv1.Violation) {
	for _, s := range warnings {
		output.Writef(w, "Warning: %s\n", s)
	}

	for _, v := range violations {
		output.Writef(w, "Violation: %s %s: %s\n", v.Component, v.GetPath().GetDisplay(), v.Message)
	}
}

// setEdit turns one --set into an edit. The value reads as a YAML scalar,
// as helm --set does; forceString is --set-string. A null is sent as the
// JSON null, which clears a chart default.
func setEdit(a valuesfile.Assignment, forceString bool) (*changesetv1.Edit, error) {
	if err := componentName(a.Component); err != nil {
		return nil, err
	}

	var v any = a.Raw
	if !forceString {
		parsed, err := valuesfile.ParseScalar(a.Raw)
		if err != nil {
			return nil, cmderr.Usage("%s.%s: %v", a.Component, displayPath(a.Path), err)
		}

		v = parsed
	}

	js, err := valuesfile.EncodeJSON(v)
	if err != nil {
		return nil, cmderr.Usage("%s.%s: %v", a.Component, displayPath(a.Path), err)
	}

	return &changesetv1.Edit{Edit: &changesetv1.Edit_SetValue{SetValue: &changesetv1.SetValue{
		Component: a.Component,
		Path:      &changesetv1.ValuePath{Segments: pathSegments(a.Path), Display: displayPath(a.Path)},
		ValueJson: js,
	}}}, nil
}

// setEdits parses --set then --set-string, in that order, as helm applies
// them.
func setEdits(sets, setStrings []string) ([]*changesetv1.Edit, error) {
	out := make([]*changesetv1.Edit, 0, len(sets)+len(setStrings))
	for i, group := range [][]string{sets, setStrings} {
		for _, s := range group {
			a, err := valuesfile.ParseAssignment(s)
			if err != nil {
				return nil, cmderr.Usage("%v", err)
			}

			e, err := setEdit(a, i == 1)
			if err != nil {
				return nil, err
			}

			out = append(out, e)
		}
	}

	return out, nil
}

func pathSegments(keys []string) []*changesetv1.PathSegment {
	out := make([]*changesetv1.PathSegment, len(keys))
	for i, k := range keys {
		out[i] = &changesetv1.PathSegment{Segment: &changesetv1.PathSegment_Key{Key: k}}
	}

	return out
}

// displayPath is for error messages only; the server renders the display
// form it stores.
func displayPath(keys []string) string { return strings.Join(keys, ".") }

func revisionName(csID string, r *changesetv1.Revision) string {
	return fmt.Sprintf("%s/%d", csID, r.GetNumber())
}

// setFlags registers the helm-style pair on create.
func setFlags(cmd *cobra.Command, sets, setStrings *[]string) {
	cmd.Flags().StringArrayVar(sets, "set", nil, "set <component>.<path>=<value>; the value reads as YAML (true, 3, null, !ref db.host) (repeatable)")
	cmd.Flags().StringArrayVar(setStrings, "set-string", nil, "set <component>.<path>=<value> as a string, whatever it looks like (repeatable)")
}
