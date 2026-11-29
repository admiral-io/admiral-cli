package component

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"go.admiral.io/cli/internal/client"
	"go.admiral.io/cli/internal/manifest"
	"go.admiral.io/cli/internal/output"
	registryv1 "go.admiral.io/sdk/proto/admiral/api/registry/v1"
)

// Publishing a repository is the Docker shape: pack every component the
// manifest declares and push each one. The registry is content-addressed,
// so bytes it already holds are a no-op and only what changed becomes a new
// version; no git diff decides what to send, and a shared module's change
// surfaces as a new digest in every component that vendors it. The tags
// (<branch> and sha-<short> unless --tag says otherwise) go on every
// declared component, the way pushing an image tags it whether or not a
// layer was new.

type repositoryOptions struct {
	manifestPath string
	tags         []string
	labels       map[string]string
	description  string
}

func publishRepository(cmd *cobra.Command, opts *client.Options, o repositoryOptions) error {
	ctx := cmd.Context()
	p := output.NewPrinter(cmd, opts.OutputFormat)

	m, err := manifest.Read(o.manifestPath)
	if err != nil {
		return err
	}

	root := filepath.Dir(o.manifestPath)

	// Explicit --tag applies to every publish as given. Otherwise the branch
	// tag rides on the publish and the commit tag is set only on a version
	// this run created (see tags.go).
	tags, sha := o.tags, ""
	if len(tags) == 0 {
		var skipped string

		tags, sha, skipped = defaultTags(ctx, root)
		if skipped != "" {
			what := "no tag"
			if sha != "" {
				what = sha + " only"
			}

			output.Writef(p.Err(), "branch %s is not a valid tag name; tagging %s (use --tag to choose one)\n", skipped, what)
		}
	}

	cl, err := client.CreateClient(ctx, opts)
	if err != nil {
		return err
	}
	defer cl.Close() //nolint:errcheck

	var (
		versions []*registryv1.Version
		rows     []publishedRow
		names    []string
		failures []string
	)

	for _, c := range m.Components {
		abs := filepath.Join(root, filepath.FromSlash(c.Path))

		packed, err := pack(ctx, p, abs, c.Path)
		if err != nil {
			output.Writef(p.Err(), "%s: %v\n", c.Name, err)
			failures = append(failures, c.Name)

			continue
		}

		resp, err := publishOne(cmd, p, cl, publishRequest{
			name: c.Name, tags: tags, description: o.description, labels: o.labels,
			dir: abs, packed: packed,
		})
		if err != nil {
			output.Writef(p.Err(), "%s: %v\n", c.Name, err)
			failures = append(failures, c.Name)

			continue
		}

		resp.Version.Tags = applyTags(ctx, p, cl, resp, packed, afterPublish{sha: sha})
		versions = append(versions, resp.Version)
		rows = append(rows, publishedRow{name: last(resp.GetComponent().GetName()), ver: resp.Version, unchanged: resp.Unchanged})
		names = append(names, publishedRef(resp.GetComponent(), resp.GetVersion()))
	}

	if err := p.PrintList(output.List{
		Kind:  "versions",
		Items: output.Messages(versions),
		Name:  func(i int) string { return names[i] },
	}, publishedTable.Render(p, rows...)); err != nil {
		return err
	}

	if len(failures) > 0 {
		return fmt.Errorf("%d of %d components failed to publish: %s", len(failures), len(m.Components), strings.Join(failures, ", "))
	}

	return nil
}

// defaultTags is the push policy: the branch, applied to every publish, and
// sha-<short>, applied only to a version the publish created. On a
// detached HEAD (which is what CI checks out) the branch comes from
// GITHUB_REF_NAME when set. A ref with a slash in it is not a tag name and
// is left out; it is returned as skipped so the caller can say so rather
// than publish under the commit tag alone without a word. Outside git,
// nothing is applied and --tag is the way.
func defaultTags(ctx context.Context, root string) (tags []string, sha, skipped string) {
	branch, _ := gitOutput(ctx, root, "rev-parse", "--abbrev-ref", "HEAD")
	if branch == "HEAD" || branch == "" {
		branch = os.Getenv("GITHUB_REF_NAME")
	}

	switch {
	case branch == "":
	case strings.Contains(branch, "/"):
		skipped = branch
	default:
		tags = append(tags, branch)
	}

	if short, err := gitOutput(ctx, root, "rev-parse", "--short=7", "HEAD"); err == nil && short != "" {
		sha = "sha-" + short
	}

	return tags, sha, skipped
}

func gitOutput(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...).Output()
	if err != nil {
		return "", err
	}

	return strings.TrimSpace(string(out)), nil
}

// publishedRow is one component's outcome in a repository publish: the
// table needs the name, which the version does not carry.
type publishedRow struct {
	name      string
	ver       *registryv1.Version
	unchanged bool
}

var publishedTable = output.Table[publishedRow]{
	{Header: "COMPONENT", Cell: func(r publishedRow) string { return r.name }},
	{Header: "DIGEST", Cell: func(r publishedRow) string { return shortDigest(r.ver.Digest) }},
	{Header: "TAGS", Cell: func(r publishedRow) string { return strings.Join(r.ver.Tags, ",") }},
	{Header: "RESULT", Cell: func(r publishedRow) string {
		if r.unchanged {
			return "unchanged"
		}

		return "published"
	}},
	{Header: "FINDINGS", Cell: func(r publishedRow) string { return formatFindingCount(r.ver.Findings) }},
	{Header: "FULL-DIGEST", Wide: true, Cell: func(r publishedRow) string { return r.ver.Digest }},
}
