package coding

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/secrets"
)

// coding.env values resolve at each command through the engine's Secrets: a
// process variable only when the node lists it; the process is never asked
// for an unlisted or a reserved one.
func TestCodingEnvReadsOnlyTheVariablesTheNodeLists(t *testing.T) {
	var reads []string
	pol, err := domain.NewEnvRefPolicy("LISTED_TOKEN", "")
	require.NoError(t, err)
	env := secrets.Env{Policy: pol, Lookup: func(n string) (string, bool) { reads = append(reads, n); return "value-of-" + n, true }}
	m := &Module{d: Deps{Secrets: func(ctx context.Context, in domain.SecretContext, ref string) (string, error) {
		return secrets.ResolveRef(ctx, env, in, ref)
	}}}
	c := m.engineConfig(Workspace{Actor: "ws1", App: "fixer", Policy: mustJSON(Policy{Env: map[string]string{"A": "${LISTED_TOKEN}"}})}, nil)
	require.NotNil(t, c.Secrets)
	v, err := c.Secrets(context.Background(), "${LISTED_TOKEN}")
	require.NoError(t, err)
	assert.Equal(t, "value-of-LISTED_TOKEN", v)
	reads = nil
	for _, ref := range []string{"${UNLISTED_TOKEN}", "${ARBOR_SECRET}", "${GCP_PROJECT}", "secret:UNLISTED_TOKEN", "secret:AWS_ACCESS_KEY_ID"} {
		v, err := c.Secrets(context.Background(), ref)
		require.Error(t, err, ref)
		assert.Empty(t, v)
	}
	assert.Empty(t, reads)
}
