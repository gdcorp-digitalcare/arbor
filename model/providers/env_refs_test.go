package providers_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/providers"
	"github.com/loaapp/arbor/secrets"
)

type countedEnv struct {
	vars  map[string]string
	reads []string
}

func (e *countedEnv) lookup(n string) (string, bool) {
	e.reads = append(e.reads, n)
	v, ok := e.vars[n]
	return v, ok
}

// A provider's api_key, base_url and headers read a process variable only
// when the node lists it: an unlisted or a reserved name is refused before
// the process is asked, and no client is built.
func TestAProviderConfigReadsOnlyTheVariablesTheNodeLists(t *testing.T) {
	env := &countedEnv{vars: map[string]string{"GW_KEY": "gw-value", "ARBOR_SECRET": "token-secret", "OTHER": "other-value", "AWS_SECRET_ACCESS_KEY": "aws-value"}}
	pol, err := domain.NewEnvRefPolicy("GW_KEY", "")
	require.NoError(t, err)
	r := providers.New()
	r.Secrets = secrets.Env{Policy: pol, Lookup: env.lookup}
	built := 0
	r.Register("mine", func(ep model.Endpoint) (model.Provider, error) { built++; return fake{ep}, nil })
	ctx := context.Background()
	in := domain.SecretContext{App: "support"}

	p, err := r.ForIn(ctx, in, domain.ModelConfig{Model: "a", API: "mine", BaseURL: "https://x/${GW_KEY}", APIKey: "secret:GW_KEY", Headers: map[string]string{"x-k": "Bearer ${GW_KEY}"}})
	require.NoError(t, err)
	assert.Equal(t, "gw-value", p.(fake).ep.APIKey)
	assert.Equal(t, "https://x/gw-value", p.(fake).ep.BaseURL)
	assert.Equal(t, "Bearer gw-value", p.(fake).ep.Headers["x-k"])

	built, env.reads = 0, nil
	refuse := func(c domain.ModelConfig, what string) {
		_, err := r.ForIn(ctx, in, c)
		require.Error(t, err, what)
		assert.Contains(t, err.Error(), "--env-refs", "%s: %v", what, err)
		for _, secret := range []string{"other-value", "token-secret", "aws-value"} {
			assert.NotContains(t, err.Error(), secret)
		}
	}
	for _, name := range []string{"OTHER", "ARBOR_SECRET", "AWS_SECRET_ACCESS_KEY"} {
		base := domain.ModelConfig{Model: "a", API: "mine", BaseURL: "https://x"}
		c := base
		c.APIKey = "${" + name + "}"
		refuse(c, "api_key ${}")
		c = base
		c.APIKey = "secret:" + name
		refuse(c, "api_key secret:")
		c = base
		c.BaseURL = "https://x/${" + name + "}"
		refuse(c, "base_url")
		c = base
		c.Headers = map[string]string{"x-k": "Bearer ${" + name + "}"}
		refuse(c, "header ${}")
		c = base
		c.Headers = map[string]string{"x-k": "secret:" + name}
		refuse(c, "header secret:")
	}
	assert.Zero(t, built, "no client was built")
	assert.Empty(t, env.reads, "the process was never asked")
}
