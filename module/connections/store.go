package connections

import (
	"context"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Holder is one holder of a connection's authorization
// (docs/2026-11-10-design-connections.md §4): a participant of an app by subject, a
// partition of an app by key, or the app itself (Key "").
type Holder struct {
	App  string                  `json:"app"`
	Kind domain.ConnectionHolder `json:"kind"`
	Key  string                  `json:"key,omitempty"`
}

// ParticipantHolder, PartitionHolder and AppHolder name a holder.
func ParticipantHolder(app, subject string) Holder {
	return Holder{App: app, Kind: domain.HolderParticipant, Key: subject}
}
func PartitionHolder(app, partition string) Holder {
	return Holder{App: app, Kind: domain.HolderPartition, Key: partition}
}
func AppHolder(app string) Holder { return Holder{App: app, Kind: domain.HolderApp} }

// Scope is the secret plane's scope the holder's tokens live at.
func (h Holder) Scope() domain.ScopeKey {
	switch h.Kind {
	case domain.HolderParticipant:
		return domain.ParticipantScope(h.App, h.Key)
	case domain.HolderPartition:
		return domain.PartitionScope(h.App, h.Key)
	}
	return domain.AppScope(h.App)
}

// Check is the holder's own shape: an app, a kind, a key for a participant
// or a partition and none for the app, a scope the plane takes.
func (h Holder) Check() error {
	var ds []domain.Detail
	switch {
	case h.App == "":
		ds = append(ds, domain.FieldDetail("app", "required", "a holder is an app's"))
	case h.Kind != domain.HolderApp && h.Kind != domain.HolderParticipant && h.Kind != domain.HolderPartition:
		ds = append(ds, domain.FieldDetail("as", "enum", "a holder is a participant, a partition or the app"))
	case h.Kind == domain.HolderApp && h.Key != "":
		ds = append(ds, domain.FieldDetail("key", "unused", "the app's holder has no key"))
	case h.Kind != domain.HolderApp && h.Key == "":
		ds = append(ds, domain.FieldDetail("key", "required", "a "+string(h.Kind)+" holder names its "+map[domain.ConnectionHolder]string{domain.HolderParticipant: "subject", domain.HolderPartition: "partition"}[h.Kind]))
	case !h.Scope().Valid():
		ds = append(ds, domain.FieldDetail("key", "format", "the holder's key is no scope of the secret plane"))
	}
	if len(ds) > 0 {
		return domain.Invalid("invalid connection holder", ds...)
	}
	return nil
}

// State is one authorize flow in progress (connections_state): what the
// callback needs to finish it, for ten minutes. ID is the state's digest
// (StateID): the state itself, a bearer the provider echoes, is never
// stored. Verifier is the PKCE verifier sealed by the node's cipher under
// the app's scope (the zero envelope when the recipe sends no challenge).
type State struct {
	ID     string
	Holder Holder
	Name   string
	// Provider is the recipe the flow started through: the callback
	// exchanges the code at its token endpoint.
	Provider    string
	Session     string
	Scopes      []string
	Verifier    domain.Envelope
	RedirectURI string
	ReturnTo    string
	CreatedAt   time.Time
	ExpiresAt   time.Time
}

// Status is a holder's connection as the module knows it beside the
// token record (connections_status): never a token. ExpiresAt is the
// access token's expiry (zero: the provider gave none); Expired that a
// refresh failed, so the next use holds again; Refreshable that a refresh
// token is held. Owner and LeaseUntil are the lease of the node
// refreshing it.
type Status struct {
	Holder Holder
	Name   string
	// Provider is the recipe it was authorized through: where a refresh
	// and a revoke go.
	Provider    string
	Scopes      []string
	ObtainedAt  time.Time
	ExpiresAt   time.Time
	Expired     bool
	Refreshable bool
	Owner       string
	LeaseUntil  time.Time
	UpdatedAt   time.Time
}

// Wait is a tool call held for a holder's authorization of a connection
// (connections_wait, docs/2026-11-10-design-connections.md §6): the actor and the
// call, recorded when the credential seam answered the hold, taken by the
// callback that connects the holder, which answers each. Kept until the
// hold's own timeout (ExpiresAt), then swept.
type Wait struct {
	Holder    Holder
	Name      string
	Session   string
	Agent     string
	CallID    string
	CreatedAt time.Time
	ExpiresAt time.Time
}

// Store is the connections module's storage: a memory, a SQLite and a
// Postgres implementation, held to one contract (storetest). It holds no
// token: tokens are the secret plane's.
type Store interface {
	// PutWait records w: a replace when its session, agent and call wait
	// already (a call held again).
	PutWait(ctx context.Context, w Wait) error
	// TakeWaits removes the waits on (h, name) and returns those not
	// expired at now, oldest first.
	TakeWaits(ctx context.Context, h Holder, name string, now time.Time) ([]Wait, error)
	// SweepWaits removes every wait expired at now, and says how many.
	SweepWaits(ctx context.Context, now time.Time) (int, error)

	// PutState stores a new state; conflict.connection_state when its id
	// is taken.
	PutState(ctx context.Context, s State) error
	// TakeState removes the state id names and returns it, once: a second
	// take, or one at or after its expiry, is not_found.connection_state
	// (an expired state is removed too).
	TakeState(ctx context.Context, id string, now time.Time) (State, error)
	// DeleteSession removes the flows in progress and the held calls that
	// name the session (a purge takes everything of it), and says how many;
	// none is not an error.
	DeleteSession(ctx context.Context, session string) (int, error)
	// SessionsAfter is the distinct sessions the flows in progress
	// (StateSessions) or the held calls (WaitSessions) name, in session
	// order, at most limit of those after the session after ("" starts;
	// a flow with no session names none): the consistency checker's sweep,
	// read from the index on the column (the flows' own, the calls' primary
	// key).
	SessionsAfter(ctx context.Context, source, after string, limit int) ([]SessionCount, error)
	// SessionRows is the flows and held calls that name the session, each
	// with its app and when it was made (what a purge removes).
	SessionRows(ctx context.Context, session string) ([]SessionRow, error)
	// SweepStates removes every state expired at now, and says how many.
	SweepStates(ctx context.Context, now time.Time) (int, error)

	// PutStatus writes a holder's status of a connection whole (an insert
	// or a replace), its lease released.
	PutStatus(ctx context.Context, s Status) error
	// GetStatus is not_found.connection_status when there is none.
	GetStatus(ctx context.Context, h Holder, name string) (Status, error)
	// ListStatus is the holder's statuses by name (empty when none).
	ListStatus(ctx context.Context, h Holder) ([]Status, error)
	// DeleteStatus removes one and says whether there was one;
	// DeleteHolder removes every one of the holder's (its statuses, its
	// flows in progress and its held calls), and says how many.
	DeleteStatus(ctx context.Context, h Holder, name string) (bool, error)
	DeleteHolder(ctx context.Context, h Holder) (int, error)
	// ClaimRefresh makes node the refresher of (h, name) until until, when
	// no other node's lease runs past now; it says whether node holds it.
	// not_found.connection_status when there is none.
	ClaimRefresh(ctx context.Context, h Holder, name, node string, until, now time.Time) (bool, error)
	// FinishRefresh writes s (its holder and name) when node still holds
	// its lease, the lease released, and says whether it did; a node whose
	// lease another took changes nothing.
	FinishRefresh(ctx context.Context, s Status, node string) (bool, error)
}

// The store's codes.
const (
	CodeStateNotFound  = "not_found.connection_state"
	CodeStateTaken     = "conflict.connection_state"
	CodeStatusNotFound = "not_found.connection_status"
)

// StateNotFound is a state that is not there, or no longer.
func StateNotFound() error {
	return domain.New(CodeStateNotFound, "no authorization is in progress for this state: it expired, was used, or was never made; start again").WithRetryable(false)
}

// StatusNotFound is a holder's connection the module has no status of.
func StatusNotFound(name string) error {
	return domain.New(CodeStatusNotFound, "connection "+name+" is not authorized for this holder").WithRetryable(false)
}

// The sources of SessionsAfter, and the kinds of a SessionRow.
const (
	StateSessions = "state"
	WaitSessions  = "wait"
)

// SessionCount is a session a sweep returned and how many rows of the
// source name it: the index entries the sweep read for it.
type SessionCount struct {
	Session string
	Rows    int
}

// SessionRow is a row that names a session: Kind is StateSessions or
// WaitSessions.
type SessionRow struct {
	Kind      string
	App       string
	CreatedAt time.Time
}
