package catalog

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The environment document and the overrides refuse a key whose scopes allow
// neither env nor app (an actor's or a session's alone); no key of today's
// configuration is one, so the policy is a stand-in that makes app.caps a
// session's key only.
func TestDocumentsRefuseALevelTheyMayNotCarry(t *testing.T) {
	policy := func(key string) (domain.Policy, bool) {
		if key == "app.caps" {
			return domain.Policy{Scopes: domain.Scopes{domain.LevelSession}}, true
		}
		return domain.KernelSettings().KeyPolicy(key)
	}
	doc := json.RawMessage(`{"app":{"caps":[{"counter":"steps","scope":"session","thresholds":[{"at":1,"action":"stop"}]}],"budget":{"soft_pct":70}},"model":{"fast":{"model":"m"}}}`)
	for _, kind := range []SettingsKind{SettingsEnvironment, SettingsOverrides} {
		err := checkDocScopes(kind, doc, policy, nil)
		require.Error(t, err, kind)
		assert.Equal(t, domain.CodeInvalidParams, domain.CodeOf(err))
		d := domain.As(err).Details
		require.Len(t, d, 1, "the environment's model keys are the %s document's to carry", kind)
		assert.Equal(t, "app.caps", d[0].Field)
		assert.Equal(t, CodeScope, d[0].Code)
		assert.Equal(t, "session", d[0].Value)
	}
	require.NoError(t, CheckSettingsDocScopes(nil, SettingsEnvironment, doc), "today app.caps is an app key")
	require.NoError(t, CheckSettingsDocScopes(nil, SettingsOverrides, doc))
	require.Error(t, CheckSettingsDocScopes(nil, SettingsDefaults, doc), "the model role is the environment's")
}
