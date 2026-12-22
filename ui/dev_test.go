package ui_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/ui"
)

// In development the node proxies /ui/ to Vite, so the page hot-reloads on
// the node's own origin; when Vite is down the page says so.
func TestDevProxyForwardsToViteOnTheNodesOrigin(t *testing.T) {
	var seenPath, seenHost string
	vite := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPath, seenHost = r.URL.Path, r.Host
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<!doctype html>vite"))
	}))
	defer vite.Close()
	h, err := ui.DevProxy(vite.URL, nil)
	require.NoError(t, err)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://node:8787/ui/sessions/abc/chat", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "/ui/sessions/abc/chat", seenPath, "paths pass through: Vite's base is /ui/")
	assert.Equal(t, vite.Listener.Addr().String(), seenHost, "the host header is Vite's, for its allowed-hosts check")
	assert.Contains(t, rec.Body.String(), "vite")

	vite.Close()
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://node:8787/ui/", nil))
	assert.Equal(t, http.StatusBadGateway, rec.Code)
	assert.Contains(t, rec.Body.String(), "make web-dev")
}
