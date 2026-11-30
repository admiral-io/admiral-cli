package apikey

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// A key is created under the caller's own user, named by its id; the name
// field is the server's to set.
func TestCreateRequest(t *testing.T) {
	req := createRequest("users/usr-s0jg9fam3x0x", "ci-state", []string{"state:read"})
	require.Equal(t, "users/usr-s0jg9fam3x0x", req.GetParent())
	require.Equal(t, "ci-state", req.GetApiKey().GetName(), "the short name rides in the body")
	require.Empty(t, req.GetApiKey().GetResourceName())
	require.Equal(t, []string{"state:read"}, req.GetApiKey().GetScopes())
}
