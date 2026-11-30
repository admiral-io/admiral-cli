package component

import (
	"strings"

	registryv1 "go.admiral.io/sdk/proto/admiral/api/registry/v1"
)

// componentName is the resource name of a component typed as a name or uid.
func componentName(ref string) string {
	if strings.HasPrefix(ref, "components/") {
		return ref
	}

	return "components/" + ref
}

// publishedRef is what -o name prints for a published version,
// cloud-sql@sha256:..., which the deploy script splits on @.
func publishedRef(comp *registryv1.Component, ver *registryv1.Version) string {
	return comp.GetName() + "@" + ver.GetDigest()
}
