package gateway_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/gateway"
	"github.com/loaapp/arbor/model/price"
)

// scopedProviders is a registry that resolves in the call's context
// (providers.Registry.ForIn), recording each context it was asked in.
type scopedProviders struct {
	providers
	asked []domain.SecretContext
}

func (s *scopedProviders) ForIn(ctx context.Context, in domain.SecretContext, c domain.ModelConfig) (model.Provider, error) {
	s.asked = append(s.asked, in)
	return s.For(ctx, c)
}

// A request's credentials context (the session's app and partition)
// reaches the registry, so its references resolve in the chain's most
// specific scope; a registry with no ForIn is asked as before.
func TestTheRequestsCredentialsReachTheRegistry(t *testing.T) {
	h := newHarness(t)
	ps := &scopedProviders{providers: providers{"alpha": h.a}}
	h.gw = gateway.New(gateway.Config{Providers: ps, Breaker: h.breaker, Pricer: price.Null{}, Clock: h.timers, Timers: h.timers})
	h.a.plan = []step{{text: "ok"}}
	req := ask()
	req.Credentials = domain.SecretContext{App: "support", Partition: "acme"}
	r := h.run(context.Background(), domain.ModelConfig{Model: "alpha", API: "anthropic"}.Policy(), req)
	require.NoError(t, r.err)
	assert.Equal(t, []domain.SecretContext{{App: "support", Partition: "acme"}}, ps.asked)
}
