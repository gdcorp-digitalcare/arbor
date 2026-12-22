package coding_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding"
)

// K-41's class (docs/configuration-model.md §5): an actor's override of one
// key of the coding section (actor.<name>.coding.<path>) leaves every other
// key of the app's section, and the other keys of the same map or struct.
func TestKeysSurvive_AnActorsCodingKeyKeepsTheAppsSection(t *testing.T) {
	var s domain.AppSettings
	require.NoError(t, json.Unmarshal([]byte(`{
	  "coding": {"check": {"go": "go vet", "ts": "tsc"}, "tool": {"patch": {"enabled": false}}, "sandbox": "seatbelt",
	             "repo": {"app": {"url": "https://example.com/r.git"}}, "keep": "48h", "browser": "on"},
	  "actor": {"coder": {"coding": {"check": {"go": "go build ./..."}}}, "other": {"coding": {"tool": {"patch": {"enabled": true}}}}}
	}`), &s))

	got, err := coding.ConfigOf(&s, "coder")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"go": "go build ./...", "ts": "tsc"}, got.Check, "one check overridden, the other kept")
	require.NotNil(t, got.PatchEnabled())
	assert.False(t, *got.PatchEnabled(), "the app's tool switch")
	assert.Equal(t, "seatbelt", got.Sandbox, "a key the actor may not override is the app's")
	assert.Equal(t, "https://example.com/r.git", got.Repos["app"].URL)
	assert.Equal(t, "on", got.Browser)
	assert.Equal(t, domain.Duration(48*60*60*1e9), got.Keep)

	got, err = coding.ConfigOf(&s, "other")
	require.NoError(t, err)
	require.NotNil(t, got.PatchEnabled())
	assert.True(t, *got.PatchEnabled(), "the actor's switch")
	assert.Equal(t, map[string]string{"go": "go vet", "ts": "tsc"}, got.Check, "the app's checks")
	assert.Equal(t, "seatbelt", got.Sandbox)

	got, err = coding.ConfigOf(&s, "nobody")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"go": "go vet", "ts": "tsc"}, got.Check)
}
