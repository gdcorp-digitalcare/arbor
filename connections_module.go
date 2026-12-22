package arbor

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"log/slog"
	"sync"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
	"github.com/loaapp/arbor/module"
	connmod "github.com/loaapp/arbor/module/connections"
	connmem "github.com/loaapp/arbor/module/connections/store/memory"
	connpg "github.com/loaapp/arbor/module/connections/store/postgres"
	connsqlite "github.com/loaapp/arbor/module/connections/store/sqlite"
	"github.com/loaapp/arbor/secrets"
	"github.com/loaapp/arbor/store/postgres"
	"github.com/loaapp/arbor/store/sqlite"
	"github.com/loaapp/arbor/usecase"
)

// The connections module (docs/2026-11-10-design-connections.md) is one of the
// node's standard modules: registered on every node, so every app may
// declare uses.connections (an environment refuses it with
// capability.arbor:connections: false), unless the composer registered
// another module of the name (WithModule). Its states and statuses live
// beside the kernel's tables (ConnectionsStore); the tokens are the secret
// plane's, at each holder's scope; the recipes are the catalog's records.

// withConnectionsModule adds the connections module to mods and returns it
// (nil when a composer registered its own module of the name).
func withConnectionsModule(ctx context.Context, mods []module.Module, cfg Config, deps Deps, stores Stores, plane *secrets.Plane, chain *secrets.Chain, cipher domain.Cipher, clock domain.Clock, logger *slog.Logger) ([]module.Module, *connmod.Module, *connectionsHost, error) {
	for _, m := range mods {
		if m != nil && m.Name() == connmod.Name {
			return mods, nil, nil, nil
		}
	}
	store := deps.ConnectionsStore
	if store == nil {
		var err error
		if store, err = ConnectionsStore(ctx, stores.Coord); err != nil {
			return nil, nil, nil, err
		}
	}
	host := &connectionsHost{}
	m, err := connmod.New(connmod.Deps{Tick: deps.ModuleAfter, Store: store, Clock: clock, Secrets: plane, Recipes: stores.Catalog, Cipher: cipher,
		Resolve: func(ctx context.Context, in domain.SecretContext, ref string) (string, error) {
			return secrets.ResolveRef(ctx, chain, in, ref)
		},
		// states and verifiers are bearer values: key material's source,
		// never the injected domain.Random
		Entropy: rand.Reader, PublicURL: cfg.PublicURL, Transport: deps.ConnectionsTransport, Node: cfg.NodeID,
		LeaseTTL: cfg.LeaseTTL, Logger: logger, Answer: host.Answer})
	if err != nil {
		return nil, nil, nil, err
	}
	return append(append([]module.Module{}, mods...), m), m, host, nil
}

// ConnectionsIdentity is who the module answers a held call as when the
// callback connects its holder: the connections service, the platform's
// machinery, privileged to answer a call addressed to the holder.
func ConnectionsIdentity() domain.Identity { return domain.ServiceIdentity(connmod.DefaultBy) }

// connectionsHost is the module's way to the node (connmod.Deps.Answer):
// the post use case, read when a callback answers (bind, once the App's
// use cases are built).
type connectionsHost struct {
	mu sync.RWMutex
	a  *App
}

func (h *connectionsHost) bind(a *App) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.a = a
}

// Answer answers one held call waiting on a connection the callback just
// connected: a call_answer whose result names the connection, posted to
// the actor as the connections service; the loop runs the tool again
// with the token there now (docs/2026-11-10-design-connections.md §6). The post
// checks it as any answer (domain.CheckCallAnswer): a call answered or
// timed out meanwhile is conflict.no_pending_call.
func (h *connectionsHost) Answer(ctx context.Context, w connmod.Wait) error {
	h.mu.RLock()
	a := h.a
	h.mu.RUnlock()
	if a == nil {
		return domain.Unavailable("connections: the node is not wired yet", nil)
	}
	ctx = domain.WithIdentity(ctx, ConnectionsIdentity())
	c, err := a.Callers.Session(ctx, w.Session)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(map[string]any{"subtype": domain.ClientEventCallAnswer, "call_id": w.CallID, "result": map[string]string{"connected": w.Name}})
	if err != nil {
		return domain.Internal("connections: encode the answer", err)
	}
	_, err = a.PostMessage.Do(ctx, c, usecase.PostMessageCmd{AgentID: w.Agent, Kind: domain.KindClientEvent, Payload: raw})
	return err
}

// ConnectionsStore is the connections module's store for a coordination
// store: its tables in the same database (SQLite through the kernel
// store's handle, Postgres through its pool), each migrated here; in
// process for any other store (the in-memory profile, a test's wrapper).
func ConnectionsStore(ctx context.Context, coord domain.CoordinationStore) (connmod.Store, error) {
	switch c := coord.(type) {
	case *sqlite.Store:
		s, err := connsqlite.New(c.DB())
		if err != nil {
			return nil, err
		}
		if err := checkSchema(ctx, coord, "connections"); err != nil {
			return nil, err
		}
		return s, nil
	case *postgres.CoordinationStore:
		s, err := connpg.New(ctx, c.Pool())
		if err != nil {
			return nil, err
		}
		if err := checkSchema(ctx, coord, "connections"); err != nil {
			return nil, err
		}
		return s, nil
	}
	return connmem.New(), nil
}

// participantModules is the registry as a participant's erase asks it
// (usecase.EraseParticipant): every module that keeps state about a person
// across sessions removes it.
type participantModules struct{ r *module.Registry }

func (p participantModules) DeleteParticipant(ctx context.Context, app, subject string) error {
	for _, name := range p.r.Names() {
		m, _ := p.r.Get(name)
		if d, ok := m.(module.ParticipantDeleter); ok {
			if err := d.DeleteParticipant(ctx, app, subject); err != nil {
				return err
			}
		}
	}
	return nil
}

// connectionFlow is the module as the use cases reach it
// (usecase.ConnectionFlow).
type connectionFlow struct{ m *connmod.Module }

func holderOf(h usecase.ConnectionHolderRef) connmod.Holder {
	return connmod.Holder{App: h.App, Kind: h.Kind, Key: h.Key}
}

func (f connectionFlow) Authorize(ctx context.Context, cmd usecase.ConnectionAuthorizeCmd) (usecase.ConnectionAuthorization, error) {
	a, err := f.m.Authorize(ctx, connmod.AuthorizeCmd{Holder: holderOf(cmd.Holder), Name: cmd.Name, Decl: cmd.Decl, Session: cmd.Session, ReturnTo: cmd.ReturnTo})
	return usecase.ConnectionAuthorization{URL: a.URL, State: a.State, ExpiresAt: a.ExpiresAt}, err
}

func (f connectionFlow) Callback(ctx context.Context, cmd usecase.ConnectionCallbackCmd) (usecase.ConnectionConnected, error) {
	c, err := f.m.Callback(ctx, connmod.CallbackCmd{Code: cmd.Code, State: cmd.State, Error: cmd.Error, ErrorDescription: cmd.ErrorDescription})
	if err != nil {
		return usecase.ConnectionConnected{}, err
	}
	return usecase.ConnectionConnected{App: c.Holder.App, Holder: c.Holder.Kind, Name: c.Name, ReturnTo: c.ReturnTo}, nil
}

func (f connectionFlow) Revoke(ctx context.Context, h usecase.ConnectionHolderRef, name string) (bool, error) {
	r, err := f.m.Revoke(ctx, holderOf(h), name)
	return r.AtProvider, err
}

func (f connectionFlow) Status(ctx context.Context, h usecase.ConnectionHolderRef) ([]usecase.ConnectionRecord, error) {
	all, err := f.m.Status(ctx, holderOf(h))
	if err != nil {
		return nil, err
	}
	out := make([]usecase.ConnectionRecord, len(all))
	for i, s := range all {
		out[i] = usecase.ConnectionRecord{Name: s.Name, Provider: s.Provider, Scopes: s.Scopes, ObtainedAt: s.ObtainedAt, ExpiresAt: s.ExpiresAt, Expired: s.Expired, Refreshable: s.Refreshable}
	}
	return out, nil
}

// registerRecipe is the recipe register route's use case over the module
// (nil when a composer replaced it: the route answers 503).
func (a *App) registerRecipe() interface {
	Do(ctx context.Context, name, clientID string) (usecase.RecipeView, error)
} {
	if a.Connections == nil {
		return nil
	}
	return usecase.RegisterRecipe{Registrar: a.Connections}
}

// connectionRoutes is the connection routes' use cases over the module
// (nil, the routes answering 503, when a composer replaced it).
func (a *App) connectionRoutes() *httpapi.Connections {
	if a.Connections == nil {
		return nil
	}
	flow := connectionFlow{m: a.Connections}
	return &httpapi.Connections{
		Authorize: usecase.AuthorizeConnection{Catalog: a.Stores.Catalog, Callers: a.Callers, Flow: flow},
		Complete:  usecase.CompleteConnection{Flow: flow},
		Revoke:    usecase.RevokeConnection{Catalog: a.Stores.Catalog, Callers: a.Callers, Flow: flow},
		Read:      usecase.ReadConnections{Catalog: a.Stores.Catalog, Callers: a.Callers, Flow: flow},
		Declared:  usecase.ReadDeclaredConnections{Catalog: a.Stores.Catalog},
	}
}
