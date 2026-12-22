// Package fakeissuer is an OpenID Connect issuer in process, for the tests
// of auth/oidc (docs/2026-11-11-design-identity.md §2.3), as
// module/connections/fakeprovider is for OAuth: a discovery document
// (/.well-known/openid-configuration under the issuer URL, with jwks_uri
// and token_endpoint), a key set, and a token endpoint (token.go: a
// client_credentials grant authenticated by an ES256 client assertion,
// verified as identity/1 §3 says, minting real access tokens). It holds real ES256
// (P-256) and Ed25519 keys derived from a seed and signs real tokens
// through go-jose, so the verifier is exercised for real. It is reached
// through Transport, or, as an http.Handler, through an httptest server on
// loopback (the node's end-to-end tests, whose fetches go through the
// node's address guard): no test reaches the network.
//
// What a test can make it do: mint a token from claims with any header or
// claim overridden or left out (Mint and its options), rotate its key (the
// old key stays in the set, as the first outside issuer's does), drop a
// key from the set, sign with a key not in the set, sign with alg none and
// with HS256 keyed by the public key's bytes (attack inputs, assembled
// outside the protocol the node speaks), go down and come back, hold its
// answers behind a gate the test releases, count the fetches of the
// discovery document and of the key set, set the key set's
// cache-control, and serve a key set that changes from one fetch to the
// next; at the token endpoint, register principals and their keys, say
// which apps a principal serves and which scopes it may get, suspend the
// tenant, fail with a 5xx on demand, set a token's life, and read every
// request it saw. Every response carries a Date header from the fake's
// own clock (SetClock), which never reads the wall clock.
//
// It imports nothing of ours: a test wires it to the provider.
package fakeissuer

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"

	jose "github.com/go-jose/go-jose/v4"
)

// The endpoints a fetch count names.
const (
	Discovery = "discovery"
	Keys      = "keys"
	Token     = "token"
)

// The paths under the issuer URL.
const (
	DiscoveryPath = "/.well-known/openid-configuration"
	KeysPath      = "/jwks"
	TokenPath     = "/token"
)

// downError is the transport's answer while the issuer is down.
type downError struct{}

func (downError) Error() string { return "fakeissuer: connection refused (the issuer is down)" }

// key is one signing key the fake holds.
type key struct {
	kid   string
	alg   jose.SignatureAlgorithm
	priv  crypto.Signer
	inSet bool
}

// Issuer is the fake. Safe for concurrent use.
type Issuer struct {
	url  string
	seed string

	mu           sync.Mutex
	n            int // keys derived so far
	keys         []*key
	active       map[jose.SignatureAlgorithm]*key
	stranger     map[jose.SignatureAlgorithm]*key
	down         bool
	gate         chan struct{}
	arrived      chan struct{}
	abandoned    chan struct{}
	cacheControl string
	sequence     [][]string
	fetches      map[string]int
	jti          int
	tok          tokenState
}

// New is a fake issuer at url (a made-up host such as
// https://id.example.test/t/<uuid>), its keys derived from seed: the same
// seed gives the same keys. It holds one ES256 and one EdDSA key in its
// set, each the active key of its algorithm.
func New(url, seed string) *Issuer {
	i := &Issuer{url: strings.TrimSuffix(url, "/"), seed: seed,
		active: map[jose.SignatureAlgorithm]*key{}, stranger: map[jose.SignatureAlgorithm]*key{}, fetches: map[string]int{},
		abandoned: make(chan struct{}, 64)}
	for _, alg := range []jose.SignatureAlgorithm{jose.ES256, jose.EdDSA} {
		k := i.derive(alg)
		k.inSet = true
		i.keys = append(i.keys, k)
		i.active[alg] = k
		i.stranger[alg] = i.derive(alg)
	}
	return i
}

// URL is the issuer URL, the iss its tokens carry.
func (i *Issuer) URL() string { return i.url }

// KeysURL is the key set's URL (the discovery document's jwks_uri).
func (i *Issuer) KeysURL() string { return i.url + KeysPath }

// derive makes the next key of alg from the seed. Caller holds mu, or the
// issuer is not yet shared.
func (i *Issuer) derive(alg jose.SignatureAlgorithm) *key {
	for {
		i.n++
		var ctr [8]byte
		binary.BigEndian.PutUint64(ctr[:], uint64(i.n))
		sum := sha256.Sum256(append([]byte(i.seed+"/"+string(alg)+"/"), ctr[:]...))
		var priv crypto.Signer
		switch alg {
		case jose.EdDSA:
			priv = ed25519.NewKeyFromSeed(sum[:])
		default:
			k, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), sum[:])
			if err != nil {
				continue // a scalar out of range (about one seed in 2^32): the next one
			}
			priv = k
		}
		jwk := jose.JSONWebKey{Key: priv.Public()}
		tp, err := jwk.Thumbprint(crypto.SHA256)
		if err != nil {
			panic(err)
		}
		return &key{kid: base64.RawURLEncoding.EncodeToString(tp), alg: alg, priv: priv}
	}
}

// Kid is the kid of the active key of alg (ES256 or EdDSA).
func (i *Issuer) Kid(alg jose.SignatureAlgorithm) string {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.active[alg].kid
}

// Kids is the kids in the key set, in order.
func (i *Issuer) Kids() []string {
	i.mu.Lock()
	defer i.mu.Unlock()
	var out []string
	for _, k := range i.keys {
		if k.inSet {
			out = append(out, k.kid)
		}
	}
	return out
}

// Rotate makes a new key of alg the active one and returns its kid; the
// old key stays in the set.
func (i *Issuer) Rotate(alg jose.SignatureAlgorithm) string {
	i.mu.Lock()
	defer i.mu.Unlock()
	k := i.derive(alg)
	k.inSet = true
	i.keys = append(i.keys, k)
	i.active[alg] = k
	return k.kid
}

// Drop takes the key kid out of the set; the fake can still sign with it.
func (i *Issuer) Drop(kid string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	for _, k := range i.keys {
		if k.kid == kid {
			k.inSet = false
		}
	}
}

// Down makes every request fail at the transport, and every request
// through a socket lose its connection (true), or answer again (false).
func (i *Issuer) Down(down bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.down = down
}

// Hold makes every request wait, once it has arrived, until release is
// called or the request's context is done (through Transport or over a
// socket). Arrived signals each arrival, Abandoned each one given up.
func (i *Issuer) Hold() (release func()) {
	i.mu.Lock()
	defer i.mu.Unlock()
	g := make(chan struct{})
	i.gate = g
	i.arrived = make(chan struct{}, 64)
	var once sync.Once
	return func() {
		once.Do(func() {
			i.mu.Lock()
			if i.gate == g {
				i.gate = nil
			}
			i.mu.Unlock()
			close(g)
		})
	}
}

// Abandoned receives once for each request held at the gate whose caller
// gave up (its context done, or over a socket its connection closed)
// before the gate opened: a fetch the node cancelled.
func (i *Issuer) Abandoned() <-chan struct{} { return i.abandoned }

// await holds a request at the gate Hold set, if any, until it opens or
// ctx is done (signalled on Abandoned); false when the caller gave up.
func (i *Issuer) await(ctx context.Context) bool {
	i.mu.Lock()
	gate, arrived := i.gate, i.arrived
	i.mu.Unlock()
	if gate == nil {
		return true
	}
	select {
	case arrived <- struct{}{}:
	default:
	}
	select {
	case <-gate:
		return true
	case <-ctx.Done():
		select {
		case i.abandoned <- struct{}{}:
		default:
		}
		return false
	}
}

// Arrived receives once for each request that reached the gate Hold set.
func (i *Issuer) Arrived() <-chan struct{} {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.arrived
}

// SetCacheControl sets the key set's Cache-Control header ("" for none).
func (i *Issuer) SetCacheControl(v string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.cacheControl = v
}

// ServeSequence makes the next fetches of the key set serve exactly the
// keys named, one list per fetch (kids of keys the fake holds, in its set
// or not), and the set as it is after the sequence: a key set that changes
// between two fetches.
func (i *Issuer) ServeSequence(sets ...[]string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.sequence = append(i.sequence[:0], sets...)
}

// Fetches is how often an endpoint was answered (Discovery, Keys, Token);
// a request refused while down is not counted.
func (i *Issuer) Fetches(endpoint string) int {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.fetches[endpoint]
}

// Transport reaches the fake in process.
func (i *Issuer) Transport() http.RoundTripper { return transport{i} }

// Client is an HTTP client over Transport.
func (i *Issuer) Client() *http.Client { return &http.Client{Transport: i.Transport()} }

type transport struct{ i *Issuer }

func (t transport) RoundTrip(r *http.Request) (*http.Response, error) {
	if !strings.HasPrefix(r.URL.String(), t.i.url+"/") {
		return nil, fmt.Errorf("fakeissuer: %s is not the fake's", r.URL.Host)
	}
	t.i.mu.Lock()
	down := t.i.down
	t.i.mu.Unlock()
	if down {
		return nil, downError{}
	}
	if !t.i.await(r.Context()) {
		return nil, r.Context().Err()
	}
	t.i.mu.Lock()
	down = t.i.down
	t.i.mu.Unlock()
	if down {
		return nil, downError{}
	}
	w := httptest.NewRecorder()
	t.i.serve(w, r)
	return w.Result(), nil
}

// ServeHTTP answers the fake's endpoints: a request through Transport
// (its URL absolute) or through a socket (an httptest server whose
// address the issuer URL names; the URL then a path), under the issuer
// URL's path. While down it drops the connection unanswered, as an issuer
// that cannot be reached.
func (i *Issuer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !r.URL.IsAbs() && !i.await(r.Context()) {
		return // the client gave up at the gate
	}
	i.serve(w, r)
}

// serve answers a request past the gate.
func (i *Issuer) serve(w http.ResponseWriter, r *http.Request) {
	i.mu.Lock()
	down := i.down
	date := i.now().UTC().Format(http.TimeFormat)
	i.mu.Unlock()
	w.Header().Set("Date", date)
	if down {
		if hj, ok := w.(http.Hijacker); ok {
			if conn, _, err := hj.Hijack(); err == nil {
				_ = conn.Close()
				return
			}
		}
		http.Error(w, "the issuer is down", http.StatusServiceUnavailable)
		return
	}
	var path string
	if r.URL.IsAbs() {
		path = strings.TrimPrefix(r.URL.String(), i.url)
		if q := strings.IndexByte(path, '?'); q >= 0 {
			path = path[:q]
		}
	} else {
		base := i.url
		if u, err := url.Parse(i.url); err == nil {
			base = u.Path
		}
		var ok bool
		if path, ok = strings.CutPrefix(r.URL.Path, base); !ok {
			http.NotFound(w, r)
			return
		}
	}
	switch path {
	case DiscoveryPath:
		i.count(Discovery)
		writeJSON(w, map[string]any{"issuer": i.url, "jwks_uri": i.KeysURL(), "token_endpoint": i.url + TokenPath,
			"id_token_signing_alg_values_supported": []string{"ES256", "EdDSA"}})
	case KeysPath:
		i.count(Keys)
		set, cc := i.keySet()
		if cc != "" {
			w.Header().Set("Cache-Control", cc)
		}
		writeJSON(w, set)
	case TokenPath:
		i.count(Token)
		i.token(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (i *Issuer) count(endpoint string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.fetches[endpoint]++
}

// keySet is the public key set this fetch serves, and its cache-control.
func (i *Issuer) keySet() (jose.JSONWebKeySet, string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	var want []string
	scripted := len(i.sequence) > 0
	if scripted {
		want, i.sequence = i.sequence[0], i.sequence[1:]
	}
	var set jose.JSONWebKeySet
	for _, k := range i.keys {
		if (scripted && slices.Contains(want, k.kid)) || (!scripted && k.inSet) {
			set.Keys = append(set.Keys, jose.JSONWebKey{Key: k.priv.Public(), KeyID: k.kid, Algorithm: string(k.alg), Use: "sig"})
		}
	}
	if set.Keys == nil {
		set.Keys = []jose.JSONWebKey{}
	}
	return set, i.cacheControl
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// mint is how one token is signed.
type mint struct {
	alg      jose.SignatureAlgorithm
	kid      *string // nil: the key's own; "": none
	keyID    string  // sign with this key of the fake's ("" the active one)
	stranger bool
	headers  map[jose.HeaderKey]any
	drop     []jose.HeaderKey
}

// MintOption changes how Mint signs.
type MintOption func(*mint)

// WithAlg signs with the active key of alg (ES256, the default, or EdDSA).
func WithAlg(alg jose.SignatureAlgorithm) MintOption { return func(m *mint) { m.alg = alg } }

// WithKid puts kid in the header in place of the signing key's ("" leaves
// the header with no kid).
func WithKid(kid string) MintOption { return func(m *mint) { m.kid = &kid } }

// WithKey signs with the fake's key kid (in its set or dropped from it).
func WithKey(kid string) MintOption { return func(m *mint) { m.keyID = kid } }

// Unlisted signs with a key not in the set (of the token's algorithm),
// under the kid of the active key unless WithKid says otherwise: a
// signature by a key not in the set under a kid that is.
func Unlisted() MintOption { return func(m *mint) { m.stranger = true } }

// WithHeader sets a header parameter (typ, alg, anything); alg set this
// way names an algorithm the key did not sign with.
func WithHeader(name string, v any) MintOption {
	return func(m *mint) {
		if m.headers == nil {
			m.headers = map[jose.HeaderKey]any{}
		}
		m.headers[jose.HeaderKey(name)] = v
	}
}

// WithoutHeader leaves a header parameter out (typ; kid is WithKid("")).
func WithoutHeader(name string) MintOption {
	return func(m *mint) { m.drop = append(m.drop, jose.HeaderKey(name)) }
}

// Mint signs claims as they are given (the test names every claim, or
// leaves one out), with typ at+jwt and the signing key's kid unless an
// option says otherwise.
func (i *Issuer) Mint(claims map[string]any, opts ...MintOption) (string, error) {
	m := mint{alg: jose.ES256}
	for _, o := range opts {
		o(&m)
	}
	i.mu.Lock()
	k := i.active[m.alg]
	if m.stranger {
		k = i.stranger[m.alg]
	}
	if m.keyID != "" {
		k = nil
		for _, c := range i.keys {
			if c.kid == m.keyID {
				k = c
			}
		}
	}
	kid := ""
	if k != nil {
		kid = k.kid
		if m.stranger {
			kid = i.active[m.alg].kid
		}
	}
	i.mu.Unlock()
	if k == nil {
		return "", fmt.Errorf("fakeissuer: no key %q", m.keyID)
	}
	if m.kid != nil {
		kid = *m.kid
	}
	so := (&jose.SignerOptions{}).WithType("at+jwt")
	for name, v := range m.headers {
		so.WithHeader(name, v)
	}
	for _, name := range m.drop {
		delete(so.ExtraHeaders, name)
	}
	var signingKey any = k.priv
	if kid != "" {
		signingKey = jose.JSONWebKey{Key: k.priv, KeyID: kid}
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: k.alg, Key: signingKey}, so)
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	jws, err := signer.Sign(payload)
	if err != nil {
		return "", err
	}
	return jws.CompactSerialize()
}

// MintNone is claims under alg none with an empty signature, kid the
// active ES256 key's: assembled by hand, since no library rightly makes
// one; an attack input.
func (i *Issuer) MintNone(claims map[string]any) (string, error) {
	header := map[string]any{"alg": "none", "typ": "at+jwt", "kid": i.Kid(jose.ES256)}
	h, err := json.Marshal(header)
	if err != nil {
		return "", err
	}
	p, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(h) + "." + base64.RawURLEncoding.EncodeToString(p) + ".", nil
}

// MintHS256 is claims signed HS256 with the active ES256 public key's
// bytes (its PEM, as a careless verifier would read the key) as the
// secret, kid that key's: the algorithm confusion attack.
func (i *Issuer) MintHS256(claims map[string]any) (string, error) {
	i.mu.Lock()
	k := i.active[jose.ES256]
	i.mu.Unlock()
	der, err := x509.MarshalPKIXPublicKey(k.priv.Public())
	if err != nil {
		return "", err
	}
	secret := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
	so := (&jose.SignerOptions{}).WithType("at+jwt").WithHeader("kid", k.kid)
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.HS256, Key: secret}, so)
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	jws, err := signer.Sign(payload)
	if err != nil {
		return "", err
	}
	return jws.CompactSerialize()
}

// NextJTI is a fresh jti, for a test's claims.
func (i *Issuer) NextJTI() string {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.jti++
	return fmt.Sprintf("jti-%d", i.jti)
}
