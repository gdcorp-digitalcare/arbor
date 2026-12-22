package domain

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseDefinitionURN(t *testing.T) {
	app, name, version, err := ParseDefinitionURN(DefinitionURN("care", "front", "1.2.0"))
	require.NoError(t, err)
	assert.Equal(t, "care", app)
	assert.Equal(t, "front", name)
	assert.Equal(t, "1.2.0", version, "the release's version")

	_, _, version, err = ParseDefinitionURN(DefinitionURN("care", "front", "0.1.0-dev.3"))
	require.NoError(t, err)
	assert.Equal(t, "0.1.0-dev.3", version)
	_, _, version, err = ParseDefinitionURN(DefinitionURN("care", "front", ""))
	require.NoError(t, err, "a session pinned to no release")
	assert.Equal(t, "", version)

	for _, bad := range []string{"", "care", "care:front", "care:front:1 0", "care:front:a/b", ":front:1", "care::1", "care:front:-1", "care:front:1:2"} {
		_, _, _, err := ParseDefinitionURN(bad)
		assert.Error(t, err, bad)
		assert.True(t, HasCode(err, "req.invalid"), bad)
	}
}
