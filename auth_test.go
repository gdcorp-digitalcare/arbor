package arbor_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
)

// The local profile's edge: a loopback caller with no credentials is the
// operator when the node listens on loopback; the data dir holds a static
// token that works from anywhere; a JWT still works.
func TestLocalProfileAuth(t *testing.T) {
	dir := t.TempDir()
	a, err := arbor.Build(context.Background(), arbor.Config{Store: "sqlite", DataDir: dir, Listen: "127.0.0.1:0", Auth: "local,jwt", Secret: "s", NodeID: "n"})
	require.NoError(t, err)
	tokenPath := filepath.Join(dir, "arbor.token")
	tok, err := os.ReadFile(tokenPath)
	require.NoError(t, err, "the static token is created on first use")
	info, err := os.Stat(tokenPath)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	srv := httptest.NewServer(a.Handler) // the test client connects over loopback
	defer srv.Close()
	res, err := http.Get(srv.URL + "/v1/sessions")
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, res.StatusCode, "credential-less loopback caller is the operator")
	res.Body.Close()

	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/v1/sessions", nil)
	req.Header.Set("X-Forwarded-For", "10.0.0.9")
	res, err = http.DefaultClient.Do(req)
	require.NoError(t, err)
	assert.Equal(t, http.StatusUnauthorized, res.StatusCode, "a proxied request is anonymous")
	res.Body.Close()

	req, _ = http.NewRequest(http.MethodGet, srv.URL+"/v1/sessions", nil)
	req.Header.Set("X-Forwarded-For", "10.0.0.9")
	req.Header.Set("Authorization", "Bearer "+string(tok))
	res, err = http.DefaultClient.Do(req)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, res.StatusCode, "the static token works from anywhere")
	res.Body.Close()

	jwt, err := a.Issuer.MintUserToken(context.Background(), "ops", "service", nil, 3600e9)
	require.NoError(t, err)
	req, _ = http.NewRequest(http.MethodGet, srv.URL+"/v1/sessions", nil)
	req.Header.Set("X-Forwarded-For", "10.0.0.9")
	req.Header.Set("Authorization", "Bearer "+jwt)
	res, err = http.DefaultClient.Do(req)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, res.StatusCode, "Arbor's own tokens still work")
	res.Body.Close()

	// the cluster profile trusts nobody without a credential
	b, err := arbor.Build(context.Background(), arbor.Config{InMemory: true, Listen: ":8080", Secret: "s", NodeID: "n"})
	require.NoError(t, err)
	srv2 := httptest.NewServer(b.Handler)
	defer srv2.Close()
	res, err = http.Get(srv2.URL + "/v1/sessions")
	require.NoError(t, err)
	assert.Equal(t, http.StatusUnauthorized, res.StatusCode)
	res.Body.Close()

	_, err = arbor.Build(context.Background(), arbor.Config{InMemory: true, Auth: "carrier-pigeon", Secret: "s", NodeID: "n"})
	require.Error(t, err)
}
