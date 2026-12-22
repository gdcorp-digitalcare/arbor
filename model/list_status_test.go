package model

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/loaapp/arbor/domain"
	"github.com/stretchr/testify/assert"
)

// An endpoint with no models route, or one whose route takes no GET (a
// gateway in front of Workers AI answers 405), cannot list its models; the
// refresh keeps the ids the operator typed instead of failing.
func TestAnEndpointThatCannotListIsSaidSo(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
		_, err := ListOpenAIModels(context.Background(), Endpoint{BaseURL: srv.URL, HTTPClient: srv.Client()})
		srv.Close()
		assert.True(t, domain.HasCode(err, CodeCannotList), "HTTP %d: %v", status, err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }))
	defer srv.Close()
	_, err := ListOpenAIModels(context.Background(), Endpoint{BaseURL: srv.URL, HTTPClient: srv.Client()})
	assert.False(t, domain.HasCode(err, CodeCannotList), "a 502 is unavailable, not cannot-list: %v", err)
}
