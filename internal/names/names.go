// Package names builds the API's AIP-122 resource names from what a user
// types, and turns them back into the short form people type: a project
// is "web", an environment "web/prod", a changeset "cs-3k9x2m7qpl0a".
package names

import "strings"

// Any is the wildcard segment: projects/-/environments/- reads across every
// project and environment.
const Any = "-"

// Project is projects/{project}.
func Project(project string) string { return "projects/" + project }

// Environment is projects/{project}/environments/{environment}. An empty
// project reads as Any.
func Environment(project, environment string) string {
	if project == "" {
		project = Any
	}

	return Project(project) + "/environments/" + environment
}

// AnyEnvironment is the parent that lists across every environment.
const AnyEnvironment = "projects/-/environments/-"

// ChangeSet names a changeset from a cs- uid or its full name. A uid is
// enough to address it, so the project and environment read as Any.
func ChangeSet(ref string) string { return under(ref, "changesets") }

// Run names a run from a run- uid or its full name.
func Run(ref string) string { return under(ref, "runs") }

func under(ref, collection string) string {
	if strings.HasPrefix(ref, "projects/") {
		return ref
	}

	return AnyEnvironment + "/" + collection + "/" + ref
}

// Last is a name's final segment, the form a list shows: "cs-3k9x2m7qpl0a"
// for a changeset, "prod" for an environment.
func Last(name string) string {
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		return name[i+1:]
	}

	return name
}

// Segment is the id that follows collection in name: Segment(
// "projects/web/environments/prod/runs/run-1", "environments") is "prod".
// It is "" when name has no such collection.
func Segment(name, collection string) string {
	parts := strings.Split(name, "/")
	for i := 0; i+1 < len(parts); i += 2 {
		if parts[i] == collection {
			return parts[i+1]
		}
	}

	return ""
}

// EnvPath is the project/environment path of a name at or under an
// environment, as a user types it: "web/prod". It is "" when name is not
// under one.
func EnvPath(name string) string {
	project, env := Segment(name, "projects"), Segment(name, "environments")
	if project == "" || env == "" {
		return ""
	}

	return project + "/" + env
}

// EnvironmentOf is the environment name a name sits under:
// projects/web/environments/prod for a changeset or run in it.
func EnvironmentOf(name string) string {
	project, env := Segment(name, "projects"), Segment(name, "environments")
	if project == "" || env == "" {
		return ""
	}

	return Environment(project, env)
}
