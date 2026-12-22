package secrets

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	// crypto/rand is the envelope cipher's source of keys and nonces:
	// domain.Random is a fast generator for draws, not a source of key
	// material, and internal/boundaries lists this package as a user.
	"crypto/rand"
	"encoding/base64"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
)

// The envelope cipher (docs/configuration-model.md §7, "Keys per scope"):
// all symmetric. Each scope's key is a random AES-256 key stored in the
// secret plane as a key record at its scope, wrapped (sealed) by its
// parent's current key: the environment's by the root, the one value from
// outside; an app's by the environment's; a partition's and a
// participant's by their app's. A value is sealed with AES-GCM under its
// scope's current key, the scope, the record's id and the key's id as
// associated data. A key is unwrapped down the chain once and kept in
// memory for DefaultKeyTTL (or until a change the plane tells drops it).
//
// Key ids are "<scope>#v<n>" ("root" for the root); a key record is named
// "v<n>". Rotate makes the scope's next version, rewraps its children's
// keys and reseals the plane's own records at the scope under it; the
// versions before stay, so whatever they sealed still opens (a KMS's
// rotation). Destroy removes the scope's keys and every key below it,
// after which nothing sealed under them opens again: erase is key
// destruction.

// DefaultKeyTTL is how long a node keeps an unwrapped key before it reads
// the key record again (a destroy on another node reaches it then, or at
// once through the plane's watch).
const DefaultKeyTTL = time.Minute

// RootKeyBytes is the root's size: an AES-256 key.
const RootKeyBytes = 32

const rootKeyID = "root"

// EnvelopeCipher is the envelope cipher over a secret store. Safe for
// concurrent use; every node of an environment runs one over the same
// store and root.
type EnvelopeCipher struct {
	store Store
	root  []byte
	clock domain.Clock
	// Entropy is where keys and nonces come from (crypto/rand when nil).
	Entropy io.Reader
	// TTL is how long an unwrapped key is kept (DefaultKeyTTL when 0).
	TTL time.Duration

	mu      sync.Mutex
	keys    map[string]heldKey          // by key id
	current map[domain.ScopeKey]heldKey // the scope's newest key
}

type heldKey struct {
	id  string
	key []byte
	at  time.Time
}

var (
	_ domain.Cipher    = (*EnvelopeCipher)(nil)
	_ domain.Destroyer = (*EnvelopeCipher)(nil)
)

// NewEnvelopeCipher is the cipher over store under root (RootKeyBytes).
func NewEnvelopeCipher(store Store, root []byte, clock domain.Clock) (*EnvelopeCipher, error) {
	if len(root) != RootKeyBytes {
		return nil, domain.Invalid("the root key is 32 bytes", domain.FieldDetail("master_key", "size", "an AES-256 key: 32 bytes, base64"))
	}
	return &EnvelopeCipher{store: store, root: append([]byte(nil), root...), clock: clock,
		keys: map[string]heldKey{}, current: map[domain.ScopeKey]heldKey{}}, nil
}

// ParseRootKey reads a root key as the resolver gives it: 32 bytes,
// base64 in the standard or URL alphabet, padded or not. The error never
// carries the value.
func ParseRootKey(v string) ([]byte, error) {
	v = strings.TrimSpace(v)
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(v); err == nil && len(b) == RootKeyBytes {
			return b, nil
		}
	}
	return nil, domain.Invalid("the root key is not 32 bytes of base64", domain.FieldDetail("master_key", "format", "an AES-256 key: 32 random bytes, base64 (openssl rand -base64 32)"))
}

func (c *EnvelopeCipher) ttl() time.Duration {
	if c.TTL <= 0 {
		return DefaultKeyTTL
	}
	return c.TTL
}

func (c *EnvelopeCipher) entropy() io.Reader {
	if c.Entropy == nil {
		return rand.Reader
	}
	return c.Entropy
}

func keyID(scope domain.ScopeKey, version int) string {
	return string(scope) + "#v" + strconv.Itoa(version)
}

func keyName(version int) string { return "v" + strconv.Itoa(version) }

// parseKeyID splits a key id into its scope and version.
func parseKeyID(id string) (domain.ScopeKey, int, bool) {
	i := strings.LastIndex(id, "#v")
	if i <= 0 {
		return "", 0, false
	}
	n, err := strconv.Atoi(id[i+2:])
	if err != nil || n <= 0 {
		return "", 0, false
	}
	scope := domain.ScopeKey(id[:i])
	return scope, n, scope.Valid()
}

func gone(what string) error {
	return domain.New(domain.CodeCipherKey, what).WithRetryable(false)
}

func seal(key, nonceSrc []byte, plaintext, aad []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, domain.Internal("the envelope cipher: a key of the wrong size", err)
	}
	g, err := cipher.NewGCM(block)
	if err != nil {
		return nil, domain.Internal("the envelope cipher: GCM", err)
	}
	return g.Seal(nonceSrc, nonceSrc, plaintext, aad), nil
}

func open(key, data, aad []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, domain.Internal("the envelope cipher: a key of the wrong size", err)
	}
	g, err := cipher.NewGCM(block)
	if err != nil {
		return nil, domain.Internal("the envelope cipher: GCM", err)
	}
	if len(data) < g.NonceSize() {
		return nil, gone("a sealed value too short to open")
	}
	out, err := g.Open(nil, data[:g.NonceSize()], data[g.NonceSize():], aad)
	if err != nil {
		// a wrong key, another record's seal, a tampered byte: one answer
		return nil, gone("the value does not open under its key (destroyed and made again, another root, or not this record's)")
	}
	return out, nil
}

func (c *EnvelopeCipher) nonce() ([]byte, error) {
	n := make([]byte, 12)
	if _, err := io.ReadFull(c.entropy(), n); err != nil {
		return nil, domain.Internal("the envelope cipher has no entropy", err)
	}
	return n, nil
}

func dataAAD(scope domain.ScopeKey, id, key string) []byte {
	return []byte("arbor.value\x00" + string(scope) + "\x00" + id + "\x00" + key)
}

func keyAAD(scope domain.ScopeKey, name string) []byte {
	return []byte("arbor.key\x00" + string(scope) + "\x00" + name)
}

// Encrypt implements domain.Cipher.
func (c *EnvelopeCipher) Encrypt(ctx context.Context, scope domain.ScopeKey, id string, plaintext []byte) (domain.Envelope, error) {
	if err := scope.Check("scope"); err != nil {
		return domain.Envelope{}, err
	}
	k, err := c.currentKey(ctx, scope)
	if err != nil {
		return domain.Envelope{}, err
	}
	nonce, err := c.nonce()
	if err != nil {
		return domain.Envelope{}, err
	}
	data, err := seal(k.key, nonce, plaintext, dataAAD(scope, id, k.id))
	if err != nil {
		return domain.Envelope{}, err
	}
	_, version, _ := parseKeyID(k.id)
	return domain.Envelope{KeyID: k.id, Version: version, Data: data}, nil
}

// Decrypt implements domain.Cipher.
func (c *EnvelopeCipher) Decrypt(ctx context.Context, scope domain.ScopeKey, id string, e domain.Envelope) ([]byte, error) {
	if err := scope.Check("scope"); err != nil {
		return nil, err
	}
	ks, _, ok := parseKeyID(e.KeyID)
	if !ok || ks != scope {
		return nil, gone("a value sealed under key " + e.KeyID + " is not this scope's (" + string(scope) + ")")
	}
	k, err := c.unwrap(ctx, e.KeyID)
	if err != nil {
		return nil, err
	}
	return open(k, e.Data, dataAAD(scope, id, e.KeyID))
}

// unwrap is the key a key id names, unwrapped down the chain (and kept).
func (c *EnvelopeCipher) unwrap(ctx context.Context, id string) ([]byte, error) {
	if id == rootKeyID {
		return c.root, nil
	}
	now := c.clock.Now()
	c.mu.Lock()
	h, ok := c.keys[id]
	c.mu.Unlock()
	if ok && now.Sub(h.at) < c.ttl() {
		return h.key, nil
	}
	scope, version, ok := parseKeyID(id)
	if !ok {
		return nil, gone("not a key id: " + id)
	}
	rec, err := c.store.Get(ctx, scope, KindKey, keyName(version))
	if domain.HasCode(err, domain.CodeSecretNotFound) {
		c.forget(func(h heldKey) bool { return h.id == id })
		return nil, gone("key " + id + " is destroyed, or was never made")
	}
	if err != nil {
		return nil, err
	}
	key, err := c.openKey(ctx, rec)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.keys[id] = heldKey{id: id, key: key, at: now}
	c.mu.Unlock()
	return key, nil
}

// openKey unwraps a key record with its parent's key.
func (c *EnvelopeCipher) openKey(ctx context.Context, rec Record) ([]byte, error) {
	parent, err := c.unwrap(ctx, rec.Envelope.KeyID)
	if err != nil {
		return nil, err
	}
	return open(parent, rec.Envelope.Data, keyAAD(rec.Scope, rec.Name))
}

// wrap seals key as scope's version under the parent's current key.
func (c *EnvelopeCipher) wrap(ctx context.Context, scope domain.ScopeKey, name string, key []byte) (domain.Envelope, error) {
	parentID, parentKey := rootKeyID, c.root
	if p, ok := scope.Parent(); ok {
		h, err := c.currentKey(ctx, p)
		if err != nil {
			return domain.Envelope{}, err
		}
		parentID, parentKey = h.id, h.key
	}
	nonce, err := c.nonce()
	if err != nil {
		return domain.Envelope{}, err
	}
	data, err := seal(parentKey, nonce, key, keyAAD(scope, name))
	if err != nil {
		return domain.Envelope{}, err
	}
	_, pv, _ := parseKeyID(parentID)
	return domain.Envelope{KeyID: parentID, Version: pv, Data: data}, nil
}

// newest is the scope's newest key record, ok false when it has none.
func (c *EnvelopeCipher) newest(ctx context.Context, scope domain.ScopeKey) (Record, int, bool, error) {
	rs, err := c.store.List(ctx, Filter{Scope: scope, Kind: KindKey})
	if err != nil {
		return Record{}, 0, false, err
	}
	best, bestV := Record{}, 0
	for _, r := range rs {
		if v, err := strconv.Atoi(strings.TrimPrefix(r.Name, "v")); err == nil && strings.HasPrefix(r.Name, "v") && v > bestV {
			best, bestV = r, v
		}
	}
	return best, bestV, bestV > 0, nil
}

// currentKey is the key a new seal at scope takes: its newest, made (v1)
// when it has none. Two nodes making one at once: one write wins, the
// other reads it.
func (c *EnvelopeCipher) currentKey(ctx context.Context, scope domain.ScopeKey) (heldKey, error) {
	now := c.clock.Now()
	c.mu.Lock()
	h, ok := c.current[scope]
	c.mu.Unlock()
	if ok && now.Sub(h.at) < c.ttl() {
		return h, nil
	}
	for range writeAttempts {
		rec, v, found, err := c.newest(ctx, scope)
		if err != nil {
			return heldKey{}, err
		}
		if found {
			key, err := c.openKey(ctx, rec)
			if err != nil {
				return heldKey{}, err
			}
			return c.hold(scope, keyID(scope, v), key, now), nil
		}
		key, err := c.makeKey(ctx, scope, 1)
		if domain.HasCode(err, CodeVersion) {
			continue // another node made it first
		}
		if err != nil {
			return heldKey{}, err
		}
		return c.hold(scope, keyID(scope, 1), key, now), nil
	}
	return heldKey{}, domain.Conflict(CodeVersion, "the key of "+string(scope)+" is being made elsewhere; try again")
}

func (c *EnvelopeCipher) hold(scope domain.ScopeKey, id string, key []byte, now time.Time) heldKey {
	h := heldKey{id: id, key: key, at: now}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.current[scope] = h
	c.keys[id] = h
	return h
}

// makeKey writes scope's version v, a new random key wrapped by the
// parent's current key; CodeVersion when the version exists.
func (c *EnvelopeCipher) makeKey(ctx context.Context, scope domain.ScopeKey, v int) ([]byte, error) {
	key := make([]byte, RootKeyBytes)
	if _, err := io.ReadFull(c.entropy(), key); err != nil {
		return nil, domain.Internal("the envelope cipher has no entropy", err)
	}
	env, err := c.wrap(ctx, scope, keyName(v), key)
	if err != nil {
		return nil, err
	}
	rec := Record{Scope: scope, Kind: KindKey, Name: keyName(v), Envelope: env, Version: 1, CreatedAt: c.clock.Now().UTC()}
	if err := c.store.Write(ctx, rec, 0); err != nil {
		return nil, err
	}
	return key, nil
}

// Rotated is what a rotation did: the scope's new key, the child keys
// rewrapped under it and the plane's records at the scope resealed.
type Rotated struct {
	Scope     domain.ScopeKey `json:"scope"`
	KeyID     string          `json:"key_id"`
	Rewrapped int             `json:"rewrapped"`
	Resealed  int             `json:"resealed"`
}

// Rotate makes scope's next key and moves what the plane holds onto it:
// each child scope's keys wrapped under an older version are rewrapped,
// and the plane's records at the scope sealed under one are resealed. The
// older versions stay, so a row sealed under them still opens; a rotation
// that stopped halfway is finished by the next.
func (c *EnvelopeCipher) Rotate(ctx context.Context, scope domain.ScopeKey) (Rotated, error) {
	out := Rotated{Scope: scope}
	if err := scope.Check("scope"); err != nil {
		return out, err
	}
	if _, err := c.currentKey(ctx, scope); err != nil {
		return out, err
	}
	_, v, _, err := c.newest(ctx, scope)
	if err != nil {
		return out, err
	}
	key, err := c.makeKey(ctx, scope, v+1)
	if err != nil {
		return out, err
	}
	now := c.clock.Now()
	h := c.hold(scope, keyID(scope, v+1), key, now)
	out.KeyID = h.id

	// the children's keys, rewrapped
	under, err := c.store.List(ctx, Filter{Scope: scope, Under: true, Kind: KindKey})
	if err != nil {
		return out, err
	}
	for _, r := range under {
		if parent, ok := r.Scope.Parent(); !ok || parent != scope || r.Envelope.KeyID == h.id {
			continue
		}
		child, err := c.openKey(ctx, r)
		if err != nil {
			return out, err
		}
		env, err := c.wrap(ctx, r.Scope, r.Name, child)
		if err != nil {
			return out, err
		}
		next := r
		next.Envelope, next.Version = env, r.Version+1
		if err := c.store.Write(ctx, next, r.Version); err != nil {
			return out, err
		}
		out.Rewrapped++
	}

	// the plane's own records at the scope, resealed
	recs, err := c.store.List(ctx, Filter{Scope: scope, Kind: KindSecret})
	if err != nil {
		return out, err
	}
	// and the node's own, which a rotation would otherwise strand
	nodes, err := c.store.List(ctx, Filter{Scope: scope, Kind: KindNode})
	if err != nil {
		return out, err
	}
	recs = append(recs, nodes...)
	for _, r := range recs {
		moved := false
		next := r
		reseal := func(e domain.Envelope) (domain.Envelope, error) {
			if e.KeyID == h.id {
				return e, nil
			}
			pt, err := c.Decrypt(ctx, scope, r.ID(), e)
			if err != nil {
				return e, err
			}
			moved = true
			return c.Encrypt(ctx, scope, r.ID(), pt)
		}
		if next.Envelope, err = reseal(r.Envelope); err != nil {
			return out, err
		}
		if r.Previous != nil {
			p := *r.Previous
			if p.Envelope, err = reseal(p.Envelope); err != nil {
				return out, err
			}
			next.Previous = &p
		}
		if !moved {
			continue
		}
		next.Version = r.Version + 1
		if err := c.store.Write(ctx, next, r.Version); err != nil {
			return out, err
		}
		out.Resealed++
	}
	return out, nil
}

// Destroy implements domain.Destroyer: the scope's keys and every key
// below it leave the store and this node's memory.
func (c *EnvelopeCipher) Destroy(ctx context.Context, scope domain.ScopeKey) error {
	if err := scope.Check("scope"); err != nil {
		return err
	}
	keys, err := c.store.List(ctx, Filter{Scope: scope, Under: true, Kind: KindKey})
	if err != nil {
		return err
	}
	c.Drop(Change{Scope: scope})
	for _, r := range keys {
		if _, err := c.store.Delete(ctx, r.Scope, KindKey, r.Name); err != nil {
			return err
		}
	}
	c.Drop(Change{Scope: scope})
	return nil
}

// Drop forgets the keys a change touched: a key record's scope, or (a
// change with no kind) every scope at and below one. The chain's watch
// hands it what another node changed.
func (c *EnvelopeCipher) Drop(ch Change) {
	if ch.Kind == KindSecret || ch.Kind == KindNode {
		return
	}
	c.forget(func(h heldKey) bool {
		s, _, ok := parseKeyID(h.id)
		return ok && ch.Scope.Covers(s)
	})
	c.mu.Lock()
	defer c.mu.Unlock()
	for s := range c.current {
		if ch.Scope.Covers(s) {
			delete(c.current, s)
		}
	}
}

func (c *EnvelopeCipher) forget(match func(heldKey) bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, h := range c.keys {
		if match(h) {
			delete(c.keys, id)
		}
	}
	for s, h := range c.current {
		if match(h) {
			delete(c.current, s)
		}
	}
}
