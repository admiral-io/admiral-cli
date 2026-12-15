package changeset

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"go.admiral.io/cli/internal/client"
	"go.admiral.io/cli/internal/cmderr"
	"go.admiral.io/cli/internal/complete"
	"go.admiral.io/cli/internal/flags"
	"go.admiral.io/cli/internal/input"
	"go.admiral.io/cli/internal/manifest"
	"go.admiral.io/cli/internal/names"
	"go.admiral.io/cli/internal/output"
	"go.admiral.io/cli/internal/valuesfile"
	sdkclient "go.admiral.io/sdk/client"
	changesetv1 "go.admiral.io/sdk/proto/admiral/api/changeset/v1"
	environmentv1 "go.admiral.io/sdk/proto/admiral/api/environment/v1"
	registryv1 "go.admiral.io/sdk/proto/admiral/api/registry/v1"
)

func newAddCmd(opts *client.Options) *cobra.Command {
	var (
		name       string
		valuesPath string
		sets       []string
		setStrings []string
		ifRev      int32
		po         planOptions
	)

	cmd := &cobra.Command{
		Use:   "add <changeset> <component>:<tag>",
		Short: "Add a component from the registry, or move a live one to a version",
		Long: `Add a component from the registry, under a name unique in the environment.
The name is the registry component's unless --name gives another, which a
second copy of the same component needs.

When the environment already runs a component under that name, add moves it
to this version and replaces its values with the ones given here, so a
script deploys the same way the first time and every time after. Without
--values its values are cleared, as a first add starts with none. A name
that runs another registry component is refused.

The name is reserved until the changeset is discarded or the component is
removed from it. A tag is resolved to its version now; only the version is
stored.

Values come from --values, a YAML file or - for stdin, then each --set and
--set-string on top, as helm install applies them. A --set path starts
inside the component: --set image.tag=v2, not api.image.tag=v2. The
component and its values are one revision.`,
		Example: `  admiral changeset add cs-7f2a1c9d0e3b cloud-sql:v1.2.0

  # A second copy, under its own name
  admiral changeset add cs-7f2a1c9d0e3b cloud-sql:v1.2.0 --name users-db

  # With values, pinned by digest
  admiral changeset add cs-7f2a1c9d0e3b cloud-sql@sha256:3f9a... --values users-db.yaml

  # A value or two, without a file
  admiral changeset add cs-7f2a1c9d0e3b hello:v0.1.0 --set message="hello from dev"

  # Values from stdin
  admiral changeset add cs-7f2a1c9d0e3b hello:v0.1.0 --values - <<'YAML'
  message: hello from dev
  YAML`,
		Args: flags.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref, err := parseChangeSet(args[0])
			if err != nil {
				return err
			}

			src, err := registryRef(args[1])
			if err != nil {
				return err
			}

			if name == "" {
				name = names.Last(src.GetResourceName())
			}

			if err := componentName(name); err != nil {
				return err
			}

			var tree map[string]any
			if valuesPath != "" {
				if tree, err = readValues(cmd, valuesPath); err != nil {
					return err
				}
			}

			es, err := addEdits(name, src, tree, sets, setStrings)
			if err != nil {
				return err
			}

			placed, err := placeEdits(name, src, tree, sets, setStrings)
			if err != nil {
				return err
			}

			if len(placed) > maxEdits {
				return cmderr.Usage("%d edits in one command; the limit is %d", len(placed), maxEdits)
			}

			if err := po.check(cmd); err != nil {
				return err
			}

			c, csName, err := dial(cmd, opts, ref)
			if err != nil {
				return err
			}
			defer c.Close() //nolint:errcheck

			live, rev, err := runsComponent(cmd.Context(), c, csName, name, src)
			if err != nil {
				return err
			}

			guard := ifRevision(cmd, ifRev)

			if live {
				es = placed

				// The API takes a whole-tree replace only against a revision.
				if guard == nil {
					guard = &rev
				}
			}

			return send(cmd, opts, c, csName, guard, po, es...)
		},
	}

	cmd.Flags().StringVar(&name, "name", "", "the component's name in the environment (default the registry component's)")
	cmd.Flags().StringVar(&valuesPath, "values", "", "a YAML values file, or - for stdin; !ref <component>.<output> references another component")
	cmd.Flags().StringArrayVar(&sets, "set", nil, "set <path>=<value> inside the component, read as YAML (repeatable)")
	cmd.Flags().StringArrayVar(&setStrings, "set-string", nil, "set <path>=<value> as a string, whatever it looks like (repeatable)")
	revisionFlag(cmd, &ifRev)
	planFlags(cmd, &po)
	cmd.ValidArgsFunction = complete.Positions(complete.Envs(opts), complete.Refs(opts))

	return cmd
}

// addEdits is the one request an add sends: the component with its file
// values, then each --set on it, so the server applies a set exactly as
// 'changeset set' would and the whole add is one revision.
func addEdits(name string, src *changesetv1.RegistryRef, tree map[string]any, sets, setStrings []string) ([]*changesetv1.Edit, error) {
	add := &changesetv1.AddComponent{Name: name, Version: src}

	if tree != nil {
		js, err := valuesfile.EncodeJSON(tree)
		if err != nil {
			return nil, err
		}

		add.ValuesJson = js
	}

	es := []*changesetv1.Edit{{Edit: &changesetv1.Edit_AddComponent{AddComponent: add}}}

	values, err := setEdits(prefixed(name, sets), prefixed(name, setStrings))
	if err != nil {
		return nil, err
	}

	return append(es, values...), nil
}

// placeEdits is an add over a component the environment runs: the version,
// then the whole values tree, then each --set, in one revision.
func placeEdits(name string, src *changesetv1.RegistryRef, tree map[string]any, sets, setStrings []string) ([]*changesetv1.Edit, error) {
	if tree == nil {
		tree = map[string]any{}
	}

	js, err := valuesfile.EncodeJSON(tree)
	if err != nil {
		return nil, err
	}

	es := []*changesetv1.Edit{
		{Edit: &changesetv1.Edit_SetVersion{SetVersion: &changesetv1.SetVersion{Component: name, Reference: src.GetReference()}}},
		{Edit: &changesetv1.Edit_ReplaceValues{ReplaceValues: &changesetv1.ReplaceValues{Component: name, TreeJson: js}}},
	}

	values, err := setEdits(prefixed(name, sets), prefixed(name, setStrings))
	if err != nil {
		return nil, err
	}

	return append(es, values...), nil
}

// runsComponent reports whether the changeset's environment runs name, and
// the changeset's latest revision. A
// version moves only within one registry component, so a name that runs
// another one is refused here rather than resolved against the wrong one.
func runsComponent(ctx context.Context, c sdkclient.AdmiralClient, csName, name string, src *changesetv1.RegistryRef) (bool, int32, error) {
	cs, err := c.ChangeSet().GetChangeSet(ctx, &changesetv1.GetChangeSetRequest{ResourceName: csName})
	if err != nil {
		return false, 0, err
	}

	rev := cs.GetLatestRevision().GetNumber()

	env := names.EnvironmentOf(cs.GetChangeSet().GetResourceName())

	got, err := c.Environment().GetEnvironmentComponent(ctx, &environmentv1.GetEnvironmentComponentRequest{
		ResourceName: env + "/components/" + name,
	})
	if status.Code(err) == codes.NotFound {
		return false, rev, nil
	}

	if err != nil {
		return false, 0, err
	}

	reg, err := c.Registry().GetComponent(ctx, &registryv1.GetComponentRequest{ResourceName: src.GetResourceName()})
	if err != nil {
		return false, 0, err
	}

	if got.GetComponent().GetVersion().GetComponentId() != reg.GetComponent().GetId() {
		return false, 0, cmderr.UsageHint("Give this copy its own name with --name.",
			"%q runs another registry component in this environment, not %s", name, names.Last(src.GetResourceName()))
	}

	return true, rev, nil
}

// prefixed turns add's component-relative paths into set's
// component.path form. A path written with the component's name in front
// is not stripped: it is a key of that name inside the component.
func prefixed(name string, assignments []string) []string {
	out := make([]string, len(assignments))
	for i, a := range assignments {
		out[i] = name + "." + a
	}

	return out
}

// registryRef reads NAME:TAG or NAME@DIGEST, the form the component
// commands use.
func registryRef(s string) (*changesetv1.RegistryRef, error) {
	var (
		name, ref string
		found     bool
	)
	if i := strings.Index(s, "@"); i >= 0 {
		name, ref, found = s[:i], s[i+1:], true
	} else {
		name, ref, found = strings.Cut(s, ":")
	}

	if !found || ref == "" {
		return nil, cmderr.UsageHint("Name a version: cloud-sql:v1.2.0 or cloud-sql@sha256:<hex>.",
			"%q names no tag or digest", s)
	}

	if !manifest.ValidName(name) {
		return nil, cmderr.Usage("invalid registry component name %q: lowercase letters, digits and hyphens, starting with a letter", name)
	}

	return &changesetv1.RegistryRef{ResourceName: "components/" + name, Reference: ref}, nil
}

// readValues reads and parses a values file. The warnings name each map
// that was stored escaped, which is what a person meant as !ref more often
// than not.
func readValues(cmd *cobra.Command, path string) (map[string]any, error) {
	data, err := readValuesFile(cmd, path)
	if err != nil {
		return nil, err
	}

	tree, warnings, err := valuesfile.Parse(data)
	if err != nil {
		return nil, cmderr.Usage("%s: %v", path, err)
	}

	for _, w := range warnings {
		output.Writef(cmd.ErrOrStderr(), "Warning: %s: %s\n", path, w)
	}

	return tree, nil
}

// readValuesFile reads path, or stdin when path is -.
func readValuesFile(cmd *cobra.Command, path string) ([]byte, error) {
	if path == "-" {
		data, err := io.ReadAll(cmd.InOrStdin())
		if err != nil {
			return nil, fmt.Errorf("read values from stdin: %w", err)
		}

		return data, nil
	}

	p, err := input.ExpandPath(path)
	if err != nil {
		return nil, err
	}

	data, err := os.ReadFile(p)
	if err != nil {
		return nil, fmt.Errorf("read values: %w", err)
	}

	return data, nil
}
