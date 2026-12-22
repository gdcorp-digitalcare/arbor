package gateway_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model/gateway"
	"github.com/loaapp/arbor/model/price"
)

// The gateway tells the provider what the candidate's model accepts, from
// the pricer's profile when it has one; a model with none is sent nothing.
func TestTheProviderIsToldWhatTheModelAccepts(t *testing.T) {
	h := newHarness(t)
	s, err := price.ParseSheet([]byte(`
version: e1
models:
  - {provider: chat, match: gamma, efforts: [low, medium, xhigh], per_million: {input: 1, output: 2}}
`))
	require.NoError(t, err)
	h.gw = gateway.New(gateway.Config{Providers: providers{"alpha": h.a, "gamma": h.c}, Breaker: h.breaker,
		Pricer: price.Chain(s), Clock: h.timers, Timers: h.timers, Jitter: func() float64 { return 1 }})
	h.c.plan = []step{{text: "ok"}}
	h.a.plan = []step{{text: "ok"}}
	h.ok(domain.ModelConfig{Model: "gamma", API: "chat", BaseURL: "http://c/v1", Reasoning: "none"}.Policy())
	assert.Equal(t, []string{"low", "medium", "xhigh"}, h.c.request(0).Efforts)
	h.ok(domain.ModelConfig{Model: "alpha", API: "anthropic", BaseURL: "https://a"}.Policy())
	assert.Nil(t, h.a.request(0).Efforts)
}
