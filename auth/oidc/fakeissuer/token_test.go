package fakeissuer_test

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/auth/oidc/fakeissuer"
)

// The token endpoint (identity/1 §3, docs/2026-11-11-design-identity.md §9.1): a
// client_credentials grant authenticated by a private_key_jwt assertion.

const principal = "service:7f0e2d4c-5b6a-4987-8a1b-2c3d4e5f6a7b"

var t0 = time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC)

type client struct {
	priv *ecdsa.PrivateKey
	kid  string
}

func newClient(t *testing.T) client {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	jwk := jose.JSONWebKey{Key: &priv.PublicKey}
	tp, err := jwk.Thumbprint(crypto.SHA256)
	require.NoError(t, err)
	return client{priv: priv, kid: base64.RawURLEncoding.EncodeToString(tp)}
}

// tokenIssuer is a fake at t0 with principal registered under c's key,
// serving the app helpdesk.
func tokenIssuer(t *testing.T, c client) *fakeissuer.Issuer {
	t.Helper()
	f := fakeissuer.New(iss, "s")
	now := t0
	f.SetClock(func() time.Time { return now })
	kid, err := f.Register(principal, &c.priv.PublicKey)
	require.NoError(t, err)
	require.Equal(t, c.kid, kid, "a key is registered under its thumbprint")
	f.Serve(principal, "helpdesk")
	return f
}

func (c client) claims(now time.Time, change map[string]any) map[string]any {
	m := map[string]any{"iss": principal, "sub": principal, "aud": iss + fakeissuer.TokenPath,
		"iat": now.Unix(), "exp": now.Add(time.Minute).Unix(), "jti": "a-" + now.Format("150405.000000000")}
	for k, v := range change {
		if v == nil {
			delete(m, k)
			continue
		}
		m[k] = v
	}
	return m
}

func (c client) sign(t *testing.T, claims map[string]any) string {
	t.Helper()
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: jose.JSONWebKey{Key: c.priv, KeyID: c.kid}}, (&jose.SignerOptions{}).WithType("JWT"))
	require.NoError(t, err)
	payload, err := json.Marshal(claims)
	require.NoError(t, err)
	jws, err := signer.Sign(payload)
	require.NoError(t, err)
	out, err := jws.CompactSerialize()
	require.NoError(t, err)
	return out
}

func form(assertion string, extra map[string]string) url.Values {
	v := url.Values{
		"grant_type":            {"client_credentials"},
		"client_assertion_type": {"urn:ietf:params:oauth:client-assertion-type:jwt-bearer"},
		"client_assertion":      {assertion},
		"audience":              {"edge:uplink"},
		"app":                   {"helpdesk"},
		"scope":                 {"edge.uplink:connect"},
	}
	for k, x := range extra {
		if x == "" {
			v.Del(k)
			continue
		}
		v.Set(k, x)
	}
	return v
}

// post answers the status, the decoded body and the Date header.
func post(t *testing.T, f *fakeissuer.Issuer, v url.Values) (int, map[string]any, string) {
	t.Helper()
	resp, err := f.Client().PostForm(iss+fakeissuer.TokenPath, v)
	require.NoError(t, err)
	defer resp.Body.Close()
	var body map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	return resp.StatusCode, body, resp.Header.Get("Date")
}

func TestTheTokenEndpointMintsATokenForAGoodAssertion(t *testing.T) {
	c := newClient(t)
	f := tokenIssuer(t, c)
	code, body, date := post(t, f, form(c.sign(t, c.claims(t0, nil)), nil))
	require.Equal(t, http.StatusOK, code, "%v", body)
	assert.Equal(t, "Bearer", body["token_type"])
	assert.Equal(t, 900.0, body["expires_in"])
	assert.Equal(t, t0.Format(http.TimeFormat), date, "Date from the fake's own clock")

	tok, _ := body["access_token"].(string)
	jws, err := jose.ParseSignedCompact(tok, []jose.SignatureAlgorithm{jose.ES256})
	require.NoError(t, err)
	assert.Equal(t, f.Kid(jose.ES256), jws.Signatures[0].Header.KeyID)
	var claims map[string]any
	require.NoError(t, json.Unmarshal(jws.UnsafePayloadWithoutVerification(), &claims))
	assert.Equal(t, iss, claims["iss"])
	assert.Equal(t, principal, claims["sub"])
	assert.Equal(t, "edge:uplink", claims["aud"])
	assert.Equal(t, "helpdesk", claims["app"])
	assert.Equal(t, "edge.uplink:connect", claims["scope"])
	assert.Equal(t, float64(t0.Unix()), claims["iat"])
	assert.Equal(t, float64(t0.Add(15*time.Minute).Unix()), claims["exp"])

	reqs := f.TokenRequests()
	require.Len(t, reqs, 1)
	r := reqs[0]
	assert.Equal(t, http.StatusOK, r.Status)
	assert.Equal(t, "ES256", r.Alg)
	assert.Equal(t, c.kid, r.Kid)
	assert.Equal(t, "JWT", r.Typ)
	assert.Equal(t, principal, r.Claims["sub"])
	assert.Equal(t, "edge:uplink", r.Form.Get("audience"))
	assert.Equal(t, 1, f.Fetches(fakeissuer.Token))
}

func TestTheTokenLifeIsConfigurable(t *testing.T) {
	c := newClient(t)
	f := tokenIssuer(t, c)
	f.SetTokenLife(10 * time.Minute)
	code, body, _ := post(t, f, form(c.sign(t, c.claims(t0, nil)), map[string]string{"app": "", "scope": ""}))
	require.Equal(t, http.StatusOK, code, "%v", body)
	assert.Equal(t, 600.0, body["expires_in"])
}

// Each refusal is RFC 6749's error with its status.
func TestTheTokenEndpointRefusals(t *testing.T) {
	stranger := newClient(t)
	for _, tc := range []struct {
		name   string
		setup  func(f *fakeissuer.Issuer, c client)
		claims map[string]any
		form   map[string]string
		signer *client
		status int
		error  string
	}{
		{name: "an unknown kid", signer: &stranger, status: 401, error: "invalid_client"},
		{name: "iss is not sub", claims: map[string]any{"iss": "service:other"}, status: 401, error: "invalid_client"},
		{name: "an unknown subject", claims: map[string]any{"iss": "service:other", "sub": "service:other"}, status: 401, error: "invalid_client"},
		{name: "a wrong aud", claims: map[string]any{"aud": iss + "/elsewhere"}, status: 401, error: "invalid_client"},
		{name: "expired", claims: map[string]any{"iat": t0.Add(-2 * time.Minute).Unix(), "exp": t0.Add(-time.Second).Unix()}, status: 401, error: "invalid_client"},
		{name: "a life over 300 seconds", claims: map[string]any{"exp": t0.Add(301 * time.Second).Unix()}, status: 401, error: "invalid_client"},
		{name: "no jti", claims: map[string]any{"jti": nil}, status: 401, error: "invalid_client"},
		{name: "an unregistered key", setup: func(f *fakeissuer.Issuer, c client) { f.Unregister(principal, c.kid) }, status: 401, error: "invalid_client"},
		{name: "an app the principal does not serve", form: map[string]string{"app": "billing"}, status: 400, error: "invalid_target"},
		{name: "a scope not granted", setup: func(f *fakeissuer.Issuer, _ client) { f.Scopes(principal, "edge.blobs:use") }, status: 400, error: "invalid_scope"},
		{name: "a suspended tenant", setup: func(f *fakeissuer.Issuer, _ client) { f.Suspend(true) }, status: 403, error: "access_denied"},
		{name: "another grant", form: map[string]string{"grant_type": "password"}, status: 400, error: "unsupported_grant_type"},
		{name: "no assertion type", form: map[string]string{"client_assertion_type": ""}, status: 400, error: "invalid_request"},
		{name: "no audience", form: map[string]string{"audience": ""}, status: 400, error: "invalid_request"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newClient(t)
			f := tokenIssuer(t, c)
			if tc.setup != nil {
				tc.setup(f, c)
			}
			s := c
			if tc.signer != nil {
				s = *tc.signer
			}
			code, body, date := post(t, f, form(s.sign(t, c.claims(t0, tc.claims)), tc.form))
			assert.Equal(t, tc.status, code)
			assert.Equal(t, tc.error, body["error"])
			assert.NotContains(t, body, "access_token")
			assert.NotEmpty(t, date, "Date on every response")
			reqs := f.TokenRequests()
			require.Len(t, reqs, 1)
			assert.Equal(t, tc.error, reqs[0].Error)
		})
	}
}

func TestABadSignatureIsInvalidClient(t *testing.T) {
	c := newClient(t)
	f := tokenIssuer(t, c)
	a := c.sign(t, c.claims(t0, nil))
	parts := strings.Split(a, ".")
	other := c.sign(t, c.claims(t0, map[string]any{"jti": "another"}))
	forged := parts[0] + "." + parts[1] + "." + strings.Split(other, ".")[2]
	code, body, _ := post(t, f, form(forged, nil))
	assert.Equal(t, 401, code)
	assert.Equal(t, "invalid_client", body["error"])
}

func TestAnAssertionIsAcceptedOnce(t *testing.T) {
	c := newClient(t)
	f := tokenIssuer(t, c)
	a := c.sign(t, c.claims(t0, nil))
	code, _, _ := post(t, f, form(a, nil))
	require.Equal(t, http.StatusOK, code)
	code, body, _ := post(t, f, form(a, nil))
	assert.Equal(t, 401, code, "a replay")
	assert.Equal(t, "invalid_client", body["error"])
}

func TestAnAssertionSignedOtherThanES256IsRefused(t *testing.T) {
	c := newClient(t)
	f := tokenIssuer(t, c)
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.HS256, Key: []byte("0123456789abcdef0123456789abcdef")},
		(&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", c.kid))
	require.NoError(t, err)
	payload, _ := json.Marshal(c.claims(t0, nil))
	jws, err := signer.Sign(payload)
	require.NoError(t, err)
	a, err := jws.CompactSerialize()
	require.NoError(t, err)
	code, body, _ := post(t, f, form(a, nil))
	assert.Equal(t, 401, code)
	assert.Equal(t, "invalid_client", body["error"])
}

func TestTheTokenEndpointFailsOnDemand(t *testing.T) {
	c := newClient(t)
	f := tokenIssuer(t, c)
	f.FailNextToken(http.StatusServiceUnavailable)
	resp, err := f.Client().PostForm(iss+fakeissuer.TokenPath, form(c.sign(t, c.claims(t0, nil)), nil))
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
	assert.NotEmpty(t, resp.Header.Get("Date"))
	code, _, _ := post(t, f, form(c.sign(t, c.claims(t0, map[string]any{"jti": "second"})), nil))
	assert.Equal(t, http.StatusOK, code, "once")

	f.FailTokens(http.StatusBadGateway)
	for range 2 {
		resp, err := f.Client().PostForm(iss+fakeissuer.TokenPath, form(c.sign(t, c.claims(t0, map[string]any{"jti": "x"})), nil))
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusBadGateway, resp.StatusCode)
	}
	f.FailTokens(0)
	code, _, _ = post(t, f, form(c.sign(t, c.claims(t0, map[string]any{"jti": "third"})), nil))
	assert.Equal(t, http.StatusOK, code)
}

func TestTheGateHoldsTheTokenEndpoint(t *testing.T) {
	c := newClient(t)
	f := tokenIssuer(t, c)
	release := f.Hold()
	done := make(chan int, 1)
	go func() {
		resp, err := f.Client().PostForm(iss+fakeissuer.TokenPath, form(c.sign(t, c.claims(t0, nil)), nil))
		if err != nil {
			done <- 0
			return
		}
		_ = resp.Body.Close()
		done <- resp.StatusCode
	}()
	select {
	case <-f.Arrived():
	case <-time.After(10 * time.Second):
		t.Fatal("the request never reached the gate")
	}
	assert.Equal(t, 0, f.Fetches(fakeissuer.Token), "held before it is answered")
	release()
	select {
	case code := <-done:
		assert.Equal(t, http.StatusOK, code)
	case <-time.After(10 * time.Second):
		t.Fatal("the request was never answered")
	}
}
