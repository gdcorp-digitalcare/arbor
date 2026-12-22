package usecase

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// Connections (docs/2026-11-10-design-connections.md §4): a holder's authorization of
// a connection the app declares (uses.connections), acquired by OAuth at
// the edge. The use cases decide who the holder is (the caller's own
// subject, the app for an admin, the session's partition for a member of
// the declared role) and reach the connections module through
// ConnectionFlow, which the root adapts. Nothing here sees a token.

// ConnectionHolderRef is a holder: the app's participant by subject, its
// partition by key, or the app (Key "").
type ConnectionHolderRef struct {
	App  string
	Kind domain.ConnectionHolder
	Key  string
}

// ConnectionAuthorizeCmd is the module's authorize, as the use case asks it.
type ConnectionAuthorizeCmd struct {
	Holder   ConnectionHolderRef
	Name     string
	Decl     domain.ConnectionDecl
	Session  string
	ReturnTo string
}

// ConnectionAuthorization is where the person goes: the provider's URL,
// the state, its expiry.
type ConnectionAuthorization struct {
	URL       string    `json:"url"`
	State     string    `json:"state"`
	ExpiresAt time.Time `json:"expires_at"`
}

// ConnectionCallbackCmd is what the provider's redirect carried.
type ConnectionCallbackCmd struct {
	Code, State, Error, ErrorDescription string
}

// ConnectionConnected is a finished authorization.
type ConnectionConnected struct {
	App      string                  `json:"app"`
	Holder   domain.ConnectionHolder `json:"holder"`
	Name     string                  `json:"name"`
	ReturnTo string                  `json:"-"`
}

// ConnectionRecord is what the module knows of one holder's connection,
// never a token. Refreshable is whether a refresh token is held.
type ConnectionRecord struct {
	Name        string
	Provider    string
	Scopes      []string
	ObtainedAt  time.Time
	ExpiresAt   time.Time
	Expired     bool
	Refreshable bool
}

// ConnectionFlow is the connections module's operations.
type ConnectionFlow interface {
	Authorize(ctx context.Context, cmd ConnectionAuthorizeCmd) (ConnectionAuthorization, error)
	Callback(ctx context.Context, cmd ConnectionCallbackCmd) (ConnectionConnected, error)
	Revoke(ctx context.Context, h ConnectionHolderRef, name string) (atProvider bool, err error)
	Status(ctx context.Context, h ConnectionHolderRef) ([]ConnectionRecord, error)
}

// The module's actions the use cases ask of a caller for a partition's
// connection beside the declared role.
const (
	connectionsRead  domain.Action = "connections.read"
	connectionsWrite domain.Action = "connections.write"
)

// connectionReads is what the use cases read: the app's latest release's
// declaration, and a session's caller.
type connectionReads struct {
	Catalog catalog.Store
	Callers interface {
		SessionIn(ctx context.Context, app, id string) (domain.Caller, error)
	}
}

// session is the caller against the session a call names, resolved
// against the path's app first of all (usecase.Callers.SessionIn): a
// session of another app is not_found.session, as one that does not
// exist, whatever else the call names. None named is nil.
func (r connectionReads) session(ctx context.Context, app, id string) (*domain.Caller, error) {
	if id == "" {
		return nil, nil
	}
	got, err := r.Callers.SessionIn(ctx, app, id)
	if err != nil {
		return nil, err
	}
	return &got, nil
}

// declared is the latest release's connections of app.
func (r connectionReads) declared(ctx context.Context, app string) (map[string]domain.ConnectionDecl, error) {
	if err := requireApp(app); err != nil {
		return nil, err
	}
	_, m, err := ReadReleaseManifest{Catalog: r.Catalog}.Do(ctx, app, "")
	if err != nil {
		return nil, err
	}
	return m.Connections()
}

// declaration is the connection name app declares.
func (r connectionReads) declaration(ctx context.Context, app, name string) (domain.ConnectionDecl, error) {
	decls, err := r.declared(ctx, app)
	if err != nil {
		return domain.ConnectionDecl{}, err
	}
	d, ok := decls[name]
	if !ok {
		return domain.ConnectionDecl{}, domain.New("not_found.connection", fmt.Sprintf("app %q declares no connection %q (uses.connections)", app, name)).WithRetryable(false)
	}
	return d, nil
}

// holder is who holds kind for the caller c at app, the session named
// when there is one. write is whether the caller changes the holder's
// connection (authorize, revoke) or reads it.
//
//   - participant: the caller's own; in a session, their participant's
//     subject there (an anonymous caller needs the session), else the
//     identity's subject.
//   - app: an admin's (admin:write to change it, admin:read to read it).
//   - partition: the session's partition, for a member of the role the
//     declaration names, a role granted connections.write (connections.read
//     to read), or an admin.
func (r connectionReads) holder(ctx context.Context, c domain.Caller, app string, kind domain.ConnectionHolder, role string, sc *domain.Caller, write bool) (ConnectionHolderRef, error) {
	h := ConnectionHolderRef{App: app, Kind: kind}
	admin := domain.ScopeAdminRead
	if write {
		admin = domain.ScopeAdminWrite
	}
	switch kind {
	case domain.HolderParticipant:
		switch {
		case sc != nil && sc.Participant != nil:
			h.Key = sc.Participant.Subject
		case sc != nil:
			return h, sc.Refuse("you are not a participant of this session: a participant's connection is their own")
		case c.Identity.IsAnonymous():
			return h, c.Identity.Refusal(false, "an anonymous caller's connection is held by its session's participant: name the session")
		default:
			h.Key = c.Identity.Subject
		}
	case domain.HolderApp:
		if !c.Identity.HasScope(admin) {
			return h, c.Refuse(fmt.Sprintf("the app's connection is an admin's: %s", admin))
		}
	case domain.HolderPartition:
		if sc == nil {
			return h, domain.Invalid("a partition's connection is the session's partition's: name the session", domain.FieldDetail("session", "required", "a session of the partition"))
		}
		if sc.Session.Partition == "" {
			return h, domain.Invalid("the session is in no partition", domain.FieldDetail("session", "no_partition", "a session of a partitioned app"))
		}
		action := connectionsRead
		if write {
			action = connectionsWrite
		}
		member := sc.Participant != nil && sc.Participant.Role == role
		if !member && !sc.May(action) && !c.Identity.HasScope(admin) {
			return h, sc.Refuse(fmt.Sprintf("the partition's connection is authorized by its %s role", role))
		}
		h.Key = sc.Session.Partition
	default:
		return h, domain.Invalid("a holder is participant, app or partition", domain.FieldDetail("holder", "enum", string(kind)))
	}
	return h, nil
}

// pick is the holder kind asked for, the declaration's first when none;
// one the declaration does not hold it by is refused.
func pick(d domain.ConnectionDecl, name, asked string) (domain.ConnectionHolder, error) {
	if asked == "" {
		return d.Holders()[0], nil
	}
	k := domain.ConnectionHolder(asked)
	if !d.HeldBy(k) {
		held := make([]string, 0, 3)
		for _, h := range d.Holders() {
			held = append(held, string(h))
		}
		return k, domain.Invalid(fmt.Sprintf("connection %q is held by %s, not %s", name, strings.Join(held, ", "), asked),
			domain.FieldDetail("holder", "enum", "one of the declaration's holders: "+strings.Join(held, ", ")))
	}
	return k, nil
}

// AuthorizeConnection starts a holder's authorization of a declared
// connection.
type AuthorizeConnection struct {
	Catalog catalog.Store
	Callers interface {
		SessionIn(ctx context.Context, app, id string) (domain.Caller, error)
	}
	Flow ConnectionFlow
}

// AuthorizeConnectionCmd names the connection, the holder kind (""
// is the declaration's first), the session it is asked from, and where the
// person goes after.
type AuthorizeConnectionCmd struct {
	App, Name, Holder, Session, ReturnTo string
}

// Do runs the command for the caller c (resolved at the app).
func (u AuthorizeConnection) Do(ctx context.Context, c domain.Caller, cmd AuthorizeConnectionCmd) (ConnectionAuthorization, error) {
	if u.Flow == nil {
		return ConnectionAuthorization{}, domain.Unavailable("this node has no connections module", nil).WithRetryable(false)
	}
	r := connectionReads{Catalog: u.Catalog, Callers: u.Callers}
	sc, err := r.session(ctx, cmd.App, cmd.Session)
	if err != nil {
		return ConnectionAuthorization{}, err
	}
	d, err := r.declaration(ctx, cmd.App, cmd.Name)
	if err != nil {
		return ConnectionAuthorization{}, err
	}
	kind, err := pick(d, cmd.Name, cmd.Holder)
	if err != nil {
		return ConnectionAuthorization{}, err
	}
	h, err := r.holder(ctx, c, cmd.App, kind, d.Role, sc, true)
	if err != nil {
		return ConnectionAuthorization{}, err
	}
	return u.Flow.Authorize(ctx, ConnectionAuthorizeCmd{Holder: h, Name: cmd.Name, Decl: d, Session: cmd.Session, ReturnTo: cmd.ReturnTo})
}

// CompleteConnection is the public callback: no caller, the state is the
// credential (one use, ten minutes).
type CompleteConnection struct{ Flow ConnectionFlow }

// Do runs the command.
func (u CompleteConnection) Do(ctx context.Context, cmd ConnectionCallbackCmd) (ConnectionConnected, error) {
	if u.Flow == nil {
		return ConnectionConnected{}, domain.Unavailable("this node has no connections module", nil).WithRetryable(false)
	}
	return u.Flow.Callback(ctx, cmd)
}

// RevokeConnection ends a holder's connection.
type RevokeConnection struct {
	Catalog catalog.Store
	Callers interface {
		SessionIn(ctx context.Context, app, id string) (domain.Caller, error)
	}
	Flow ConnectionFlow
}

// RevokeConnectionCmd names it as AuthorizeConnectionCmd does.
type RevokeConnectionCmd struct {
	App, Name, Holder, Session string
}

// RevokeConnectionResult is what was done: whether the provider was told.
type RevokeConnectionResult struct {
	Name       string                  `json:"name"`
	Holder     domain.ConnectionHolder `json:"holder"`
	AtProvider bool                    `json:"at_provider"`
}

// Do runs the command for the caller c.
func (u RevokeConnection) Do(ctx context.Context, c domain.Caller, cmd RevokeConnectionCmd) (RevokeConnectionResult, error) {
	if u.Flow == nil {
		return RevokeConnectionResult{}, domain.Unavailable("this node has no connections module", nil).WithRetryable(false)
	}
	r := connectionReads{Catalog: u.Catalog, Callers: u.Callers}
	sc, err := r.session(ctx, cmd.App, cmd.Session)
	if err != nil {
		return RevokeConnectionResult{}, err
	}
	d, err := r.declaration(ctx, cmd.App, cmd.Name)
	if err != nil {
		return RevokeConnectionResult{}, err
	}
	kind, err := pick(d, cmd.Name, cmd.Holder)
	if err != nil {
		return RevokeConnectionResult{}, err
	}
	h, err := r.holder(ctx, c, cmd.App, kind, d.Role, sc, true)
	if err != nil {
		return RevokeConnectionResult{}, err
	}
	at, err := u.Flow.Revoke(ctx, h, cmd.Name)
	if err != nil {
		return RevokeConnectionResult{}, err
	}
	return RevokeConnectionResult{Name: cmd.Name, Holder: kind, AtProvider: at}, nil
}

// ReadConnections is a holder's view of the app's declared connections.
type ReadConnections struct {
	Catalog catalog.Store
	Callers interface {
		SessionIn(ctx context.Context, app, id string) (domain.Caller, error)
	}
	Flow ConnectionFlow
}

// ReadConnectionsQuery names the app, the holder kind ("" is the
// participant: the caller's own) and the session.
type ReadConnectionsQuery struct {
	App, Holder, Session string
}

// ConnectionView is one declared connection as its holder sees it: the
// recipe, whether connected, what was granted, when it was obtained and
// expires, whether it expired, whether a refresh token is held (Refresh:
// the module renews the token before it expires; false, the holder
// authorizes again after). Never a token.
type ConnectionView struct {
	Name       string                  `json:"name"`
	Provider   string                  `json:"provider"`
	Holder     domain.ConnectionHolder `json:"holder"`
	Connected  bool                    `json:"connected"`
	Scopes     []string                `json:"scopes"`
	ObtainedAt *time.Time              `json:"obtained_at,omitempty"`
	ExpiresAt  *time.Time              `json:"expires_at,omitempty"`
	Expired    bool                    `json:"expired"`
	Refresh    bool                    `json:"refresh"`
}

// ConnectionsView is the holder's connections, by name.
type ConnectionsView struct {
	App         string                  `json:"app"`
	Holder      domain.ConnectionHolder `json:"holder"`
	Connections []ConnectionView        `json:"connections"`
}

// Do runs the query for the caller c: every connection the app declares
// with the holder among its holders.
func (u ReadConnections) Do(ctx context.Context, c domain.Caller, q ReadConnectionsQuery) (ConnectionsView, error) {
	if u.Flow == nil {
		return ConnectionsView{}, domain.Unavailable("this node has no connections module", nil).WithRetryable(false)
	}
	r := connectionReads{Catalog: u.Catalog, Callers: u.Callers}
	sc, err := r.session(ctx, q.App, q.Session)
	if err != nil {
		return ConnectionsView{}, err
	}
	decls, err := r.declared(ctx, q.App)
	if err != nil {
		return ConnectionsView{}, err
	}
	kind := domain.HolderParticipant
	if q.Holder != "" {
		kind = domain.ConnectionHolder(q.Holder)
	}
	out := ConnectionsView{App: q.App, Holder: kind, Connections: []ConnectionView{}}
	var names []string
	role := ""
	for name, d := range decls {
		if d.HeldBy(kind) {
			names = append(names, name)
			if kind == domain.HolderPartition && role == "" {
				role = d.Role
			}
		}
	}
	if len(names) == 0 {
		return out, nil
	}
	slices.Sort(names)
	h, err := r.holder(ctx, c, q.App, kind, role, sc, false)
	if err != nil {
		return ConnectionsView{}, err
	}
	records, err := u.Flow.Status(ctx, h)
	if err != nil {
		return ConnectionsView{}, err
	}
	byName := map[string]ConnectionRecord{}
	for _, rec := range records {
		byName[rec.Name] = rec
	}
	for _, name := range names {
		v := ConnectionView{Name: name, Provider: decls[name].Provider, Holder: kind, Scopes: []string{}}
		if rec, ok := byName[name]; ok {
			v.Connected, v.Expired, v.Refresh = !rec.Expired, rec.Expired, rec.Refreshable
			if rec.Scopes != nil {
				v.Scopes = slices.Clone(rec.Scopes)
			}
			if !rec.ObtainedAt.IsZero() {
				t := rec.ObtainedAt
				v.ObtainedAt = &t
			}
			if !rec.ExpiresAt.IsZero() {
				t := rec.ExpiresAt
				v.ExpiresAt = &t
			}
		}
		out.Connections = append(out.Connections, v)
	}
	return out, nil
}

// ReadDeclaredConnections is what an app declares (uses.connections of its
// latest release): no holder is resolved and no status read, so a front
// end lists the connect buttons before any session or call (the generated
// client's connections()).
type ReadDeclaredConnections struct {
	Catalog catalog.Store
}

// DeclaredConnection is one declared connection: its recipe, its holders in
// order, the scopes it asks for, the role of a partition's.
type DeclaredConnection struct {
	Name     string                    `json:"name"`
	Provider string                    `json:"provider"`
	As       []domain.ConnectionHolder `json:"as"`
	Scopes   []string                  `json:"scopes"`
	Role     string                    `json:"role,omitempty"`
}

// DeclaredConnectionsView is the app's declared connections, by name.
type DeclaredConnectionsView struct {
	App         string               `json:"app"`
	Connections []DeclaredConnection `json:"connections"`
}

// Do reads app's declarations.
func (u ReadDeclaredConnections) Do(ctx context.Context, app string) (DeclaredConnectionsView, error) {
	decls, err := connectionReads{Catalog: u.Catalog}.declared(ctx, app)
	if err != nil {
		return DeclaredConnectionsView{}, err
	}
	out := DeclaredConnectionsView{App: app, Connections: []DeclaredConnection{}}
	names := make([]string, 0, len(decls))
	for name := range decls {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		d := decls[name]
		scopes := slices.Clone(d.Scopes)
		if scopes == nil {
			scopes = []string{}
		}
		out.Connections = append(out.Connections, DeclaredConnection{Name: name, Provider: d.Provider, As: d.Holders(), Scopes: scopes, Role: d.Role})
	}
	return out, nil
}
