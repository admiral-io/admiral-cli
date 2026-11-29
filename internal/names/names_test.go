package names

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBuild(t *testing.T) {
	require.Equal(t, "projects/web", Project("web"))
	require.Equal(t, "projects/web/environments/prod", Environment("web", "prod"))
	require.Equal(t, "projects/-/environments/prod", Environment("", "prod"))
	require.Equal(t, "projects/-/environments/-/changesets/cs-3k9x2m7qpl0a", ChangeSet("cs-3k9x2m7qpl0a"))
	require.Equal(t, "projects/web/environments/prod/changesets/cs-1", ChangeSet("projects/web/environments/prod/changesets/cs-1"))
	require.Equal(t, "projects/-/environments/-/runs/run-1", Run("run-1"))
}

func TestShort(t *testing.T) {
	const run = "projects/web/environments/prod/runs/run-1"
	require.Equal(t, "run-1", Last(run))
	require.Equal(t, "web", Last("projects/web"))
	require.Equal(t, "bare", Last("bare"))
	require.Equal(t, "prod", Segment(run, "environments"))
	require.Equal(t, "", Segment(run, "agents"))
	require.Equal(t, "web/prod", EnvPath(run))
	require.Equal(t, "", EnvPath("projects/web"))
	require.Equal(t, "projects/web/environments/prod", EnvironmentOf(run))
}
