package arbor_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
)

// --cors-origins at the root (F1): a bad origin, or the wildcard off a
// development node, refuses the build; a listed origin reaches the node's
// listener through the API handler.
func TestBuildRefusesBadCORSOrigins(t *testing.T) {
	for name, cfg := range map[string]arbor.Config{
		"the wildcard off a dev node": {InMemory: true, Behavior: "echo", CORSOrigins: []string{"*"}},
		"a path":                      {InMemory: true, Behavior: "echo", CORSOrigins: []string{"https://app.example.com/x"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := arbor.Build(context.Background(), cfg)
			require.Error(t, err)
			assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
		})
	}
}

func TestTheNodeAnswersAListedOrigin(t *testing.T) {
	a := arbortest.BootApp(t, arbor.Config{InMemory: true, Secret: "test-secret", NodeID: "cors", Behavior: "echo",
		CORSOrigins: []string{"https://app.example.com"}})
	req := httptest.NewRequest(http.MethodOptions, "/v1/apps", nil)
	req.Header.Set("Origin", "https://app.example.com")
	req.Header.Set("Access-Control-Request-Method", "GET")
	rec := httptest.NewRecorder()
	a.Handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusNoContent, rec.Code)
	assert.Equal(t, "https://app.example.com", rec.Header().Get("Access-Control-Allow-Origin"))

	dev := arbortest.BootApp(t, arbor.Config{InMemory: true, Secret: "test-secret", NodeID: "cors-dev", Behavior: "echo", Dev: true, CORSOrigins: []string{"*"}})
	rec = httptest.NewRecorder()
	dev.Handler.ServeHTTP(rec, req)
	assert.Equal(t, "*", rec.Header().Get("Access-Control-Allow-Origin"))
}
