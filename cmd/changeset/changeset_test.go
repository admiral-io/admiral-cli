package changeset

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.admiral.io/cli/internal/client"
	"go.admiral.io/cli/internal/cmderr"
	"go.admiral.io/cli/internal/credentials"
	"go.admiral.io/cli/internal/valuesfile"
	changesetv1 "go.admiral.io/sdk/proto/admiral/api/changeset/v1"
)

// run executes the changeset tree with no stored credential, so anything
// that gets past argument handling fails at client creation, which tells a
// usage error apart from a command that was accepted.
// newTestRoot is the changeset command with no credentials, so a command
// that gets past its own checks fails at client creation.
func newTestRoot(t *testing.T) *ChangeSetCmd {
	t.Helper()
	os.Unsetenv(credentials.EnvAPIKey)

	return NewChangeSetCmd(&client.Options{ConfigDir: t.TempDir()})
}

func run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	root := newTestRoot(t)

	var out, errOut bytes.Buffer
	root.Cmd.SetOut(&out)
	root.Cmd.SetErr(&errOut)
	root.Cmd.SetArgs(args)
	err := root.Cmd.Execute()

	return out.String() + errOut.String(), err
}

const (
	csID  = "cs-7f2a1c9d0e3b"
	envID = "env-3k9x2m7qpl0a"
)

func requireUsage(t *testing.T, err error, contains string) {
	t.Helper()
	require.ErrorContains(t, err, contains)
	require.Equal(t, cmderr.ExitUsage, cmderr.Code(err), err.Error())
}

func requireAccepted(t *testing.T, err error, args ...string) {
	t.Helper()
	require.ErrorIs(t, err, credentials.ErrNotAuthenticated, "%v: should fail at client creation, not usage", args)
}

func TestPositionalUsageErrors(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"create"}, "missing argument: create <project>/<environment>"},
		{[]string{"get"}, "missing argument: get <changeset>"},
		{[]string{"discard"}, "missing argument: discard <changeset>"},
		{[]string{"revert"}, "missing argument: revert <changeset>"},
		{[]string{"bogus"}, `unknown command "bogus" for "changeset"`},
	}
	for _, tc := range cases {
		t.Run(tc.args[0], func(t *testing.T) {
			printed, err := run(t, tc.args...)
			require.EqualError(t, err, tc.want)
			require.Equal(t, cmderr.ExitUsage, cmderr.Code(err))
			require.Contains(t, cmderr.Hint(err), "--help")
			require.NotContains(t, printed, "Usage:", "usage block must not be dumped")
		})
	}
}

// A changeset is addressed by its cs- ID or by project/environment; anything else is
// refused before any sign-in.
func TestChangeSetIsCheckedBeforeTheNetwork(t *testing.T) {
	for _, bad := range []string{"cs-7F2A1C9D0E3B", "cs-7f2a1", "7f2a1c9d0e3b", envID} {
		_, err := run(t, "get", bad)
		requireUsage(t, err, `invalid changeset "`+bad+`"`)
		require.Contains(t, cmderr.Hint(err), "project/environment")

		_, err = run(t, "discard", bad, "--reason", "why", "--yes")
		requireUsage(t, err, `invalid changeset "`+bad+`"`)
	}

	for _, bad := range []string{"shop/", "/dev", "shop/dev/x"} {
		_, err := run(t, "plan", bad)
		requireUsage(t, err, `invalid environment "`+bad+`": expected project/environment`)
	}

	for _, good := range []string{csID, "shop/dev"} {
		_, err := run(t, "get", good)
		requireAccepted(t, err, "get", good)
		_, err = run(t, "add", good, "hello:v0.1.0")
		requireAccepted(t, err, "add", good)
	}
}

// create takes the environment as project/environment or a UUID; a bare name has no
// project to look it up in.
func TestCreate_NeedsAnEnvironmentPath(t *testing.T) {
	_, err := run(t, "create", "prod")
	requireUsage(t, err, "no project specified")
	require.Contains(t, cmderr.Hint(err), "shop/prod")

	_, err = run(t, "create", "shop/")
	requireUsage(t, err, `invalid environment "shop/": expected project/environment`)

	for _, target := range []string{"shop/prod", envID} {
		_, err = run(t, "create", target, "--title", "bump api")
		requireAccepted(t, err, "create", target)
	}
}

// --set is parsed in full before the client is built, so a typo never
// half-applies and never costs a sign-in.
func TestCreate_SetIsParsedBeforeTheNetwork(t *testing.T) {
	cases := []struct{ flag, set, want string }{
		{"--set", "api.image.tag", "is not component.path=value"},
		{"--set", "api=1", "names no path inside the component"},
		{"--set", "api.image..tag=v2", "has an empty key"},
		{"--set", "Api.replicas=3", `invalid component name "Api"`},
		{"--set", "api.replicas=[3", "api.replicas"},
		{"--set-string", "api.image.tag", "is not component.path=value"},
	}
	for _, tc := range cases {
		t.Run(tc.set, func(t *testing.T) {
			_, err := run(t, "create", "shop/prod", tc.flag, tc.set)
			requireUsage(t, err, tc.want)
		})
	}

	args := []string{"create", "shop/prod", "--set", "api.replicas=3", "--set-string", "api.build=0042"}
	_, err := run(t, args...)
	requireAccepted(t, err, args...)
}

func TestList_NamesAnEnvironmentByItsPath(t *testing.T) {
	_, err := run(t, "list", "prod")
	requireUsage(t, err, "no project specified")
	require.Contains(t, cmderr.Hint(err), "changeset list shop/prod")

	_, err = run(t, "list", "shop/prod", "--status", "merged")
	requireUsage(t, err, "must be one of open, closed, applied")

	_, err = run(t, "list", "--env", "shop/prod")
	require.ErrorContains(t, err, "unknown flag: --env")

	for _, args := range [][]string{
		{"list"},
		{"list", "--status", "open"},
		{"list", "shop/prod"},
		{"list", envID, "--status", "open"},
	} {
		_, err = run(t, args...)
		requireAccepted(t, err, args...)
	}
}

func TestRevertNamesAChangesetByID(t *testing.T) {
	_, err := run(t, "revert", "shop/prod", "--reason", "why")
	requireUsage(t, err, `invalid changeset "shop/prod": expected cs-xxxxxxxxxxxx`)

	for _, bad := range []string{"web/" + csID, "projects/web/" + csID, "projects/web/changesets/" + csID} {
		_, err = run(t, "revert", bad, "--reason", "why")
		requireUsage(t, err, fmt.Sprintf("invalid changeset %q: expected cs-xxxxxxxxxxxx", bad))
	}

	_, err = run(t, "revert", csID, "--reason", "why", "--no-wait")
	requireUsage(t, err, "--no-wait, --wait-timeout and --full need --plan")

	for _, args := range [][]string{
		{"revert", csID, "--reason", "why"},
		{"revert", "projects/shop/environments/prod/changesets/" + csID, "--reason", "why"},
		{"revert", csID, "--reason", "why", "--title", "Back out the bump", "--plan"},
		{"revert", csID, "--reason", "why", "--component", "api", "--component", "db"},
	} {
		_, err = run(t, args...)
		requireAccepted(t, err, args...)
	}
}

// The server records why, so neither command starts without a reason.
func TestDiscardAndRevertNeedAReason(t *testing.T) {
	for _, args := range [][]string{{"discard", csID, "--yes"}, {"revert", csID}} {
		_, err := run(t, args...)
		require.ErrorContains(t, err, `required flag(s) "reason" not set`)
	}
}

// discard is the moderate confirmation tier: a piped run needs --yes,
// and says so before any sign-in.
func TestDiscardWithoutYesFailsBeforeNetwork(t *testing.T) {
	_, err := run(t, "discard", csID, "--reason", "why")
	require.EqualError(t, err, "--yes required when not running interactively")
	require.Equal(t, cmderr.ExitUsage, cmderr.Code(err))

	for _, yes := range []string{"--yes", "-y"} {
		_, err = run(t, "discard", csID, "--reason", "why", yes)
		requireAccepted(t, err, "discard", csID, yes)
	}
}

func keys(segs []*changesetv1.PathSegment) []string {
	out := make([]string, len(segs))
	for i, s := range segs {
		out[i] = s.GetKey()
	}

	return out
}

// A --set value reads as a YAML scalar, as helm --set does; --set-string
// keeps the characters; null is the JSON null, never the string "null".
func TestSetEdit_ReadsValuesLikeHelm(t *testing.T) {
	cases := []struct {
		raw         string
		forceString bool
		want        string // value_json
	}{
		{"3", false, `3`},
		{"3", true, `"3"`},
		{`"3"`, false, `"3"`},
		{"true", false, `true`},
		{"true", true, `"true"`},
		{"1.50", false, `1.50`},
		{"12345678901234567890", false, `12345678901234567890`},
		{"v1.4.0", false, `"v1.4.0"`},
		{"", false, `""`},
		{"!ref users-db.host", false, `{"$ref":"users-db.host"}`},
		{"!ref users-db.host", true, `"!ref users-db.host"`},
		{"null", true, `"null"`},
		{"null", false, `null`},
		{"~", false, `null`},
	}
	for _, tc := range cases {
		a := valuesfile.Assignment{Component: "api", Path: []string{"image", "tag"}, Raw: tc.raw}
		e, err := setEdit(a, tc.forceString)
		require.NoError(t, err, tc.raw)

		sv := e.GetSetValue()
		require.NotNil(t, sv, "%q should be SetValue", tc.raw)
		assert.Equal(t, "api", sv.Component)
		assert.Equal(t, []string{"image", "tag"}, keys(sv.GetPath().GetSegments()))
		assert.Equal(t, tc.want, sv.ValueJson, "raw %q, forceString %v", tc.raw, tc.forceString)
	}
}

// A dot inside a key survives as one segment, and --set-string lands after
// --set, so the later edit wins at the same path.
func TestSetEdits_PathsAndOrder(t *testing.T) {
	es, err := setEdits(
		[]string{`api.annotations."nginx.io/rewrite"=/`, `api.replicas=3`},
		[]string{`api.replicas=3`},
	)
	require.NoError(t, err)
	require.Len(t, es, 3)
	assert.Equal(t, []string{"annotations", "nginx.io/rewrite"}, keys(es[0].GetSetValue().GetPath().GetSegments()))
	assert.Equal(t, `3`, es[1].GetSetValue().ValueJson)
	assert.Equal(t, `"3"`, es[2].GetSetValue().ValueJson)
}

func TestPathSegments(t *testing.T) {
	assert.Empty(t, pathSegments(nil))
	assert.Equal(t, []string{"a", "b.c", ""}, keys(pathSegments([]string{"a", "b.c", ""})))
}

// Every edit verb checks what it can locally, in full, before the client
// is built: a typo never costs a sign-in and never half-applies.
func TestSetAndAddRefuseBeforeTheNetwork(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"set without =", []string{"set", csID, "api.image.tag"}, "is not component.path=value"},
		{"set a whole component", []string{"set", csID, "api=1"}, "names no path inside the component"},
		{"set an empty key", []string{"set", csID, "api.image..tag=v2"}, "has an empty key"},
		{"set a bad id", []string{"set", "cs-1", "api.replicas=3"}, `invalid changeset "cs-1"`},
		{"set nothing", []string{"set", csID}, "nothing to set"},
		{"set --to with a path", []string{"set", csID, "api.image.tag=v2", "--to", "v2"}, "--to takes exactly one component"},
		{"set --to on two", []string{"set", csID, "api", "web", "--to", "v2"}, "--to takes exactly one component"},
		{"set --to and --set-string", []string{"set", csID, "api", "--to", "v2", "--set-string", "api.a=1"}, "--to cannot be combined with --set-string"},
		{"set --to a bad name", []string{"set", csID, "API", "--to", "v2"}, `invalid component name "API"`},
		{"unset with a value", []string{"unset", csID, "api.image.tag=v2"}, "unset takes a path, not a value"},
		{"unset a whole component", []string{"unset", csID, "api"}, "names no path inside the component"},
		{"unset nothing", []string{"unset", csID}, "missing argument: unset"},
		{"remove a bad name", []string{"remove", csID, "Api"}, `invalid component name "Api"`},
		{"add a bad name", []string{"add", csID, "cloud-sql:v1", "--name", "Users_DB"}, `invalid component name "Users_DB"`},
		{"add without a tag", []string{"add", csID, "cloud-sql"}, `"cloud-sql" names no tag or digest`},
		{"add an empty tag", []string{"add", csID, "cloud-sql:"}, "names no tag or digest"},
		{"add an empty digest", []string{"add", csID, "cloud-sql@"}, "names no tag or digest"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := run(t, tc.args...)
			requireUsage(t, err, tc.want)
		})
	}

	_, err := run(t, "add", csID)
	require.ErrorContains(t, err, "missing argument: add <changeset> <component>:<tag>")

	// The name is the reference now; --from is gone.
	_, err = run(t, "add", csID, "users-db", "--from", "cloud-sql:v1")
	require.ErrorContains(t, err, "unknown flag: --from")

	// -f is not a values flag; a values file is --values.
	for _, args := range [][]string{
		{"add", csID, "cloud-sql:v1", "-f", "values.yaml"},
		{"create", "shop/prod", "-f", "values.yaml"},
	} {
		_, err := run(t, args...)
		require.ErrorContains(t, err, "unknown shorthand flag: 'f'", "%v", args)
	}

	// One command is one request: more edits than the API takes in one
	// revision is refused here, not split into several revisions.
	many := []string{"set", csID}
	for i := range maxEdits + 1 {
		many = append(many, fmt.Sprintf("api.k%d=1", i))
	}

	_, err = run(t, many...)
	requireUsage(t, err, "accepts at most 101 arg(s)")

	for _, args := range [][]string{
		{"set", csID, "api.image.tag=v2", "api.replicas=3", "--if-revision", "4"},
		{"set", csID, "--set-string", "api.build=0042"},
		{"set", csID, "api", "--to", "v1.4.0"},
		{"unset", csID, "api.image.tag", `api.annotations."a.b"`},
		{"remove", csID, "api"},
		{"rm", csID, "api"},
		{"add", csID, "cloud-sql:v1.2.0"},
		{"add", csID, "cloud-sql@sha256:3f9a2c1d", "--name", "users-db"},
	} {
		_, err := run(t, args...)
		requireAccepted(t, err, args...)
	}
}

func TestAddFromReference(t *testing.T) {
	ref, err := registryRef("cloud-sql:v1.2.0")
	require.NoError(t, err)
	assert.Equal(t, "components/cloud-sql", ref.GetResourceName(), "a RegistryRef names the component by its resource name")
	assert.Equal(t, "v1.2.0", ref.Reference)

	ref, err = registryRef("cloud-sql@sha256:3f9a")
	require.NoError(t, err)
	assert.Equal(t, "components/cloud-sql", ref.GetResourceName(), "a RegistryRef names the component by its resource name")
	assert.Equal(t, "sha256:3f9a", ref.Reference, "the digest keeps its prefix, which is how the API tells it from a tag")
}

// A values file is read and parsed before the client is built.
func TestAddFromValuesFile(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(p, []byte(body), 0o644))

		return p
	}
	add := func(path string) (string, error) {
		return run(t, "add", csID, "cloud-sql:v1", "--name", "users-db", "--values", path)
	}

	_, err := add(filepath.Join(dir, "missing.yaml"))
	require.ErrorContains(t, err, "read values")
	require.NotErrorIs(t, err, credentials.ErrNotAuthenticated)

	_, err = add(write("list.yaml", "- 1\n- 2\n"))
	requireUsage(t, err, "values must be a map at the top level")

	_, err = add(write("merge.yaml", "base: &b {tier: db}\nprimary:\n  <<: *b\n"))
	requireUsage(t, err, "merge keys (<<) are not supported")

	_, err = add(write("tag.yaml", "key: !secret x\n"))
	requireUsage(t, err, "only !ref is")

	_, err = add(write("ok.yaml", "tier: db-custom-2-7680\nnetwork: !ref vpc.self_link\n"))
	requireAccepted(t, err, "add --values ok.yaml")

	// A literal map whose only key is $ref is stored escaped, and the
	// person is told, since they most likely meant !ref.
	printed, err := add(write("escaped.yaml", "labels:\n  $ref: literal\n"))
	requireAccepted(t, err, "add --values escaped.yaml")
	assert.Contains(t, printed, "stored as $$ref")
}

// downloaded writes a file as `values` downloads it.
func downloaded(t *testing.T, h valuesfile.Header, tree map[string]any) string {
	t.Helper()

	data, err := valuesfile.Render(tree, h)
	require.NoError(t, err)
	p := filepath.Join(t.TempDir(), "values.yaml")
	require.NoError(t, os.WriteFile(p, data, 0o644))

	return p
}

// An upload is checked against the header before any sign-in: a file from
// another changeset or component, or one with no header, is refused.
func TestValuesUploadRefusesAFileFromElsewhere(t *testing.T) {
	tree := map[string]any{"replicas": json.Number("3")}
	upload := func(path string) error {
		_, err := run(t, "values", csID, "api", "--values", path)
		return err
	}

	err := upload(downloaded(t, valuesfile.Header{ChangeSet: "cs-000000000000", Component: "api", Revision: 3}, tree))
	requireUsage(t, err, "was downloaded from changeset cs-000000000000, not "+csID)

	err = upload(downloaded(t, valuesfile.Header{ChangeSet: csID, Component: "web", Revision: 3}, tree))
	requireUsage(t, err, "holds the values of web, not api")

	dir := t.TempDir()
	for name, body := range map[string]string{
		"bare.yaml":        "replicas: 3\n",
		"no-revision.yaml": "# changeset: " + csID + "\n# component: api\nreplicas: 3\n",
		"bad-revision.yaml": "# changeset: " + csID + "\n# component: api\n# revision: head\n" +
			"replicas: 3\n",
		"no-names.yaml": "# revision: 3\nreplicas: 3\n",
	} {
		p := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(p, []byte(body), 0o644))
		err = upload(p)
		requireUsage(t, err, "has no changeset, component and revision header")
		require.Contains(t, cmderr.Hint(err), "admiral changeset values "+csID+" api", name)
	}

	// The header matches, so the body is what is wrong; still no sign-in.
	bad := downloaded(t, valuesfile.Header{ChangeSet: csID, Component: "api", Revision: 3}, tree)
	f, err := os.OpenFile(bad, os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	_, err = f.WriteString("key: !secret x\n")
	require.NoError(t, err)
	require.NoError(t, f.Close())
	requireUsage(t, upload(bad), "only !ref is")

	err = upload(downloaded(t, valuesfile.Header{ChangeSet: csID, Component: "api", Revision: 3}, tree))
	requireAccepted(t, err, "values upload")
}

// An upload is one ReplaceValues carrying the whole tree, sent with the
// revision the file was taken at as if_revision, so a stale file is refused
// by the server.
func TestValuesUploadSendsTheTreeAndItsRevision(t *testing.T) {
	path := downloaded(t, valuesfile.Header{ChangeSet: csID, Component: "api", Revision: 7, BaseDigest: "sha256:ab"},
		map[string]any{
			"replicas": json.Number("12345678901234567890"),
			"db":       map[string]any{"$ref": "users-db.host"},
			"literal":  map[string]any{"$$ref": "kept"},
			"tier":     nil,
		})
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Contains(t, string(data), "!ref users-db.host", "a download writes a reference as !ref")

	var stderr bytes.Buffer

	e, rev, fromCS, err := uploadEdit(&stderr, path, changeSetRef{id: csID}, "api", data)
	require.NoError(t, err)
	assert.Equal(t, csID, fromCS)

	rv := e.GetReplaceValues()
	require.NotNil(t, rv)
	assert.Equal(t, "api", rv.Component)
	assert.Equal(t, int32(7), rev)
	assert.JSONEq(t,
		`{"replicas":12345678901234567890,"db":{"$ref":"users-db.host"},"literal":{"$$ref":"kept"},"tier":null}`,
		rv.TreeJson)
	assert.Contains(t, rv.TreeJson, "12345678901234567890", "digits survive the round trip")

	// The empty tree is `{}`, which the API accepts as "no values".
	path = downloaded(t, valuesfile.Header{ChangeSet: csID, Component: "api", Revision: 0}, map[string]any{})
	data, err = os.ReadFile(path)
	require.NoError(t, err)
	// By project/environment the header is not compared until the environment resolves.
	e, rev, _, err = uploadEdit(&stderr, path, changeSetRef{app: "shop", env: "dev"}, "api", data)
	require.NoError(t, err)
	assert.Equal(t, `{}`, e.GetReplaceValues().TreeJson)
	assert.Equal(t, int32(0), rev)
}

func TestValuesAndDiffArguments(t *testing.T) {
	_, err := run(t, "values", csID)
	requireUsage(t, err, "missing argument: values <changeset> <component>")

	_, err = run(t, "values", csID, "Api")
	requireUsage(t, err, `invalid component name "Api"`)

	_, err = run(t, "values", csID, "api", "-f", "api.yaml")
	require.ErrorContains(t, err, "unknown shorthand flag: 'f'")

	_, err = run(t, "diff", "cs-1")
	requireUsage(t, err, `invalid changeset "cs-1"`)

	for _, args := range [][]string{{"values", csID, "api"}, {"diff", csID}} {
		_, err = run(t, args...)
		requireAccepted(t, err, args...)
	}
}

func TestWriteDiff(t *testing.T) {
	var b bytes.Buffer
	writeDiff(&b, csID, &changesetv1.DiffChangeSetResponse{
		RevisionId: "rev-4",
		Components: []*changesetv1.ComponentDiff{
			{
				Component: "api", Action: changesetv1.EntryAction_UPDATE,
				OldVersion: &changesetv1.VersionRef{Requested: "1.3.0", Digest: "sha256:aaaaaaaaaaaaaaaa"},
				NewVersion: &changesetv1.VersionRef{Requested: "sha256:bbbbbbbbbbbbbbbb", Digest: "sha256:bbbbbbbbbbbbbbbb"},
				Paths: []*changesetv1.PathDiff{
					{Path: &changesetv1.ValuePath{Display: "image.tag"}, BeforePresent: true, BeforeJson: `"v1"`, AfterPresent: true, AfterJson: `"v2"`},
					{Path: &changesetv1.ValuePath{Display: "replicas"}, AfterPresent: true, AfterJson: `3`},
					{Path: &changesetv1.ValuePath{Display: "resources"}, BeforePresent: true, BeforeJson: `{"cpu":"1"}`, AfterPresent: true, AfterJson: `null`},
				},
				Violations: []*changesetv1.Violation{{Component: "api", Path: &changesetv1.ValuePath{Display: "replicas"}, Message: "must be <= 2"}},
			},
			{Component: "old-cache", Action: changesetv1.EntryAction_DELETE},
		},
	})
	out := b.String()
	assert.Contains(t, out, csID+" at revision rev-4")
	assert.Contains(t, out, "~ api (update)  1.3.0 (sha256:aaaaaaaaaaaa) -> sha256:bbbbbbbbbbbb")
	assert.Contains(t, out, `image.tag: "v1" -> "v2"`)
	assert.Contains(t, out, "replicas: <absent> -> 3", "absent and null are different")
	assert.Contains(t, out, `resources: {"cpu":"1"} -> null`)
	assert.Contains(t, out, "! replicas: must be <= 2")
	assert.Contains(t, out, "- old-cache (delete)")
}

func TestDiffShowsNestedValuesAtTheirOwnPath(t *testing.T) {
	cases := []struct {
		name    string
		bp      bool
		b       string
		ap      bool
		a       string
		want    []string
		wantNot string
	}{
		{"a value inside a new object", false, "", true, `{"message":"hello"}`,
			[]string{`ui.message: <absent> -> "hello"`}, "{"},
		{"one key of several changes", true, `{"a":1,"b":{"c":2}}`, true, `{"a":1,"b":{"c":3}}`,
			[]string{"ui.b.c: 2 -> 3"}, "ui.a"},
		{"a key that is not a plain word", false, "", true, `{"a.b":"x"}`,
			[]string{`ui."a.b": <absent> -> "x"`}, ""},
		{"an object cleared to null stays whole", true, `{"cpu":"1"}`, true, `null`,
			[]string{`ui: {"cpu":"1"} -> null`}, ""},
		{"an empty object", false, "", true, `{}`,
			[]string{"ui: <absent> -> {}"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var b bytes.Buffer
			writeDiff(&b, csID, &changesetv1.DiffChangeSetResponse{Components: []*changesetv1.ComponentDiff{{
				Component: "web", Action: changesetv1.EntryAction_UPDATE,
				Paths: []*changesetv1.PathDiff{{Path: &changesetv1.ValuePath{Display: "ui"}, BeforePresent: tc.bp, BeforeJson: tc.b, AfterPresent: tc.ap, AfterJson: tc.a}},
			}}})

			for _, w := range tc.want {
				assert.Contains(t, b.String(), w)
			}

			if tc.wantNot != "" {
				assert.NotContains(t, b.String(), tc.wantNot)
			}
		})
	}
}

// A component name is at most 53 characters, Helm's limit on a release
// name; the registry name it comes from may be longer.
func TestComponentNameLimit(t *testing.T) {
	name53 := "a" + strings.Repeat("b", 52)
	name54 := name53 + "c"
	require.NoError(t, componentName(name53))
	requireUsage(t, componentName(name54), "invalid component name")

	for _, args := range [][]string{
		{"add", csID, "cloud-sql:v1", "--name", name54},
		{"set", csID, name54 + ".replicas=3"},
		{"set", csID, name54, "--to", "v2"},
		{"set", csID, name54, "--namespace", "shop"},
		{"unset", csID, name54 + ".replicas"},
		{"remove", csID, name54},
		{"values", csID, name54},
		{"get", csID, "--rendered", "--component", name54},
	} {
		_, err := run(t, args...)
		requireUsage(t, err, `invalid component name "`+name54+`"`)
	}

	_, err := registryRef(strings.Repeat("r", 63) + ":v1")
	require.NoError(t, err, "a registry name keeps the registry's 63")
	_, err = run(t, "add", csID, strings.Repeat("r", 63)+":v1", "--name", name53)
	requireAccepted(t, err, "add", name53)
}

func TestPlacementEdit(t *testing.T) {
	e, err := placementEdit("api", "shop-api", []string{"kube-system", "monitoring"})
	require.NoError(t, err)

	ss := e.GetSetSettings()
	require.NotNil(t, ss)
	assert.Equal(t, "api", ss.Component)
	assert.Equal(t, "shop-api", ss.Settings.GetKubernetes().GetNamespace())
	assert.Equal(t, []string{"kube-system", "monitoring"}, ss.Settings.GetKubernetes().GetExtraNamespaces())

	e, err = placementEdit("api", "", nil)
	require.NoError(t, err)
	require.NotNil(t, e.GetSetSettings().Settings.GetKubernetes(), "the environment's default is an empty namespace, not no settings")
	assert.Empty(t, e.GetSetSettings().Settings.GetKubernetes().GetNamespace())

	_, err = placementEdit("api", "Shop", nil)
	requireUsage(t, err, `invalid namespace "Shop"`)
	_, err = placementEdit("api", strings.Repeat("n", 64), nil)
	requireUsage(t, err, "invalid namespace")
	_, err = placementEdit("api", "shop", []string{""})
	requireUsage(t, err, `invalid extra namespace ""`)
	_, err = placementEdit("api", "shop", []string{"kube-system", "kube-system"})
	requireUsage(t, err, `extra namespace "kube-system" given twice`)

	many := make([]string, maxExtraNamespaces+1)
	for i := range many {
		many[i] = fmt.Sprintf("ns-%d", i)
	}

	_, err = placementEdit("api", "shop", many)
	requireUsage(t, err, "17 extra namespaces; the limit is 16")
}

func TestSetNamespaceArguments(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"no component", []string{"set", csID, "--namespace", "shop"}, "--namespace takes a component"},
		{"a path first", []string{"set", csID, "api.replicas=3", "--namespace", "shop"}, "--namespace takes a component"},
		{"extra alone", []string{"set", csID, "api", "--extra-namespace", "kube-system"}, "--extra-namespace needs --namespace"},
		{"a bad namespace", []string{"set", csID, "api", "--namespace", "Shop"}, `invalid namespace "Shop"`},
		{"a bare second component", []string{"set", csID, "api", "web", "--namespace", "shop"}, "is not component.path=value"},
		{"--to on two", []string{"set", csID, "api", "web", "--to", "v2", "--namespace", "shop"}, "--to takes exactly one component"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := run(t, tc.args...)
			requireUsage(t, err, tc.want)
		})
	}

	// Settings and values in one command are one request, so one revision.
	for _, args := range [][]string{
		{"set", csID, "api", "--namespace", "shop-api"},
		{"set", csID, "api", "--namespace", ""},
		{"set", csID, "api", "--namespace", "shop-api", "--extra-namespace", "kube-system", "--extra-namespace", "monitoring"},
		{"set", csID, "api", "--namespace", "shop-api", "api.replicas=3", "web.replicas=2"},
		{"set", csID, "api", "--namespace", "shop-api", "--set-string", "api.build=0042"},
		{"set", csID, "api", "--namespace", "shop-api", "--to", "v1.4.0"},
		{"set", csID, "api", "--namespace", "shop-api", "--plan"},
	} {
		_, err := run(t, args...)
		requireAccepted(t, err, args...)
	}
}

// Settings combined with values or a version change is one request,
// settings first, so it is one revision.
func TestSetRequestCombinesPlacement(t *testing.T) {
	es, err := setRequest{
		args:           []string{"api", "api.replicas=3", "web.replicas=2"},
		setStrings:     []string{"api.build=0042"},
		namespaceGiven: true, namespace: "shop-api", extraNamespaces: []string{"kube-system"},
	}.edits()
	require.NoError(t, err)
	require.Len(t, es, 4)
	assert.Equal(t, "shop-api", es[0].GetSetSettings().GetSettings().GetKubernetes().GetNamespace())
	assert.Equal(t, []string{"kube-system"}, es[0].GetSetSettings().GetSettings().GetKubernetes().GetExtraNamespaces())
	assert.Equal(t, "api", es[1].GetSetValue().GetComponent())
	assert.Equal(t, "web", es[2].GetSetValue().GetComponent())
	assert.Equal(t, `"0042"`, es[3].GetSetValue().GetValueJson())

	es, err = setRequest{args: []string{"api"}, to: "v1.4.0", namespaceGiven: true}.edits()
	require.NoError(t, err)
	require.Len(t, es, 2)
	assert.Equal(t, "api", es[0].GetSetSettings().GetComponent())
	assert.Empty(t, es[0].GetSetSettings().GetSettings().GetKubernetes().GetNamespace())
	assert.Equal(t, "v1.4.0", es[1].GetSetVersion().GetReference())

	es, err = setRequest{args: []string{"api.replicas=3"}}.edits()
	require.NoError(t, err)
	require.Len(t, es, 1, "no placement unless --namespace is given")
	assert.NotNil(t, es[0].GetSetValue())
}
