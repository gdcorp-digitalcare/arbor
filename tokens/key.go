// Package tokens is the node's own credential at an outside issuer
// (docs/2026-11-11-design-identity.md §9): Source, the domain.TokenSource that signs
// a client assertion with the fleet's key and asks the issuer's token
// endpoint, caching what it gets; Keys, the small interface the fleet's
// key is read and written through (the root implements it over the
// secret plane; MemoryKeys is the in-memory one); and Memory, an
// in-memory domain.TokenSource for other packages' tests. Its contract
// suites are in tokens/tokenstest. It imports domain and go-jose for the assertion; it records no telemetry,
// which the root adds on the HTTP transport it hands the source.
package tokens

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"strings"

	jose "github.com/go-jose/go-jose/v4"

	"github.com/loaapp/arbor/domain"
)

// The states of a fleet key (docs/2026-11-11-design-identity.md §9.3): the one the
// fleet signs with, and every other (registered at the issuer, or about
// to be, before it is made active; or left from a rotation until it is
// removed).
const (
	StateActive  = "active"
	StatePending = "pending"
)

// The Keys' error codes.
const (
	// CodeKeyNotFound is no key under the kid, or no active key.
	CodeKeyNotFound = "not_found.fleet_key"
	// CodeKeyExists refuses a Put of a kid already held: one writer wins.
	CodeKeyExists = "conflict.fleet_key_exists"
	// CodeActiveChanged refuses a SetActive whose expected active key is
	// not the active one (another writer was first), and a Delete of the
	// active key.
	CodeActiveChanged = "conflict.fleet_key_active"
)

// Key is one of the fleet's keys: an ECDSA P-256 private key, its kid
// (the RFC 7638 thumbprint of its public half) and whether it is the one
// the fleet signs with.
type Key struct {
	Kid     string
	Private *ecdsa.PrivateKey
	Active  bool
}

// State is the key's state: StateActive or StatePending.
func (k Key) State() string {
	if k.Active {
		return StateActive
	}
	return StatePending
}

// PublicJWK is the key's public half as a JWK (kid, alg ES256, use sig):
// what the operator registers at the issuer.
func (k Key) PublicJWK() jose.JSONWebKey {
	return jose.JSONWebKey{Key: &k.Private.PublicKey, KeyID: k.Kid, Algorithm: string(jose.ES256), Use: "sig"}
}

// NewKey generates a fleet key: P-256 from crypto/rand, its kid the
// thumbprint. A key whose kid would begin with "-" is drawn again (one in
// sixty-four): the kid is an argument of arbor admin fleet-key, and a
// command line reads such a word as a flag.
func NewKey() (Key, error) {
	return newKey(func() (*ecdsa.PrivateKey, error) { return ecdsa.GenerateKey(elliptic.P256(), rand.Reader) })
}

// newKey is NewKey over generate, which a test replaces.
func newKey(generate func() (*ecdsa.PrivateKey, error)) (Key, error) {
	for {
		priv, err := generate()
		if err != nil {
			return Key{}, domain.Internal("a fleet key could not be generated", err)
		}
		k, err := KeyFrom(priv)
		if err != nil || !strings.HasPrefix(k.Kid, "-") {
			return k, err
		}
	}
}

// KeyFrom is the Key of priv, a P-256 private key.
func KeyFrom(priv *ecdsa.PrivateKey) (Key, error) {
	if priv == nil || priv.Curve != elliptic.P256() {
		return Key{}, domain.Invalid("a fleet key is an ECDSA P-256 private key", domain.FieldDetail("key", "format", "ECDSA P-256"))
	}
	kid, err := Thumbprint(&priv.PublicKey)
	if err != nil {
		return Key{}, err
	}
	return Key{Kid: kid, Private: priv}, nil
}

// Thumbprint is pub's RFC 7638 thumbprint (SHA-256, base64url without
// padding), computed by go-jose: a fleet key's kid.
func Thumbprint(pub crypto.PublicKey) (string, error) {
	jwk := jose.JSONWebKey{Key: pub}
	tp, err := jwk.Thumbprint(crypto.SHA256)
	if err != nil {
		return "", domain.Invalid("not a public key with a thumbprint", domain.FieldDetail("key", "format", "ECDSA P-256"))
	}
	return base64.RawURLEncoding.EncodeToString(tp), nil
}

// CheckKey is a key as Put takes it: P-256, its kid its thumbprint.
func CheckKey(k Key) error {
	got, err := KeyFrom(k.Private)
	if err != nil {
		return err
	}
	if got.Kid != k.Kid {
		return domain.Invalid("a fleet key's kid is its thumbprint", domain.FieldDetail("kid", "thumbprint", "the RFC 7638 thumbprint of the key's public half"))
	}
	return nil
}

// EncodeKey is a key's stored form: its PKCS #8 encoding in standard
// base64 (the secret plane's values are text).
func EncodeKey(k Key) (string, error) {
	if err := CheckKey(k); err != nil {
		return "", err
	}
	der, err := x509.MarshalPKCS8PrivateKey(k.Private)
	if err != nil {
		return "", domain.Internal("a fleet key could not be encoded", err)
	}
	return base64.StdEncoding.EncodeToString(der), nil
}

// DecodeKey reads a key's stored form, refusing one that is not a P-256
// key or whose thumbprint is not kid ("" accepts any).
func DecodeKey(kid, stored string) (Key, error) {
	der, err := base64.StdEncoding.DecodeString(stored)
	if err != nil {
		return Key{}, domain.Internal("a stored fleet key is not base64", nil)
	}
	parsed, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return Key{}, domain.Internal("a stored fleet key is not PKCS #8", nil)
	}
	priv, ok := parsed.(*ecdsa.PrivateKey)
	if !ok {
		return Key{}, domain.Internal("a stored fleet key is not an ECDSA key", nil)
	}
	k, err := KeyFrom(priv)
	if err != nil {
		return Key{}, domain.Internal("a stored fleet key is not P-256", nil)
	}
	if kid != "" && k.Kid != kid {
		return Key{}, domain.Internal("a stored fleet key's thumbprint is not the kid it is stored under", nil)
	}
	return k, nil
}

// Keys is what the token source reads the fleet's keys through, and what
// the fleet-key commands manage (docs/2026-11-11-design-identity.md §9.2, §9.3). The
// root implements it over the secret plane at the environment scope;
// MemoryKeys is the in-memory one. Every implementation passes
// tokenstest.RunKeys.
type Keys interface {
	// Get is the key under kid, Active set when it is the active one;
	// CodeKeyNotFound when there is none.
	Get(ctx context.Context, kid string) (Key, error)
	// Put stores k (pending) when no key is held under its kid, so of two
	// writers of one kid exactly one wins; CodeKeyExists otherwise.
	Put(ctx context.Context, k Key) error
	// List is every key, by kid, Active set on the active one; never nil.
	List(ctx context.Context) ([]Key, error)
	// Active is the key the fleet signs with; CodeKeyNotFound when none is
	// set.
	Active(ctx context.Context) (Key, error)
	// SetActive makes kid (a key held) the active key when the active key
	// is prev ("" for none), so of two writers expecting the same prev
	// exactly one wins; CodeActiveChanged when the active key is not
	// prev, CodeKeyNotFound when kid is not held.
	SetActive(ctx context.Context, kid, prev string) error
	// Delete removes the key under kid and says whether there was one; the
	// active key is refused (CodeActiveChanged): another is made active
	// first.
	Delete(ctx context.Context, kid string) (bool, error)
}

// KeyNotFound is CodeKeyNotFound's error.
func KeyNotFound(what string) error {
	return &domain.Error{Code: CodeKeyNotFound, Reason: "fleet key " + what + " not found"}
}

// KeyExists is CodeKeyExists's error.
func KeyExists(kid string) error {
	return domain.Conflict(CodeKeyExists, "fleet key "+kid+" is already held")
}

// ActiveChanged is CodeActiveChanged's error.
func ActiveChanged(reason string) error {
	return domain.Conflict(CodeActiveChanged, reason)
}
