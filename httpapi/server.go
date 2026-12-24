package httpapi

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// Consumer-defined interfaces: exactly what the edge needs from the token
// verifier and the use cases, nothing more.

// Authentication is who the edge's caller is: the node's authenticator
// chain (a domain.Authenticator, auth.Chain) behind delegation
// (auth.Delegation), which judges a subject the request names in
// X-Arbor-On-Behalf-Of (onBehalfOf, "" when it names none). handled is
// false when no authenticator took the credential and it presented none;
// the caller is then anonymous.
type Authentication interface {
	Authenticate(ctx context.Context, c domain.Credential, onBehalfOf string) (id domain.Identity, handled bool, err error)
}

// Authorizer maps an authenticated identity to the coarse scopes it holds
// by who it is; they are unioned with what the credential carried.
type Authorizer interface {
	Scopes(id domain.Identity) []string
}

// CreateSession is the session creation use case.
type CreateSession interface {
	Do(ctx context.Context, cmd usecase.CreateSessionCmd) (usecase.CreateSessionResult, error)
}

// PostMessage is the message delivery use case.
type PostMessage interface {
	Do(ctx context.Context, c domain.Caller, cmd usecase.PostMessageCmd) (usecase.PostMessageResult, error)
}

// Roots resolves and opens a session's roots by name (model.md §4 "Route
// modes"; usecase.Roots).
type Roots interface {
	FindRoot(ctx context.Context, c domain.Caller, name string) (usecase.RootTarget, error)
	OpenRoot(ctx context.Context, c domain.Caller, name string, action domain.Action) (usecase.RootTarget, error)
	OpenInstance(ctx context.Context, c domain.Caller, name, key string) (usecase.RootTarget, error)
	OpenInstanceThrough(ctx context.Context, c domain.Caller, app, ingress, name, key string) (usecase.RootTarget, error)
}

// TerminateSession is the graceful session termination use case.
type TerminateSession interface {
	Do(ctx context.Context, c domain.Caller) (usecase.TerminateSessionResult, error)
	// ByOperator is the operator's, on a session it holds no grant on.
	ByOperator(ctx context.Context, c domain.Caller) (usecase.TerminateSessionResult, error)
}

// AdvanceSessionClock advances a fork's, a replay's or (on a node in
// development mode) any session's clock (usecase.AdvanceSessionClock).
type AdvanceSessionClock interface {
	Do(ctx context.Context, c domain.Caller, by time.Duration) (domain.ClockAdvance, error)
}

// PurgeSession removes a closed or archived session with its blobs, its
// archive file and its module data (an operator's action;
// usecase.PurgeSession).
type PurgeSession interface {
	Do(ctx context.Context, c domain.Caller, sessionID string) (usecase.PurgeSessionResult, error)
	// Force purges dropping what a module is still owed (?force=true).
	Force(ctx context.Context, c domain.Caller, sessionID string) (usecase.PurgeSessionResult, error)
}

// ArchiveSession archives a closed session (an operator's action;
// usecase.ArchiveSession).
type ArchiveSession interface {
	Do(ctx context.Context, c domain.Caller, sessionID string) (usecase.ArchiveSessionResult, error)
	// Force archives dropping what a module is still owed (?force=true).
	Force(ctx context.Context, c domain.Caller, sessionID string) (usecase.ArchiveSessionResult, error)
}

// ReadOutbound is a session's outbound delivery, by ingress (an
// operator's read; usecase.ReadOutbound).
type ReadOutbound interface {
	Do(ctx context.Context, c domain.Caller) (usecase.ReadOutboundResult, error)
}

// ReadSessionStreams is a session's streams beside its ledger, with the
// follows open on it (an operator's read; usecase.ReadSessionStreams).
type ReadSessionStreams interface {
	Do(ctx context.Context, c domain.Caller) (usecase.ReadSessionStreamsResult, error)
}

// ArchiveFile is a session's archive file, up to a head (0: its own; an
// operator's download; usecase.ArchiveFile).
type ArchiveFile interface {
	Do(ctx context.Context, c domain.Caller, sessionID string, head int64) (domain.SessionArchive, []byte, error)
}

// ImportSession creates a session from an archive file (an operator's;
// usecase.ImportSession).
type ImportSession interface {
	Do(ctx context.Context, cmd usecase.ImportSessionCmd) (usecase.ImportSessionResult, error)
}

// UnparkAgent returns a parked agent to service (an operator's action).
type UnparkAgent interface {
	Do(ctx context.Context, c domain.Caller, cmd usecase.UnparkAgentCmd) (usecase.UnparkAgentResult, error)
}

// SetInbox is an operator's write of an actor's inbox control
// (usecase.SetInbox).
type SetInbox interface {
	Do(ctx context.Context, c domain.Caller, cmd usecase.SetInboxCmd) (usecase.SetInboxResult, error)
}

// SetCaps changes a session's or an agent's caps (an operator's action).
type SetCaps interface {
	Do(ctx context.Context, c domain.Caller, cmd usecase.SetCapsCmd) (usecase.SetCapsResult, error)
}

// GetSession is the session inspection query.
type GetSession interface {
	Do(ctx context.Context, c domain.Caller) (usecase.GetSessionResult, error)
}

// ListCalls lists a session's held calls the caller may answer (model.md
// §7.3c).
type ListCalls interface {
	Do(ctx context.Context, c domain.Caller) ([]usecase.WaitingCall, error)
}

// GetMessage reads one message of the session for its sender or an operator
// (usecase.GetMessage).
type GetMessage interface {
	Do(ctx context.Context, c domain.Caller, q usecase.GetMessageQuery) (usecase.MessageView, error)
}

// ReadLedger is the journal's read model of a session (a ledger reader's).
type ReadLedger interface {
	Do(ctx context.Context, c domain.Caller, q usecase.ReadLedgerQuery) (usecase.ReadLedgerResult, error)
}

// ReadOutbox is the outbox read: what a participant reads of a session.
type ReadOutbox interface {
	Do(ctx context.Context, c domain.Caller, q usecase.ReadOutboxQuery) (usecase.ReadOutboxResult, error)
}

// Timers is where the edge gets its waits (a ledger follower's poll); nil
// means the wall clock.
type Timers interface {
	After(d time.Duration) <-chan time.Time
}

type wallTimers struct{}

func (wallTimers) After(d time.Duration) <-chan time.Time { return time.After(d) }

// FindSessions lists sessions by filter: an operator's listing, or the
// caller's own (Mine), each row as the caller reads it.
type FindSessions interface {
	List(ctx context.Context, q usecase.FindSessionsQuery) ([]usecase.ListedSession, error)
}

// ParkedRoots marks the sessions of a listing whose root the runtime parked.
type ParkedRoots interface {
	Listed(ctx context.Context, rows []usecase.ListedSession) (map[string]usecase.ParkedRoot, error)
}

// ReadCosts is the session cost view.
type ReadCosts interface {
	Do(ctx context.Context, c domain.Caller) (usecase.ReadCostsResult, error)
}

// GetExchange reads one recorded model call of a session.
type GetExchange interface {
	Do(ctx context.Context, c domain.Caller, q usecase.GetExchangeQuery) (domain.Exchange, error)
}

// GetHTTPExchange reads one recorded outbound HTTP call of a session
// (arbor:http).
type GetHTTPExchange interface {
	Do(ctx context.Context, c domain.Caller, q usecase.GetHTTPExchangeQuery) (domain.HTTPExchange, error)
}

// ForkSession forks a session at a ledger position (a plain fork in
// development mode only; a replay anywhere).
type ForkSession interface {
	Do(ctx context.Context, c domain.Caller, cmd usecase.ForkSessionCmd) (usecase.ForkSessionResult, error)
}

// FeedReplay posts a replay fork the next of its origin's inputs once it
// is at rest.
type FeedReplay interface {
	Do(ctx context.Context, c domain.Caller) (usecase.FeedReplayResult, error)
}

// CompareSessions sets two sessions' ledgers side by side.
type CompareSessions interface {
	Do(ctx context.Context, c domain.Caller, q usecase.CompareQuery) (usecase.CompareResult, error)
}

// ListPartitions lists an app's partitions (model.md §2), and says the
// mode its latest release declares.
type ListPartitions interface {
	Do(ctx context.Context, app string) ([]domain.PartitionSummary, error)
	Mode(ctx context.Context, app string) (domain.PartitionMode, error)
}

// EraseParticipant erases a person's data of an app (usecase.EraseParticipant).
type EraseParticipant interface {
	Do(ctx context.Context, cmd usecase.EraseParticipantCmd) (usecase.EraseParticipantResult, error)
}

// ErasePartition erases a partition of an app whole (usecase.ErasePartition).
type ErasePartition interface {
	Do(ctx context.Context, cmd usecase.ErasePartitionCmd) (usecase.ErasePartitionResult, error)
}

// ConsistencyCheck is the in-node consistency checker (usecase.ConsistencyCheck):
// one call of its sweep, and its residue check of what an erase or a purge
// removed. Both read only.
type ConsistencyCheck interface {
	Do(ctx context.Context, cmd usecase.CheckCmd) (usecase.CheckAnswer, error)
	DoResidue(ctx context.Context, cmd usecase.ResidueCmd) (usecase.CheckAnswer, error)
}

// HostBootstrap is the operator's read of an AgentCore runtime's bootstrap hash, the one value the runtime's environment
// holds of the secret its sessions' daemons start from (the root's HostBootstrapHash).
type HostBootstrap interface {
	Hash(ctx context.Context, runtime string) (HostBootstrapView, error)
}

// HostBootstrapView is the hash of a runtime's bootstrap secret at its epoch: never the secret.
type HostBootstrapView struct {
	Runtime string `json:"runtime"`
	ARN     string `json:"arn"`
	Epoch   int    `json:"epoch"`
	SHA256  string `json:"sha256"`
}

// PostToPartition posts to a partition (model.md §2.1): its running
// session, or one the post opens.
type PostToPartition interface {
	Do(ctx context.Context, cmd usecase.PostToPartitionCmd) (usecase.PostToPartitionResult, error)
}

// GetPartition reads a partition's state.
type GetPartition interface {
	Do(ctx context.Context, c domain.Caller, app, partition string) (usecase.PartitionState, error)
}

// ReadSchedules reads an app's schedules (docs/2026-10-04-design-resource.md §6): each
// declared one with its setting, its next run and its firings.
type ReadSchedules interface {
	Do(ctx context.Context, app string) (usecase.ReadSchedulesResult, error)
}

// PauseSchedule pauses or resumes one of an app's schedules, through the
// environment document's setting.
type PauseSchedule interface {
	Do(ctx context.Context, app, name string, paused bool) (usecase.PauseScheduleResult, error)
}

// Blobs puts and reads a session's stored blobs as the caller
// (usecase.Blobs).
type Blobs interface {
	Put(ctx context.Context, c domain.Caller, mime string, data []byte) (domain.Artifact, error)
	Get(ctx context.Context, c domain.Caller, ref string) (domain.Artifact, []byte, error)
}

// ReadMetricSeries reads one metric's series (usecase.ReadMetricSeries).
type ReadMetricSeries interface {
	Do(ctx context.Context, q usecase.MetricSeriesQuery) (telemetry.SeriesResult, error)
}

// ListMetrics lists the stored metrics (usecase.ListMetrics).
type ListMetrics interface {
	Do(ctx context.Context) ([]telemetry.MetricInfo, error)
}

// MetricsReader reads this node's instruments; *telemetry.Telemetry is one.
type MetricsReader interface {
	Metrics(ctx context.Context) ([]telemetry.Metric, error)
}

// PutPriceSheet and GetPriceSheet manage the fleet's live price sheet.
type PutPriceSheet interface {
	Do(ctx context.Context, raw []byte) (usecase.PriceSheetResult, error)
}

// GetPriceSheet reads the live price sheet.
type GetPriceSheet interface {
	Do(ctx context.Context) (usecase.PriceSheetResult, error)
}

// GetBundleSource reads the files a version was built from.
type GetBundleSource interface {
	Do(ctx context.Context, q usecase.GetBundleSourceQuery) (usecase.GetBundleSourceResult, error)
}

// GetBundleManifest reads one version's published manifest and settings
// (redacted of credentials) for the UI's topology view.
type GetBundleManifest interface {
	Do(ctx context.Context, q usecase.GetBundleManifestQuery) (usecase.GetBundleManifestResult, error)
}

// PutAppSettings stores one of an app's settings documents and returns it
// with the effective settings and warnings for anything the bundle's
// requirements still find unsatisfied (usecase.PutAppSettingsResult).
type PutAppSettings interface {
	Do(ctx context.Context, cmd usecase.PutAppSettingsCmd) (usecase.PutAppSettingsResult, error)
}

// GetAppSettings reads an app's effective settings.
type GetAppSettings interface {
	Do(ctx context.Context, app string) (domain.AppSettings, error)
}

// GetAppSettingsDoc reads one of an app's settings documents.
type GetAppSettingsDoc interface {
	Do(ctx context.Context, app string, kind catalog.SettingsKind) (catalog.SettingsDoc, error)
}

// ListApps is the operator's registry listing.
type ListApps interface {
	Do(ctx context.Context) ([]usecase.AppSummary, error)
}

// ListNodes is the operator's fleet view.
type ListNodes interface {
	Do(ctx context.Context) ([]usecase.NodeStatus, error)
}

// Defaults for the optional knobs on Deps.
const (
	DefaultMaxArtifactBytes = 15 << 20
	DefaultPingInterval     = 15 * time.Second
	DefaultLedgerPoll       = 250 * time.Millisecond
)

// DefaultAnonymousScopes are the coarse scopes a caller with no credentials
// holds. Creating a session is the point of being anonymous; read and write
// are included so apps that grant audience:anonymous can serve bare callers,
// while grants still decide which sessions they may touch.
func DefaultAnonymousScopes() []string {
	return []string{domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite}
}

// Deps is everything the edge needs. Use cases are behind consumer-defined
// interfaces; stores are used directly only where the edge itself owns the
// behavior (SSE tailing, artifact bytes).
type Deps struct {
	// Settings is the configuration's walk, the components' sections
	// composed in (nil: the kernel's alone): the settings schema, its JSON
	// Schema and the configuration reference describe it.
	Settings         *domain.SettingsWalk
	Authentication   Authentication // who the caller is (required)
	Authorizer       Authorizer     // nil = the identity's scopes are what its credential carried
	CreateSession    CreateSession
	PostMessage      PostMessage
	Roots            Roots // nil = the routes by root name answer 503
	TerminateSession TerminateSession
	PurgeSession     PurgeSession // nil = the purge route answers 503
	// AdvanceSessionClock nil = the clock route answers 503
	AdvanceSessionClock AdvanceSessionClock
	ArchiveSession      ArchiveSession     // nil = the archive route answers 503
	ArchiveFile         ArchiveFile        // nil = the archive download answers 503
	ReadOutbound        ReadOutbound       // nil = the outbound read answers 503
	ReadSessionStreams  ReadSessionStreams // nil = the streams read answers 503
	UnparkAgent         UnparkAgent        // nil = the unpark route answers 503
	SetCaps             SetCaps            // nil = the caps route answers 503
	SetInbox            SetInbox           // nil = the inbox route answers 503
	GetSession          GetSession
	ListCalls           ListCalls  // nil = the calls listing answers 503
	GetMessage          GetMessage // nil = the message read answers 503
	ReadCosts           ReadCosts
	ReadLogs            ReadLogs         // nil = the logs route answers 503
	GetExchange         GetExchange      // nil = the exchange route answers 503
	GetHTTPExchange     GetHTTPExchange  // nil = the HTTP exchange route answers 503
	ForkSession         ForkSession      // nil = the fork route answers 503; a plain fork on a node not in --dev answers 403 through it
	ImportSession       ImportSession    // nil = the import route answers 503; a live import on a node not in --dev answers 403 through it
	FeedReplay          FeedReplay       // nil = the replay route answers 503
	CompareSessions     CompareSessions  // nil = the compare route answers 503
	ListPartitions      ListPartitions   // nil = the partitions route answers 503
	ErasePartition      ErasePartition   // nil = the erase answers 503
	EraseParticipant    EraseParticipant // nil = a participant's erase answers 503
	ConsistencyCheck    ConsistencyCheck // nil = the check routes answer 503
	HostBootstrap       HostBootstrap    // nil = the host bootstrap route answers 503
	PostToPartition     PostToPartition  // nil = the partition post answers 503
	GetPartition        GetPartition     // nil = the partition read answers 503
	ReadSchedules       ReadSchedules    // nil = the schedules routes answer 503
	PauseSchedule       PauseSchedule    // nil = the pause and resume routes answer 503
	ListPrompts         ListPrompts      // nil = the prompts routes answer 503
	GetPrompt           GetPrompt
	PutPrompt           PutPrompt
	TagPrompt           TagPrompt
	PromptUsage         PromptUsage
	FindSessions        FindSessions
	ParkedRoots         ParkedRoots // nil = the sessions listing carries no parked marker
	ReadLedger          ReadLedger
	ReadOutbox          ReadOutbox    // nil = a usecase.ReadOutbox on Coord
	PutPriceSheet       PutPriceSheet // nil = the price routes answer 503
	GetPriceSheet       GetPriceSheet
	Providers           *Providers   // nil = the provider routes answer 503 (provider.go)
	Secrets             *Secrets     // nil = the secret plane's routes answer 503 (secrets.go)
	Recipes             *Recipes     // nil = the recipe routes answer 503 (recipes.go)
	Connections         *Connections // nil = the connection routes answer 503 (connections.go)
	PutLabel            PutLabel     // nil = the label routes answer 503
	DeleteLabel         DeleteLabel
	ListLabels          ListLabels
	ReadIngresses       ReadIngresses     // nil = the ingress routes answer 503
	GetBundleSource     GetBundleSource   // nil = the bundle source route answers 503
	GetBundleManifest   GetBundleManifest // nil = the bundle manifest route answers 503
	PutAppSettings      PutAppSettings
	GetAppSettings      GetAppSettings
	GetAppSettingsDoc   GetAppSettingsDoc // nil = the one-document read answers 503
	ListApps            ListApps          // nil = the apps listing answers 503
	ListNodes           ListNodes         // nil = the fleet listing answers 503
	ReadNodeEvents      ReadNodeEvents    // nil = the node events route answers 503
	ReadConfig          ReadConfig        // nil = the fleet settings routes answer 503
	SetConfig           SetConfig
	UnsetConfig         UnsetConfig
	Build               Build        // nil = the build route answers 503
	ListBuilds          ListBuilds   // nil = the builds route answers 503
	ListReleases        ListReleases // nil = the release routes answer 503
	GetRelease          GetRelease
	DiffReleases        DiffReleases
	ListRevisions       ListRevisions // nil = the revision routes answer 503
	GetRevision         GetRevision
	PublishRevision     PublishRevision
	GetDraft            GetDraft // nil = the draft routes answer 503
	StageDraft          StageDraft
	ReviewDraft         ReviewDraft
	PublishDraft        PublishDraft
	DiscardDraft        DiscardDraft
	PatchDraft          PatchDraft
	SDKTypes            SDKTypes // nil = the SDK typings route answers 503
	ReadView            ReadView // nil = the admin views answer 503 (the listing is static)
	AppStats            AppStats // nil = the stats routes answer 503
	// CapabilitySheet is a release's capability sheet (usecase.CapabilitySheet); nil = the sheet routes answer 503.
	CapabilitySheet CapabilitySheet
	// CatalogViews are the console's catalog projections under
	// /v1/admin/apps/{app}/view/… (catalog_views.go); nil = they answer
	// unavailable.views.
	CatalogViews *CatalogViews
	// ConsoleViews are the console's page views: the session's, the
	// environment's home and attention, the app's overview
	// (console_views.go); nil = they answer unavailable.views.
	ConsoleViews *ConsoleViews
	// Blobs is a session's stored blobs (usecase.Blobs); nil = a Blobs on
	// Artifacts and Clock.
	Blobs Blobs
	// Tail is an agent's tail as the caller reads it (usecase.Tail); nil =
	// a Tail on Coord, Ephemeral and Clock.
	Tail Tail

	// Version is the binary's version (arbor.Version, as the node
	// describes itself): every response carries Server: arbor/<Version>
	// ("dev" when empty), so a client tells an Arbor node from whatever
	// else holds the port.
	Version string

	// Project is the project the node was started for (Config.Project): every
	// response carries X-Arbor-Project: <Project> beside Server, none when empty.
	Project string

	JoinParticipant     JoinParticipant // nil = the participants routes answer 503
	LeaveParticipant    LeaveParticipant
	IdentifyParticipant IdentifyParticipant
	ListParticipants    ListParticipants

	// Managed identities (model.md §4, tier 2): nil = the node does not run
	// the users authenticator, and the routes answer unavailable.users.
	ListIdentities  ListIdentities
	InviteIdentity  InviteIdentity
	RevokeIdentity  RevokeIdentity
	ReissueIdentity ReissueIdentity
	RedeemInvite    RedeemInvite
	WhoAmI          WhoAmI // nil = GET /v1/me carries no identity block
	// MintDevToken mints a participant's token on a development node (POST
	// /v1/dev/tokens); nil = the route answers unavailable.dev_tokens.
	MintDevToken MintDevToken
	// Dev says the node runs in development mode (--dev): GET /v1/me
	// carries dev: true.
	Dev          bool
	Capabilities Capabilities // nil = GET /v1/capabilities lists nothing
	// ActorSession finds the session an actor is of (the A2A operations'
	// task ids); nil = a usecase.ActorSession on Coord.
	ActorSession ActorSession
	// PushTargets registers the A2A push configs as run-time targets of
	// the outbound module (the root's adapter); nil = no push.
	PushTargets PushTargets
	// A2AWait and A2AFirstWait bound the A2A operations' waits on a task
	// (a2a_rpc.go); 0 = DefaultA2AWait, DefaultA2AFirstWait.
	A2AWait, A2AFirstWait time.Duration
	// PublicURL is the node's base URL as the outside reaches it: an
	// Agent2Agent card's interface URL (a2a.go). Empty: the request's
	// scheme and host.
	PublicURL string
	// CORSOrigins are the origins a browser app may call the node from
	// (cors.go; --cors-origins): origins, or "*" on a development node
	// (ValidateCORSOrigins, which the root runs). Nil: none but the
	// console's own.
	CORSOrigins []string
	// Warnings are what is wrong with how the node runs (the root's,
	// domain.NodeWarning): /healthz's operator view reads them.
	Warnings []domain.NodeWarning
	// LiveWarnings are warnings decided now (the outside issuer's key set
	// failing), merged after Warnings by domain.MergeWarnings at each read
	// of the operator view; cheap, never blocking, no store or network
	// call. Nil: Warnings alone.
	LiveWarnings func() []domain.NodeWarning

	// Follows is the registry of the follows open on this node (follows.go):
	// the root's, shared with the node's reflection and the per-stream
	// read; nil = one of the edge's own, seen by nothing else.
	Follows *Follows
	// NodeEvent hands one event to the node's event window (the root's:
	// runtime.Node.Event): the tails' tail_healed and tail_gap (sse.go).
	// It must return at once. Nil writes none.
	NodeEvent func(kind string, fields map[string]string)

	// Registry is the package registry under /npm/ (usecase.Registry); nil =
	// its routes answer unavailable.registry.
	Registry Registry

	// Resource modules (docs/2026-10-04-design-resource.md §1): their routes under
	// /v1/apps/{app}/m/{module}/…; nil = those routes answer
	// not_found.module.
	Modules ModuleRoutes
	// Callers resolves every route's caller against the session, the app
	// or the module scope it touches (usecase.Callers); nil = a
	// usecase.Callers on Coord with no module catalog. Who the caller is
	// (a delegated identity included) is the Authentication's.
	Callers Callers

	// Coord is the store the defaults above read (Tail, Callers and
	// ReadOutbox when nil; the tail's heal reads a stream's rows through
	// its Bindings); the edge itself reads nothing through it.
	Coord interface {
		domain.Sessions
		domain.Actors
		domain.Ledger
		domain.Bindings
	}
	Ephemeral domain.EphemeralStore // SSE reads
	Artifacts domain.ArtifactStore  // the blob store; Blobs reads it when nil
	Clock     domain.Clock

	Tracer    trace.Tracer          // nil = no-op tracer
	Logger    *slog.Logger          // nil = discard
	Telemetry telemetry.TraceReader // nil = admin trace queries answer 503
	Metrics   MetricsReader         // nil = the metrics route answers 503
	// MetricSeries and ListMetrics are the metrics component's reads (GET
	// /v1/admin/metrics/series, GET /v1/admin/metrics's names); nil
	// answers 503 and lists none.
	MetricSeries ReadMetricSeries
	ListMetrics  ListMetrics

	AnonymousScopes  []string      // nil = DefaultAnonymousScopes()
	MaxArtifactBytes int64         // 0 = DefaultMaxArtifactBytes
	PingInterval     time.Duration // 0 = DefaultPingInterval
	LedgerPoll       time.Duration // a ledger follower's poll; 0 = DefaultLedgerPoll
	LogPoll          time.Duration // a logs follower's poll; 0 = DefaultLogPoll
	Timers           Timers        // nil = wall clock
}

// Server is the REST and SSE edge.
type Server struct {
	deps       Deps
	propagator propagation.TextMapPropagator
	mux        *http.ServeMux
	corsPolicy corsPolicy
}

// New builds the handler. Clock, Authentication, the use cases, and the stores are
// required; the observability and tuning fields have defaults.
func New(deps Deps) http.Handler {
	if deps.Clock == nil {
		panic("httpapi: Deps.Clock is required")
	}
	if deps.Tracer == nil {
		deps.Tracer = noop.NewTracerProvider().Tracer("httpapi")
	}
	if deps.Logger == nil {
		deps.Logger = slog.New(slog.DiscardHandler)
	}
	if deps.Version == "" {
		deps.Version = "dev"
	}
	if deps.AnonymousScopes == nil {
		deps.AnonymousScopes = DefaultAnonymousScopes()
	}
	if deps.Authentication == nil {
		panic("httpapi: Deps.Authentication is required")
	}
	if deps.MaxArtifactBytes <= 0 {
		deps.MaxArtifactBytes = DefaultMaxArtifactBytes
	}
	if deps.PingInterval <= 0 {
		deps.PingInterval = DefaultPingInterval
	}
	if deps.LedgerPoll <= 0 {
		deps.LedgerPoll = DefaultLedgerPoll
	}
	if deps.LogPoll <= 0 {
		deps.LogPoll = DefaultLogPoll
	}
	if deps.Timers == nil {
		deps.Timers = wallTimers{}
	}
	if deps.Blobs == nil && deps.Artifacts != nil {
		deps.Blobs = usecase.Blobs{Artifacts: deps.Artifacts, Clock: deps.Clock}
	}
	if deps.Follows == nil {
		deps.Follows = NewFollows()
	}
	if deps.Tail == nil {
		deps.Tail = usecase.Tail{Coord: deps.Coord, Ephemeral: deps.Ephemeral, Clock: deps.Clock}
	}
	if deps.Callers == nil {
		deps.Callers = usecase.Callers{Coord: deps.Coord}
	}
	if deps.ReadOutbox == nil {
		deps.ReadOutbox = usecase.ReadOutbox{Coord: deps.Coord}
	}
	if deps.ActorSession == nil {
		deps.ActorSession = usecase.ActorSession{Coord: deps.Coord}
	}
	if deps.A2AWait <= 0 {
		deps.A2AWait = DefaultA2AWait
	}
	if deps.A2AFirstWait <= 0 {
		deps.A2AFirstWait = DefaultA2AFirstWait
	}
	s := &Server{deps: deps, propagator: propagation.TraceContext{}, mux: http.NewServeMux(), corsPolicy: newCORSPolicy(deps.CORSOrigins, deps.PublicURL)}
	s.routes()
	return s
}

// Route is one entry of the edge's route table: the method and mux pattern
// it answers, its span name, and who may call it (Access).
type Route struct {
	Method, Pattern, Name string
	Access                Access
}

// AccessClass is who a route admits (docs/2026-10-04-design-access.md §2 "The route
// table says who may call").
type AccessClass string

const (
	// Operators: a caller holding the route's operator scope (an
	// admin-class scope, or sessions:read_all).
	Operators AccessClass = "operators"
	// Participants: a caller of the session in the path who may do one of
	// the route's actions there (domain.Caller.May: its role's or its
	// identity's grants, ledger.read among a role's; operators and
	// services, everything), holding the route's coarse scope.
	Participants AccessClass = "participant"
	// Anyone: any caller holding the route's coarse scope, anonymous
	// included when its scopes carry it (the caller is still resolved
	// against the session or app in the path, and the use case asks it
	// the fine questions).
	Anyone AccessClass = "anyone"
	// Public: no credential needed; one that fails to authenticate does
	// not stop the call (the caller is anonymous).
	Public AccessClass = "public"
	// Module: a resource module's route; its action is the module route's
	// own, asked of the caller resolved at the scope the route needs.
	Module AccessClass = "module"
)

// Access is a route's declaration: its class, the coarse scope it needs,
// the actions a participant must hold one of, and a stricter or looser
// declaration that applies when the request asks for it (When).
type Access struct {
	Class   AccessClass
	Scope   string
	Actions []domain.Action
	When    *When
	// Narrows marks an operator route that names no session and no
	// partition whose use case judges the partition claim itself (the
	// listings narrowed to it, an explicit open landing in it, traces by a
	// session in it); every other such route refuses a bound caller at the
	// edge (docs/2026-10-04-design-access.md §6, admit).
	Narrows bool
}

// When is a declaration that replaces the route's when the request carries
// a true query parameter or body field of one of the names: an operator's
// listing that is anyone's own with ?mine=true; a build that needs
// bundles:publish when its body asks to publish.
type When struct {
	Query string   // a query parameter, true
	Body  []string // top-level fields of the JSON body, any true
	Then  Access
}

// String is the declaration as one line: the class, the scope, the
// actions, and the variant.
func (a Access) String() string {
	out := string(a.Class)
	if a.Scope != "" {
		out += " " + a.Scope
	}
	for _, act := range a.Actions {
		out += " " + string(act)
	}
	if a.Narrows {
		out += " narrows"
	}
	if a.When != nil {
		on := "?" + a.When.Query
		if a.When.Query == "" {
			on = "body." + strings.Join(a.When.Body, "|body.")
		}
		out += "; " + on + ": " + a.When.Then.String()
	}
	return out
}

func operators(scope string) Access { return Access{Class: Operators, Scope: scope} }

// narrowed is an operators declaration whose use case judges the partition
// claim (Access.Narrows).
func narrowed(scope string) Access { return Access{Class: Operators, Scope: scope, Narrows: true} }
func participants(scope string, actions ...domain.Action) Access {
	return Access{Class: Participants, Scope: scope, Actions: actions}
}
func anyone(scope string) Access { return Access{Class: Anyone, Scope: scope} }
func public() Access             { return Access{Class: Public} }
func moduleRoutes(scope string) Access {
	return Access{Class: Module, Scope: scope}
}

// routeTable is the one place routes are declared, each with who may call
// it. Patterns are the full paths (/v1/…, the API at the root), the way
// every client writes them; Routes reports them so the UI's tests (and
// tooling) can check what they call against what the edge serves without
// booting a server.
var routeTable = []struct {
	Route
	handler func(*Server, http.ResponseWriter, *http.Request, domain.Caller) error
}{
	// a participant opens through the ingress the path names
	// (docs/2026-10-23-design-ingress.md §3.3), at an exposed root the body may name
	// (docs/2026-11-06-design-exposure.md D3); the use case decides who may
	{Route{http.MethodPost, "/v1/apps/{app}/ingress/{ingress}/sessions", "sessions.open", anyone(domain.ScopeSessionsCreate)}, (*Server).openThroughIngress},
	// an exposed root as an Agent2Agent agent, through an ingress of kind
	// a2a (docs/2026-11-07-design-a2a.md): its card (no credential needed; a private
	// ingress shows it only to an operator or a service)
	{Route{http.MethodGet, "/v1/apps/{app}/ingress/{ingress}/roots/{root}/agent-card.json", "a2a.card", public()}, (*Server).a2aCard},
	// its JSON-RPC endpoint (docs/2026-11-07-design-a2a.md §5): each operation asks
	// the scopes it needs beyond reading (a2a_rpc.go)
	{Route{http.MethodPost, "/v1/apps/{app}/ingress/{ingress}/roots/{root}/a2a", "a2a.rpc", anyone(domain.ScopeSessionsRead)}, (*Server).a2aRPC},
	// an instance of a key-keyed root opened in a session the body names
	// (model.md §4 "Route modes", instance: key): the key the body gives,
	// or one the node mints; the session's caller, resolved in the
	// handler, must hold post on the row (the use case)
	{Route{http.MethodPost, "/v1/apps/{app}/ingress/{ingress}/roots/{root}/instances", "roots.instances.open", anyone(domain.ScopeSessionsWrite)}, (*Server).openInstance},
	// the explicit open, on a revision the body names: an
	// operator's or a service's (domain.Caller.Privileged); anyone else
	// holding sessions:create is refused, told the ingress path
	{Route{http.MethodPost, "/v1/apps/{app}/sessions", "sessions.create", narrowed(domain.ScopeSessionsCreate)}, (*Server).createSession},
	// an import writes a session from an archive file (docs/model.md §2.13
	// "Import"): an operator's, as a fork is (a live one only on a node in
	// development mode, the use case's)
	{Route{http.MethodPost, "/v1/apps/{app}/sessions/import", "sessions.import", operators(domain.ScopeSessionsReadAll)}, (*Server).importSession},
	// sessions.find is an operator's listing, or with ?mine=true the
	// caller's own sessions (a present participant's)
	{Route{http.MethodGet, "/v1/sessions", "sessions.find", Access{Class: Operators, Scope: domain.ScopeAdminRead, Narrows: true,
		When: &When{Query: "mine", Then: anyone(domain.ScopeSessionsRead)}}}, (*Server).findSessions},
	{Route{http.MethodGet, "/v1/apps/{app}/sessions/{id}", "sessions.get", participants(domain.ScopeSessionsRead, domain.ActionRead)}, (*Server).getSession},
	{Route{http.MethodDelete, "/v1/apps/{app}/sessions/{id}", "sessions.terminate", participants(domain.ScopeSessionsWrite, domain.ActionTerminate)}, (*Server).terminateSession},
	// purging a closed or archived session (its rows, blobs, archive file
	// and module data) is an operator's; DELETE /v1/apps/{app}/sessions/{id} is the
	// participant's terminate
	{Route{http.MethodDelete, "/v1/admin/sessions/{id}", "sessions.purge", operators(domain.ScopeAdminWrite)}, (*Server).purgeSession},
	// the operator's terminate: an operator acts as itself, so ending a
	// session it holds no grant on is an admin route beside the archive and
	// the purge, never the participant's route admitting it (the Atlassian
	// live test's gap, docs/2026-11-10-design-connections.md §10 N5)
	{Route{http.MethodPost, "/v1/admin/sessions/{id}/terminate", "sessions.operator_terminate", operators(domain.ScopeAdminWrite)}, (*Server).terminateSessionAsOperator},
	// advancing a session's clock (docs/model.md §2.11 "The session's
	// clock"): an operator's, on a fork or a replay's session, or any on a
	// node in development mode (the use case's); a live production
	// session's time is never moved
	{Route{http.MethodPost, "/v1/admin/sessions/{id}/clock/advance", "sessions.clock_advance", operators(domain.ScopeAdminWrite)}, (*Server).advanceSessionClock},
	// archiving a closed session, and downloading its archive file, are an
	// operator's (docs/2026-10-04-design-archive.md §4)
	{Route{http.MethodPost, "/v1/admin/sessions/{id}/archive", "sessions.archive", operators(domain.ScopeAdminWrite)}, (*Server).archiveSession},
	{Route{http.MethodGet, "/v1/admin/sessions/{id}/archive", "sessions.archive_file", operators(domain.ScopeAdminRead)}, (*Server).archiveFile},
	// where a session's outbound targets stand (docs/2026-10-04-design-resource.md §5):
	// cursors, attempts, the last error, the dead letters; an operator's
	{Route{http.MethodGet, "/v1/admin/sessions/{id}/outbound", "sessions.outbound", operators(domain.ScopeAdminRead)}, (*Server).readOutbound},
	// a session's streams beside its ledger (docs/read-write.md §8): each
	// stream's window, the position delivered through and the backlog, the
	// follows open on it on this node; an operator's
	{Route{http.MethodGet, "/v1/admin/sessions/{id}/streams", "sessions.streams", operators(domain.ScopeAdminRead)}, (*Server).readSessionStreams},
	// costs (spend and tokens, by actor) are the journal's, never a
	// participant's (live RPG rerun N5: a player read them): a ledger
	// reader's, as the use case decides
	{Route{http.MethodGet, "/v1/apps/{app}/sessions/{id}/costs", "costs.read", participants(domain.ScopeSessionsRead, domain.ActionLedgerRead)}, (*Server).readCosts},
	// the console's session views (console_views.go): one call per page,
	// a session reader's; the ledger reader's parts absent for anyone else
	{Route{http.MethodGet, "/v1/apps/{app}/sessions/{id}/view/overview", "view.session.overview", participants(domain.ScopeSessionsRead, domain.ActionRead)}, (*Server).viewSessionOverview},
	{Route{http.MethodGet, "/v1/apps/{app}/sessions/{id}/view/topology", "view.session.topology", participants(domain.ScopeSessionsRead, domain.ActionRead)}, (*Server).viewSessionTopology},
	{Route{http.MethodGet, "/v1/apps/{app}/sessions/{id}/view/topology/actors/{name}", "view.session.actor", participants(domain.ScopeSessionsRead, domain.ActionRead)}, (*Server).viewSessionActor},
	// the journal's views: a ledger reader's, as the ledger read is
	{Route{http.MethodGet, "/v1/apps/{app}/sessions/{id}/view/ledger", "view.session.ledger", participants(domain.ScopeSessionsRead, domain.ActionLedgerRead)}, (*Server).viewSessionLedger},
	{Route{http.MethodGet, "/v1/apps/{app}/sessions/{id}/view/ledger/{step}", "view.session.step", participants(domain.ScopeSessionsRead, domain.ActionLedgerRead)}, (*Server).viewSessionStep},
	{Route{http.MethodGet, "/v1/apps/{app}/sessions/{id}/view/activity", "view.session.activity", participants(domain.ScopeSessionsRead, domain.ActionLedgerRead)}, (*Server).viewSessionActivity},
	{Route{http.MethodGet, "/v1/apps/{app}/sessions/{id}/view/chat", "view.session.chat", participants(domain.ScopeSessionsRead, domain.ActionLedgerRead)}, (*Server).viewSessionChat},
	{Route{http.MethodGet, "/v1/apps/{app}/sessions/{id}/view/diagnostics", "view.session.diagnostics", participants(domain.ScopeSessionsRead, domain.ActionLedgerRead)}, (*Server).viewSessionDiagnostics},
	{Route{http.MethodGet, "/v1/apps/{app}/sessions/{id}/view/diagnostics/turns/{trace_id}", "view.session.trace", participants(domain.ScopeSessionsRead, domain.ActionLedgerRead)}, (*Server).viewSessionTrace},
	{Route{http.MethodGet, "/v1/apps/{app}/sessions/{id}/view/quality", "view.session.quality", participants(domain.ScopeSessionsRead, domain.ActionLedgerRead)}, (*Server).viewSessionQuality},
	// the journal (the ledger and its follow, logs, exchanges): operators,
	// services, and a role granted ledger.read (docs/2026-10-04-design-access.md §4
	// "Decided" 1); no role holds it by default
	{Route{http.MethodGet, "/v1/apps/{app}/sessions/{id}/ledger", "ledger.read", participants(domain.ScopeSessionsRead, domain.ActionLedgerRead)}, (*Server).readLedger},
	{Route{http.MethodGet, "/v1/apps/{app}/sessions/{id}/logs", "logs.read", participants(domain.ScopeSessionsRead, domain.ActionLedgerRead)}, (*Server).readLogs},
	// what a participant reads of the session: the outbox, from the first
	// entry (?after=, ?limit=, ?agent=; ?follow=true streams on)
	{Route{http.MethodGet, "/v1/apps/{app}/sessions/{id}/outbox", "outbox.read", participants(domain.ScopeSessionsRead, domain.ActionRead)}, (*Server).readOutbox},
	// a fork reads the session whole: an operator's (and only on a node in
	// development mode, the use case's)
	{Route{http.MethodPost, "/v1/apps/{app}/sessions/{id}/fork", "session.fork", operators(domain.ScopeSessionsReadAll)}, (*Server).forkSession},
	// a replay fork is fed its origin's inputs, one each call, at rest
	// (model.md §2.12 "Intercepts" (recorded)): an operator's, as the fork is
	{Route{http.MethodPost, "/v1/apps/{app}/sessions/{id}/replay/next", "session.replay_next", operators(domain.ScopeSessionsReadAll)}, (*Server).replayNext},
	// two sessions side by side from the fork point (model.md §2.12
	// "Compare")
	{Route{http.MethodGet, "/v1/admin/sessions/{id}/compare", "sessions.compare", operators(domain.ScopeAdminRead)}, (*Server).compareSessions},
	{Route{http.MethodGet, "/v1/apps/{app}/sessions/{id}/participants", "participants.list", participants(domain.ScopeSessionsRead, domain.ActionRead)}, (*Server).listParticipants},
	// joining is anyone's who holds the scope: the role's admission decides
	// (a self-join is not yet a participant's; an invitation needs session.grant)
	{Route{http.MethodPost, "/v1/apps/{app}/sessions/{id}/participants", "participants.join", anyone(domain.ScopeSessionsWrite)}, (*Server).joinParticipant},
	{Route{http.MethodDelete, "/v1/apps/{app}/sessions/{id}/participants/{pid}", "participants.leave", anyone(domain.ScopeSessionsWrite)}, (*Server).leaveParticipant},
	{Route{http.MethodPost, "/v1/apps/{app}/sessions/{id}/participants/{pid}/identify", "participants.identify", anyone(domain.ScopeSessionsWrite)}, (*Server).identifyParticipant},
	{Route{http.MethodPost, "/v1/apps/{app}/sessions/{id}/agents/{agent}/messages", "messages.post", participants(domain.ScopeSessionsWrite, domain.ActionPost)}, (*Server).postMessage},
	// a message read is its sender's (or an operator's): the use case asks
	{Route{http.MethodGet, "/v1/apps/{app}/sessions/{id}/messages/{mid}", "messages.get", participants(domain.ScopeSessionsRead, domain.ActionPost)}, (*Server).getMessage},
	{Route{http.MethodPost, "/v1/apps/{app}/sessions/{id}/agents/{agent}/unpark", "agent.unpark", operators(domain.ScopeAdminWrite)}, (*Server).unparkAgent},
	// agent.inbox sets which roles' user messages an actor refuses while it
	// stays open (model.md §2.2 "The inbox control"): the whole list, through
	// a message its next step applies
	{Route{http.MethodPost, "/v1/apps/{app}/sessions/{id}/agents/{agent}/inbox", "agent.inbox", operators(domain.ScopeAdminWrite)}, (*Server).setInbox},
	// caps.set replaces the session's caps (agent_id absent) or one agent's;
	// it releases what a raised stop no longer holds (docs/2026-10-04-design-kernel.md §7)
	{Route{http.MethodPut, "/v1/apps/{app}/sessions/{id}/caps", "caps.set", operators(domain.ScopeAdminWrite)}, (*Server).setCaps},
	{Route{http.MethodGet, "/v1/apps/{app}/sessions/{id}/roots/{name}", "roots.get", participants(domain.ScopeSessionsRead, domain.ActionRead)}, (*Server).getRoot},
	{Route{http.MethodPost, "/v1/apps/{app}/sessions/{id}/roots/{name}/messages", "roots.post", participants(domain.ScopeSessionsWrite, domain.ActionPost)}, (*Server).postToRoot},
	{Route{http.MethodGet, "/v1/apps/{app}/sessions/{id}/roots/{name}/events", "roots.tail", participants(domain.ScopeSessionsRead, domain.ActionTail)}, (*Server).tailRoot},
	// call.answer answers a held call of any reason (model.md §7.3c)
	{Route{http.MethodPost, "/v1/apps/{app}/sessions/{id}/agents/{agent}/calls/{call_id}", "call.answer", participants(domain.ScopeSessionsWrite, domain.ActionPost)}, (*Server).answerCall},
	// the calls a caller may answer: a reader's, or a poster's
	{Route{http.MethodGet, "/v1/apps/{app}/sessions/{id}/calls", "calls.list", participants(domain.ScopeSessionsRead, domain.ActionRead, domain.ActionPost)}, (*Server).listCalls},
	{Route{http.MethodPost, "/v1/apps/{app}/sessions/{id}/artifacts", "artifacts.put", participants(domain.ScopeSessionsWrite, domain.ActionUpload)}, (*Server).putArtifact},
	{Route{http.MethodGet, "/v1/apps/{app}/sessions/{id}/artifacts/{ref}", "artifacts.get", participants(domain.ScopeSessionsRead, domain.ActionRead)}, (*Server).getArtifact},
	// resource modules (docs/2026-10-04-design-resource.md §1): a module's own routes,
	// each with its own action, asked of the caller resolved at the scope
	// the module route needs
	{Route{http.MethodGet, "/v1/apps/{app}/m/{module}/{rest...}", "module.get", moduleRoutes(domain.ScopeSessionsRead)}, nil},
	{Route{http.MethodPost, "/v1/apps/{app}/m/{module}/{rest...}", "module.post", moduleRoutes(domain.ScopeSessionsWrite)}, nil},
	{Route{http.MethodPut, "/v1/apps/{app}/m/{module}/{rest...}", "module.put", moduleRoutes(domain.ScopeSessionsWrite)}, nil},
	{Route{http.MethodPatch, "/v1/apps/{app}/m/{module}/{rest...}", "module.patch", moduleRoutes(domain.ScopeSessionsWrite)}, nil},
	{Route{http.MethodDelete, "/v1/apps/{app}/m/{module}/{rest...}", "module.delete", moduleRoutes(domain.ScopeSessionsWrite)}, nil},
	{Route{http.MethodGet, "/v1/apps/{app}/sessions/{id}/exchanges/{ref}", "exchange.get", participants(domain.ScopeSessionsRead, domain.ActionLedgerRead)}, (*Server).getExchange},
	{Route{http.MethodGet, "/v1/apps/{app}/sessions/{id}/http-exchanges/{ref}", "exchange.http.get", participants(domain.ScopeSessionsRead, domain.ActionLedgerRead)}, (*Server).getHTTPExchange},
	{Route{http.MethodGet, "/v1/apps/{app}/sessions/{id}/agents/{agent}/events", "events.tail", participants(domain.ScopeSessionsRead, domain.ActionTail)}, (*Server).tailEvents},
	{Route{http.MethodGet, "/v1/admin/apps/{app}/labels", "labels.list", operators(domain.ScopeAdminRead)}, (*Server).listLabels},
	{Route{http.MethodPut, "/v1/admin/apps/{app}/revisions/{revision}/labels/{label}", "labels.put", operators(domain.ScopeBundlesPublish)}, (*Server).putLabel},
	{Route{http.MethodDelete, "/v1/admin/apps/{app}/revisions/{revision}/labels/{label}", "labels.delete", operators(domain.ScopeBundlesPublish)}, (*Server).deleteLabel},
	// an app's ingresses (docs/2026-10-23-design-ingress.md §6): read here, written
	// through the draft
	{Route{http.MethodGet, "/v1/admin/apps/{app}/ingress", "ingress.list", operators(domain.ScopeAdminRead)}, (*Server).listIngresses},
	{Route{http.MethodGet, "/v1/admin/apps/{app}/ingress/{name}", "ingress.get", operators(domain.ScopeAdminRead)}, (*Server).getIngress},
	{Route{http.MethodGet, "/v1/admin/apps/{app}/ingress/{name}/log", "ingress.log", operators(domain.ScopeAdminRead)}, (*Server).ingressLog},
	{Route{http.MethodGet, "/v1/admin/apps/{app}/builds", "builds.list", operators(domain.ScopeAdminRead)}, (*Server).listBuilds},
	{Route{http.MethodGet, "/v1/admin/apps/{app}/releases", "releases.list", operators(domain.ScopeAdminRead)}, (*Server).listReleases},
	{Route{http.MethodGet, "/v1/admin/apps/{app}/releases/{version}", "releases.get", operators(domain.ScopeAdminRead)}, (*Server).getRelease},
	{Route{http.MethodGet, "/v1/admin/apps/{app}/releases/{version}/source", "releases.source", operators(domain.ScopeAdminRead)}, (*Server).getBundleSource},
	{Route{http.MethodGet, "/v1/admin/apps/{app}/releases/{version}/diff", "releases.diff", operators(domain.ScopeAdminRead)}, (*Server).diffReleases},
	{Route{http.MethodPost, "/v1/admin/apps/{app}/revisions", "revisions.publish", operators(domain.ScopeBundlesPublish)}, (*Server).publishRevision},
	{Route{http.MethodGet, "/v1/admin/apps/{app}/revisions", "revisions.list", operators(domain.ScopeAdminRead)}, (*Server).listRevisions},
	{Route{http.MethodGet, "/v1/admin/apps/{app}/revisions/{revision}", "revisions.get", operators(domain.ScopeAdminRead)}, (*Server).getRevision},
	{Route{http.MethodGet, "/v1/admin/apps/{app}/releases/{version}/manifest", "releases.manifest", operators(domain.ScopeAdminRead)}, (*Server).getBundleManifest},
	{Route{http.MethodPut, "/v1/admin/apps/{app}/settings/environment", "settings.put_environment", operators(domain.ScopeSettingsWrite)}, (*Server).putEnvironmentSettings},
	{Route{http.MethodPut, "/v1/admin/apps/{app}/settings/overrides", "settings.put_overrides", operators(domain.ScopeSettingsWrite)}, (*Server).putOverrideSettings},
	{Route{http.MethodGet, "/v1/admin/apps/{app}/settings", "settings.get", operators(domain.ScopeAdminRead)}, (*Server).getAppSettings},
	{Route{http.MethodGet, "/v1/admin/apps/{app}/settings/{kind}", "settings.get_doc", operators(domain.ScopeAdminRead)}, (*Server).getAppSettingsDoc},
	{Route{http.MethodGet, "/v1/admin/settings/schema", "settings.schema", operators(domain.ScopeAdminRead)}, (*Server).getSettingsSchema},
	{Route{http.MethodGet, "/v1/admin/apps/{app}/settings/schema.json", "settings.json_schema", operators(domain.ScopeAdminRead)}, (*Server).getSettingsJSONSchema},
	{Route{http.MethodGet, "/v1/admin/reference/configuration", "reference.configuration", operators(domain.ScopeAdminRead)}, (*Server).getConfigurationReference},
	{Route{http.MethodGet, "/v1/admin/apps/{app}/partitions", "partitions.list", narrowed(domain.ScopeAdminRead)}, (*Server).listPartitions},
	// a partition erased whole: its sessions purged, the modules' partition state removed
	{Route{http.MethodPost, "/v1/admin/apps/{app}/partitions/{key}/erase", "partitions.erase", operators(domain.ScopeAdminWrite)}, (*Server).erasePartition},
	{Route{http.MethodDelete, "/v1/admin/apps/{app}/participants/{subject}/data", "participants.erase", operators(domain.ScopeAdminWrite)}, (*Server).eraseParticipant},
	// the consistency checker (docs/2026-12-16-design-consistency-checker.md): both READ ONLY, so admin:read.
	// The residue check is a POST only because an erase's ids do not fit a query string; it changes nothing.
	{Route{http.MethodGet, "/v1/admin/check", "check.run", operators(domain.ScopeAdminRead)}, (*Server).checkRun},
	{Route{http.MethodPost, "/v1/admin/check/residue", "check.residue", operators(domain.ScopeAdminRead)}, (*Server).checkResidue},
	// a workspace host's bootstrap: the hash of the secret an AgentCore runtime's sessions start from, which the operator puts
	// in the runtime's environment (docs/agentcore-workspaces.md). It prints the hash, never the secret, so admin:read.
	{Route{http.MethodGet, "/v1/admin/hosts/bootstrap", "hosts.bootstrap", operators(domain.ScopeAdminRead)}, (*Server).hostBootstrap},
	// an app's schedules (docs/2026-10-04-design-resource.md §6): each declared one,
	// armed or not, its next run and firings; pause and resume write the
	// environment document's setting (settings:write, as a settings put)
	{Route{http.MethodGet, "/v1/admin/apps/{app}/schedules", "schedules.list", operators(domain.ScopeAdminRead)}, (*Server).listSchedules},
	{Route{http.MethodPost, "/v1/admin/apps/{app}/schedules/{name}/pause", "schedules.pause", operators(domain.ScopeSettingsWrite)}, (*Server).pauseSchedule},
	{Route{http.MethodPost, "/v1/admin/apps/{app}/schedules/{name}/resume", "schedules.resume", operators(domain.ScopeSettingsWrite)}, (*Server).resumeSchedule},
	// the partition address (model.md §2.1), through the ingress the path
	// names, to the root it names (docs/2026-11-06-design-exposure.md D4): a post
	// reaches the partition's running session or opens one
	// (so it needs sessions:create; the session's grants judge the post);
	// its state, to an operator or a caller in it (the use case decides)
	{Route{http.MethodPost, "/v1/apps/{app}/ingress/{ingress}/partitions/{key}/roots/{root}/messages", "partitions.post", anyone(domain.ScopeSessionsCreate)}, (*Server).postToPartition},
	{Route{http.MethodGet, "/v1/apps/{app}/partitions/{key}", "partitions.get", anyone(domain.ScopeSessionsRead)}, (*Server).getPartition},
	{Route{http.MethodGet, "/v1/admin/apps/{app}/prompts", "prompts.list", operators(domain.ScopeAdminRead)}, (*Server).listPrompts},
	{Route{http.MethodGet, "/v1/admin/apps/{app}/prompts/{id}", "prompts.get", operators(domain.ScopeAdminRead)}, (*Server).getPrompt},
	{Route{http.MethodPut, "/v1/admin/apps/{app}/prompts/{id}", "prompts.put", operators(domain.ScopeSettingsWrite)}, (*Server).putPrompt},
	{Route{http.MethodPut, "/v1/admin/apps/{app}/prompts/{id}/tags/{tag}", "prompts.tag", operators(domain.ScopeSettingsWrite)}, (*Server).tagPrompt},
	{Route{http.MethodDelete, "/v1/admin/apps/{app}/prompts/{id}/tags/{tag}", "prompts.untag", operators(domain.ScopeSettingsWrite)}, (*Server).untagPrompt},
	{Route{http.MethodGet, "/v1/admin/apps/{app}/prompts/{id}/usage", "prompts.usage", operators(domain.ScopeAdminRead)}, (*Server).promptUsage},
	// the draft (docs/2026-10-05-design-rollout.md §3): the operator's one write path
	// to the configuration, the labels and the ingresses: staged whole (PUT)
	// or by the configuration's flat keys (PATCH, docs/2026-10-23-design-overlay.md §6)
	{Route{http.MethodGet, "/v1/admin/apps/{app}/draft", "draft.get", operators(domain.ScopeAdminRead)}, (*Server).getDraft},
	{Route{http.MethodPut, "/v1/admin/apps/{app}/draft", "draft.stage", operators(domain.ScopeSettingsWrite)}, (*Server).stageDraft},
	{Route{http.MethodPatch, "/v1/admin/apps/{app}/draft", "draft.patch", operators(domain.ScopeSettingsWrite)}, (*Server).patchDraft},
	{Route{http.MethodDelete, "/v1/admin/apps/{app}/draft", "draft.discard", operators(domain.ScopeSettingsWrite)}, (*Server).discardDraft},
	{Route{http.MethodGet, "/v1/admin/apps/{app}/draft/review", "draft.review", operators(domain.ScopeAdminRead)}, (*Server).reviewDraft},
	{Route{http.MethodPost, "/v1/admin/apps/{app}/draft/publish", "draft.publish", operators(domain.ScopeSettingsWrite)}, (*Server).publishDraft},
	{Route{http.MethodGet, "/v1/admin/apps", "apps.list", operators(domain.ScopeAdminRead)}, (*Server).listApps},
	{Route{http.MethodGet, "/v1/admin/nodes", "nodes.list", operators(domain.ScopeAdminRead)}, (*Server).listNodes},
	{Route{http.MethodGet, "/v1/admin/nodes/{id}/events", "nodes.events", operators(domain.ScopeAdminRead)}, (*Server).readNodeEvents},
	{Route{http.MethodGet, "/v1/admin/config", "config.read", operators(domain.ScopeAdminRead)}, (*Server).readConfig},
	{Route{http.MethodPut, "/v1/admin/config/{key}", "config.put", operators(domain.ScopeSettingsWrite)}, (*Server).putConfig},
	{Route{http.MethodDelete, "/v1/admin/config/{key}", "config.delete", operators(domain.ScopeSettingsWrite)}, (*Server).deleteConfig},
	// a build alone is admin:read (a developer may build without
	// publishing); a body that releases or publishes needs bundles:publish
	{Route{http.MethodPost, "/v1/admin/build", "build.run", Access{Class: Operators, Scope: domain.ScopeAdminRead,
		When: &When{Body: []string{"publish", "release"}, Then: operators(domain.ScopeBundlesPublish)}}}, (*Server).runBuild},
	{Route{http.MethodGet, "/v1/admin/sdk/types", "sdk.types", operators(domain.ScopeAdminRead)}, (*Server).sdkTypes},
	{Route{http.MethodGet, "/v1/admin/traces", "traces.query", narrowed(domain.ScopeAdminRead)}, (*Server).queryTraces},
	{Route{http.MethodGet, "/v1/admin/metrics", "metrics.read", operators(domain.ScopeAdminRead)}, (*Server).readMetrics},
	{Route{http.MethodGet, "/v1/admin/metrics/series", "metrics.series", operators(domain.ScopeAdminRead)}, (*Server).readMetricSeries},
	// the console's catalog views (catalog_views.go): projections of the
	// catalog, beside its REST collections
	// a module's views (docs/2026-11-08-design-console-views.md §4): the module's route
	// view/{rest}, read at the app level by an operator
	{Route{http.MethodGet, "/v1/admin/apps/{app}/view/{module}", "view.module.hub", operators(domain.ScopeAdminRead)}, (*Server).serveModuleView},
	{Route{http.MethodGet, "/v1/admin/apps/{app}/view/{module}/{rest...}", "view.module", operators(domain.ScopeAdminRead)}, (*Server).serveModuleView},
	{Route{http.MethodGet, "/v1/admin/apps/{app}/view/configuration", "view.configuration", operators(domain.ScopeAdminRead)}, (*Server).viewConfiguration},
	{Route{http.MethodGet, "/v1/admin/apps/{app}/view/drift", "view.drift", operators(domain.ScopeAdminRead)}, (*Server).viewDrift},
	{Route{http.MethodGet, "/v1/admin/apps/{app}/view/capabilities", "view.capabilities", operators(domain.ScopeAdminRead)}, (*Server).viewCapabilities},
	{Route{http.MethodGet, "/v1/admin/apps/{app}/view/releases", "view.releases", operators(domain.ScopeAdminRead)}, (*Server).viewReleases},
	{Route{http.MethodGet, "/v1/admin/apps/{app}/view/release-tree", "view.release_tree", operators(domain.ScopeAdminRead)}, (*Server).viewReleaseTree},
	{Route{http.MethodGet, "/v1/admin/apps/{app}/view/release-diff", "view.release_diff", operators(domain.ScopeAdminRead)}, (*Server).viewReleaseDiff},
	{Route{http.MethodGet, "/v1/admin/views", "views.list", operators(domain.ScopeAdminRead)}, (*Server).listViews},
	// the environment's console views (console_views.go), beside the
	// metric views under {view}
	{Route{http.MethodGet, "/v1/admin/views/home", "views.home", operators(domain.ScopeAdminRead)}, (*Server).viewEnvHome},
	{Route{http.MethodGet, "/v1/admin/views/attention", "views.attention", operators(domain.ScopeAdminRead)}, (*Server).viewEnvAttention},
	{Route{http.MethodGet, "/v1/admin/views/apps", "views.apps", operators(domain.ScopeAdminRead)}, (*Server).viewEnvApps},
	{Route{http.MethodGet, "/v1/admin/views/nodes", "views.nodes", operators(domain.ScopeAdminRead)}, (*Server).viewEnvNodes},
	{Route{http.MethodGet, "/v1/admin/views/spend", "views.spend", operators(domain.ScopeAdminRead)}, (*Server).viewEnvSpend},
	{Route{http.MethodGet, "/v1/admin/views/settings", "views.settings", operators(domain.ScopeAdminRead)}, (*Server).viewEnvSettings},
	{Route{http.MethodGet, "/v1/admin/apps/{app}/view/overview", "view.app.overview", operators(domain.ScopeAdminRead)}, (*Server).viewAppOverview},
	// an app's sessions, narrowed to a bound caller's partition as the
	// session listing is
	{Route{http.MethodGet, "/v1/admin/apps/{app}/view/sessions", "view.app.sessions", narrowed(domain.ScopeAdminRead)}, (*Server).viewAppSessions},
	{Route{http.MethodGet, "/v1/admin/apps/{app}/view/deployments", "view.app.deployments", operators(domain.ScopeAdminRead)}, (*Server).viewAppDeployments},
	{Route{http.MethodGet, "/v1/admin/apps/{app}/view/spend", "view.app.spend", operators(domain.ScopeAdminRead)}, (*Server).viewAppSpend},
	{Route{http.MethodGet, "/v1/admin/apps/{app}/view/revisions", "view.revisions", operators(domain.ScopeAdminRead)}, (*Server).viewAppRevisions},
	{Route{http.MethodGet, "/v1/admin/apps/{app}/view/compare", "view.compare", operators(domain.ScopeAdminRead)}, (*Server).viewAppCompare},
	{Route{http.MethodGet, "/v1/admin/apps/{app}/view/settings", "view.settings", operators(domain.ScopeAdminRead)}, (*Server).viewAppSettings},
	{Route{http.MethodGet, "/v1/admin/views/{view}", "views.read", operators(domain.ScopeAdminRead)}, (*Server).readView},
	{Route{http.MethodGet, "/v1/admin/apps/{app}/stats", "stats.app", operators(domain.ScopeAdminRead)}, (*Server).appStats},
	// the capability sheet (docs/2026-10-07-design-drafter.md §2), as a document and as Markdown
	{Route{http.MethodGet, "/v1/admin/apps/{app}/sheet", "sheet.get", operators(domain.ScopeAdminRead)}, (*Server).getSheet},
	{Route{http.MethodGet, "/v1/admin/apps/{app}/sheet.md", "sheet.markdown", operators(domain.ScopeAdminRead)}, (*Server).getSheetMarkdown},
	{Route{http.MethodGet, "/v1/admin/stats", "stats.fleet", operators(domain.ScopeAdminRead)}, (*Server).fleetStats},
	{Route{http.MethodPut, "/v1/admin/price", "price.put", operators(domain.ScopeAdminWrite)}, (*Server).putPriceSheet},
	{Route{http.MethodGet, "/v1/admin/price", "price.get", operators(domain.ScopeAdminRead)}, (*Server).getPriceSheet},
	// the fleet's model providers (docs/2026-10-08-design-providers.md): operators read;
	// settings:write puts, deletes and refreshes
	{Route{http.MethodGet, "/v1/admin/providers", "providers.list", operators(domain.ScopeAdminRead)}, (*Server).listProviders},
	{Route{http.MethodGet, "/v1/admin/providers/{name}", "providers.get", operators(domain.ScopeAdminRead)}, (*Server).getProvider},
	{Route{http.MethodPut, "/v1/admin/providers/{name}", "providers.put", operators(domain.ScopeSettingsWrite)}, (*Server).putProvider},
	{Route{http.MethodDelete, "/v1/admin/providers/{name}", "providers.delete", operators(domain.ScopeSettingsWrite)}, (*Server).deleteProvider},
	{Route{http.MethodPost, "/v1/admin/providers/{name}/refresh", "providers.refresh", operators(domain.ScopeSettingsWrite)}, (*Server).refreshProvider},
	{Route{http.MethodGet, "/v1/admin/providers/{name}/models", "providers.models", operators(domain.ScopeAdminRead)}, (*Server).listProviderModels},
	// a holder's connections (connections.go): the caller's own, an
	// admin's app, a partition's role; the use case decides the holder. The
	// callback is public: the state is its credential.
	{Route{http.MethodPost, "/v1/apps/{app}/connections/{name}/authorize", "connections.authorize", anyone(domain.ScopeSessionsWrite)}, (*Server).authorizeConnection},
	{Route{http.MethodGet, "/v1/apps/{app}/connections", "connections.list", anyone(domain.ScopeSessionsRead)}, (*Server).listConnections},
	// what the app declares, no holder resolved: the client's connect
	// buttons before any session (docs/2026-11-10-design-connections.md §10 N5)
	{Route{http.MethodGet, "/v1/apps/{app}/connections/declared", "connections.declared", anyone(domain.ScopeSessionsRead)}, (*Server).declaredConnections},
	{Route{http.MethodDelete, "/v1/apps/{app}/connections/{name}", "connections.revoke", anyone(domain.ScopeSessionsWrite)}, (*Server).revokeConnection},
	{Route{http.MethodGet, "/v1/connections/callback", "connections.callback", public()}, (*Server).connectionCallback},
	// the environment's connection recipes (recipes.go): operators read;
	// admin:write puts and deletes
	{Route{http.MethodGet, "/v1/admin/recipes", "recipes.list", operators(domain.ScopeAdminRead)}, (*Server).listRecipes},
	{Route{http.MethodGet, "/v1/admin/recipes/{name}", "recipes.get", operators(domain.ScopeAdminRead)}, (*Server).getRecipe},
	{Route{http.MethodPut, "/v1/admin/recipes/{name}", "recipes.put", operators(domain.ScopeAdminWrite)}, (*Server).putRecipe},
	{Route{http.MethodDelete, "/v1/admin/recipes/{name}", "recipes.delete", operators(domain.ScopeAdminWrite)}, (*Server).deleteRecipe},
	{Route{http.MethodPost, "/v1/admin/recipes/{name}/register", "recipes.register", operators(domain.ScopeAdminWrite)}, (*Server).registerRecipe},
	// the secret plane's records (secrets.go): never a value in an answer
	{Route{http.MethodGet, "/v1/admin/secrets", "secrets.list", operators(domain.ScopeAdminWrite)}, (*Server).listSecrets},
	{Route{http.MethodGet, "/v1/admin/secrets/{path...}", "secrets.get", operators(domain.ScopeAdminWrite)}, (*Server).getSecret},
	{Route{http.MethodPut, "/v1/admin/secrets/{path...}", "secrets.put", operators(domain.ScopeAdminWrite)}, (*Server).putSecret},
	{Route{http.MethodPost, "/v1/admin/secrets/{path...}", "secrets.rotate", operators(domain.ScopeAdminWrite)}, (*Server).rotateSecret},
	{Route{http.MethodDelete, "/v1/admin/secrets/{path...}", "secrets.delete", operators(domain.ScopeAdminWrite)}, (*Server).deleteSecret},
	{Route{http.MethodGet, "/v1/me", "me.get", anyone(domain.ScopeSessionsRead)}, (*Server).getMe},
	// a development node's participant token (field report 2026-10-28 finding 10)
	{Route{http.MethodPost, "/v1/dev/tokens", "dev.tokens.mint", operators(domain.ScopeAdminWrite)}, (*Server).mintDevToken},
	{Route{http.MethodGet, "/v1/admin/identities", "identities.list", operators(domain.ScopeAdminRead)}, (*Server).listIdentities},
	{Route{http.MethodPost, "/v1/admin/identities/invites", "identities.invite", operators(domain.ScopeIdentitiesWrite)}, (*Server).inviteIdentity},
	{Route{http.MethodPost, "/v1/admin/identities/{subject}/revoke", "identities.revoke", operators(domain.ScopeIdentitiesWrite)}, (*Server).revokeIdentity},
	{Route{http.MethodPost, "/v1/admin/identities/{subject}/reissue", "identities.reissue", operators(domain.ScopeIdentitiesWrite)}, (*Server).reissueIdentity},
	// The package registry (docs/2026-10-10-design-application.md §8; registry.go):
	// read-only, for a caller holding packages:read. The escaped form of a
	// scoped name is one segment ({pkg} = "@arbor/care").
	{Route{http.MethodGet, RegistryPrefix + "-/ping", "registry.ping", anyone(domain.ScopePackagesRead)}, (*Server).registryPing},
	{Route{http.MethodGet, RegistryPrefix + "{pkg}", "registry.packument", anyone(domain.ScopePackagesRead)}, (*Server).registryPackument},
	{Route{http.MethodGet, RegistryPrefix + "{scope}/{name}", "registry.packument", anyone(domain.ScopePackagesRead)}, (*Server).registryPackument},
	{Route{http.MethodGet, RegistryPrefix + "{scope}/{name}/-/{file}", "registry.tarball", anyone(domain.ScopePackagesRead)}, (*Server).registryTarball},
	// Public routes: anyone may call them, and a credential that fails to
	// authenticate does not stop them (the caller is anonymous).
	{Route{http.MethodPost, "/v1/auth/redeem", "auth.redeem", public()}, (*Server).redeemInvite},
	{Route{http.MethodGet, "/v1/capabilities", "capabilities.get", public()}, (*Server).getCapabilities},
}

// Routes lists the routes the edge serves, in table order, with their
// paths (every one starts with APIPrefix, but the registry's with
// RegistryPrefix) and their access declarations.
// The health probe is not among them.
func Routes() []Route {
	out := make([]Route, len(routeTable))
	for i, r := range routeTable {
		out[i] = r.Route
	}
	return out
}

func (s *Server) routes() {
	for _, r := range routeTable {
		if err := r.Access.valid(); err != nil {
			panic(fmt.Sprintf("httpapi: route %s: %v", r.Name, err))
		}
		s.route(r.Route, r.handler)
	}
	// Health needs no authentication: the probe answers "ok" to anyone.
	// Its operator view is for a request whose credential holds
	// admin:read: the node's warnings as JSON (Deps.Warnings, the
	// development secret under managed identities among them, then
	// Deps.LiveWarnings). A
	// credential that fails is no failure of the probe.
	health := s.otel("healthz", s.recover(s.publicAuthn(false, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The warnings are an operator's view: never an outside identity's,
		// whatever its own credential carries (outsideOperator's rule; the
		// probe applies no authorizer, so the scope table's cap is not here).
		if id := domain.IdentityFrom(r.Context()); r.Header.Get("Authorization") != "" && id.Issuer == "" && scopeAllowed(id, domain.ScopeAdminRead) {
			var live []domain.NodeWarning
			if s.deps.LiveWarnings != nil {
				live = s.deps.LiveWarnings()
			}
			ws := domain.MergeWarnings(s.deps.Warnings, live, time.Time{})
			if ws == nil {
				ws = []domain.NodeWarning{}
			}
			writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "warnings": ws})
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok\n"))
	}))))
	s.mux.Handle("GET "+HealthPath, health)
}

// valid reports a declaration that says who may call: a class, a scope
// for every class but public, at least one action for a participant route.
func (a Access) valid() error {
	switch a.Class {
	case Public:
		if a.Scope != "" || a.When != nil {
			return fmt.Errorf("a public route needs no scope")
		}
		return nil
	case Operators, Anyone, Module:
	case Participants:
		if len(a.Actions) == 0 {
			return fmt.Errorf("a participant route names its action")
		}
	default:
		return fmt.Errorf("no access declared")
	}
	if a.Scope == "" {
		return fmt.Errorf("a %s route needs a coarse scope", a.Class)
	}
	if a.When != nil {
		if (a.When.Query == "") == (len(a.When.Body) == 0) {
			return fmt.Errorf("a variant names a query parameter or body fields")
		}
		return a.When.Then.valid()
	}
	return nil
}

// handlerFunc is a handler that reports failure as an error; handle maps it
// to the wire envelope in one place.
type handlerFunc func(w http.ResponseWriter, r *http.Request) error

// route installs the middleware chain for one route: span, recover, authn,
// the route's declaration (coarse scope, the caller resolved against the
// session or app in the path, and what the class asks of it), handler.
func (s *Server) route(rt Route, h func(*Server, http.ResponseWriter, *http.Request, domain.Caller) error) {
	pattern := rt.Method + " " + rt.Pattern
	serve := s.handle(func(w http.ResponseWriter, r *http.Request) error { return s.admit(w, r, rt, h) })
	inApp := namesApp(rt.Pattern)
	if rt.Access.Class == Public {
		s.mux.Handle(pattern, s.otel(rt.Name, s.recover(s.publicAuthn(inApp, serve))))
		return
	}
	s.mux.Handle(pattern, s.otel(rt.Name, s.recover(s.authn(inApp, serve))))
}

// namesApp reports whether a route's pattern names {app}: the routes the
// audience claim (domain.Identity.InApp) holds a caller to, decided by the
// pattern, never by a list of routes, so a route added later is covered.
func namesApp(pattern string) bool { return strings.Contains(pattern, "{app}") }

// ServeHTTP dispatches through the mux. Requests that match no pattern get an
// envelope instead of the mux's plain-text 404/405, and a panic before any
// route middleware runs still yields an envelope.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	defer s.recoverTo(w, r)
	w.Header().Set("Server", ServerHeaderPrefix+s.deps.Version)
	if s.deps.Project != "" {
		w.Header().Set(ProjectHeader, s.deps.Project)
	}
	if s.cors(w, r) {
		return // a preflight, answered
	}
	h, pattern := s.mux.Handler(r)
	if pattern != "" {
		s.mux.ServeHTTP(w, r) // the mux, not h: only ServeHTTP binds path values
		return
	}
	probe := &probeWriter{header: http.Header{}}
	h.ServeHTTP(probe, r)
	if probe.status == http.StatusMethodNotAllowed {
		if allow := probe.header.Get("Allow"); allow != "" {
			w.Header().Set("Allow", allow)
		}
		s.writeError(w, r, domain.New(codeMethodNotAllowed, fmt.Sprintf("%s is not allowed on %s", r.Method, r.URL.Path)))
		return
	}
	s.writeError(w, r, domain.NotFound("route", r.Method+" "+r.URL.Path))
}

func (s *Server) handle(h handlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := h(w, r); err != nil {
			s.writeError(w, r, err)
		}
	})
}

// ---- middleware --------------------------------------------------------------

// otel extracts the incoming W3C trace context and runs the route under a
// server span named arbor.http.<route>, stamped with the facets the path
// carries.
func (s *Server) otel(name string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := s.propagator.Extract(r.Context(), propagation.HeaderCarrier(r.Header))
		attrs := []attribute.KeyValue{
			attribute.String("http.request.method", r.Method),
			attribute.String("http.route", name),
		}
		attrs = append(attrs, telemetry.Facets{
			SessionID: r.PathValue("id"),
			AgentID:   r.PathValue("agent"),
			BundleApp: r.PathValue("app"),
		}.Attributes()...)
		ctx, span := s.deps.Tracer.Start(ctx, "arbor.http."+name, trace.WithSpanKind(trace.SpanKindServer), trace.WithAttributes(attrs...))
		defer span.End()

		sw := &statusWriter{ResponseWriter: w, span: span.SpanContext()}
		next.ServeHTTP(sw, r.WithContext(ctx))
		if sw.encodeErr != nil {
			s.deps.Logger.LogAttrs(ctx, slog.LevelError, "http response could not be encoded",
				slog.String("path", r.URL.Path), slog.Any("err", sw.encodeErr))
			span.RecordError(sw.encodeErr)
		}
		span.SetAttributes(attribute.Int("http.response.status_code", sw.statusOr(http.StatusOK)))
		if sw.status >= http.StatusInternalServerError {
			span.SetStatus(codes.Error, http.StatusText(sw.status))
		}
	})
}

// recover turns a panic into a 500 envelope inside the route span.
func (s *Server) recover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer s.recoverTo(w, r)
		next.ServeHTTP(w, r)
	})
}

func (s *Server) recoverTo(w http.ResponseWriter, r *http.Request) {
	if p := recover(); p != nil {
		if p == http.ErrAbortHandler {
			panic(p)
		}
		s.deps.Logger.LogAttrs(r.Context(), slog.LevelError, "http handler panicked",
			slog.Any("panic", p), slog.String("path", r.URL.Path))
		s.writeError(w, r, domain.Internal("internal error", fmt.Errorf("panic: %v", p)))
	}
}

// authn runs the two layers: the authenticator chain decides who the caller
// is (no credential = anonymous, with the anonymous scopes), then the
// authorizer adds the scopes that identity holds by who it is. A header
// that is present but unusable is a 401; anonymity is never a fallback for a
// bad token. On a route whose pattern names {app} (inApp) the identity is
// held to the apps its token names (domain.Identity.InApp), once, here.
func (s *Server) authn(inApp bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, handled, err := s.authenticate(r)
		if err != nil {
			s.writeError(w, r, err)
			return
		}
		if !handled {
			id = domain.Anonymous()
			id.Scopes = slices.Clone(s.deps.AnonymousScopes)
		}
		// The audience claim is asked right after the chain (and
		// delegation: a delegated identity is asked as the one that
		// results) and before anything resolves the caller. The order is
		// a security property, the same one the session routes keep
		// (usecase.Callers.SessionIn): the app is checked before anything
		// that could reveal whether a session exists. A token for another app is refused 403
		// app_claim before usecase.Callers reads the session the path
		// names, so it never learns whether that session exists (a token
		// for the right app naming another app's session is
		// not_found.session, the session routes' answer). Nothing after
		// this asks the claim again: not Callers, not module.Serve, not a
		// use case.
		if inApp {
			if err := id.InApp(r.PathValue("app")); err != nil {
				trace.SpanFromContext(r.Context()).SetAttributes(telemetry.KeyIdentity.String(id.Subject), telemetry.KeyIdentityAuthenticated.Bool(handled))
				s.writeError(w, r, err)
				return
			}
		}
		if s.deps.Authorizer != nil {
			for _, sc := range s.deps.Authorizer.Scopes(id) {
				if sc != "" && !slices.Contains(id.Scopes, sc) {
					id.Scopes = append(id.Scopes, sc)
				}
			}
		}
		trace.SpanFromContext(r.Context()).SetAttributes(telemetry.KeyIdentity.String(id.Subject), telemetry.KeyIdentityAuthenticated.Bool(handled))
		next.ServeHTTP(w, r.WithContext(domain.WithIdentity(r.Context(), id)))
	})
}

// publicAuthn is authn for a public route: the caller's identity when its
// credential authenticates, anonymous when it does not (a revoked or stale
// token must not keep a browser from the capabilities or the redeem it
// needs to sign in again). On a public route under an app (inApp: an
// ingress's agent card) a token for another app (domain.Identity.InApp) is
// read the same way, as no credential: the route answers it as it answers
// an anonymous caller.
func (s *Server) publicAuthn(inApp bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, handled, err := s.authenticate(r)
		if err == nil && handled && inApp && id.InApp(r.PathValue("app")) != nil {
			handled = false
		}
		if err != nil || !handled {
			// a credential refused here is read as none: anonymous, and
			// never stamped authenticated
			handled = false
			id = domain.Anonymous()
			id.Scopes = slices.Clone(s.deps.AnonymousScopes)
		}
		trace.SpanFromContext(r.Context()).SetAttributes(telemetry.KeyIdentity.String(id.Subject), telemetry.KeyIdentityAuthenticated.Bool(handled))
		next.ServeHTTP(w, r.WithContext(domain.WithIdentity(r.Context(), id)))
	})
}

// scopeAllowed is "scope X or admin:write" (CLAUDE.md, docs/tasks.md §3), in
// the one place the edge checks it: admin:write is the union of every
// admin-domain coarse scope (admin:read, bundles:publish, settings:write),
// not of the sessions:* ones, which stay a separate axis entirely; on that
// axis, sessions:read_all (reading any session) holds sessions:read. The
// rule is domain.Identity.Holds, which arbor:node asks too.
func scopeAllowed(id domain.Identity, scope string) bool { return id.Holds(scope) }

// ---- response writers ----------------------------------------------------------

// statusWriter records the status code for the span and passes Flush
// through so SSE works behind the middleware. It hears a JSON body that
// could not be encoded (writeJSON), for the middleware to log with the
// request's context.
type statusWriter struct {
	http.ResponseWriter
	status    int
	span      trace.SpanContext
	encodeErr error
}

func (w *statusWriter) encodeFailed(err error) string {
	w.encodeErr = err
	if w.span.HasTraceID() {
		return w.span.TraceID().String()
	}
	return ""
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) statusOr(def int) int {
	if w.status == 0 {
		return def
	}
	return w.status
}

// Unwrap lets http.ResponseController reach Flush on the underlying writer.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// probeWriter captures what the mux's fallback handler would have said so the
// edge can answer with an envelope instead.
type probeWriter struct {
	header http.Header
	status int
}

func (p *probeWriter) Header() http.Header         { return p.header }
func (p *probeWriter) WriteHeader(code int)        { p.status = code }
func (p *probeWriter) Write(b []byte) (int, error) { return len(b), nil }
