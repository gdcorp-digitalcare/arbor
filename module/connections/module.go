// Package connections is the connections module (docs/2026-11-10-design-connections.md):
// the per-holder authorizations an app needs to reach a downstream service
// as a person, a tenant or itself, acquired by OAuth at the edge. A bundle
// declares them (uses.connections); the environment holds the recipes (how
// a provider authorizes: domain.ConnectionRecipe, the catalog's record); a
// holder authorizes through the flow (Authorize, then the provider's
// redirect to the node's public callback, Callback), and the tokens land in
// the secret plane at the holder's scope under the connection's name, one
// record {access, refresh?, expires_at, scopes, obtained_at}. Refresh keeps
// a token live under a lease (one node refreshes), Revoke ends it.
//
// The module's own store keeps the ten-minute authorize states and each
// holder's status (scopes, when obtained and expiring, expired), never a
// token: a token is the plane's, and no route, log line, span or error of
// this module carries one, nor a code, a verifier or a client secret. It
// imports domain and module only; the root wires the store, the plane, the
// recipes, the cipher, the transport and the public URL.
package connections

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
)

// Name is the module's name.
const Name = domain.ConnectionsModule

// The module's actions: reading and changing a holder's connections that
// are not the caller's own (a partition's, beside the declared role's
// members).
const (
	ActionRead  = "connections.read"
	ActionWrite = "connections.write"
)

// CallbackPath is the node's callback a provider redirects to, under the
// node's public URL.
const CallbackPath = "/v1/connections/callback"

// Defaults.
const (
	DefaultStateTTL      = 10 * time.Minute
	DefaultRefreshWithin = time.Minute
	DefaultLeaseTTL      = 30 * time.Second
	DefaultSweepEvery    = 5 * time.Minute
	// DefaultBy is who the module writes the plane's records as.
	DefaultBy = "service:connections"
)

// Secrets is the secret plane as the module uses it (secrets.Plane): a
// holder's token record put the first time, rotated on a refresh (the
// previous value readable for the grace), read, deleted.
type Secrets interface {
	Put(ctx context.Context, scope domain.ScopeKey, name, value, by string) (domain.SecretRecord, error)
	Rotate(ctx context.Context, scope domain.ScopeKey, name, value, by string) (domain.SecretRecord, error)
	Value(ctx context.Context, scope domain.ScopeKey, name string) (string, int, error)
	Delete(ctx context.Context, scope domain.ScopeKey, name string) (bool, error)
}

// Recipes is the environment's recipes (the catalog's): read, and an mcp
// recipe's registration written (Register).
type Recipes interface {
	GetConnectionRecipe(ctx context.Context, name string) (domain.ConnectionRecipe, error)
	PutConnectionRecipe(ctx context.Context, r domain.ConnectionRecipe) error
}

// Deps are what the module is built over.
type Deps struct {
	Store   Store
	Clock   domain.Clock
	Secrets Secrets
	Recipes Recipes
	// Cipher seals a state's PKCE verifier under the app's scope (nil:
	// domain.IdentityCipher, an unencrypted node).
	Cipher domain.Cipher
	// Resolve resolves a recipe's client secret reference in the app's
	// context (the node's chain); nil refuses a recipe that names one.
	Resolve func(ctx context.Context, in domain.SecretContext, ref string) (string, error)
	// Entropy is where states and verifiers are drawn from (the root's
	// crypto/rand); required.
	Entropy io.Reader
	// PublicURL is the node's base URL as a provider's redirect reaches it
	// (--public-url); "" refuses every authorize with the reason.
	PublicURL string
	// Transport carries the token endpoint's and the revocation endpoint's
	// calls (nil: http.DefaultTransport); a test's fake provider here.
	Transport http.RoundTripper
	// Node is this node's id, a refresh lease's owner.
	Node string
	// By is who the plane's records are written as (DefaultBy).
	By string
	// StateTTL, RefreshWithin, LeaseTTL and SweepEvery: the defaults when 0.
	StateTTL      time.Duration
	RefreshWithin time.Duration
	LeaseTTL      time.Duration
	SweepEvery    time.Duration
	// After is the timer the sweep waits on (nil: time.After).
	After func(time.Duration) <-chan time.Time
	// Tick is the timer the loop's own wait arms (its poll, its retry's wake): nil is After. A test that makes each pass itself gives one
	// that never fires; After stays the deadlines' (a bound a call or a run must keep).
	Tick func(d time.Duration) <-chan time.Time
	// Logger is the module's log; nil discards.
	Logger *slog.Logger
	// Answer answers one held call waiting for an authorization the
	// callback just finished (a call_answer posted to the actor as the
	// module's service, docs/2026-11-10-design-connections.md §6); nil answers none.
	// The root hands it, over the post use case.
	Answer func(ctx context.Context, w Wait) error
	// HoldTimeout is how long a wait is kept: a connection's hold's own
	// timeout (0: domain.DefaultHeldTimeout).
	HoldTimeout time.Duration
}

// Module is the connections module on one node. Safe for concurrent use.
type Module struct {
	d      Deps
	client *http.Client
	// refreshing is this node's lock per (holder, name) a refresh holds
	refreshing sync.Map
}

var (
	_ module.Module             = (*Module)(nil)
	_ module.PartitionDeleter   = (*Module)(nil)
	_ module.ParticipantDeleter = (*Module)(nil)
)

// New checks d and applies its defaults.
func New(d Deps) (*Module, error) {
	if d.Store == nil || d.Clock == nil || d.Secrets == nil || d.Recipes == nil || d.Entropy == nil {
		return nil, domain.Internal("connections: a store, a clock, the secret plane, the recipes and entropy are required", nil)
	}
	if d.Cipher == nil {
		d.Cipher = domain.IdentityCipher{}
	}
	if d.Transport == nil {
		d.Transport = http.DefaultTransport
	}
	if d.By == "" {
		d.By = DefaultBy
	}
	if d.StateTTL <= 0 {
		d.StateTTL = DefaultStateTTL
	}
	if d.RefreshWithin <= 0 {
		d.RefreshWithin = DefaultRefreshWithin
	}
	if d.LeaseTTL <= 0 {
		d.LeaseTTL = DefaultLeaseTTL
	}
	if d.SweepEvery <= 0 {
		d.SweepEvery = DefaultSweepEvery
	}
	if d.HoldTimeout <= 0 {
		d.HoldTimeout = domain.DefaultHeldTimeout
	}
	if d.After == nil {
		d.After = time.After
	}
	if d.Tick == nil {
		d.Tick = d.After
	}
	if d.Logger == nil {
		d.Logger = slog.New(slog.DiscardHandler)
	}
	d.PublicURL = strings.TrimRight(d.PublicURL, "/")
	return &Module{d: d, client: &http.Client{Transport: d.Transport, Timeout: 30 * time.Second,
		// a token endpoint answers; it never redirects a POST somewhere else
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

// Store is the module's store (for tests and the composition root).
func (m *Module) Store() Store { return m.d.Store }

// Run is the module's node service: every SweepEvery it removes the
// authorize states that expired and the waits whose calls timed out, until
// ctx is done. A failed pass is
// logged and tried again on the next.
func (m *Module) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.d.Tick(m.d.SweepEvery):
		}
		if n, err := m.d.Store.SweepStates(ctx, m.d.Clock.Now()); err != nil {
			m.d.Logger.WarnContext(ctx, "connections: the state sweep failed", slog.Any("error", err))
		} else if n > 0 {
			m.d.Logger.InfoContext(ctx, "connections: swept expired authorize states", slog.Int("states", n))
		}
		if n, err := m.d.Store.SweepWaits(ctx, m.d.Clock.Now()); err != nil {
			m.d.Logger.WarnContext(ctx, "connections: the wait sweep failed", slog.Any("error", err))
		} else if n > 0 {
			m.d.Logger.InfoContext(ctx, "connections: swept the waits of held calls that timed out", slog.Int("waits", n))
		}
	}
}

// ---- the catalog ------------------------------------------------------------------------------

// Name is "connections".
func (m *Module) Name() string { return Name }

// Declare checks uses.connections (domain.ParseConnections) and returns it
// in wire form: the names, each a recipe, its scopes, its holders as a list.
func (m *Module) Declare(decl json.RawMessage) (module.Declared, error) {
	decls, err := domain.ParseConnections(decl)
	if err != nil {
		return nil, err
	}
	for name, d := range decls {
		d.As = d.Holders()
		decls[name] = d
	}
	raw, err := json.Marshal(decls)
	if err != nil {
		return nil, domain.Internal("connections: encode the declaration", err)
	}
	return raw, nil
}

// Actions: read and write a holder's connections that are not the
// caller's own.
func (m *Module) Actions() []module.Action {
	return []module.Action{
		{Name: ActionRead, Description: "read the app's and the session's partition's connections (their status, never a token)"},
		{Name: ActionWrite, Description: "authorize and revoke the session's partition's connections"},
	}
}

// Routes: none under the module's mount. The flow's routes are the edge's
// own (/v1/apps/{app}/connections/…, the public callback), served through
// the module's operations by the root.
func (m *Module) Routes() []module.Route { return nil }

// Views: none yet (the console's handoff names the connect link).
func (m *Module) Views() []module.View { return nil }

// Settings is nil: what a connection needs of the environment is its
// recipe, a record of its own, not a key of the configuration.
func (m *Module) Settings() *module.Settings { return nil }

// ---- the kernel's lifecycle -------------------------------------------------------------------

// A connection is its holder's, never a session's: the lifecycle keeps
// nothing per session.
func (m *Module) SessionClosed(context.Context, module.SessionRef) error  { return nil }
func (m *Module) SessionDeleted(context.Context, module.SessionRef) error { return nil }
func (m *Module) SessionForked(context.Context, module.SessionRef, module.SessionRef, int64, time.Time) error {
	return nil
}

// SessionExport is the empty object: nothing is the session's.
func (m *Module) SessionExport(context.Context, module.SessionRef) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}

// For gives an actor nothing yet: the hold on first use and
// ctx.needConnection are N3's (docs/2026-11-10-design-connections.md §6).
func (m *Module) For(module.ActorScope, module.Declared) module.Capability { return noCapability{} }

type noCapability struct{}

func (noCapability) Tools() []module.Tool                        { return nil }
func (noCapability) Methods() map[string]module.Method           { return nil }
func (noCapability) Context(ctx context.Context) (string, error) { return module.NoContext(ctx) }

// DeletePartition removes the partition's statuses when the partition is
// erased (its scope of the plane is erased by the erase itself).
func (m *Module) DeletePartition(ctx context.Context, app, partition string) error {
	_, err := m.d.Store.DeleteHolder(ctx, PartitionHolder(app, partition))
	return err
}

// DeleteParticipant removes a person's statuses when their data is erased
// (their scope of the plane, the tokens, is erased by the erase itself).
func (m *Module) DeleteParticipant(ctx context.Context, app, subject string) error {
	_, err := m.d.Store.DeleteHolder(ctx, ParticipantHolder(app, subject))
	return err
}

// SessionPurged implements module.SessionPurger.
//
// A purged session takes the flows in progress and the held calls that name
// it, whatever the holder: nothing of it is left to answer (the module is
// told of every purged session, declared by its bundle or not). A holder's
// authorization is the holder's own, never a session's, and stays.
func (m *Module) SessionPurged(ctx context.Context, s module.SessionRef) error {
	_, err := m.d.Store.DeleteSession(ctx, s.ID)
	return err
}
