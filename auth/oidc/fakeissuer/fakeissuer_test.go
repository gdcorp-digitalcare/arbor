package fakeissuer_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/auth/oidc/fakeissuer"
)

const iss = "https://id.example.test/t/0b6e1c3a-1d2e-4f5a-8b7c-9d0e1f2a3b4c"

func get(t *testing.T, f *fakeissuer.Issuer, path string) *http.Response {
	t.Helper()
	resp, err := f.Client().Get(iss + path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func TestDiscoveryNamesTheKeySetAndTheTokenEndpoint(t *testing.T) {
	f := fakeissuer.New(iss, "s")
	var doc map[string]any
	require.NoError(t, json.NewDecoder(get(t, f, fakeissuer.DiscoveryPath).Body).Decode(&doc))
	assert.Equal(t, iss, doc["issuer"])
	assert.Equal(t, iss+"/jwks", doc["jwks_uri"])
	assert.Equal(t, iss+"/token", doc["token_endpoint"])
	assert.Equal(t, 1, f.Fetches(fakeissuer.Discovery))
}

func TestTheTokenEndpointRefusesAGet(t *testing.T) {
	f := fakeissuer.New(iss, "s")
	assert.Equal(t, http.StatusMethodNotAllowed, get(t, f, fakeissuer.TokenPath).StatusCode)
}

func TestTheKeysComeFromTheSeedAndTheirKidsAreThumbprints(t *testing.T) {
	a, b, c := fakeissuer.New(iss, "one"), fakeissuer.New(iss, "one"), fakeissuer.New(iss, "two")
	assert.Equal(t, a.Kids(), b.Kids())
	assert.NotEqual(t, a.Kids(), c.Kids())
	var set jose.JSONWebKeySet
	require.NoError(t, json.NewDecoder(get(t, a, fakeissuer.KeysPath).Body).Decode(&set))
	require.Len(t, set.Keys, 2)
	for _, k := range set.Keys {
		assert.True(t, k.IsPublic(), "the set holds public keys only")
		assert.Equal(t, "sig", k.Use)
	}
}

func TestATokenVerifiesWithTheSetsKey(t *testing.T) {
	f := fakeissuer.New(iss, "s")
	tok, err := f.Mint(map[string]any{"iss": iss, "sub": "user:1"})
	require.NoError(t, err)
	jws, err := jose.ParseSignedCompact(tok, []jose.SignatureAlgorithm{jose.ES256})
	require.NoError(t, err)
	var set jose.JSONWebKeySet
	require.NoError(t, json.NewDecoder(get(t, f, fakeissuer.KeysPath).Body).Decode(&set))
	keys := set.Key(jws.Signatures[0].Header.KeyID)
	require.Len(t, keys, 1)
	_, err = jws.Verify(keys[0].Key)
	assert.NoError(t, err)
}

func TestDownIsATransportFailure(t *testing.T) {
	f := fakeissuer.New(iss, "s")
	f.Down(true)
	_, err := f.Client().Get(iss + fakeissuer.KeysPath)
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "down"))
	assert.Equal(t, 0, f.Fetches(fakeissuer.Keys))
}

// Served over a socket (httptest, as the node's end-to-end tests reach
// it), the fake answers its endpoints under the issuer URL's path, and
// while down it drops the connection, as an issuer that cannot be reached.
func TestServedOverASocketTheFakeAnswersAndGoesDown(t *testing.T) {
	srv := httptest.NewUnstartedServer(nil)
	issuer := "http://" + srv.Listener.Addr().String() + "/t/0b6e1c3a-1d2e-4f5a-8b7c-9d0e1f2a3b4c"
	f := fakeissuer.New(issuer, "s")
	srv.Config.Handler = f
	srv.Start()
	t.Cleanup(srv.Close)

	resp, err := srv.Client().Get(issuer + fakeissuer.DiscoveryPath)
	require.NoError(t, err)
	var doc map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&doc))
	_ = resp.Body.Close()
	assert.Equal(t, issuer, doc["issuer"])
	resp, err = srv.Client().Get(issuer + fakeissuer.KeysPath)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, 1, f.Fetches(fakeissuer.Keys))
	resp, err = srv.Client().Get("http://" + srv.Listener.Addr().String() + "/elsewhere/jwks")
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusNotFound, resp.StatusCode, "a path outside the issuer's")

	f.Down(true)
	_, err = srv.Client().Get(issuer + fakeissuer.KeysPath)
	assert.Error(t, err, "down: the connection is dropped")
	assert.Equal(t, 1, f.Fetches(fakeissuer.Keys))
	f.Down(false)
	resp, err = srv.Client().Get(issuer + fakeissuer.KeysPath)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

// Over a socket the gate holds a request too, and a held request whose
// client gave up (its connection closed) is signalled on Abandoned: how
// a test sees a fetch the node cancelled.
func TestOverASocketTheGateHoldsAndSignalsAnAbandonedRequest(t *testing.T) {
	srv := httptest.NewUnstartedServer(nil)
	issuer := "http://" + srv.Listener.Addr().String() + "/t/1"
	f := fakeissuer.New(issuer, "s")
	srv.Config.Handler = f
	srv.Start()
	t.Cleanup(srv.Close)
	f.Hold()
	ctx, cancel := context.WithCancel(context.Background())
	errs := make(chan error, 1)
	go func() {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, issuer+fakeissuer.KeysPath, nil)
		resp, err := srv.Client().Do(req)
		if err == nil {
			_ = resp.Body.Close()
		}
		errs <- err
	}()
	select {
	case <-f.Arrived():
	case <-time.After(10 * time.Second):
		t.Fatal("the request never reached the gate")
	}
	cancel()
	select {
	case <-f.Abandoned():
	case <-time.After(10 * time.Second):
		t.Fatal("the abandoned request was not signalled")
	}
	assert.Error(t, <-errs)
	assert.Equal(t, 0, f.Fetches(fakeissuer.Keys), "never answered")
}
