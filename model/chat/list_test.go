package chat_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/chat"
)

// ListModels reads GET {base_url}/models (data[].id) with the key and the
// endpoint's headers as a request sends them; a 404 is "cannot list".
func TestListModels(t *testing.T) {
	var seen *http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Clone(context.Background())
		if r.URL.Path != "/gw/v1/models" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"@cf/qwen/qwen3-30b","object":"model"},{"id":"@cf/meta/llama-3.3"}]}`))
	}))
	t.Cleanup(srv.Close)

	ids, err := chat.ListModels(context.Background(), model.Endpoint{BaseURL: srv.URL + "/gw/v1/", APIKey: "k1", Headers: map[string]string{"cf-aig-authorization": "Bearer t"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"@cf/qwen/qwen3-30b", "@cf/meta/llama-3.3"}, ids)
	assert.Equal(t, http.MethodGet, seen.Method)
	assert.Equal(t, "Bearer k1", seen.Header.Get("Authorization"))
	assert.Equal(t, "Bearer t", seen.Header.Get("cf-aig-authorization"))

	_, err = chat.ListModels(context.Background(), model.Endpoint{BaseURL: srv.URL + "/elsewhere"})
	assert.True(t, domain.HasCode(err, model.CodeCannotList), "%v", err)
}
