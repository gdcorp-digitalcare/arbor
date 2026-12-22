// Package outbound is the outbound module (docs/2026-10-04-design-resource.md §5): an
// exposed root's outbox, as the root's stream carries it, pushed to a
// receiver outside, at least once, idempotent on the entry. The deployment
// declares the target on the ingress (catalog.Ingress.Outbound); a session
// opened through that ingress pins it, following the root it talks to, as
// this module's declaration
// (uses.outbound, domain.OutboundDecl), so the kernel owes the module the
// session's lifecycle calls. The module keeps its own cursor per (session,
// ingress) in its own store and reads the root's stream through the
// ephemeral store's stream read it is handed, never the coordination
// store: delivery is the module's, not the kernel's.
//
//   - A session opening (SessionOpening, before the kernel writes it)
//     opens a cursor per pinned target, at position 0.
//   - Pass delivers what each cursor this node holds has not: one POST per
//     entry, in position order; 2xx advances the cursor, a 5xx, a 429, the
//     network, the guard or a credential that does not resolve retries
//     with a bounded exponential backoff (the cursor waits), any other 4xx
//     dead-letters the entry (the cursor moves past it).
//   - SessionClosed marks the session's cursors closing: Pass delivers
//     what is left and, once the kernel owes the ingress nothing more
//     (Backlog), marks each done.
//   - Across a node restart the cursor is where delivery resumes: an entry
//     delivered but not yet cursored goes again, with the same
//     Idempotency-Key, and the receiver dedupes on it.
//
// It imports domain, module and the workspace module's egress (the address guard) only; the root
// wires the stream read, the backlog, the transport and the telemetry.
package outbound

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/workspace/egress"
)

// Name is the module's name.
const Name = domain.OutboundModule

// Defaults.
const (
	DefaultTimeout     = 10 * time.Second
	DefaultMaxTimeout  = 60 * time.Second
	DefaultBackoffBase = time.Second
	DefaultBackoffMax  = 5 * time.Minute
	DefaultLeaseTTL    = 30 * time.Second
	DefaultPoll        = 5 * time.Second
	// DefaultOrphanAge is how old a cursor that has delivered nothing must
	// be before the module asks whether its session exists (a session
	// whose creation failed after its cursors were opened).
	DefaultOrphanAge = time.Minute
	// DefaultWaitSessions is Deps.WaitSessions when none is given.
	DefaultWaitSessions = 32
	// readBatch bounds the entries one cursor reads in a pass.
	readBatch = 100
	// statusAttempts bounds the attempt log an operator read returns.
	statusAttempts = 50
)

// Outcomes an attempt ends with (Observer).
const (
	OutcomeDelivered  = "delivered"
	OutcomeRetry      = "retry"
	OutcomeDeadLetter = "dead_letter"
)

// Streams is the ephemeral store's stream read (domain.EphemeralStore):
// how the module reads a root's stream from its cursor, and the stream's
// window (StreamInfo: its first entry), which says when the stream no
// longer holds the cursor's next entry.
type Streams interface {
	ReadStreams(ctx context.Context, reads []domain.StreamRead, limit int, block bool, now time.Time) ([]domain.StreamBatch, error)
	StreamInfo(ctx context.Context, key domain.Key, now time.Time) (domain.StreamInfo, error)
}

// Ledger is a root's outbox as the kernel keeps it, read by position: the
// entries of actor's outbox in session past after, in position order, at
// most limit, each as the root's stream carries it (its id
// domain.StreamEntryID(pos), its fields domain.StreamFields). The module
// reads it only to catch up what the stream trimmed or lost past a cursor
// (docs/2026-10-04-design-resource.md §5); the root hands it over the kernel's outbox
// read.
type Ledger interface {
	Since(ctx context.Context, session, actor string, after int64, limit int) ([]domain.Entry, error)
}

// Backlog says whether the kernel still owes the ingress of a session's
// root (actor) entries its stream does not carry yet (the pump's
// backlog): a closing cursor is done only once it owes none.
type Backlog interface {
	Pending(ctx context.Context, session, actor string) (bool, error)
}

// Sessions says whether a session exists (not_found when it does not): a
// cursor opened for a session whose creation then failed is dropped.
type Sessions interface {
	GetSession(ctx context.Context, id string) (domain.Session, error)
}

// Observer is the telemetry of an attempt: Deliver starts its span
// (arbor.outbound.deliver, with the session and ingress facets, linked to
// the entry's trace context) and returns the context the request carries
// and the function that ends it, counting the outcome and the latency;
// Inject puts ctx's trace context on the request's headers.
type Observer interface {
	Deliver(ctx context.Context, a Delivery) (context.Context, func(outcome string, err error))
	Inject(ctx context.Context, h http.Header)
}

// Delivery is the entry an attempt delivers: its session, ingress and app,
// its position, and the trace context it was written under.
type Delivery struct {
	Session, Ingress, App string
	Pos                   int64
	TraceContext          string
}

// Deps are what the module is built over.
type Deps struct {
	Store   Store
	Streams Streams
	Backlog Backlog  // nil: the kernel owes nothing (a closing cursor is done once its stream is read)
	Session Sessions // nil: orphans are never dropped
	// Ledger catches a cursor up on what its stream no longer holds; nil:
	// what the stream trimmed past a cursor is lost to the target.
	Ledger Ledger
	// Transport sends a request; nil is the guard's (a dialer that
	// re-checks every address it connects to).
	Transport http.RoundTripper
	// Guard is the node's address guard (--http-allow and the node's own
	// address); Resolver resolves a host for it (nil: net.DefaultResolver).
	Guard    *egress.Guard
	Resolver egress.Resolver
	// Secrets resolves a value at use: a literal unchanged, a reference
	// ("secret:<ref>", "${NAME}") to its value. Nil takes literals only.
	Secrets func(ctx context.Context, value string) (string, error)
	Clock   domain.Clock
	// After is the timer the delivery loop waits on (Run); nil is
	// time.After. A retry is due by Clock, never by the timer.
	After func(d time.Duration) <-chan time.Time
	// Tick is the timer the loop's own wait arms (its poll, its retry's wake): nil is After. A test that makes each pass itself gives one
	// that never fires; After stays the deadlines' (a bound a call or a run must keep).
	Tick     func(d time.Duration) <-chan time.Time
	Observer Observer
	Logger   *slog.Logger
	// Node is this node's id (the cursors' lease) and LeaseTTL how long a
	// lease runs.
	Node     string
	LeaseTTL time.Duration
	// BackoffBase and BackoffMax bound the retry backoff: base·2^(n-1)
	// after the nth failure, never above max.
	BackoffBase, BackoffMax time.Duration
	// DefaultTimeout is a request's deadline when the target gives none;
	// MaxTimeout bounds any.
	DefaultTimeout, MaxTimeout time.Duration
	// Poll is the longest the loop waits without a wake (Run).
	Poll      time.Duration
	OrphanAge time.Duration
	UserAgent string
	// WithTimeout derives a request's deadline; nil is context.WithTimeout.
	WithTimeout func(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc)
	// Formats are the formatters the root hands the module, by name (a
	// cursor's Format): what a protocol's receiver takes as the body of one
	// entry. The module knows no protocol; nil has none, and a cursor
	// naming one the module was not handed fails its attempts.
	Formats map[string]Formatter
	// WaitSessions bounds the sessions the delivery loop waits on at once
	// once the stream store has refused a wait across sessions (a Redis
	// cluster's CROSSSLOT: a blocked read serves one slot, so the loop
	// holds one per session, each a connection of the store's readers'
	// pool). The sessions with the most recent entries are waited on; the
	// rest are delivered at the next pass, at most Poll late. 0 is
	// DefaultWaitSessions.
	WaitSessions int
}

// Formatter makes the request body of entry e for cursor c: deliver false
// skips an entry the receiver does not take (the cursor moves past it);
// final says the receiver takes nothing after it (a run-time cursor is
// done once it is delivered).
type Formatter func(c Cursor, e domain.Entry) (body []byte, deliver, final bool)

// Module is the outbound module on one node.
type Module struct {
	d      Deps
	client *http.Client
	wake   chan struct{}

	passMu sync.Mutex // one pass at a time: a cursor is never delivered by two passes of one node
	mu     sync.Mutex
	hold   map[string]time.Time // cursors a store failure holds back, by session/ingress
	alive  map[string]bool      // sessions known to exist (orphan checks made)
	// checked is, by session/ingress, the position at which a quiet cursor
	// (its stream read returned nothing) was last caught up from the ledger
	// since this module started: one ledger read per position per start, so
	// a restart, whose stream may have lost what was in flight, reads again
	// (K-15)
	checked map[string]int64
	// recent is, by session, when the module last read entries of its
	// stream: the order of the waits past WaitSessions
	recent map[string]time.Time
	// apart says the stream store refused a wait across sessions: each
	// session is waited on by a read of its own from then on
	apart bool
}

var (
	_ module.Module         = (*Module)(nil)
	_ module.SessionOpener  = (*Module)(nil)
	_ module.SessionDrainer = (*Module)(nil)
)

// CodeUndelivered is the refusal of an archive or a purge of a session
// whose cursors have not delivered what they owe (SessionDrained).
const CodeUndelivered = "conflict.outbound_undelivered"

// New checks d and applies its defaults.
func New(d Deps) (*Module, error) {
	if d.Store == nil || d.Streams == nil || d.Clock == nil {
		return nil, domain.Internal("outbound: a store, a stream read and a clock are required", nil)
	}
	if d.Guard == nil {
		g, err := egress.New(nil, nil)
		if err != nil {
			return nil, domain.Internal("outbound: the address guard", err)
		}
		d.Guard = g
	}
	if d.After == nil {
		d.After = time.After
	}
	if d.Tick == nil {
		d.Tick = d.After
	}
	if d.Observer == nil {
		d.Observer = noObserver{}
	}
	if d.Logger == nil {
		d.Logger = slog.New(slog.DiscardHandler)
	}
	if d.Node == "" {
		d.Node = "node"
	}
	if d.LeaseTTL <= 0 {
		d.LeaseTTL = DefaultLeaseTTL
	}
	if d.BackoffBase <= 0 {
		d.BackoffBase = DefaultBackoffBase
	}
	if d.BackoffMax <= 0 {
		d.BackoffMax = DefaultBackoffMax
	}
	if d.DefaultTimeout <= 0 {
		d.DefaultTimeout = DefaultTimeout
	}
	if d.MaxTimeout <= 0 {
		d.MaxTimeout = DefaultMaxTimeout
	}
	if d.Poll <= 0 {
		d.Poll = DefaultPoll
	}
	if d.OrphanAge <= 0 {
		d.OrphanAge = DefaultOrphanAge
	}
	if d.WaitSessions <= 0 {
		d.WaitSessions = DefaultWaitSessions
	}
	if d.UserAgent == "" {
		d.UserAgent = "Arbor"
	}
	if d.WithTimeout == nil {
		d.WithTimeout = context.WithTimeout
	}
	rt := d.Transport
	if rt == nil {
		rt = d.Guard.Transport()
	}
	return &Module{d: d, client: &http.Client{Transport: rt, CheckRedirect: noRedirects},
		wake: make(chan struct{}, 1), hold: map[string]time.Time{}, alive: map[string]bool{}, checked: map[string]int64{}, recent: map[string]time.Time{}}, nil
}

// noRedirects answers a redirect with the redirect: a webhook is one URL,
// and a 3xx is the receiver's mistake (dead-lettered as a 4xx is not;
// retried).
func noRedirects(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

type noObserver struct{}

func (noObserver) Deliver(ctx context.Context, _ Delivery) (context.Context, func(string, error)) {
	return ctx, func(string, error) {}
}
func (noObserver) Inject(context.Context, http.Header) {}

// ---- the module's faces ---------------------------------------------------------------------

// Name is "outbound".
func (m *Module) Name() string { return Name }

// Declare checks the declaration a session pins (domain.OutboundDecl): a
// bundle never declares the module (the target is the environment's), so
// what comes here is the settings' targets as session creation pinned
// them.
func (m *Module) Declare(decl json.RawMessage) (module.Declared, error) {
	d, err := decodeDecl(decl)
	if err != nil {
		return nil, err
	}
	out, err := json.Marshal(d)
	if err != nil {
		return nil, domain.Internal("outbound: encode the declaration", err)
	}
	return out, nil
}

func decodeDecl(raw json.RawMessage) (domain.OutboundDecl, error) {
	var d domain.OutboundDecl
	if len(raw) == 0 || string(raw) == "null" {
		return d, domain.Invalid("the outbound module is the deployment's: an ingress declares its target (its outbound), a bundle never does")
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		return d, domain.Invalid("the outbound declaration does not decode: " + err.Error())
	}
	return d, d.Validate()
}

// SessionOpening opens a cursor per pinned target, at position 0, before
// the kernel writes the session: so no entry is ever written that no
// cursor would deliver. A session whose creation then fails leaves cursors
// the module drops once it finds the session absent (OrphanAge). A replay
// (domain.SessionReplay) opens none: its ingress stream is read by its run,
// never pushed (model.md §2.12 "Replays").
func (m *Module) SessionOpening(ctx context.Context, s module.SessionRef, decl module.Declared) error {
	d, err := decodeDecl(decl)
	if err != nil {
		return err
	}
	if s.Kind == domain.SessionReplay {
		return nil
	}
	now := m.d.Clock.Now()
	for _, p := range d.Targets {
		c := Cursor{Session: s.ID, Ingress: p.Ingress, App: s.App, Agent: p.Agent, Actor: p.Actor, Target: p.Target.Clone(), CreatedAt: now, UpdatedAt: now}
		if err := m.d.Store.Open(ctx, c); err != nil {
			return err
		}
	}
	m.Kick()
	return nil
}

// SessionClosed marks the session's cursors closing: the next passes
// deliver what is left, then mark them done.
func (m *Module) SessionClosed(ctx context.Context, s module.SessionRef) error {
	if err := m.d.Store.Close(ctx, s.ID, m.d.Clock.Now()); err != nil {
		return err
	}
	m.Kick()
	return nil
}

// SessionDrained refuses, retryably, while a cursor of the session is not
// done (open, or closing with entries left or a webhook in backoff): an
// archive or a purge would remove the stream it reads and the cursor
// itself, dropping what is left without a word (docs/2026-10-04-design-resource.md
// §5: delivery is at least once). A cursor is done once the session closed,
// the kernel owes its ingress nothing more and every entry went
// (delivered, dead-lettered, or not one the target takes).
func (m *Module) SessionDrained(ctx context.Context, s module.SessionRef) error {
	cs, err := m.d.Store.Cursors(ctx, CursorQuery{Session: s.ID})
	if err != nil {
		return err
	}
	var details []domain.Detail
	for _, c := range cs {
		if c.Done {
			continue
		}
		why := "open: the session's close is not delivered to the module yet"
		switch {
		case c.Closing && c.LastError != "":
			why = fmt.Sprintf("closing, %d attempts failed on the entry after position %d: %s", c.Attempts, c.Position, c.LastError)
		case c.Closing:
			why = fmt.Sprintf("closing, delivered through position %d", c.Position)
		}
		details = append(details, domain.Detail{Field: "ingress", Code: "undelivered", Message: why, Value: c.Ingress})
	}
	if len(details) == 0 {
		return nil
	}
	return domain.Conflict(CodeUndelivered, fmt.Sprintf("session %s has outbound deliveries left (%d targets): try again once they are delivered", s.ID, len(details))).
		WithDetails(details...)
}

var _ module.SessionDropper = (*Module)(nil)

// SessionDrop gives up what the session's cursors still owe (an operator's
// forced archive or purge): each cursor not done gets a row on its log
// saying what was dropped from where, and is marked done, so
// SessionDrained passes and the archive (which keeps the log) or the purge
// goes ahead.
func (m *Module) SessionDrop(ctx context.Context, s module.SessionRef) error {
	cs, err := m.d.Store.Cursors(ctx, CursorQuery{Session: s.ID})
	if err != nil {
		return err
	}
	now := m.d.Clock.Now()
	for _, c := range cs {
		if c.Done {
			continue
		}
		why := fmt.Sprintf("dropped: an operator forced the archive or purge with entries left after position %d", c.Position)
		if c.LastError != "" {
			why += fmt.Sprintf(" (%d attempts failed: %s)", c.Attempts, c.LastError)
		}
		if err := m.d.Store.Fail(ctx, Attempt{Session: c.Session, Ingress: c.Ingress, Pos: c.Position + 1, At: now, Error: why}, now); err != nil {
			return err
		}
		if err := m.d.Store.Finish(ctx, c.Session, c.Ingress, now); err != nil {
			return err
		}
		m.forget(cursorKey(c.Session, c.Ingress))
		m.d.Logger.WarnContext(ctx, "outbound: entries dropped by a forced archive or purge",
			slog.String("session", c.Session), slog.String("ingress", c.Ingress), slog.Int64("position", c.Position))
	}
	return nil
}

// SessionDeleted removes the session's cursors and their log.
func (m *Module) SessionDeleted(ctx context.Context, s module.SessionRef) error {
	if err := m.d.Store.DeleteSession(ctx, s.ID); err != nil {
		return err
	}
	m.forgetSession(s.ID)
	return nil
}

// SessionForked does nothing: a fork pushes nothing outside (its replies
// are not the customer's), whatever its params carry.
func (m *Module) SessionForked(context.Context, module.SessionRef, module.SessionRef, int64, time.Time) error {
	return nil
}

// Export is a session's cursors and log as the archive keeps them.
type Export struct {
	Cursors  []ExportCursor  `json:"cursors"`
	Attempts []ExportAttempt `json:"attempts"`
}

// ExportCursor is a cursor in an archive: where delivery got to.
type ExportCursor struct {
	Ingress     string    `json:"ingress"`
	Actor       string    `json:"actor"`
	Kind        string    `json:"kind"`
	Position    int64     `json:"position"`
	Delivered   int64     `json:"delivered"`
	DeadLetters int64     `json:"dead_letters"`
	LastError   string    `json:"last_error,omitempty"`
	Done        bool      `json:"done"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// ExportAttempt is a failed attempt in an archive.
type ExportAttempt struct {
	Ingress string    `json:"ingress"`
	Pos     int64     `json:"pos"`
	At      time.Time `json:"at"`
	Status  int       `json:"status,omitempty"`
	Error   string    `json:"error,omitempty"`
	Dead    bool      `json:"dead,omitempty"`
}

// SessionExport is what the module keeps for the session (Export), never
// the target's URL or credential.
func (m *Module) SessionExport(ctx context.Context, s module.SessionRef) (json.RawMessage, error) {
	cs, err := m.d.Store.Cursors(ctx, CursorQuery{Session: s.ID})
	if err != nil {
		return nil, err
	}
	as, err := m.d.Store.Attempts(ctx, s.ID, 0)
	if err != nil {
		return nil, err
	}
	out := Export{Cursors: []ExportCursor{}, Attempts: []ExportAttempt{}}
	for _, c := range cs {
		out.Cursors = append(out.Cursors, ExportCursor{Ingress: c.Ingress, Actor: c.Actor, Kind: c.Target.Kind, Position: c.Position,
			Delivered: c.Delivered, DeadLetters: c.DeadLetters, LastError: c.LastError, Done: c.Done, UpdatedAt: c.UpdatedAt})
	}
	for _, a := range as {
		out.Attempts = append(out.Attempts, ExportAttempt{Ingress: a.Ingress, Pos: a.Pos, At: a.At, Status: a.Status, Error: a.Error, Dead: a.Dead})
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, domain.Internal("outbound: encode the export", err)
	}
	return raw, nil
}

// For is nothing an actor may call: the module pushes, it is not called.
func (m *Module) For(module.ActorScope, module.Declared) module.Capability { return noCapability{} }

type noCapability struct{}

func (noCapability) Tools() []module.Tool                        { return nil }
func (noCapability) Methods() map[string]module.Method           { return nil }
func (noCapability) Context(ctx context.Context) (string, error) { return module.NoContext(ctx) }

// Routes, Actions and Views: none. The operator reads the delivery through
// the node's own route (GET /v1/admin/sessions/{id}/outbound), Status.
func (m *Module) Routes() []module.Route   { return nil }
func (m *Module) Actions() []module.Action { return nil }

// Settings is nil: the module has no section of the configuration of its own.
func (m *Module) Settings() *module.Settings { return nil }

func (m *Module) Views() []module.View { return nil }

// Status is a session's cursors (by ingress) and the last of its attempt
// log, oldest first: what an operator reads.
func (m *Module) Status(ctx context.Context, session string) ([]Cursor, []Attempt, error) {
	cs, err := m.d.Store.Cursors(ctx, CursorQuery{Session: session})
	if err != nil {
		return nil, nil, err
	}
	as, err := m.d.Store.Attempts(ctx, session, statusAttempts)
	if err != nil {
		return nil, nil, err
	}
	return cs, as, nil
}

// Kick wakes the delivery loop (Run) at once.
func (m *Module) Kick() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

func cursorKey(session, ingress string) string { return session + "/" + ingress }

// backoff is the wait after the nth failure: base·2^(n-1), at most max.
func (m *Module) backoff(n int) time.Duration {
	d := m.d.BackoffBase
	for i := 1; i < n && d < m.d.BackoffMax; i++ {
		d *= 2
	}
	return min(d, m.d.BackoffMax)
}

// timeoutFor is a request's deadline: the target's, else the default,
// never above the maximum.
func (m *Module) timeoutFor(t domain.OutboundTarget) time.Duration {
	d := m.d.DefaultTimeout
	if t.Timeout != nil && t.Timeout.D() > 0 {
		d = t.Timeout.D()
	}
	return min(d, m.d.MaxTimeout)
}

// AddTarget registers a run-time target (Cursor.Runtime): an edge's
// receiver of one actor's stream, delivered as a pinned target is, from
// c.Position, every value of its target a literal. Registering one that
// exists keeps it as it is.
func (m *Module) AddTarget(ctx context.Context, c Cursor) error {
	if !c.Runtime {
		return domain.Invalid("outbound: a run-time target is marked Runtime")
	}
	if c.Session == "" || c.Ingress == "" || c.Actor == "" || c.Target.URL == "" {
		return domain.Invalid("outbound: a run-time target names its session, its key, its actor and its URL")
	}
	if c.Target.Kind == "" {
		c.Target.Kind = domain.OutboundWebhook
	}
	now := m.d.Clock.Now()
	c.CreatedAt, c.UpdatedAt = now, now
	if err := m.d.Store.Open(ctx, c); err != nil {
		return err
	}
	m.Kick()
	return nil
}

// RemoveTarget deletes the session's run-time target key, and says whether
// there was one; a pinned target is not removed here.
func (m *Module) RemoveTarget(ctx context.Context, session, key string) (bool, error) {
	cs, err := m.d.Store.Cursors(ctx, CursorQuery{Session: session})
	if err != nil {
		return false, err
	}
	for _, c := range cs {
		if c.Ingress == key && c.Runtime {
			return m.d.Store.Remove(ctx, session, key)
		}
	}
	return false, nil
}

// Targets is the session's run-time targets, done ones included.
func (m *Module) Targets(ctx context.Context, session string) ([]Cursor, error) {
	cs, err := m.d.Store.Cursors(ctx, CursorQuery{Session: session})
	if err != nil {
		return nil, err
	}
	var out []Cursor
	for _, c := range cs {
		if c.Runtime {
			out = append(out, c)
		}
	}
	return out, nil
}

// value is a target's value as it is sent: a run-time target's literal, a
// pinned one's resolved (a reference to the node's secret).
func (m *Module) value(ctx context.Context, c Cursor, v string) (string, error) {
	if c.Runtime {
		return v, nil
	}
	return m.resolve(ctx, v)
}

func (m *Module) resolve(ctx context.Context, v string) (string, error) {
	if m.d.Secrets == nil {
		if domain.IsSecretRef(v) {
			return "", fmt.Errorf("no secret resolver for %s", v)
		}
		return v, nil
	}
	return m.d.Secrets(ctx, v)
}

// DeadLetters is the dead letters across sessions since since, grouped by
// app and ingress (Store.DeadLetters): what the environment's attention
// view reads.
func (m *Module) DeadLetters(ctx context.Context, since time.Time) ([]DeadLetterGroup, error) {
	return m.d.Store.DeadLetters(ctx, since)
}
