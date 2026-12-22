package arbor_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
)

func muxGet(t *testing.T, h http.Handler, path string) (int, string, http.Header) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	body, _ := io.ReadAll(rec.Result().Body)
	return rec.Code, string(body), rec.Header()
}

// The node's listener: exactly / redirects to the console, the console, the
// API and the health probe answer at their paths, any other path is the
// API's 404 envelope, and the paths Arbor served before the API moved to the
// root (/arbor/...) are not found: no legacy redirects.
func TestTheNodesListener(t *testing.T) {
	a, err := arbor.New(context.Background(), arbor.Config{InMemory: true, Behavior: "echo", Secret: "test", NodeID: "mux"})
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = a.Stores.Close(context.Background())
		_ = a.Telemetry.Shutdown(context.Background())
	})
	code, _, hdr := muxGet(t, a.Handler, "/")
	assert.Equal(t, http.StatusFound, code)
	assert.Equal(t, "/ui/", hdr.Get("Location"))
	for _, p := range []string{"/ui/", "/ui/sessions", "/v1/capabilities", "/healthz"} {
		code, body, _ := muxGet(t, a.Handler, p)
		assert.Equal(t, http.StatusOK, code, "%s: %s", p, body)
	}
	for _, p := range []string{"/arbor/v2/capabilities", "/arbor/ui/", "/arbor", "/arbor/", "/arbor/healthz", "/v2/capabilities", "/api/game/x", "/elsewhere"} {
		code, body, _ := muxGet(t, a.Handler, p)
		assert.Equal(t, http.StatusNotFound, code, p)
		assert.Contains(t, body, `"code"`, "%s: the API's envelope", p)
	}
}
