package secrets

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
)

// DefaultCacheTTL is how long a node serves a secret it read before it
// reads the record's version again.
const DefaultCacheTTL = 30 * time.Second

// Chain is the node's domain.SecretResolver (docs/configuration-model.md
// §7, "The resolution chain"): a reference resolves most specific first
// against the call's context, participant, partition, app, environment,
// in the secret plane; "secret:<kind>/<name>" pins one of those scopes;
// and a bare name no scope holds goes on to the fallback (the node's
// environment, secrets.Env, or what arbor.WithSecretResolver wired), so
// every reference that resolved before the plane still does. A body that
// names no record ("kv/data/x") goes to the fallback alone.
//
// It keeps a per-node cache keyed by the record's version: an entry is
// served for the TTL, then the record is read again and its value opened
// only when the version moved. A write through this node's plane drops the
// entry at once, and so does a change a Watcher store tells (Postgres's
// notify; Watch is the node's service for it).
type Chain struct {
	plane    *Plane
	fallback domain.SecretResolver
	env      Env // what a "${NAME}" and the default fallback read (SetEnv)
	clock    domain.Clock
	ttl      time.Duration
	logger   *slog.Logger

	mu    sync.Mutex
	cache map[cacheKey]cached

	observers []func(Change) // told of every change the watch hears (Observe)
	dropped   func(Change)   // a test's hook, after a drop
	watching  func()         // a test's hook, once a watch started
}

var (
	_ domain.SecretChain = (*Chain)(nil)
	_ EnvReader          = (*Chain)(nil)
)

type cacheKey struct {
	scope domain.ScopeKey
	name  string
}

type cached struct {
	found   bool
	value   string
	version int
	at      time.Time
}

// NewChain is the chain over plane, then fallback (Env when nil); ttl 0 is
// DefaultCacheTTL. It drops its cache entries on the plane's own writes.
func NewChain(plane *Plane, fallback domain.SecretResolver, clock domain.Clock, ttl time.Duration, logger *slog.Logger) *Chain {
	if fallback == nil {
		fallback = Env{}
	}
	env, _ := fallback.(Env)
	if ttl <= 0 {
		ttl = DefaultCacheTTL
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	c := &Chain{plane: plane, fallback: fallback, env: env, clock: clock, ttl: ttl, logger: logger, cache: map[cacheKey]cached{}}
	plane.changed = c.drop
	return c
}

// SetEnv is the environment the chain reads for a "${NAME}" reference: its
// list and its lookup (the root's, from --env-refs). When the fallback is
// an Env it is that one; a composer's own fallback is theirs (the node
// holds only the reserved names against it, ResolveIn).
func (c *Chain) SetEnv(e Env) {
	c.env = e
	if _, ok := c.fallback.(Env); ok {
		c.fallback = e
	}
}

// ReadEnvRef implements EnvReader.
func (c *Chain) ReadEnvRef(name string) (string, bool, error) { return c.env.ReadEnvRef(name) }

// viaFallback asks the fallback: never for a variable the node reserves
// (domain.NodeEnvNames), whichever resolver the composer wired.
func (c *Chain) viaFallback(ctx context.Context, ref string) (string, error) {
	if c.env.Policy.Reserved(ref) {
		return "", envRefRefused(ref)
	}
	return c.fallback.Resolve(ctx, ref)
}

// Fallback is what the chain asks after the plane: the root key's resolver.
func (c *Chain) Fallback() domain.SecretResolver { return c.fallback }

// Resolve implements domain.SecretResolver: the environment's scope, then
// the fallback.
func (c *Chain) Resolve(ctx context.Context, ref string) (string, error) {
	return c.ResolveIn(ctx, domain.SecretContext{}, ref)
}

// ResolveIn implements domain.SecretChain.
func (c *Chain) ResolveIn(ctx context.Context, in domain.SecretContext, ref string) (string, error) {
	// the root key's reference, in any spelling, and a name the node keeps
	// for itself are refused before anything reads: not the plane, and not
	// the fallback (an embedder's resolver) in its place
	if domain.UnsafeSecretRefBody(strings.TrimSpace(ref)) {
		return "", domain.Invalid("a secret reference holds a control character", domain.UnsafeSecretRefRefusal("secret"))
	}
	if c.env.Policy.NamesRootKey(ref) {
		if c.env.Policy.Reserved(ref) {
			return "", envRefRefused(ref) // the variable's own refusal, as before
		}
		return "", rootKeyRefused()
	}
	pin, name, ok, err := domain.ParseSecretRecordRef(ref)
	if err != nil {
		return "", err
	}
	if !ok {
		return c.viaFallback(ctx, ref)
	}
	if pin != "" {
		scope, ok := in.Pin(pin)
		if !ok {
			return "", &domain.Error{Code: domain.CodeSecretNotFound, Reason: "secret " + ref + " names the " + string(pin) + " scope and this call is made for none"}
		}
		v, found, err := c.lookup(ctx, scope, name)
		if err != nil {
			return "", err
		}
		if !found {
			return "", &domain.Error{Code: domain.CodeSecretNotFound, Reason: "secret " + name + " not found at " + string(scope)}
		}
		return v, nil
	}
	for _, scope := range in.Scopes() {
		v, found, err := c.lookup(ctx, scope, name)
		if err != nil {
			return "", err
		}
		if found {
			return v, nil
		}
	}
	return c.viaFallback(ctx, ref)
}

// lookup is one scope's secret through the cache.
func (c *Chain) lookup(ctx context.Context, scope domain.ScopeKey, name string) (string, bool, error) {
	k := cacheKey{scope, name}
	now := c.clock.Now()
	c.mu.Lock()
	e, had := c.cache[k]
	c.mu.Unlock()
	if had && now.Sub(e.at) < c.ttl {
		return e.value, e.found, nil
	}
	r, err := c.plane.Store.Get(ctx, scope, KindSecret, name)
	switch {
	case domain.HasCode(err, domain.CodeSecretNotFound):
		c.put(k, cached{at: now})
		return "", false, nil
	case err != nil:
		return "", false, err
	}
	if had && e.found && e.version == r.Version {
		e.at = now
		c.put(k, e)
		return e.value, true, nil
	}
	v, err := c.plane.open(ctx, scope, name, r.Envelope)
	if err != nil {
		return "", false, err
	}
	c.put(k, cached{found: true, value: v, version: r.Version, at: now})
	return v, true, nil
}

func (c *Chain) put(k cacheKey, e cached) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cache[k] = e
}

// drop forgets what a change touched: one record, or (a change with no
// name) every record at the scope and below it.
func (c *Chain) drop(ch Change) {
	if c.dropped != nil {
		defer c.dropped(ch)
	}
	if ch.Kind == KindKey || ch.Kind == KindNode {
		return // the chain caches secrets alone
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if ch.Name != "" {
		delete(c.cache, cacheKey{ch.Scope, ch.Name})
		return
	}
	for k := range c.cache {
		if ch.Scope.Covers(k.scope) {
			delete(c.cache, k)
		}
	}
}

// Observe has f told of every change the watch hears from another node:
// the envelope cipher's key cache drops a destroyed or rotated key so.
// Call before Watch starts.
func (c *Chain) Observe(f func(Change)) { c.observers = append(c.observers, f) }

// flush forgets everything: a watch that was lost may have missed changes.
func (c *Chain) flush() {
	c.mu.Lock()
	defer c.mu.Unlock()
	clear(c.cache)
}

// Watch is the node's service over a Watcher store: every change another
// node makes drops this node's entry at once. A watch that ends (the
// connection lost) flushes the cache and starts again after retry; it
// returns when ctx is done, or at once for a store that is no Watcher.
func (c *Chain) Watch(ctx context.Context, retry func(context.Context) bool) {
	w, ok := c.plane.Store.(Watcher)
	if !ok {
		return
	}
	for ctx.Err() == nil {
		ch, err := w.Watch(ctx)
		if err == nil {
			if c.watching != nil {
				c.watching()
			}
			for change := range ch {
				c.drop(change)
				for _, f := range c.observers {
					f(change)
				}
			}
		} else {
			c.logger.WarnContext(ctx, "the secret plane's watch did not start; the cache's TTL bounds what this node serves", slog.String("error", err.Error()))
		}
		c.flush()
		if ctx.Err() != nil || retry == nil || !retry(ctx) {
			return
		}
	}
}
