package domain

import (
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The arbor tag's grammar (docs/configuration-model.md §5): what it reads,
// and every mistake it refuses.
func TestArborTagGrammar(t *testing.T) {
	good := map[string]arborTag{
		"":                         {},
		"scope=env":                {scopes: Scopes{LevelEnv}, hasScope: true},
		"scope=session|app|env":    {scopes: Scopes{LevelEnv, LevelApp, LevelSession}, hasScope: true},
		"scope=env|actor,live":     {scopes: Scopes{LevelEnv, LevelActor}, hasScope: true, live: true},
		"secret":                   {secret: true},
		"required,secret":          {required: true, secret: true},
		"host":                     {host: true},
		"live, doc=the next, then": {live: true, doc: "the next, then"},
	}
	for tag, want := range good {
		got, err := parseArborTag(tag)
		require.NoError(t, err, tag)
		assert.Equal(t, want, got, tag)
	}
	bad := map[string]string{
		"scope=":              "an empty scope",
		"scope":               "a scope with no levels",
		"scope=env|":          "an empty level",
		"scope=tenant":        "an unknown level",
		"scope=env|env":       "a level twice",
		"scope=env,scope=app": "a fact twice",
		"pinned":              "an unknown fact",
		"live=yes":            "a flag with a value",
		"live,,secret":        "an empty fact",
		"doc=":                "a doc with no text",
	}
	for tag, why := range bad {
		_, err := parseArborTag(tag)
		assert.Error(t, err, why)
	}
}

// A field with no arbor tag, or a tag the grammar refuses, fails the walk:
// every struct the walk reaches says where its keys may be set.
func TestTheWalkRefusesAnUntaggedOrMistaggedField(t *testing.T) {
	type inner struct {
		A string `json:"a"`
	}
	type untagged struct {
		In inner `json:"in" arbor:"scope=env"`
	}
	_, err := walkSettingsType(reflect.TypeOf(untagged{}))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "in.a")

	type mistagged struct {
		X string `json:"x" arbor:"scope=everywhere"`
	}
	_, err = walkSettingsType(reflect.TypeOf(mistagged{}))
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "everywhere"))
}

// The walk over AppSettings runs: every field of the configuration is tagged
// and every tag parses (a panic here is a test failure, never a node's).
func TestTheConfigurationWalks(t *testing.T) {
	fields, err := walkSettingsType(reflect.TypeOf(AppSettings{}))
	require.NoError(t, err)
	require.NotEmpty(t, fields)
	require.NotPanics(t, func() { KernelSettings().Fields() })
}
