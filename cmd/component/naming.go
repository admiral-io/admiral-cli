package component

import (
	"strings"

	"go.admiral.io/cli/internal/names"
	registryv1 "go.admiral.io/sdk/proto/admiral/api/registry/v1"
)

// last is a resource name's final segment, the form people type:
// components/cloud-sql is cloud-sql.
func last(name string) string { return names.Last(name) }

// componentName is the API name of a component typed as a slug or uid.
func componentName(ref string) string {
	if strings.HasPrefix(ref, "components/") {
		return ref
	}

	return "components/" + ref
}

// publishedRef is what -o name prints for a published version,
// cloud-sql@sha256:..., which the deploy script splits on @.
func publishedRef(comp *registryv1.Component, ver *registryv1.Version) string {
	return last(comp.GetName()) + "@" + ver.GetDigest()
}
