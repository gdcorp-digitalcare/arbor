package providers_test

import (
	"context"
	"iter"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/providers"
)

func TestDefaultRegistryKnowsTheThreeAPIs(t *testing.T) {
	r := providers.Default()
	for api, base := range map[string]string{"chat": "http://localhost:11434/v1", "responses": "https://api.openai.com/v1", "anthropic": "https://api.anthropic.com"} {
		p, err := r.For(context.Background(), domain.ModelConfig{Model: "m", API: api, BaseURL: base})
		require.NoError(t, err, api)
		assert.Equal(t, api, p.Name())
	}
	assert.ElementsMatch(t, []string{"anthropic", "chat", "responses"}, r.APIs())
}

// A candidate without an api is the Responses API, as it always was; the
// hosted APIs have a home when no base URL is given, a local server has not.
func TestDefaults(t *testing.T) {
	r := providers.Default()
	p, err := r.For(context.Background(), domain.ModelConfig{Model: "m"})
	require.NoError(t, err)
	assert.Equal(t, "responses", p.Name())

	_, err = r.For(context.Background(), domain.ModelConfig{Model: "m", API: "anthropic"})
	require.NoError(t, err)

	_, err = r.For(context.Background(), domain.ModelConfig{Model: "m", API: "chat"})
	require.Error(t, err, "Chat Completions has no default endpoint")
	assert.Equal(t, model.ClassInvalid, model.ClassOf(err))

	_, err = r.For(context.Background(), domain.ModelConfig{Model: "m", API: "grpc"})
	require.Error(t, err)
	assert.Equal(t, model.ClassInvalid, model.ClassOf(err))
}

type fake struct{ ep model.Endpoint }

func (fake) Name() string                     { return "mine" }
func (fake) Capabilities() model.Capabilities { return model.Capabilities{} }
func (fake) Generate(context.Context, model.Request) iter.Seq2[model.Event, error] {
	return func(func(model.Event, error) bool) {}
}

// One client per endpoint: the same endpoint serves many models and many
// agents; another credential or header is another client. Another
// API registers the same way the built-in ones are.
func TestClientsAreCachedPerEndpoint(t *testing.T) {
	built := 0
	r := providers.New()
	r.Register("mine", func(ep model.Endpoint) (model.Provider, error) {
		built++
		return fake{ep}, nil
	})
	base := domain.ModelConfig{Model: "a", API: "mine", BaseURL: "https://x", APIKey: "k1", Headers: map[string]string{"X-Gw": "1"}}
	p1, err := r.For(context.Background(), base)
	require.NoError(t, err)
	other := base
	other.Model, other.Reasoning = "b", "high"
	p2, err := r.For(context.Background(), other)
	require.NoError(t, err)
	assert.Equal(t, 1, built, "another model and other options on the same endpoint reuse the client")
	assert.Equal(t, p1, p2)
	assert.Equal(t, model.Endpoint{BaseURL: "https://x", APIKey: "k1", Headers: map[string]string{"X-Gw": "1"}}, p1.(fake).ep)

	rekeyed := base
	rekeyed.APIKey = "k2"
	_, err = r.For(context.Background(), rekeyed)
	require.NoError(t, err)
	reheaded := base
	reheaded.Headers = map[string]string{"X-Gw": "2"}
	_, err = r.For(context.Background(), reheaded)
	require.NoError(t, err)
	assert.Equal(t, 3, built)
}

// A candidate's api_key and header values may be a settings reference
// (docs/tasks.md §8a): "${NAME}" is resolved against the node's own
// environment, "secret:<ref>" through the registry's SecretResolver
// (secrets.Env by default). Resolution happens here, at the client's
// construction, never earlier.
func TestForResolvesSecretReferencesAtUse(t *testing.T) {
	t.Setenv("TEST_TOKEN", "env-resolved")
	t.Setenv("GW_TOKEN", "also-env-resolved")
	r := providers.New()
	r.Secrets = listedEnv(t, "TEST_TOKEN", "GW_TOKEN")
	r.Register("mine", func(ep model.Endpoint) (model.Provider, error) { return fake{ep}, nil })

	p, err := r.For(context.Background(), domain.ModelConfig{
		Model: "a", API: "mine", BaseURL: "https://x", APIKey: "${TEST_TOKEN}",
		Headers: map[string]string{"X-Gw": "secret:GW_TOKEN"},
	})
	require.NoError(t, err)
	assert.Equal(t, "env-resolved", p.(fake).ep.APIKey)
	assert.Equal(t, "also-env-resolved", p.(fake).ep.Headers["X-Gw"], "secrets.Env: secret:<ref> reads the environment variable named ref")

	_, err = r.For(context.Background(), domain.ModelConfig{Model: "b", API: "mine", BaseURL: "https://y", APIKey: "${NOT_SET_ANYWHERE}"})
	assert.Error(t, err, "an unresolvable env reference fails the call, not silently empties the key")
}

// base_url may itself carry a "${VAR}" reference, e.g. the Cloudflare AI
// Gateway's account id and gateway name baked into the path: resolved here,
// at the client's construction, the same as api_key and headers, and on the
// same node environment loadEnvFile would have populated from a .env file.
func TestForResolvesBaseURLReferenceAtUse(t *testing.T) {
	t.Setenv("CF_ACCOUNT_ID", "acct-123")
	t.Setenv("CF_AIG_GATEWAY", "my-gateway")
	r := providers.New()
	r.Secrets = listedEnv(t, "CF_ACCOUNT_ID", "CF_AIG_GATEWAY")
	r.Register("mine", func(ep model.Endpoint) (model.Provider, error) { return fake{ep}, nil })

	p, err := r.For(context.Background(), domain.ModelConfig{
		Model: "a", API: "mine",
		BaseURL: "https://gateway.ai.cloudflare.com/v1/${CF_ACCOUNT_ID}/${CF_AIG_GATEWAY}/anthropic",
	})
	require.NoError(t, err)
	assert.Equal(t, "https://gateway.ai.cloudflare.com/v1/acct-123/my-gateway/anthropic", p.(fake).ep.BaseURL)

	_, err = r.For(context.Background(), domain.ModelConfig{Model: "b", API: "mine", BaseURL: "https://x/${NOT_SET_ANYWHERE}"})
	assert.Error(t, err, "an unresolvable env reference in base_url fails the call, the same as api_key")
}

// fakeSecrets is a domain.SecretResolver a test controls directly, for
// another secret store in place of secrets.Env.
type fakeSecrets map[string]string

func (f fakeSecrets) Resolve(_ context.Context, ref string) (string, error) {
	v, ok := f[ref]
	if !ok {
		return "", domain.NotFound("secret", ref)
	}
	return v, nil
}

func TestForUsesTheRegistrysSecretResolver(t *testing.T) {
	r := providers.New()
	r.Secrets = fakeSecrets{"gw-token": "from-the-other-store"}
	r.Register("mine", func(ep model.Endpoint) (model.Provider, error) { return fake{ep}, nil })

	p, err := r.For(context.Background(), domain.ModelConfig{Model: "a", API: "mine", BaseURL: "https://x", APIKey: "secret:gw-token"})
	require.NoError(t, err)
	assert.Equal(t, "from-the-other-store", p.(fake).ep.APIKey)
}
