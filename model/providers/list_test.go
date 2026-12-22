package providers_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/providers"
)

// The registry lists an endpoint's models through its API's lister, with
// the config's references resolved as a call resolves them; an API with no
// lister cannot list.
func TestRegistryListModels(t *testing.T) {
	t.Setenv("P1_GW_TOKEN", "resolved")
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("cf-aig-authorization")
		_, _ = w.Write([]byte(`{"data":[{"id":"m1"}]}`))
	}))
	t.Cleanup(srv.Close)
	r := providers.Default()
	r.Secrets = listedEnv(t, "P1_GW_TOKEN")
	ids, err := r.ListModels(context.Background(), domain.ModelConfig{API: "chat", BaseURL: srv.URL, Headers: map[string]string{"cf-aig-authorization": "Bearer ${P1_GW_TOKEN}"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"m1"}, ids)
	assert.Equal(t, "Bearer resolved", auth)

	r.Register("mine", func(model.Endpoint) (model.Provider, error) { return nil, nil })
	_, err = r.ListModels(context.Background(), domain.ModelConfig{API: "mine", BaseURL: srv.URL})
	assert.True(t, domain.HasCode(err, model.CodeCannotList), "%v", err)
}
