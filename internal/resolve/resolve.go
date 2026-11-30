// Package resolve turns what a user typed into the resource name the API
// wants. A name builds the resource name directly, as web becomes projects/web; a
// uid, which commands have always accepted, is looked up with a uid filter.
// Misses are typed errors that carry the command that lists the
// candidates, so the root can print a remedy line.
package resolve

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"go.admiral.io/cli/internal/cmderr"
	"go.admiral.io/cli/internal/filter"
	"go.admiral.io/cli/internal/names"
	agentv1 "go.admiral.io/sdk/proto/admiral/api/agent/v1"
	credentialv1 "go.admiral.io/sdk/proto/admiral/api/credential/v1"
	environmentv1 "go.admiral.io/sdk/proto/admiral/api/environment/v1"
	projectv1 "go.admiral.io/sdk/proto/admiral/api/project/v1"
	registryv1 "go.admiral.io/sdk/proto/admiral/api/registry/v1"
)

var idRE = regexp.MustCompile(`^([a-z]+)-[0-9a-z]{12}$`)

// IsID reports whether s is a server uid of the type prefix names, such as
// `env-3k9x2m7qpl0a` for "env", rather than a name.
func IsID(prefix, s string) bool {
	m := idRE.FindStringSubmatch(s)
	return m != nil && m[1] == prefix
}

// NotFoundError is returned when a name matches nothing in its scope.
type NotFoundError struct {
	Kind  string // "environment"
	Name  string // what the user typed
	Scope string // `in project "shop"`, or ""
	// ListCommand is the admiral command that lists the candidates, used
	// for the hint: "env list --project shop".
	ListCommand string
}

func (e *NotFoundError) Error() string {
	if e.Scope != "" {
		return fmt.Sprintf("%s %q not found %s", e.Kind, e.Name, e.Scope)
	}

	return fmt.Sprintf("%s %q not found", e.Kind, e.Name)
}

// Hint names the command that shows what does exist.
func (e *NotFoundError) Hint() string {
	if e.ListCommand == "" {
		return ""
	}

	return fmt.Sprintf("To see %ss, run: admiral %s", e.Kind, e.ListCommand)
}

// AmbiguousError is returned when a name matches more than one resource.
type AmbiguousError struct {
	Kind string
	Name string
	IDs  []string
}

func (e *AmbiguousError) Error() string {
	return fmt.Sprintf("%d %ss are named %q", len(e.IDs), e.Kind, e.Name)
}

// Hint lists the candidate IDs so the user can pass one instead.
func (e *AmbiguousError) Hint() string {
	return "Pass an ID instead: " + strings.Join(e.IDs, ", ")
}

// Project resolves a project name or prj- uid to projects/{project}. A
// name is read once, so a typo is a NotFoundError with its remedy rather
// than a bare NotFound from whatever call uses the name next.
func Project(ctx context.Context, c projectv1.ProjectAPIClient, ref string) (string, error) {
	name, err := projectName(ctx, c, ref)
	if err != nil || IsID("prj", ref) {
		return name, err
	}

	_, err = c.GetProject(ctx, &projectv1.GetProjectRequest{ResourceName: name})

	return name, found(err, &NotFoundError{Kind: "project", Name: ref, ListCommand: "project list"})
}

// projectName is Project without the read of a name.
func projectName(ctx context.Context, c projectv1.ProjectAPIClient, ref string) (string, error) {
	if ref == "" {
		return "", cmderr.UsageHint("Pass --project.", "no project specified")
	}

	return byRef(ctx, kind{"project", "prj", "projects/", "project list"}, ref, "",
		func(ctx context.Context, f string) ([]*projectv1.Project, error) {
			resp, err := c.ListProjects(ctx, &projectv1.ListProjectsRequest{Filter: f})
			return resp.GetProjects(), err
		},
		func(p *projectv1.Project) string { return p.GetResourceName() },
		names.Project,
	)
}

// found maps a read's NotFound to nf and wraps any other failure.
func found(err error, nf *NotFoundError) error {
	switch {
	case err == nil:
		return nil
	case status.Code(err) == codes.NotFound:
		return nf
	default:
		return fmt.Errorf("looking up %s %q: %w", nf.Kind, nf.Name, err)
	}
}

// Environment resolves an environment to projects/{p}/environments/{e}. A
// uid needs no project; a name is scoped by project, a name or uid. The
// caller has already split a project/environment path with flags.EnvTarget.
func Environment(ctx context.Context, envs environmentv1.EnvironmentAPIClient, projects projectv1.ProjectAPIClient, project, ref string) (string, error) {
	if ref == "" {
		return "", cmderr.UsageHint("Pass --env as a name or project/environment.", "no environment specified")
	}

	list := func(ctx context.Context, f string) ([]*environmentv1.Environment, error) {
		resp, err := envs.ListEnvironments(ctx, &environmentv1.ListEnvironmentsRequest{Parent: names.Project(names.Any), Filter: f})
		return resp.GetEnvironments(), err
	}
	nameOf := func(e *environmentv1.Environment) string { return e.GetResourceName() }
	k := kind{"environment", "env", "projects/", "env list --project " + project}

	if IsID("env", ref) {
		return byRef(ctx, k, ref, "", list, nameOf, nil)
	}

	name, scope := ref, ""
	if !strings.HasPrefix(ref, "projects/") {
		if project == "" {
			return "", cmderr.UsageHint("Pass --project or give the environment as project/environment.", "no project specified")
		}

		p, err := projectName(ctx, projects, project)
		if err != nil {
			return "", err
		}

		name, scope = p+"/environments/"+ref, fmt.Sprintf("in project %q", project)
	}

	_, err := envs.GetEnvironment(ctx, &environmentv1.GetEnvironmentRequest{ResourceName: name})

	return name, found(err, &NotFoundError{Kind: "environment", Name: ref, Scope: scope, ListCommand: k.listCommand})
}

// Credential resolves a credential name or cred- uid to credentials/{c}.
func Credential(ctx context.Context, c credentialv1.CredentialAPIClient, ref string) (string, error) {
	return byRef(ctx, kind{"credential", "cred", "credentials/", "credential list"}, ref, "",
		func(ctx context.Context, f string) ([]*credentialv1.Credential, error) {
			resp, err := c.ListCredentials(ctx, &credentialv1.ListCredentialsRequest{Filter: f})
			return resp.GetCredentials(), err
		},
		func(c *credentialv1.Credential) string { return c.GetResourceName() },
		func(s string) string { return "credentials/" + s },
	)
}

// Agent resolves an agent name or agt- uid to agents/{a}.
func Agent(ctx context.Context, c agentv1.AgentAPIClient, ref string) (string, error) {
	return byRef(ctx, kind{"agent", "agt", "agents/", "agent list"}, ref, "",
		func(ctx context.Context, f string) ([]*agentv1.Agent, error) {
			resp, err := c.ListAgents(ctx, &agentv1.ListAgentsRequest{Filter: f})
			return resp.GetAgents(), err
		},
		func(a *agentv1.Agent) string { return a.GetResourceName() },
		func(s string) string { return "agents/" + s },
	)
}

// kind describes one collection byRef resolves in.
type kind struct {
	noun        string // "project"
	uidPrefix   string // "prj"
	namePrefix  string // "projects/", which marks a full name passed through
	listCommand string // "project list"
}

// byRef returns ref's resource name. A full name passes through, a uid is
// read with a uid filter, and a name becomes fromName(ref) with no call.
// fromName nil means a name alone cannot name the resource.
func byRef[T any](
	ctx context.Context,
	k kind, ref, scope string,
	list func(ctx context.Context, filter string) ([]T, error),
	nameOf func(T) string,
	fromName func(string) string,
) (string, error) {
	if ref == "" {
		return "", cmderr.Usage("no %s specified", k.noun)
	}

	if strings.HasPrefix(ref, k.namePrefix) {
		return ref, nil
	}

	if !IsID(k.uidPrefix, ref) {
		if fromName == nil {
			return "", cmderr.Usage("invalid %s %q", k.noun, ref)
		}

		return fromName(ref), nil
	}

	items, err := list(ctx, filter.Eq("uid", ref))
	if err != nil {
		return "", fmt.Errorf("looking up %s %q: %w", k.noun, ref, err)
	}

	if len(items) == 0 {
		return "", &NotFoundError{Kind: k.noun, Name: ref, Scope: scope, ListCommand: k.listCommand}
	}

	return nameOf(items[0]), nil
}

// Component reads a registry component by name, uid or resource name. Both
// a name and a uid address it directly, as components/{name-or-uid}.
func Component(ctx context.Context, c registryv1.RegistryAPIClient, ref string) (*registryv1.Component, error) {
	if ref == "" {
		return nil, cmderr.Usage("no component specified")
	}

	name := ref
	if !strings.HasPrefix(ref, "components/") {
		name = "components/" + ref
	}

	resp, err := c.GetComponent(ctx, &registryv1.GetComponentRequest{ResourceName: name})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return nil, &NotFoundError{Kind: "component", Name: ref, ListCommand: "component list"}
		}

		return nil, fmt.Errorf("looking up component %q: %w", ref, err)
	}

	return resp.GetComponent(), nil
}
