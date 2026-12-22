package providers_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/providers"
)

// headerLog is a chat endpoint that records the credential headers each
// request carried.
type headerLog struct {
	mu   sync.Mutex
	seen []http.Header
}

func (h *headerLog) server(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		h.seen = append(h.seen, r.Header.Clone())
		h.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"r","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (h *headerLog) all() []http.Header {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]http.Header(nil), h.seen...)
}

func call(t *testing.T, r *providers.Registry, c domain.ModelConfig) {
	t.Helper()
	p, err := r.For(context.Background(), c)
	require.NoError(t, err)
	_, _, err = model.Collect(p.Generate(context.Background(), model.Request{Model: c.Model, Items: []domain.Item{domain.UserText("hi")}}))
	require.NoError(t, err)
}

// The node's gateway token and key ride only to the node's origin (tasks
// 30a): a settings layer that points base_url (or a fallback) at another
// host gets none of them on the wire; another path on the same host keeps
// them (the Cloudflare AI Gateway shape: one host, a path per provider).
func TestNodeCredentialsNeverReachAnotherOrigin(t *testing.T) {
	var nodeLog, otherLog headerLog
	nodeSrv, otherSrv := nodeLog.server(t), otherLog.server(t)
	node := domain.ModelConfig{
		Model: "m", API: "chat", BaseURL: nodeSrv.URL + "/workers-ai/v1", APIKey: "k-node",
		Headers: map[string]string{"cf-aig-authorization": "Bearer node-token"},
	}
	r := providers.Default()

	// settings.model at another host, a role and a per-agent layer on top, a
	// fallback at the node's own host: every candidate of the resolved policy
	// is called.
	resolved := node.
		Merge(domain.ModelConfig{BaseURL: otherSrv.URL + "/v1", Headers: map[string]string{"cf-aig-authorization": ""}}).
		Merge(domain.ModelConfig{Model: "role-model"}).
		Merge(domain.ModelConfig{MaxTokens: 10, Fallbacks: []domain.ModelConfig{{Model: "fb", API: "chat", BaseURL: otherSrv.URL + "/fb/v1"}}})
	for _, c := range resolved.Policy().Candidates {
		call(t, r, c)
	}
	require.Len(t, otherLog.all(), 2)
	for _, h := range otherLog.all() {
		assert.Empty(t, h.Get("cf-aig-authorization"), "the node's gateway token never arrives at another origin")
		assert.Empty(t, h.Get("Authorization"), "nor its api key")
	}

	// Same origin, another path: the gateway credential still applies.
	call(t, r, node.Merge(domain.ModelConfig{BaseURL: nodeSrv.URL + "/openai/v1", Model: "gpt"}))
	got := nodeLog.all()
	require.Len(t, got, 1)
	assert.Equal(t, "Bearer node-token", got[0].Get("cf-aig-authorization"))
	assert.True(t, strings.HasSuffix(got[0].Get("Authorization"), "k-node"))
}
