package anthropic_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/anthropic"
)

// ListModels reads GET {base_url}/v1/models (data[].id) page by page, with
// the key as x-api-key, the version header and the endpoint's headers; a
// base URL that already ends in /v1 is the same endpoint; a 404 is
// "cannot list".
func TestListModels(t *testing.T) {
	var pages []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Header.Get("x-api-key") != "sk-ant" || r.Header.Get("anthropic-version") == "" || r.Header.Get("x-gw") != "1" {
			http.NotFound(w, r)
			return
		}
		pages = append(pages, r.URL.Query().Get("after_id"))
		if r.URL.Query().Get("after_id") == "" {
			_, _ = w.Write([]byte(`{"data":[{"id":"claude-opus-5-5","type":"model"}],"has_more":true,"last_id":"claude-opus-5-5"}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"claude-sonnet-5-5"}],"has_more":false,"last_id":"claude-sonnet-5-5"}`))
	}))
	t.Cleanup(srv.Close)

	for _, base := range []string{srv.URL, srv.URL + "/v1"} {
		pages = nil
		ids, err := anthropic.ListModels(context.Background(), model.Endpoint{BaseURL: base, APIKey: "sk-ant", Headers: map[string]string{"x-gw": "1"}})
		require.NoError(t, err, base)
		assert.Equal(t, []string{"claude-opus-5-5", "claude-sonnet-5-5"}, ids)
		assert.Equal(t, []string{"", "claude-opus-5-5"}, pages)
	}

	_, err := anthropic.ListModels(context.Background(), model.Endpoint{BaseURL: srv.URL, APIKey: "sk-ant"})
	assert.True(t, domain.HasCode(err, model.CodeCannotList), "%v", err)
}
