package providers_test

import (
	"context"
	"os"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/providers"
)

// scopedSecrets is the node's chain as a test controls it: a value by
// app, the environment's under "".
type scopedSecrets struct {
	mu    sync.Mutex
	byIn  map[string]string
	asked int
}

// reads is how many references the resolver was asked.
func (s *scopedSecrets) reads() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.asked
}

func (s *scopedSecrets) Resolve(ctx context.Context, ref string) (string, error) {
	return s.ResolveIn(ctx, domain.SecretContext{}, ref)
}

func (s *scopedSecrets) ResolveIn(_ context.Context, in domain.SecretContext, ref string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked++
	if v, ok := s.byIn[in.App+"|"+ref]; ok {
		return v, nil
	}
	if v, ok := s.byIn["|"+ref]; ok {
		return v, nil
	}
	return "", domain.NotFound("secret", ref)
}

// ReadEnvRef is the node's list as a test of this package leaves it open: a
// "${NAME}" reads the process (the list is the secrets package's, and tested
// there and below in env_refs_test.go).
func (s *scopedSecrets) ReadEnvRef(name string) (string, bool, error) {
	v, ok := os.LookupEnv(name)
	return v, ok, nil
}

func (s *scopedSecrets) set(k, v string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.byIn[k] = v
}

// A provider's credential resolves through the chain in the app's
// context: one reference, the app's own key for one app and the
// environment's for another; a rotation reaches the next call with a
// client of its own. The cache key holds no secret.
func TestForInResolvesInTheCallsContext(t *testing.T) {
	sec := &scopedSecrets{byIn: map[string]string{"|anthropic_key": "env-key", "support|anthropic_key": "support-key"}}
	r := providers.New()
	r.Secrets = sec
	built := 0
	r.Register("mine", func(ep model.Endpoint) (model.Provider, error) { built++; return fake{ep}, nil })
	c := domain.ModelConfig{Model: "a", API: "mine", BaseURL: "https://x", APIKey: "secret:anthropic_key"}
	ctx := context.Background()

	p, err := r.ForIn(ctx, domain.SecretContext{App: "support", Partition: "acme"}, c)
	require.NoError(t, err)
	assert.Equal(t, "support-key", p.(fake).ep.APIKey)
	p, err = r.ForIn(ctx, domain.SecretContext{App: "billing"}, c)
	require.NoError(t, err)
	assert.Equal(t, "env-key", p.(fake).ep.APIKey)
	p, err = r.For(ctx, c)
	require.NoError(t, err)
	assert.Equal(t, "env-key", p.(fake).ep.APIKey, "For is the environment's scope")
	assert.Equal(t, 2, built, "the environment's key is one client")

	sec.set("support|anthropic_key", "support-key-2")
	p, err = r.ForIn(ctx, domain.SecretContext{App: "support"}, c)
	require.NoError(t, err)
	assert.Equal(t, "support-key-2", p.(fake).ep.APIKey, "a rotation reaches the next call")
	assert.Equal(t, 3, built)
}
