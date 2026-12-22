package responses_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/responses"
)

// ListModels reads GET {base_url}/models (data[].id) with the key as a
// bearer token; a 404 is "cannot list"; a refused key is auth.forbidden; a
// 5xx is unavailable and retryable.
func TestListModels(t *testing.T) {
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer sk" {
			http.NotFound(w, r)
			return
		}
		if status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"gpt-5"},{"id":"gpt-5-mini"}]}`))
	}))
	t.Cleanup(srv.Close)
	ep := model.Endpoint{BaseURL: srv.URL + "/v1", APIKey: "sk"}

	ids, err := responses.ListModels(context.Background(), ep)
	require.NoError(t, err)
	assert.Equal(t, []string{"gpt-5", "gpt-5-mini"}, ids)

	_, err = responses.ListModels(context.Background(), model.Endpoint{BaseURL: srv.URL + "/v1", APIKey: "other"})
	assert.True(t, domain.HasCode(err, model.CodeCannotList), "%v", err)

	status = http.StatusUnauthorized
	_, err = responses.ListModels(context.Background(), ep)
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
	status = http.StatusBadGateway
	_, err = responses.ListModels(context.Background(), ep)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	assert.True(t, domain.IsRetryable(err))
}
