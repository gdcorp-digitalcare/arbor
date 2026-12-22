package providers_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/providers"
)

// A header value may name the calling app ({app}) and its partition
// ({partition}), resolved per call before the references: two apps on one
// node send two values and get two clients; a value with an environment
// reference beside the placeholder resolves both; a secret reference is
// never touched by a placeholder.
func TestAHeaderMayNameTheCallingApp(t *testing.T) {
	t.Setenv("ARBOR_TEST_TENANT", "acme")
	sec := &scopedSecrets{byIn: map[string]string{"|gw_token": "tok"}}
	r := providers.New()
	r.Secrets = sec
	built := 0
	r.Register("mine", func(ep model.Endpoint) (model.Provider, error) { built++; return fake{ep}, nil })
	c := domain.ModelConfig{Model: "a", API: "mine", BaseURL: "https://x", Headers: map[string]string{
		"x-loa-app": "{app}", "x-loa-scope": "${ARBOR_TEST_TENANT}/{app}/{partition}", "authorization": "secret:gw_token"}}
	ctx := context.Background()

	p, err := r.ForIn(ctx, domain.SecretContext{App: "support", Partition: "p-1"}, c)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"x-loa-app": "support", "x-loa-scope": "acme/support/p-1", "authorization": "tok"}, p.(fake).ep.Headers)
	q, err := r.ForIn(ctx, domain.SecretContext{App: "billing"}, c)
	require.NoError(t, err)
	assert.Equal(t, "billing", q.(fake).ep.Headers["x-loa-app"])
	assert.Equal(t, "acme/billing/", q.(fake).ep.Headers["x-loa-scope"], "no partition: empty")
	assert.Equal(t, 2, built, "two apps, two clients")
	_, err = r.ForIn(ctx, domain.SecretContext{App: "support", Partition: "p-1"}, c)
	require.NoError(t, err)
	assert.Equal(t, 2, built, "the same app's calls share its client")
}

// Where headers are validated, an unknown placeholder is refused naming
// the key, and so is a placeholder in a secret reference's name; braces
// that are not a placeholder ({"a":1}, ${NAME}) stand.
func TestHeaderPlaceholdersAreChecked(t *testing.T) {
	ok := domain.ModelConfig{Headers: map[string]string{"x-loa-app": "{app}", "x-part": "{partition}", "x-json": `{"a":1}`, "x-env": "${NAME}", "x-env-lower": "${home}"}}
	require.NoError(t, ok.Validate("model"))
	bad := domain.ModelConfig{Headers: map[string]string{"x-loa-app": "{tenant}"}}
	err := bad.Validate("model")
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"))
	assert.Equal(t, "model.headers.x-loa-app", domain.As(err).Details[0].Field)
	err = domain.ModelConfig{Headers: map[string]string{"authorization": "secret:token_{app}"}}.Validate("model")
	require.Error(t, err)
	assert.Equal(t, "model.headers.authorization", domain.As(err).Details[0].Field)
	err = domain.ModelConfig{Fallbacks: []domain.ModelConfig{{Model: "b", API: "chat", Headers: map[string]string{"x": "{who}"}}}}.Validate("model")
	require.Error(t, err)
	assert.Equal(t, "model.fallbacks[0].headers.x", domain.As(err).Details[0].Field)
}

// A provider's api_key, base_url and headers resolve nothing the node keeps
// for itself: a configuration that got there past the write's refusal is
// refused here, whatever the resolver would answer, and no client is built.
func TestAProviderConfigNeverResolvesTheNodesSecrets(t *testing.T) {
	sec := &scopedSecrets{byIn: map[string]string{"|fleet-key.active": "PRIVATE", "|coding-host-key": "PRIVATE", "|ok": "fine"}}
	r := providers.New()
	r.Secrets = sec
	built := 0
	r.Register("mine", func(ep model.Endpoint) (model.Provider, error) { built++; return fake{ep}, nil })
	ctx := context.Background()
	base := func() domain.ModelConfig {
		return domain.ModelConfig{Model: "a", API: "mine", BaseURL: "https://x", APIKey: "secret:ok", Headers: map[string]string{"x-gw": "secret:ok"}}
	}
	_, err := r.ForIn(ctx, domain.SecretContext{App: "support"}, base())
	require.NoError(t, err)
	built = 0
	for _, set := range []func(*domain.ModelConfig){
		func(c *domain.ModelConfig) { c.APIKey = "secret:fleet-key.active" },
		func(c *domain.ModelConfig) { c.APIKey = "secret:env/Fleet-Key.Active" },
		func(c *domain.ModelConfig) { c.BaseURL = "secret:coding-host-key" },
		func(c *domain.ModelConfig) { c.Headers["x-gw"] = "secret:app/coding-host-key" },
	} {
		c := base()
		set(&c)
		_, err := r.ForIn(ctx, domain.SecretContext{App: "support"}, c)
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "PRIVATE")
	}
	assert.Zero(t, built, "no client was built")
}

// A placeholder's value never makes a reference: a partition or an app that
// would turn a header into "secret:<name>" or "${NAME}" is refused, with the
// header's key, and neither the resolver nor the store behind it is asked.
func TestAPlaceholderNeverAssemblesAReference(t *testing.T) {
	t.Setenv("ARBOR_TEST_SENTINEL", "PRIVATE")
	sec := &scopedSecrets{byIn: map[string]string{"|fleet-key.active": "PRIVATE", "|HOME": "PRIVATE", "|x": "PRIVATE", "|ok": "fine"}}
	r := providers.New()
	r.Secrets = sec
	r.Register("mine", func(ep model.Endpoint) (model.Provider, error) { return fake{ep}, nil })
	ctx := context.Background()
	for _, tc := range []struct {
		name, header string
		in           domain.SecretContext
		want         string
	}{
		{"a braced reference from a partition", "${{partition}}", domain.SecretContext{App: "support", Partition: "ARBOR_TEST_SENTINEL"}, "${ARBOR_TEST_SENTINEL}"},
		{"a braced reference from an empty app", "${{app}ARBOR_TEST_SENTINEL}", domain.SecretContext{}, "${ARBOR_TEST_SENTINEL}"},
		{"a reference split across the template", "${" + "{partition}" + "}", domain.SecretContext{App: "support", Partition: "ARBOR_TEST_SENTINEL"}, "${ARBOR_TEST_SENTINEL}"},
		{"a partition that is a reserved reference", "{partition}", domain.SecretContext{App: "support", Partition: "secret:fleet-key.active"}, "secret:fleet-key.active"},
		{"a partition that reads the process environment", "{partition}", domain.SecretContext{App: "support", Partition: "secret:HOME"}, "secret:HOME"},
		{"an app named secret", "{app}:HOME", domain.SecretContext{App: "secret"}, "secret:HOME"},
		{"a partition that is a whole secret", "{partition}", domain.SecretContext{Partition: "secret:x"}, "secret:x"},
		{"nested braces", "{{partition}}", domain.SecretContext{Partition: "p"}, "{p}"},
		{"an ordinary reference beside a partition", "${ARBOR_TEST_SENTINEL}-{partition}", domain.SecretContext{Partition: "HOME"}, "PRIVATE-HOME"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := sec.reads()
			c := domain.ModelConfig{Model: "a", API: "mine", BaseURL: "https://x", Headers: map[string]string{"x-gw": tc.header}}
			p, err := r.ForIn(ctx, tc.in, c)
			require.NoError(t, err)
			assert.Equal(t, tc.want, p.(fake).ep.Headers["x-gw"], "what a placeholder contributes is data")
			assert.Equal(t, before, sec.reads(), "no secret was read for it")
		})
	}
}
