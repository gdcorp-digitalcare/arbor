package usecase

import (
	"context"
	"fmt"
	"slices"

	"github.com/loaapp/arbor/domain"
)

// Route modes (model.md §4 "Route modes: how a front door picks the root
// instance"): a client addresses a root by its definition's name, and the
// caller's key picks the row — the one row of a singleton, or the caller's
// own instance of an instanced root, made on demand.

// RootTarget is the row a caller reaches by a root's name.
type RootTarget struct {
	Name string
	Mode domain.InstanceMode
	Key  string // the caller's key; "" for a singleton
	// Agent is the row; nil when an instanced root has none for the key yet
	// (FindRoot only: OpenRoot makes it).
	Agent   *domain.Agent
	Created bool // OpenRoot made the row
}

// Roots resolves and opens roots by name.
// A delegated caller is the person it acts for (domain.Delegated): its
// instance is the one reached, and a message posted that way records the
// real caller as posted_by.
type Roots struct {
	Coord interface {
		domain.Actors
	}
	Archives ArchiveReader // nil: an archived session's roots are unavailable
	Clock    domain.Clock
	IDs      domain.IDGen
}

// FindRoot is the row the caller reaches by the root's name, never making
// one: a singleton's row, or the caller's open instance (Agent nil when
// none yet), and a root whose gate does not admit the caller is not found.
// The caller must be able to read the session; an instanced
// root's key must resolve for them (domain.Caller.InstanceKey).
func (u Roots) FindRoot(ctx context.Context, c domain.Caller, name string) (RootTarget, error) {
	session, m, err := u.load(ctx, c)
	if err != nil {
		return RootTarget{}, err
	}
	if !c.May(domain.ActionRead) {
		return RootTarget{}, c.Refuse("no read grant on this session")
	}
	t, err := targetOf(m, c, name)
	if err != nil {
		return RootTarget{}, err
	}
	agents, err := sessionActors(ctx, u.Coord, u.Archives, session)
	if err != nil {
		return RootTarget{}, err
	}
	t.Agent = findRootRow(agents, name, t.Key)
	if t.Agent != nil {
		// as the caller reads it (model.md §4 "What a participant reads"): a
		// root whose gate does not admit the caller is no root of theirs
		f := c.ReadFilter(agents)
		if !f.Reaches(t.Agent.ID) {
			return RootTarget{}, domain.NotFound("root", name)
		}
		a := f.Agent(*t.Agent)
		t.Agent = &a
	}
	return t, nil
}

// OpenRoot is FindRoot that makes the caller's instance when there is
// none (domain.Actors.EnsureRootInstance), after checking the
// caller holds action (post, or tail) on it: a participant may open only
// its own instance. A singleton's row is never made here.
func (u Roots) OpenRoot(ctx context.Context, c domain.Caller, name string, action domain.Action) (RootTarget, error) {
	session, m, err := u.load(ctx, c)
	if err != nil {
		return RootTarget{}, err
	}
	if session.Status == domain.SessionArchived {
		return RootTarget{}, domain.ErrSessionArchived(session.ID)
	}
	t, err := targetOf(m, c, name)
	if err != nil {
		return RootTarget{}, err
	}
	agents, err := u.Coord.ListAgents(ctx, session.ID)
	if err != nil {
		return RootTarget{}, err
	}
	t.Agent = findRootRow(agents, name, t.Key)
	if t.Agent != nil || !t.Mode.Instanced() {
		if t.Agent == nil {
			return RootTarget{}, domain.NotFound("agent", name)
		}
		return t, nil
	}
	// The grant is checked on the row the caller would reach, before it
	// exists: nobody opens an instance they could not talk to.
	prospective := domain.Agent{ID: "(new)", SessionID: session.ID, DefinitionURN: domain.DefinitionURN(session.App, name, session.Release), InstanceKey: t.Key}
	if !c.Reaches(action, prospective) {
		return RootTarget{}, c.Refuse("no " + string(action) + " grant on this root")
	}
	if session.Status != domain.SessionRunning {
		return RootTarget{}, domain.Conflict(domain.CodeSessionClosing, fmt.Sprintf("session %q is %s", session.ID, session.Status)).WithRetryable(false)
	}
	inst, err := u.instance(ctx, session, m, agents, name, t.Key)
	if err != nil {
		return RootTarget{}, err
	}
	a, created, err := u.Coord.EnsureRootInstance(ctx, inst, u.Clock.Now())
	if err != nil {
		return RootTarget{}, err
	}
	t.Agent, t.Created = &a, created
	return t, nil
}

// OpenInstance opens the instance of the key-keyed root name
// (domain.InstanceKeyed) for key, or finds the open one: one row per key,
// chosen here (key "" has the node mint one), never derived from the
// caller. The caller must hold post on the row it would reach (the root's
// gate; an internal root grants no one), as OpenRoot asks. A root of
// another mode is req.invalid.params (field root), a bad key
// req.invalid.instance_key.
// OpenInstanceThrough is OpenInstance through app's ingress (the instances
// route): the session must be the app's and have come through that ingress
// or none (domain.Caller.CameThrough).
func (u Roots) OpenInstanceThrough(ctx context.Context, c domain.Caller, app, ingress, name, key string) (RootTarget, error) {
	if err := c.CameThrough(app, ingress); err != nil {
		return RootTarget{}, err
	}
	return u.OpenInstance(ctx, c, name, key)
}

func (u Roots) OpenInstance(ctx context.Context, c domain.Caller, name, key string) (RootTarget, error) {
	session, m, err := u.load(ctx, c)
	if err != nil {
		return RootTarget{}, err
	}
	if session.Status == domain.SessionArchived {
		return RootTarget{}, domain.ErrSessionArchived(session.ID)
	}
	def, ok := m.Agents[name]
	if !ok || !slices.Contains(m.Roots, name) {
		return RootTarget{}, domain.NotFound("root", name)
	}
	if def.InstanceMode() != domain.InstanceKeyed {
		return RootTarget{}, domain.Invalid(fmt.Sprintf("root %q is not instanced by a key (its mode is %s); only a root declaring instance: 'key' opens an instance by key", name, def.InstanceMode()),
			domain.FieldDetail("root", "not_keyed", string(def.InstanceMode())))
	}
	if key == "" {
		key = u.IDs.NewID()
	}
	if err := domain.CheckInstanceKey(key); err != nil {
		return RootTarget{}, err
	}
	t := RootTarget{Name: name, Mode: domain.InstanceKeyed, Key: key}
	agents, err := u.Coord.ListAgents(ctx, session.ID)
	if err != nil {
		return RootTarget{}, err
	}
	prospective := domain.Agent{ID: "(new)", SessionID: session.ID, DefinitionURN: domain.DefinitionURN(session.App, name, session.Release), InstanceKey: key}
	if !c.Reaches(domain.ActionPost, prospective) {
		return RootTarget{}, c.Refuse("no post grant on this root")
	}
	if t.Agent = findRootRow(agents, name, key); t.Agent != nil {
		return t, nil
	}
	if session.Status != domain.SessionRunning {
		return RootTarget{}, domain.Conflict(domain.CodeSessionClosing, fmt.Sprintf("session %q is %s", session.ID, session.Status)).WithRetryable(false)
	}
	inst, err := u.instance(ctx, session, m, agents, name, key)
	if err != nil {
		return RootTarget{}, err
	}
	a, created, err := u.Coord.EnsureRootInstance(ctx, inst, u.Clock.Now())
	if err != nil {
		return RootTarget{}, err
	}
	t.Agent, t.Created = &a, created
	return t, nil
}

// load is the caller's session and its manifest.
func (u Roots) load(ctx context.Context, c domain.Caller) (domain.Session, domain.Manifest, error) {
	session, err := callerSession(c)
	if err != nil {
		return domain.Session{}, domain.Manifest{}, err
	}
	m, err := sessionManifest(session)
	if err != nil {
		return domain.Session{}, domain.Manifest{}, err
	}
	return session, m, nil
}

// targetOf resolves the root's mode and the caller's key.
func targetOf(m domain.Manifest, c domain.Caller, name string) (RootTarget, error) {
	def, ok := m.Agents[name]
	if !ok || !slices.Contains(m.Roots, name) {
		return RootTarget{}, domain.NotFound("root", name)
	}
	mode := def.InstanceMode()
	key, err := c.InstanceKey(mode)
	if err != nil {
		return RootTarget{}, err
	}
	return RootTarget{Name: name, Mode: mode, Key: key}, nil
}

// findRootRow is the open row of root name for key ("" = the singleton),
// or nil.
func findRootRow(agents []domain.Agent, name, key string) *domain.Agent {
	var found *domain.Agent
	for i := range agents {
		a := agents[i]
		if a.ParentID != "" || a.InstanceKey != key || a.Template() != name {
			continue
		}
		if key == "" {
			return &agents[i] // a singleton's one row, whatever its status
		}
		if a.Status != domain.AgentClosing && a.Status != domain.AgentClosed {
			found = &agents[i]
		}
	}
	return found
}

// instance builds the row an instanced root opens with for key, as
// CreateSession builds a singleton's (rootRow): modules resolved, settings
// stamped as the session pinned them, and the bindings its definition
// makes for it (definitionBindings). A root that taps this definition or
// the whole forest needs nothing new: its binding matches the instance by
// definition.
func (u Roots) instance(ctx context.Context, session domain.Session, m domain.Manifest, agents []domain.Agent, name, key string) (domain.RootInstance, error) {
	plan := u.stampPlan(session)
	singletonIDs := map[string]string{}
	for _, a := range agents {
		if a.ParentID == "" && a.InstanceKey == "" {
			singletonIDs[a.Template()] = a.ID
		}
	}
	modules, wiretap, err := resolveModules(name, m.Agents[name].Modules, singletonIDs, m)
	if err != nil {
		return domain.RootInstance{}, err
	}
	// the instance and its bindings carry the session's placement
	placed := domain.PlacedIDs(u.IDs, session.ID)
	id := placed.NewID()
	agent, boot, err := rootRow(rootSpec{app: session.App, version: session.Release, sessionID: session.ID, id: id, name: name, key: key,
		def: m.Agents[name], modules: modules, plan: plan, now: u.Clock.Now(), trace: domain.TraceContextFrom(ctx), bootID: u.IDs.NewID()})
	if err != nil {
		return domain.RootInstance{}, err
	}
	// the bundle's peer edges from this definition, as the open writes a
	// singleton's (model.md §2.1)
	agent.Granted = append(agent.Granted, m.PeerGrants(name)...)
	inst := domain.RootInstance{Agent: agent, Definition: name, Boot: boot, Bindings: definitionBindings(placed, m, name, id, wiretap)}
	return inst, nil
}

// stampPlan is the part of the session's plan rootRow stamps on a root,
// as the session pinned it (domain.SessionParams: the exposure per
// exposed root, the roots' caps and each definition's, the lifetimes): an instance opens from the
// pinned definition, never from the catalog.
func (u Roots) stampPlan(session domain.Session) sessionPlan {
	p := domain.ParamsOf(session)
	plan := sessionPlan{lifetimes: p.Lifetimes, rootCaps: domain.CloneCaps(p.RootCaps), agentCaps: p.AgentCaps, exposure: map[string]domain.HTTPConfig{}}
	// the pin is the exposure of each exposed instanced root
	// (instanceExposure), keyed by the root's name; an internal one has none
	for name, cfg := range p.Exposure {
		plan.exposure[name] = cfg
	}
	return plan
}

// instanceListing is every instanced root of m with the rows given, by
// definition name; a root with none lists none (never absent).
func instanceListing(m domain.Manifest, rows []domain.Agent) map[string][]InstanceRef {
	names := m.InstancedRoots()
	if len(names) == 0 {
		return nil
	}
	out := make(map[string][]InstanceRef, len(names))
	for _, n := range names {
		out[n] = []InstanceRef{}
	}
	for _, a := range rows {
		if a.ParentID != "" || a.InstanceKey == "" {
			continue
		}
		if list, ok := out[a.Template()]; ok {
			out[a.Template()] = append(list, InstanceRef{Key: a.InstanceKey, AgentID: a.ID, Status: a.Status})
		}
	}
	return out
}
