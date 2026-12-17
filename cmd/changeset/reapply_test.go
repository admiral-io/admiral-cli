package changeset

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// Each named component is its own reapply edit, in the order given.
func TestReapplyEditsNameEachComponent(t *testing.T) {
	es := reapplyEdits([]string{"web", "users-db"})
	require.Len(t, es, 2)
	require.Equal(t, "web", es[0].GetReapplyComponent().GetComponent())
	require.Equal(t, "users-db", es[1].GetReapplyComponent().GetComponent())
}

func TestReapplyUsage(t *testing.T) {
	testCases := []struct {
		name string
		args []string
		want string
	}{
		{"no changeset", []string{"reapply"}, "missing argument"},
		{"an invalid changeset", []string{"reapply", "cs-nope"}, "invalid changeset"},
		{"an invalid component", []string{"reapply", csID, "Web"}, "Web"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := run(t, tc.args...)
			requireUsage(t, err, tc.want)
		})
	}
}

// Named components and the whole environment both get past usage to sign-in.
func TestReapplyIsAccepted(t *testing.T) {
	for _, args := range [][]string{
		{"reapply", csID, "web", "users-db"},
		{"reapply", "shop/prod"},
		{"reapply", "shop/prod", "--plan"},
	} {
		_, err := run(t, args...)
		requireAccepted(t, err, args...)
	}
}
