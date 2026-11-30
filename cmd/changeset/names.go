package changeset

import (
	"go.admiral.io/cli/internal/names"
	runv1 "go.admiral.io/sdk/proto/admiral/api/run/v1"
)

// runName addresses r by the name the server gave it, or by its uid when
// a response left the name out.
func runName(r *runv1.Run) string {
	if r.GetResourceName() != "" {
		return r.GetResourceName()
	}

	return names.Run(r.GetUid())
}
