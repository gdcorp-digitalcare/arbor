package domain

import (
	"context"
	"strings"
	"unicode"
)

// The cipher (docs/configuration-model.md §7, "Pluggable, at two seams"):
// what seals a value at rest under its scope's key and opens it again. The
// secret plane stores every value through it, and the content encryption
// program's payload codec and the archive writer are to encrypt through the
// same one, so a deployment swaps one thing (arbor.WithCipher). Arbor ships
// two: IdentityCipher (an unencrypted node, the default when nothing is
// wired) and the envelope cipher of the key hierarchy (package secrets).

// ScopeKey is a scope's path: "env", "app/<app>",
// "app/<app>/partition/<key>", "app/<app>/participant/<subject>". A
// session has none of its own: its rows are its partition's.
type ScopeKey string

// ScopeKind is the kind of scope a key names.
type ScopeKind string

// The scope kinds, from the broadest.
const (
	ScopeEnv         ScopeKind = "env"
	ScopeApp         ScopeKind = "app"
	ScopePartition   ScopeKind = "partition"
	ScopeParticipant ScopeKind = "participant"
)

// EnvScope is the environment's scope.
func EnvScope() ScopeKey { return ScopeKey(ScopeEnv) }

// AppScope is an app's scope.
func AppScope(app string) ScopeKey { return ScopeKey("app/" + app) }

// PartitionScope is a partition's scope, inside its app.
func PartitionScope(app, partition string) ScopeKey {
	return ScopeKey("app/" + app + "/partition/" + partition)
}

// ParticipantScope is a participant's scope, by subject, inside its app.
func ParticipantScope(app, subject string) ScopeKey {
	return ScopeKey("app/" + app + "/participant/" + subject)
}

// parts splits a well-formed key; ok is false for one that is not.
func (k ScopeKey) parts() (kind ScopeKind, app, holder string, ok bool) {
	s := string(k)
	if s == string(ScopeEnv) {
		return ScopeEnv, "", "", true
	}
	rest, found := strings.CutPrefix(s, "app/")
	if !found {
		return "", "", "", false
	}
	app, tail, more := strings.Cut(rest, "/")
	if !validScopeApp(app) {
		return "", "", "", false
	}
	if !more {
		return ScopeApp, app, "", true
	}
	which, holder, found := strings.Cut(tail, "/")
	if !found || holder == "" {
		return "", "", "", false
	}
	switch ScopeKind(which) {
	case ScopePartition:
		if !ValidPartition(holder) {
			return "", "", "", false
		}
		return ScopePartition, app, holder, true
	case ScopeParticipant:
		if !validScopeSubject(holder) {
			return "", "", "", false
		}
		return ScopeParticipant, app, holder, true
	}
	return "", "", "", false
}

// validScopeApp is an app's name as a scope admits it: non-empty, no
// slash, no space or control character.
func validScopeApp(app string) bool {
	if app == "" || len(app) > 128 {
		return false
	}
	for _, r := range app {
		if r == '/' || unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// validScopeSubject is a subject as a scope admits it: the
// authenticator's, any printable text but a control character.
func validScopeSubject(s string) bool {
	if len(s) > 256 {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// Valid reports whether k is a well-formed scope key.
func (k ScopeKey) Valid() bool { _, _, _, ok := k.parts(); return ok }

// Check is k's validation as a request's field: nil, or req.invalid.params.
func (k ScopeKey) Check(field string) error {
	if k.Valid() {
		return nil
	}
	return Invalid("not a scope: "+string(k), FieldDetail(field, "format",
		"a scope is env, app/<app>, app/<app>/partition/<key> or app/<app>/participant/<subject>"))
}

// ParseScopeKey reads a scope's path, refusing one that is not a scope.
func ParseScopeKey(s string) (ScopeKey, error) {
	k := ScopeKey(s)
	if err := k.Check("scope"); err != nil {
		return "", err
	}
	return k, nil
}

// Kind is the scope's kind ("" for a malformed key).
func (k ScopeKey) Kind() ScopeKind { kind, _, _, _ := k.parts(); return kind }

// App is the app the scope is in ("" for the environment).
func (k ScopeKey) App() string { _, app, _, _ := k.parts(); return app }

// Holder is a partition's key or a participant's subject ("" for the app
// and the environment).
func (k ScopeKey) Holder() string { _, _, h, _ := k.parts(); return h }

// Parent is the scope k sits under: an app's is the environment, a
// partition's and a participant's their app; the environment has none.
func (k ScopeKey) Parent() (ScopeKey, bool) {
	kind, app, _, ok := k.parts()
	if !ok {
		return "", false
	}
	switch kind {
	case ScopeApp:
		return EnvScope(), true
	case ScopePartition, ScopeParticipant:
		return AppScope(app), true
	}
	return "", false
}

// Covers reports whether other is k or a scope below it: the environment
// covers every scope, an app its partitions and participants, a leaf only
// itself.
func (k ScopeKey) Covers(other ScopeKey) bool {
	if k == other {
		return true
	}
	kind, app, _, ok := k.parts()
	if !ok || !other.Valid() {
		return false
	}
	switch kind {
	case ScopeEnv:
		return true
	case ScopeApp:
		return other.App() == app
	}
	return false
}

// Envelope is a sealed value: the ciphertext and what its cipher needs to
// open it, opaque to Arbor but for the key id and version it carries (a
// key's name in the hierarchy, a library's key handle).
type Envelope struct {
	KeyID   string `json:"key_id"`
	Version int    `json:"version"`
	Data    []byte `json:"data"`
}

// Cipher seals and opens values under a scope's key. id is the row's or
// the record's id, bound into the seal (associated data) so a sealed value
// moved onto another row does not open; a cipher that has no use for it
// (a library whose signature is encrypt(partition, data)) ignores it.
type Cipher interface {
	Encrypt(ctx context.Context, scope ScopeKey, id string, plaintext []byte) (Envelope, error)
	Decrypt(ctx context.Context, scope ScopeKey, id string, e Envelope) ([]byte, error)
}

// Destroyer is a Cipher that can destroy a scope's key and every key under
// it: what is sealed under them never opens again (erase is key
// destruction). An erase calls it when the node's cipher has it.
type Destroyer interface {
	Destroy(ctx context.Context, scope ScopeKey) error
}

// CodeCipherKey refuses an envelope whose key this cipher cannot open: a
// key destroyed, never made, or another cipher's.
const CodeCipherKey = "not_found.cipher_key"

// IdentityKeyID is the identity cipher's key id: the value is in clear.
const IdentityKeyID = "identity"

// IsIdentityEnvelope reports whether e was sealed by the identity cipher,
// that is, holds its plaintext.
func IsIdentityEnvelope(e Envelope) bool { return e.KeyID == IdentityKeyID }

// IdentityCipher is an unencrypted node: an envelope holds the plaintext.
// The default when no cipher is wired, and the node warns at boot that
// secrets are stored in clear.
type IdentityCipher struct{}

var _ Cipher = IdentityCipher{}

// Encrypt implements Cipher.
func (IdentityCipher) Encrypt(_ context.Context, scope ScopeKey, _ string, plaintext []byte) (Envelope, error) {
	if err := scope.Check("scope"); err != nil {
		return Envelope{}, err
	}
	return Envelope{KeyID: IdentityKeyID, Data: append([]byte(nil), plaintext...)}, nil
}

// Decrypt implements Cipher.
func (IdentityCipher) Decrypt(_ context.Context, scope ScopeKey, _ string, e Envelope) ([]byte, error) {
	if err := scope.Check("scope"); err != nil {
		return nil, err
	}
	if !IsIdentityEnvelope(e) {
		return nil, New(CodeCipherKey, "this node stores in clear and cannot open a value sealed under key "+e.KeyID).WithRetryable(false)
	}
	return append([]byte(nil), e.Data...), nil
}

// ScopeErased is what an erase of a scope destroyed in the secret plane:
// the secrets it held (the scope's and every scope's below it) and whether
// the cipher destroyed its key, after which nothing sealed under it, in a
// backup or an archive, opens again. KeyDestroyed is false on a node whose
// cipher keeps no keys (the identity cipher: nothing was sealed).
type ScopeErased struct {
	Scope        ScopeKey `json:"scope"`
	Secrets      int      `json:"secrets"`
	KeyDestroyed bool     `json:"key_destroyed"`
}
