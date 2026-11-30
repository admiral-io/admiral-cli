package filter

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestQuote(t *testing.T) {
	cases := map[string]string{
		"inventory-api":       `"inventory-api"`,
		"":                    `""`,
		"o'neil":              `"o'neil"`,
		`x" OR uid != "`:      `"x\" OR uid != \""`,
		`back\slash`:          `"back\\slash"`,
		`ends-with\`:          `"ends-with\\"`,
		`field['name'] = 'x'`: `"field['name'] = 'x'"`,
	}
	for in, want := range cases {
		require.Equal(t, want, Quote(in), in)
	}
}

func TestEq(t *testing.T) {
	require.Equal(t, `resource_name = "projects/web"`, Eq("resource_name", "projects/web"))
	require.Equal(t, `change_set_id = "cs-1\"x"`, Eq("change_set_id", `cs-1"x`))
}

func TestEnum(t *testing.T) {
	require.Equal(t, `status = OPEN`, Enum("status", "OPEN"))
	require.Equal(t, `type = SSH_KEY`, Enum("type", "SSH_KEY"))
	require.Equal(t, `status = "OPEN OR uid = x"`, Enum("status", "OPEN OR uid = x"), "a non-enum value is quoted")
}

func TestLabel(t *testing.T) {
	require.Equal(t, `labels.region = "us-east-1"`, Label("region", "us-east-1"))
	require.Equal(t, `labels."app.kubernetes.io/name" = "web"`, Label("app.kubernetes.io/name", "web"))
}

func TestAnd(t *testing.T) {
	require.Equal(t, "", And())
	require.Equal(t, "a", And("", "a", ""))
	require.Equal(t, "a AND b", And("a", "b"))
}

func TestAnyOf(t *testing.T) {
	require.Equal(t, "", AnyOf("uid", nil))
	require.Equal(t, `uid = "env-a"`, AnyOf("uid", []string{"env-a"}))
	require.Equal(t, `(uid = "env-a" OR uid = "o\"neil")`, AnyOf("uid", []string{"env-a", `o"neil`}))
}
