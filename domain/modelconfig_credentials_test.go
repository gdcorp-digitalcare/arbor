package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

// Credentials are scoped to an origin (tasks 30a, model.md §17.1): an api_key
// or header a lower layer set rides on to a layer above only while the
// effective base URL keeps the same scheme, host and port. A layer that
// points the config at another origin starts with no inherited credentials,
// so a settings author cannot point base_url at a host they control and
// receive the node's gateway token.
func TestMergeDropsInheritedCredentialsAcrossOrigins(t *testing.T) {
	node := domain.ModelConfig{
		Model: "qwen", API: "chat", BaseURL: "https://gw.example.com/v1/acct/gw/workers-ai/v1",
		APIKey: "k-node", Headers: map[string]string{"cf-aig-authorization": "Bearer node"},
	}

	other := node.Merge(domain.ModelConfig{BaseURL: "http://127.0.0.1:8080/v1"})
	assert.Empty(t, other.APIKey, "the node's key never reaches another host")
	assert.Empty(t, other.Headers, "the node's headers never reach another host")
	assert.Equal(t, "qwen", other.Model, "non-credential fields still inherit")

	own := node.Merge(domain.ModelConfig{BaseURL: "https://evil.example.net/v1", Headers: map[string]string{"X-Own": "mine"}})
	assert.Equal(t, map[string]string{"X-Own": "mine"}, own.Headers, "a layer's own headers apply to its own origin")

	samePath := node.Merge(domain.ModelConfig{API: "anthropic", BaseURL: "https://gw.example.com/v1/acct/gw/anthropic"})
	assert.Equal(t, "k-node", samePath.APIKey, "same origin, another path: the gateway's credentials still apply")
	assert.Equal(t, "Bearer node", samePath.Headers["cf-aig-authorization"])

	port := node.Merge(domain.ModelConfig{BaseURL: "https://gw.example.com:8443/v1"})
	assert.Empty(t, port.Headers, "another port is another origin")
	scheme := node.Merge(domain.ModelConfig{BaseURL: "http://gw.example.com/v1"})
	assert.Empty(t, scheme.Headers, "another scheme is another origin")
	explicit := node.Merge(domain.ModelConfig{BaseURL: "https://GW.example.com:443/other"})
	assert.Equal(t, "k-node", explicit.APIKey, "host case and the default port do not make another origin")

	// No base_url, but another API whose home is elsewhere: the effective URL
	// moved, so the credentials do not follow.
	openai := domain.ModelConfig{Model: "gpt", API: "responses", APIKey: "sk-openai"}
	moved := openai.Merge(domain.ModelConfig{API: "anthropic", Model: "claude"})
	assert.Empty(t, moved.APIKey, "an OpenAI key never goes to the Anthropic API's home")
	stayed := openai.Merge(domain.ModelConfig{Model: "gpt-mini"})
	assert.Equal(t, "sk-openai", stayed.APIKey)

	// A reference in the authority compares as written.
	ref := domain.ModelConfig{BaseURL: "${GW_BASE}/v1", APIKey: "k"}
	assert.Equal(t, "k", ref.Merge(domain.ModelConfig{BaseURL: "${GW_BASE}/v2"}).APIKey)
	assert.Empty(t, ref.Merge(domain.ModelConfig{BaseURL: "${OTHER_BASE}/v1"}).APIKey)
}

// A header set to "" in a layer removes the inherited header (case-blind,
// as HTTP header names are) instead of sending it empty.
func TestMergeEmptyHeaderRemovesInherited(t *testing.T) {
	node := domain.ModelConfig{BaseURL: "https://gw.example.com/v1", Headers: map[string]string{"Cf-Aig-Authorization": "Bearer node", "X-Keep": "1"}}
	got := node.Merge(domain.ModelConfig{Headers: map[string]string{"cf-aig-authorization": ""}})
	assert.Equal(t, map[string]string{"X-Keep": "1"}, got.Headers)

	replaced := node.Merge(domain.ModelConfig{Headers: map[string]string{"cf-aig-authorization": "Bearer app"}})
	assert.Equal(t, map[string]string{"cf-aig-authorization": "Bearer app", "X-Keep": "1"}, replaced.Headers, "one header, not two spellings")

	gone := node.Merge(domain.ModelConfig{Headers: map[string]string{"Cf-Aig-Authorization": "", "X-Keep": ""}})
	assert.Empty(t, gone.Headers)
}

// Fallbacks inherit no credentials from the primary or any outer layer: a
// fallback is its own endpoint (Policy). An empty header in a fallback is
// dropped, not sent.
func TestPolicyFallbacksCarryOnlyTheirOwnCredentials(t *testing.T) {
	cfg := domain.ModelConfig{
		Model: "qwen", API: "chat", BaseURL: "https://gw.example.com/v1", APIKey: "k-node",
		Headers: map[string]string{"cf-aig-authorization": "Bearer node"},
		Fallbacks: []domain.ModelConfig{
			{Model: "local", API: "chat", BaseURL: "http://127.0.0.1:8080/v1", Headers: map[string]string{"X-Drop": ""}},
			{Model: "haiku", API: "anthropic", BaseURL: "https://gw.example.com/anthropic", Headers: map[string]string{"cf-aig-authorization": "Bearer fb"}},
		},
	}
	p := cfg.Policy()
	assert.Empty(t, p.Candidates[1].APIKey)
	assert.Empty(t, p.Candidates[1].Headers)
	assert.Empty(t, p.Candidates[2].APIKey)
	assert.Equal(t, map[string]string{"cf-aig-authorization": "Bearer fb"}, p.Candidates[2].Headers)
}

// A base_url written to look like the node's host while resolving to
// another must not keep the node's credentials: userinfo before the real
// host, a backslash a lenient client reads as a slash, a look-alike suffix.
func TestMergeIsNotFooledByALookAlikeHost(t *testing.T) {
	node := domain.ModelConfig{
		Model: "qwen", API: "chat", BaseURL: "https://gw.example.com/v1",
		APIKey: "k-node", Headers: map[string]string{"cf-aig-authorization": "Bearer node"},
	}
	for name, base := range map[string]string{
		"userinfo":  "https://gw.example.com@evil.example.net/v1",
		"userpass":  "https://gw.example.com:443@evil.example.net/v1",
		"backslash": `https://evil.example.net\@gw.example.com/v1`,
		"suffix":    "https://gw.example.com.evil.example.net/v1",
		"prefix":    "https://evil-gw.example.com/v1",
	} {
		got := node.Merge(domain.ModelConfig{BaseURL: base})
		assert.Empty(t, got.APIKey, name)
		assert.Empty(t, got.Headers, name)
	}
}
