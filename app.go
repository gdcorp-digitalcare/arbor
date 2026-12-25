package arbor

import (
	"context"
	"errors"
	"fmt"
	"go.opentelemetry.io/otel/trace"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/loaapp/arbor/archive"
	"github.com/loaapp/arbor/auth"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/credentials/awsfed"
	"github.com/loaapp/arbor/directory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/model/price"
	"github.com/loaapp/arbor/model/providers"
	"github.com/loaapp/arbor/module"
	artmod "github.com/loaapp/arbor/module/artifacts"
	codingmod "github.com/loaapp/arbor/module/coding"
	connmod "github.com/loaapp/arbor/module/connections"
	memmod "github.com/loaapp/arbor/module/memory"
	outmod "github.com/loaapp/arbor/module/outbound"
	qualitymod "github.com/loaapp/arbor/module/quality"
	schedmod "github.com/loaapp/arbor/module/schedules"
	"github.com/loaapp/arbor/nodemod"
	"github.com/loaapp/arbor/relaymod"
	"github.com/loaapp/arbor/runtime"
	"github.com/loaapp/arbor/script/build"
	"github.com/loaapp/arbor/script/httpmod"
	"github.com/loaapp/arbor/script/tsgen"
	"github.com/loaapp/arbor/secrets"
	"github.com/loaapp/arbor/store/localfs"
	"github.com/loaapp/arbor/store/memory"
	s3store "github.com/loaapp/arbor/store/s3"
	"github.com/loaapp/arbor/store/sqlite"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/tokens"
	"github.com/loaapp/arbor/ui"
	"github.com/loaapp/arbor/usecase"
)

// Version is the binary's version, stamped on the node's fleet reflection
// (domain.NodeReflection). A release build sets it with
// -ldflags "-X github.com/loaapp/arbor.Version=...".
var Version = "dev"

// Stores are the three abstractions, however they are backed.
type Stores struct {
	Coord domain.CoordinationStore
	// Catalog and Directory are the planes beside the kernel
	// (docs/2026-10-04-design-catalog.md): nil is the stores CatalogStore and
	// DirectoryStore place beside Coord.
	Catalog   catalog.Store
	Directory directory.Store
	// Secrets is the secret plane's store (docs/configuration-model.md
	// §7): nil is the one SecretStore places beside Coord.
	Secrets   secrets.Store
	Ephemeral domain.EphemeralStore
	// TraceEphemeral is the instance the fleet's trace store runs on
	// (Config.TraceRedis); nil is Ephemeral. New opens it from the flag
	// when this is nil (and closes it with Close); a test hands one in.
	TraceEphemeral domain.EphemeralStore
	Artifacts      domain.ArtifactStore
	Close          func(context.Context) error
}

// App is a fully wired process: stores, use cases, node, and HTTP edge.
type App struct {
	Cfg       Config
	Telemetry *telemetry.Telemetry
	// Install is how this node was installed (WithInstall, or what the
	// process says): what a missing tsc's remedy fits (arbor dev watch's line).
	Install build.Install
	// Traces is the node's trace read (Config.TraceStore): every reader of
	// spans and session logs goes through it; nil when the node keeps none.
	Traces telemetry.TraceReader
	Clock  domain.Clock
	random domain.Random // Random(): what WithRandom injected, or the node's own
	IDs    domain.IDGen
	// Stores are the stores the node runs on: timed, and on a --dev node
	// through the chaos decorator. Opened are the stores as opened (or handed
	// in with WithStores), under both: the tests' seam (what a test faults or
	// reads the concrete type of) and the store of the root's own assertions
	// (the Redis pools' counts, the probe's backend name). Nothing the node
	// runs on reads Opened.
	Stores Stores
	Opened Stores
	Issuer *auth.Issuer
	// OutsideIssuer is the outside identity issuer the node trusts
	// (--identity-issuer): its checked file, its guarded client and its
	// provider, the chain's oidc link. Nil when the node trusts none.
	OutsideIssuer *OutsideIssuer
	// TokenSource is the node's own credential at the outside issuer
	// (docs/2026-11-11-design-identity.md §9): a token by audience, app and scope,
	// signed for with the fleet's key. Nil when the node trusts no outside
	// issuer or is told no principal subject (Config.IdentityClient);
	// nothing consumes it yet.
	TokenSource domain.TokenSource
	tokenSrc    *tokens.Source
	// CredentialSources are the credential sources the apps' environment
	// documents declare (docs/2026-12-20-design-credential-sources.md), the
	// model registry's.
	CredentialSources *credentialSources
	// hostsClose lets go of what the coding module's remote path holds (the Docker
	// client) at the node's stop; nil where the module is a composer's.
	hostsClose func() error
	timers     runtime.TimerSource // the root's own waits (WithTimers): pause, the shutdown's grace
	Engine     *Engine             // nil under the echo behavior
	// Cipher is what the node seals values at rest with, by scope
	// (WithCipher; domain.IdentityCipher when nothing is wired).
	Cipher domain.Cipher
	// SecretPlane is the secret plane's records over Stores.Secrets, and
	// Secrets the node's resolver: the chain over the plane, then the
	// node's environment or what WithSecretResolver wired
	// (docs/configuration-model.md §7).
	SecretPlane *secrets.Plane
	Secrets     *secrets.Chain
	Node        *runtime.Node
	Handler     http.Handler
	// Follows is the registry of the follows the edge has open
	// (docs/read-write.md §8): the reflection counts it, the per-stream
	// read lists it.
	Follows *httpapi.Follows

	CreateSession usecase.CreateSession
	PostMessage   usecase.PostMessage
	Roots         usecase.Roots
	Tail          usecase.Tail
	Blobs         usecase.Blobs
	// Participants (model.md §4 "Participants").
	JoinParticipant     usecase.JoinParticipant
	LeaveParticipant    usecase.LeaveParticipant
	IdentifyParticipant usecase.IdentifyParticipant
	ListParticipants    usecase.ListParticipants
	ListCalls           usecase.ListCalls
	GetMessage          usecase.GetMessage
	TerminateSession    usecase.TerminateSession
	AnswerChildHold     usecase.AnswerChildHold
	PurgeSession        usecase.PurgeSession
	ArchiveSession      usecase.ArchiveSession
	ArchiveFile         usecase.ArchiveFile
	ImportSession       usecase.ImportSession
	ReadOutbound        usecase.ReadOutbound
	ReadSessionStreams  usecase.ReadSessionStreams
	ApplyRetention      usecase.ApplyRetention
	UnparkAgent         usecase.UnparkAgent
	SetInbox            usecase.SetInbox
	SetCaps             usecase.SetCaps
	GetSession          usecase.GetSession
	ReadCosts           usecase.ReadCosts
	ReadLogs            usecase.ReadLogs
	GetExchange         usecase.GetExchange
	GetHTTPExchange     usecase.GetHTTPExchange
	ForkSession         usecase.ForkSession
	FeedReplay          usecase.FeedReplay
	AdvanceSessionClock usecase.AdvanceSessionClock
	CompareSessions     usecase.CompareSessions
	ReadSnapshot        usecase.ReadSnapshot
	// Artifacts is the artifacts module the node registered
	// (artifacts_module.go): a test reads and writes named artifacts
	// through it in-process, as a caller Callers resolves; nil without
	// an artifact store, or when a composer replaced it with another module
	// of the name.
	Artifacts      *artmod.Module
	ListPartitions usecase.ListPartitions
	ErasePartition usecase.ErasePartition
	// EraseParticipant erases a person's data of an app (the secret
	// plane's scope and key; docs/configuration-model.md §7).
	EraseParticipant usecase.EraseParticipant
	// CheckConsistency is the in-node consistency checker
	// (docs/2026-12-16-design-consistency-checker.md): read only, one call at a time.
	CheckConsistency *usecase.ConsistencyCheck
	// HostBootstrap is the operator's read of an AgentCore runtime's bootstrap hash (nil without the backend)
	HostBootstrap httpapi.HostBootstrap
	// PostToPartition and GetPartition are the partition address (model.md
	// §2.1): a post reaches the partition's running session or opens one.
	PostToPartition usecase.PostToPartition
	OpenSuccessor   usecase.OpenSuccessor
	GetPartition    usecase.GetPartition
	ListPrompts     usecase.ListPrompts
	GetPrompt       usecase.GetPrompt
	PutPrompt       usecase.PutPrompt
	TagPrompt       usecase.TagPrompt
	PromptUsage     usecase.PromptUsage
	FindSessions    usecase.FindSessions
	ParkedRoots     usecase.ParkedRoots
	ReadLedger      usecase.ReadLedger
	ReadOutbox      usecase.ReadOutbox
	PutPriceSheet   usecase.PutPriceSheet
	GetPriceSheet   usecase.GetPriceSheet

	// the fleet's model providers (docs/2026-10-08-design-providers.md)
	ListProviders      usecase.ListProviders
	GetProvider        usecase.GetProvider
	ListProviderModels usecase.ListProviderModels
	PutProvider        usecase.PutProvider
	DeleteProvider     usecase.DeleteProvider
	RefreshProvider    usecase.RefreshProvider

	PutLabel          usecase.PutLabel
	DeleteLabel       usecase.DeleteLabel
	ListLabels        usecase.ListLabels
	ReadIngresses     usecase.ReadIngresses
	PublishRevision   usecase.PublishRevision
	GetDraft          usecase.GetDraft
	StageDraft        usecase.StageDraft
	PatchDraft        usecase.PatchDraft
	ReviewDraft       usecase.ReviewDraft
	PublishDraft      usecase.PublishDraft
	DiscardDraft      usecase.DiscardDraft
	GetBundleSource   usecase.GetBundleSource
	GetBundleManifest usecase.GetBundleManifest
	PutAppSettings    usecase.PutAppSettings
	PutRecipe         usecase.PutRecipe // a connection recipe's write (the edge's and the tests' door)
	// EnvRefs is the process variables an app's reference may read
	// (Config.EnvRefs): the writers refuse a value naming another, and the
	// node's last resolver link reads no other.
	EnvRefs           domain.EnvRefPolicy
	GetAppSettings    usecase.GetAppSettings
	GetAppSettingsDoc usecase.GetAppSettingsDoc
	ListApps          usecase.ListApps
	ListBuilds        usecase.ListBuilds
	ListReleases      usecase.ListReleases
	GetRelease        usecase.GetRelease
	DiffReleases      usecase.DiffReleases
	CatalogViews      usecase.CatalogViews
	// SessionViews are the console's session views (view/overview,
	// view/topology) over the session's reads.
	SessionViews usecase.SessionViews
	// EnvViews are the environment's console views (views/home,
	// views/attention); AppViews an app's (view/overview).
	EnvViews       usecase.EnvViews
	AppViews       usecase.AppViews
	ListRevisions  usecase.ListRevisions
	GetRevision    usecase.GetRevision
	ListNodes      usecase.ListNodes
	ReadConfig     usecase.ReadConfig
	SetConfig      usecase.SetConfig
	UnsetConfig    usecase.UnsetConfig
	Tunables       domain.Tunables // the fleet's settings store (Config.Tunables, or WithTunables)
	ReadNodeEvents usecase.ReadNodeEvents
	ReadView       usecase.ReadView // the admin views (GET /v1/admin/views/{view})
	// ReadMetricSeries and ListMetrics are the metrics component's reads
	// (GET /v1/admin/metrics/series, GET /v1/admin/metrics's names).
	ReadMetricSeries usecase.ReadMetricSeries
	ListMetrics      usecase.ListMetrics
	AppStats         usecase.AppStats // the stats by revision, ingress, app, actor and model (GET /v1/admin/apps/{app}/stats)
	// CapabilitySheet is the capability sheet of a release (GET /v1/admin/apps/{app}/sheet).
	CapabilitySheet usecase.CapabilitySheet
	// Managed identities (model.md §4, tier 2): wired only when Users.
	Users           bool
	ListIdentities  usecase.ListIdentities
	InviteIdentity  usecase.InviteIdentity
	RevokeIdentity  usecase.RevokeIdentity
	ReissueIdentity usecase.ReissueIdentity
	RedeemInvite    usecase.RedeemInvite
	Bootstrap       usecase.Bootstrap
	WhoAmI          usecase.WhoAmI
	// MintDevToken mints a participant's token on a --dev node (POST
	// /v1/dev/tokens); off one it refuses auth.forbidden.
	MintDevToken usecase.MintDevToken
	Capabilities usecase.Capabilities // what GET /v1/capabilities answers
	// Modules is the node's resource modules (WithModule).
	Modules *module.Registry
	// Settings is the configuration's walk (docs/configuration-model.md
	// §6): the kernel's sections and the node's modules' (their Settings
	// faces) composed into one (catalog.ComposeSettings), what every writer
	// and reader of an app's configuration asks.
	Settings *domain.SettingsWalk
	// Callers resolves a caller against a session, an app or a module
	// route's scope (docs/2026-10-04-design-access.md): what the edge resolves for
	// every route, and what a test calling the session use cases
	// in-process resolves its callers with.
	Callers usecase.Callers
	// Memory is the memory module the node registered (memory_module.go):
	// a test reads and writes notes through it in-process, as the house
	// (an operator viewer); nil when a composer replaced it with another
	// module of the name.
	Memory *memmod.Module
	// Outbound is the outbound module the node registered
	// (outbound_module.go): its delivery loop runs with the node; a test
	// makes a pass now (Pass) or wakes the loop (Kick). Nil when a composer
	// replaced it.
	Outbound *outmod.Module
	// Schedules is the schedules module the node registered
	// (schedules_module.go): its loop runs with the node; a test makes a
	// pass now (Pass) or wakes the loop (Kick). Nil when a composer
	// replaced it.
	Schedules *schedmod.Module
	// Quality is the quality module the node registered (quality_module.go):
	// the operator's evals, cases, benchmarks, experiments, runs and probes.
	// Nil when a composer replaced it, or the node keeps no blobs.
	Quality *qualitymod.Module
	// Coding is the coding module the node registered (coding_module.go):
	// the workspaces of docs/2026-11-09-design-coding-tools.md; nil when a composer
	// registered its own module of the name.
	Coding *codingmod.Module
	// Connections is the connections module the node registered
	// (connections_module.go): the flow's operations, the refresh N3's
	// egress calls; nil when a composer registered its own of the name.
	Connections *connmod.Module
	// Credentials is the credential seam (docs/2026-11-10-design-connections.md §5,
	// domain.Credentials): the connections module's, handed to arbor:http
	// and the MCP tool source; nil when a composer
	// replaced the module.
	Credentials domain.Credentials
	// Chaos is the decorator a --dev node runs its stores through (chaos.go):
	// where a replay's kernel:<fault> rows are armed. Nil off --dev.
	Chaos *Chaos
	// The schedules' use cases (docs/2026-10-04-design-resource.md §6): what the
	// module reads and fires through, and the operator's read and pause.
	ScheduleSource *usecase.ScheduleSource
	FireSchedule   usecase.FireSchedule
	ReadSchedules  usecase.ReadSchedules
	PauseSchedule  usecase.PauseSchedule
	Build          usecase.Build
	SDKTypes       tsgen.Lib // the declarations the editor loads; built once from the binary
	// Registry is the package registry's reads (/npm/; docs/2026-10-10-design-application.md
	// §8): the apps' released packages and the client packed at boot.
	Registry usecase.Registry
}

// Deps are the seams a composer may fill (see New and the With* options);
// a nil field takes the config's default. This is how a program built on
// Arbor brings its own stores, prices, providers, tool sources and auth
// without forking the wiring.
type Deps struct {
	// EnvName is the environment's name the console's views carry
	// (WithEnvironmentName); "" none.
	EnvName string
	// Docs is the documentation the binary ships, at its repository paths
	// (WithDocs; the docs package's FS): the console module's read_guide
	// serves docs/scripting.md from it. nil = none, and read_guide answers
	// unavailable.guide.
	Docs          fs.FS
	Stores        *Stores             // every store at once; nil opens them per Config
	Catalog       catalog.Store       // nil = Stores.Catalog, else the catalog beside the kernel (CatalogStore)
	Directory     directory.Store     // nil = Stores.Directory, else the directory beside the kernel (DirectoryStore)
	SecretStore   secrets.Store       // nil = Stores.Secrets, else the secret plane's beside the kernel (SecretStore)
	Clock         domain.Clock        // nil = the system clock
	Timers        runtime.TimerSource // the root's own waits (pause; WithTimers); nil = SystemTimers
	ReflectTimers runtime.TimerSource // the reflect loop's timer alone (WithReflectTimers, the tests' seam); nil = the runtime's own
	RuntimeTimers runtime.TimerSource // the node's own loops (WithRuntimeTimers, the tests' seam); nil = runtime.RealTimers
	// CheckPrior sees each turn's Activation.Prior beside the store's steps
	// (WithPriorCheck, the tests' seam); nil = none
	CheckPrior func(ctx context.Context, given, stored []domain.TurnStep) error
	// StoreClock, when set, is handed the root's choice of the clock the
	// node compares its own with (storeClockFor) and returns the one the
	// node uses (WithStoreClock: the tests' seam; production never sets it,
	// and a binary runs storeClockFor's choice).
	StoreClock func(chosen domain.StoreClock) domain.StoreClock
	// TraceEphemeral is the instance of the fleet's trace store alone
	// (WithTraceEphemeral): the seam the tests fault it through; nil opens
	// Config.TraceRedis, else the trace store shares the ephemeral store.
	TraceEphemeral domain.EphemeralStore
	// UnregisteredInTurn is told of a resident unregistered with its turn
	// still running (WithUnregisteredInTurn, the tests' seam); nil = none
	UnregisteredInTurn func(agentID string)
	CallTimers         loop.Timers           // a model call's watch and the gateway's waits (WithCallTimers, the tests' seam); nil = RuntimeTimers, else SystemTimers
	IDs                domain.IDGen          // nil = UUIDs
	Placer             domain.Placer         // places a new session (docs/2026-11-07-design-placement.md); nil = domain.PlaceByApp
	Telemetry          *telemetry.Telemetry  // nil = built from Config (in-memory store, OTLP when set)
	Providers          *providers.Registry   // nil = providers.Default()
	Secrets            domain.SecretResolver // resolves a settings "secret:<ref>" value at use; nil = secrets.Env
	// EnvLookup is the process environment, as the node reads it
	// (WithEnvLookup, the tests' seam: a counting one); nil = os.LookupEnv.
	// Only the node's own reads and secrets.Env, under the list
	// (Config.EnvRefs), call it.
	EnvLookup func(name string) (string, bool)
	// AWSConfig and STSEndpoint are what the aws_web_identity credential kind
	// signs with and calls (WithAWSFederation, the tests' seam); nil and "":
	// the node's default AWS credential chain and the Regional STS endpoint.
	AWSConfig   awsfed.Loader
	STSEndpoint string
	// DevEnvRefs are the variables the dev node lists when --env-refs is
	// empty (WithDevEnvRefs: what the .env files filled); reserved names are
	// dropped.
	DevEnvRefs       []string
	ModuleAfter      func(time.Duration) <-chan time.Time // the waits of the schedules, quality, connections and outbound modules' loops (WithModuleAfter, the tests' seam); nil = the wall's
	Cipher           domain.Cipher                        // seals values at rest by scope (WithCipher); nil = domain.IdentityCipher
	Pricer           price.Pricer                         // asked before the live sheet and the built-in rates
	ToolPricer       price.ToolPricer                     // asked before the live sheet and the built-in rates
	ToolSources      []loop.ToolSource                    // offered beside the tools file's registry
	ToolSearcher     domain.ToolSearcher                  // ranks tools for tool_search (progressive loading); nil = tools.Lexical
	Authenticators   []domain.Authenticator               // added to the chain Config.Auth names, after users (WithAuthenticator)
	Authorizer       httpapi.Authorizer                   // nil = auth.NewScopeTable(Config.OperatorAudiences, Config.AudienceScopes)
	ExchangeSinks    []domain.ExchangeSink                // copies of every model call (a company's own trace store, …), after the artifact record
	Tunables         domain.Tunables                      // the fleet's settings store; nil = per Config.Tunables
	Describe         Describer                            // what the node says it runs; nil = DefaultDescriber()
	BookFloor        *usecase.BookFloor                   // the activity books' floor (WithBookFloor); nil = usecase.DefaultBookFloor()
	BooksBudget      int64                                // the activity books' bound in bytes (WithBooksBudget); 0 = usecase.DefaultBooksBudget
	TSCDirs          func() []string                      // where builds look for tsc past node_modules (WithTSCDirs); nil = build.DefaultBinDirs
	Install          *build.Install                       // how the node was installed (WithInstall); nil = what the process says (processInstall)
	Capabilities     []domain.Capability                  // more entries in GET /v1/capabilities (WithCapability)
	Random           domain.Random                        // nil = domain.NewRandom (random.go)
	AppSources       []AppSource                          // apps built at boot beside Config.AppSources (apps.go)
	Modules          []module.Module                      // the node's resource modules (WithModule, modules.go)
	HTTPTransport    http.RoundTripper                    // arbor:http's transport; nil = one whose dialer re-checks every address (WithHTTPTransport)
	HTTPResolver     httpmod.Resolver                     // arbor:http's DNS for the address guard; nil = net.DefaultResolver (WithHTTPResolver)
	OutboundStore    outmod.Store                         // the outbound module's store; nil = beside the kernel's tables (WithOutboundStore)
	SchedulesStore   schedmod.Store                       // the schedules module's store; nil = beside the kernel's tables (WithSchedulesStore)
	QualityStore     qualitymod.Store                     // the quality module's store; nil = beside the kernel's tables (WithQualityStore)
	CodingStore      codingmod.Store                      // the coding module's store; nil = beside the kernel's tables (WithCodingStore)
	CodingBrowser    codingmod.Browser                    // the workspaces' browser runtime; nil = --coding-browser's (WithCodingBrowser)
	CodingAfter      func(time.Duration) <-chan time.Time // the coding module's own wait (WithCodingAfter, the tests' seam); nil = the wall's
	CodingHosts      *CodingHosts                         // the hosts a test places workspaces on (WithCodingHosts); nil: none
	ConnectionsStore connmod.Store                        // the connections module's store; nil = beside the kernel's tables (WithConnectionsStore)
	// ConnectionsTransport carries the connections module's token and
	// revocation calls; nil = http.DefaultTransport (WithConnectionsTransport).
	ConnectionsTransport http.RoundTripper
	// MCPTransport carries the tools file's streamable-HTTP MCP servers'
	// calls; nil = http.DefaultTransport (WithMCPTransport).
	MCPTransport http.RoundTripper
	// NodeAPI wraps what arbor:node calls (the node's use cases, node_module.go):
	// a test's counting decorator, an audit (WithNodeAPI); nil = as is.
	NodeAPI func(nodemod.Node) nodemod.Node

	resources *moduleHost // the registry wired to its seams; set by BuildWith
	// credentials is the connections module's credential seam, set by
	// BuildWith (nil when a composer replaced the module)
	credentials domain.Credentials
	// credentialSources is the node's credential sources (credential_sources.go),
	// handed to the model registry; set by BuildWith
	credentialSources *credentialSources
	node              nodemod.Node      // arbor:node's use cases (NodeAPI applied); set by BuildWith
	relay             relaymod.Answerer // arbor:relay's use case, read when a call runs; set by BuildWith
	circuits          *circuitBoard     // the model circuits not closed, for the reflection; set by BuildWith
	// untimedEphemeral leaves the ephemeral store's calls untimed
	// (export_test.go: the cost benchmark's baseline); a real node times them.
	untimedEphemeral bool
}

// Build wires an App from its config alone: what the arbor binary does.
func Build(ctx context.Context, cfg Config) (*App, error) { return BuildWith(ctx, cfg, Deps{}) }

// devSecret is the token secret a node runs on when none is given (and
// the CLI's --secret default): a development one, a warning under managed
// identities.
const devSecret = "dev-secret-change-me"

// BuildWith wires an App with the seams in deps filled by the caller. With
// cfg.InMemory every store is in-process; otherwise Postgres and Redis are
// used (see OpenStores).
func BuildWith(ctx context.Context, cfg Config, deps Deps) (*App, error) {
	if cfg.ServiceName == "" {
		// OpenTelemetry's own variable names the node's service; a span about
		// an app is the app's all the same (telemetry's appService)
		cfg.ServiceName = os.Getenv("OTEL_SERVICE_NAME")
	}
	if cfg.ServiceName == "" {
		cfg.ServiceName = "arbor"
	}
	host, _ := os.Hostname()
	if cfg.NodeID == "" {
		cfg.NodeID = defaultNodeID(host, os.Getpid())
	}
	if cfg.Secret == "" {
		cfg.Secret = devSecret
	}
	if cfg.LeaseTTL == 0 {
		cfg.LeaseTTL = 30 * time.Second
	}
	if deps.EnvName == "" {
		deps.EnvName = cfg.EnvName
	}
	if err := httpapi.ValidateCORSOrigins(cfg.CORSOrigins, cfg.Dev); err != nil {
		return nil, err
	}
	// a --model-header value may name the calling app ({app}) or its
	// partition, nothing else (domain.HeaderPlaceholderDetails)
	if ds := domain.HeaderPlaceholderDetails("model", cfg.ModelHeaders); len(ds) > 0 {
		return nil, domain.Invalid("--model-header: "+ds[0].Field+": "+ds[0].Message, ds...)
	}
	// a credential source is an app's (credential.<name> of its environment
	// document): the node's own model headers have no app to ask for one
	for k, v := range cfg.ModelHeaders {
		if domain.HasCredentialRef(v) {
			return nil, domain.Invalid("--model-header: "+k+": a ${credential:<name>} reference is an app's, written in its model header",
				domain.CredentialPlaceDetail("model.headers."+k))
		}
	}
	if deps.EnvLookup == nil {
		deps.EnvLookup = os.LookupEnv
	}
	envRefs, err := nodeEnvRefs(cfg, deps)
	if err != nil {
		return nil, err
	}
	tel := deps.Telemetry
	if tel == nil {
		var err error
		tel, err = telemetry.New(ctx, telemetry.Config{ServiceName: cfg.ServiceName, InMemory: true, OTLPEndpoint: cfg.OTLPEndpoint, Stderr: cfg.LogWriter})
		if err != nil {
			return nil, domain.Internal("telemetry setup", err)
		}
	}
	var clock domain.Clock = SystemClock{}
	if deps.Clock != nil {
		clock = deps.Clock
	}
	var stores Stores
	if deps.Stores != nil {
		stores = *deps.Stores
		if stores.Close == nil {
			stores.Close = func(context.Context) error { return nil }
		}
	} else {
		var err error
		// a SQLite store measures its calls by the node's clock, and keeps
		// the waits for its lock past the node's threshold (store_wait.go);
		// the node hands it the live threshold at every reflect tick
		stores, err = openStores(ctx, cfg, tel.Tracer("arbor.store"), sqlite.WithClock(clock), sqlite.WithLongWait(runtime.DefaultConfig(cfg.NodeID).StoreWait))
		if err != nil {
			return nil, err
		}
	}
	if deps.Catalog != nil {
		stores.Catalog = deps.Catalog
	}
	if deps.Directory != nil {
		stores.Directory = deps.Directory
	}
	if deps.SecretStore != nil {
		stores.Secrets = deps.SecretStore
	}
	if planes, err := withPlanes(ctx, stores); err != nil {
		_ = stores.Close(ctx)
		return nil, err
	} else {
		stores = planes
	}
	if deps.TraceEphemeral != nil {
		stores.TraceEphemeral = deps.TraceEphemeral
	}
	// the fleet's trace store on an instance of its own (--trace-redis),
	// so a flood of traces cannot take the memory the kernel's ephemeral
	// writes need; closed with the stores
	if stores.TraceEphemeral == nil && cfg.TraceRedis != "" && cfg.TraceStore != TraceStoreMemory {
		traceEph, closeTrace, err := openRedisPools(ctx, strings.TrimPrefix(cfg.TraceRedis, "redis:"), redisPools{Readers: cfg.RedisReaders}, nil)
		if err != nil {
			_ = stores.Close(ctx)
			return nil, err
		}
		stores.TraceEphemeral = traceEph
		closeStores := stores.Close
		stores.Close = func(ctx context.Context) error { return errors.Join(closeStores(ctx), closeTrace()) }
	}
	// the root's own waits (pause); the runtime's and the loop's are theirs
	var timers runtime.TimerSource = SystemTimers{}
	if deps.Timers != nil {
		timers = deps.Timers
	}
	var ids domain.IDGen = UUIDGen{}
	if deps.IDs != nil {
		ids = deps.IDs
	}
	// the placer is fixed from boot on: its answer is in every session id
	// (docs/2026-11-07-design-placement.md §2)
	placer := domain.Placer(domain.PlaceByApp)
	if deps.Placer != nil {
		placer = deps.Placer
	}
	scopeTable, err := auth.NewScopeTable(cfg.OperatorAudiences, cfg.AudienceScopes)
	if err != nil {
		return nil, err
	}
	// the trace read: this node's in-memory store, or the fleet's on the
	// ephemeral store. The fleet's trace store and series make their calls
	// through the timed ephemeral store (ephemeral_timed.go), while the
	// choice of default reads the store as opened (never the chaos
	// decorator's).
	//
	// The swap is made here, before any module or service is built, so
	// nothing built afterwards can be handed the bare store: every call of
	// the node to its ephemeral store is timed (a blocking read apart: its
	// length is the caller's wait). opened keeps the stores as they were
	// opened or handed in, which the pools' counts, the probe's backend name,
	// the storage gauge and App.Opened read; the chaos decorator is composed
	// later, over the timed store (an injected fault is no store call).
	opened := stores
	timedEph := stores.Ephemeral
	if !deps.untimedEphemeral && stores.Ephemeral != nil {
		timedEph = newTimedEphemeral(stores.Ephemeral, tel.Instruments().WithNode(cfg.NodeID), tel.Tracer("arbor.store"))
	}
	stores.Ephemeral = timedEph
	traces, traceMode, err := traceRead(ctx, cfg, opened.Ephemeral, stores.TraceEphemeral, timedEph, tel, clock)
	if err != nil {
		_ = stores.Close(ctx)
		return nil, err
	}
	tel.Logger().DebugContext(ctx, "trace read", slog.String("trace.store", traceMode))
	metricSeries := seriesRead(cfg, opened.Ephemeral, timedEph, tel, clock, func(ctx context.Context, err error) {
		tel.Logger().DebugContext(ctx, "metric snapshot not shared", slog.Any("error", err))
	})
	issuer := auth.NewIssuer([]byte(cfg.Secret), "arbor", clock, auth.WithIdentityTTL(cfg.IdentityTokenTTL), auth.WithScopes(scopeTable))
	logger := tel.Logger()
	if c, ok := stores.Coord.(interface{ SetLogger(*slog.Logger) }); ok {
		// the Postgres store warns of a retried call (a deadlock victim)
		c.SetLogger(logger)
	}
	// The secret plane (docs/configuration-model.md §7): its records sealed
	// by the node's cipher, and the node's resolver the chain over it, the
	// resolver the composer wired (or the node's environment) its last
	// link. Every reader of a reference below resolves through it.
	cipher, err := nodeCipher(ctx, cfg, deps, stores.Secrets, clock, logger)
	if err != nil {
		_ = stores.Close(ctx)
		return nil, err
	}
	secretPlane := &secrets.Plane{Store: stores.Secrets, Cipher: cipher, Clock: clock, Grace: cfg.SecretGrace}
	secretChain := secrets.NewChain(secretPlane, deps.Secrets, clock, cfg.SecretCacheTTL, logger)
	secretChain.SetEnv(secrets.Env{Policy: envRefs, Lookup: deps.EnvLookup})
	warnRetiredFleetKeys(ctx, secretPlane, logger)
	if d, ok := cipher.(interface{ Drop(secrets.Change) }); ok {
		// another node's destroy or rotation reaches this node's keys at once
		secretChain.Observe(d.Drop)
	}
	deps.Secrets = secretChain
	// the shipped connection recipes, as templates an admin completes;
	// never over a recipe an admin put (docs/2026-11-10-design-connections.md §3)
	if err := loadShippedRecipes(ctx, stores.Catalog); err != nil {
		_ = stores.Close(ctx)
		return nil, err
	}
	// The outside identity issuer (--identity-issuer): its file checked
	// against the node's operator audiences and audience-scope rows, its
	// key set fetched at boot (a failure a warning, below).
	outsideIssuer, err := newOutsideIssuer(ctx, cfg, deps, scopeTable.Operators, clock, tel, logger)
	if err != nil {
		_ = stores.Close(ctx)
		return nil, err
	}
	// from here on every path out but the built node's closes the provider:
	// a fetch it started never outlives a refused boot
	built := false
	defer func() {
		if !built && outsideIssuer != nil {
			outsideIssuer.Provider.Close()
		}
	}()
	var outsideAuth domain.Authenticator
	if outsideIssuer != nil {
		outsideAuth = outsideIssuer.Provider
	}
	authChain, chain, err := newAuthenticator(ctx, cfg, issuer, stores.Directory, deps.Authenticators, outsideAuth, newAuthRecorder(tel), logger)
	if err != nil {
		_ = stores.Close(ctx)
		return nil, err
	}
	usersOn := slices.Contains(chain, "users")
	// what is wrong with how the node runs: logged at boot, on the node's
	// reflection (GET /v1/admin/nodes) and /healthz's operator view
	var warnings []domain.NodeWarning
	if usersOn && cfg.Secret == devSecret {
		w := domain.NodeWarning{Code: domain.WarningDevSecret,
			Reason: "managed identities are on with the development token secret: anyone can forge a token; set --secret (ARBOR_SECRET)"}
		warnings = append(warnings, w)
		logger.WarnContext(ctx, w.Reason, slog.String("warning", w.Code))
	}
	if outsideIssuer != nil {
		// the first fetch starts now and the boot does not wait for it
		outsideIssuer.Provider.Start(ctx)
	}
	authorizer := deps.Authorizer
	if authorizer == nil {
		authorizer = scopeTable
	}
	// Delegation is the chain's (docs/2026-10-04-design-access.md §4 "Decided" 2): a
	// service naming a subject in X-Arbor-On-Behalf-Of is judged as that
	// person, carrying the service as its actor.
	subjects := auth.Subjects{Sessions: stores.Coord}
	if usersOn {
		subjects.Identities = stores.Directory
	}
	authentication := auth.Delegation{Next: authChain, Scopes: authorizer, Subjects: subjects, Dev: cfg.Dev}

	// The node's model flags are the base layer of every agent's model
	// config: CreateSession pins base ⊂ settings ⊂ bundle defaults ⊂
	// per-agent settings into the session, and the engine falls back to
	// the same base for sessions that pinned nothing.
	// folded through Merge, so a header with an empty value is never sent
	baseModel := domain.ModelConfig{}.Merge(domain.ModelConfig{Model: cfg.Model, API: cfg.ModelAPI, BaseURL: cfg.ModelBaseURL, APIKey: cfg.ModelAPIKey, Headers: cfg.ModelHeaders})
	if cfg.ModelIdleTimeout > 0 {
		baseModel.Strategy = &domain.ModelStrategy{IdleTimeout: domain.Duration(cfg.ModelIdleTimeout)}
	}

	// The model APIs a config may name are the provider registry's: a
	// replaced one (WithProviders) included. Nil: the built-in three, which
	// is what providers.Default registers.
	var modelAPIs func() []string
	if deps.Providers != nil {
		modelAPIs = deps.Providers.APIs
	}

	cfg.AppSources = append(append([]AppSource{}, cfg.AppSources...), deps.AppSources...)
	// The resource modules (modules.go): one registry, refused at build
	// when two share a name; wired to the catalog, the kernel's lifecycle,
	// the loop, the script host and the edge below.
	mods, mem, err := standardModules(ctx, deps.Modules, stores, clock)
	if err != nil {
		return nil, err
	}
	mods, arts, err := withArtifactsModule(ctx, mods, stores, clock)
	if err != nil {
		return nil, err
	}
	mods, outbound, err := withOutboundModule(ctx, mods, cfg, deps, stores, clock, tel, logger)
	if err != nil {
		return nil, err
	}
	scheduleSource := &usecase.ScheduleSource{Catalog: stores.Catalog}
	mods, scheds, schedPoster, err := withSchedulesModule(ctx, mods, cfg, deps, stores, scheduleSource, clock, tel, logger)
	if err != nil {
		return nil, err
	}
	// Randomness is injected like the clock (random.go): every Go tool
	// draws from its call's handle (domain.ToolCall.Random), the sandbox's
	// Math.random from the loader, the quality module's draws.
	if deps.Random == nil {
		deps.Random = domain.NewRandom()
	}
	mods, qualityMod, qualityArch, qualityHost, err := withQualityModule(ctx, mods, cfg, deps, stores, clock, ids, logger)
	if err != nil {
		return nil, err
	}
	mods, connMod, connHost, err := withConnectionsModule(ctx, mods, cfg, deps, stores, secretPlane, secretChain, cipher, clock, logger)
	if err != nil {
		return nil, err
	}
	if connMod != nil {
		deps.credentials = connMod.Credentials()
	}
	mods, codingMod, codingHost, err := withCodingModule(ctx, mods, cfg, deps, stores, secretPlane, clock, ids, logger)
	if err != nil {
		return nil, err
	}
	// what the remote path holds (the Docker client) is let go of if the build fails past here
	defer func() {
		if !built && codingHost != nil && codingHost.closeHosts != nil {
			_ = codingHost.closeHosts()
		}
	}()
	mods, consoleWiring := withConsoleModule(mods, deps.Docs)
	// A --dev node runs on its stores through the chaos decorator
	// (chaos.go): the kernel:<fault> rows of a replay fault that replay's own
	// calls. Composed after the modules, whose stores are built on the
	// kernel store's own handle; the storage gauge reads the stores opened.
	// where each store is, when the root opened them itself (stores handed
	// in say nothing of where they are)
	var addresses map[string]string
	if deps.Stores == nil {
		addresses = cfg.storeAddresses()
	}
	var chaos *Chaos
	var kernelFaults domain.KernelFaults
	if cfg.Dev {
		chaos = NewChaos(stores)
		stores, kernelFaults = chaos.Stores(), chaos
	}
	registry, err := module.NewRegistry(mods...)
	if err != nil {
		return nil, err
	}
	// the configuration's walk: a module whose section is untagged or
	// undescribed fails the build
	settingsWalk, err := catalog.ComposeSettings(registry.Settings()...)
	if err != nil {
		return nil, err
	}
	// the writers refuse a value naming a process variable the node does not list
	// the node's credential sources (its file; docs/2026-12-20-design-credential-sources.md):
	// read now, a bad file refuses the boot; the writers refuse a header naming
	// a source the file does not define or does not admit the app to
	deps.credentialSources = newCredentialSources(&credentialSources{path: cfg.CredentialSources, clock: clock, random: deps.Random, log: logger,
		execDir: cfg.CredentialExecDir, envPolicy: envRefs, envLookup: deps.EnvLookup,
		awsLoad: deps.AWSConfig, stsEndpoint: deps.STSEndpoint})
	if err := deps.credentialSources.Load(); err != nil {
		return nil, err
	}
	settingsWalk = settingsWalk.WithEnvRefs(envRefs).WithCredentialRules(deps.credentialSources)
	modules := newModuleHost(registry, stores.Coord, clock, logger, tel.Tracer("arbor.module"))
	deps.resources = modules
	lifecycle := newSpendRecorder(modules, stores.Coord, usecase.Archives{Artifacts: stores.Artifacts, Codec: archive.Codec{}}, stores.Catalog, logger)
	a := &App{Cfg: cfg, Telemetry: tel, Traces: traces, Cipher: cipher, SecretPlane: secretPlane, Secrets: secretChain, Clock: clock, IDs: ids, Stores: stores, Opened: opened, Issuer: issuer, OutsideIssuer: outsideIssuer, Modules: registry, Settings: settingsWalk, Memory: mem, Outbound: outbound,
		Schedules: scheds, ScheduleSource: scheduleSource, Quality: qualityMod, Coding: codingMod, Connections: connMod, Credentials: deps.credentials, Chaos: chaos, random: deps.Random, timers: timers}
	// The token source (docs/2026-11-11-design-identity.md §9): with an outside issuer
	// and the principal the fleet signs as; it fetches nothing until a
	// caller asks, and nothing asks yet.
	deps.credentialSources.tokens = func() domain.TokenSource {
		if a.TokenSource == nil {
			return nil
		}
		return a.TokenSource
	}
	a.CredentialSources = deps.credentialSources
	src, fleetKeyState := newTokenSource(ctx, cfg, outsideIssuer, secretPlane, clock, timers, ids, deps.Random, tel, logger)
	if src != nil {
		a.TokenSource, a.tokenSrc = src, src
	}
	// The node's capabilities (docs/2026-10-10-design-application.md §5): the host
	// modules its loaders link and the resource modules it was built with.
	// A release importing or using another is absent here.
	nodeCaps := BuildHostModules().Names()
	for _, name := range registry.Names() {
		nodeCaps = append(nodeCaps, domain.CapabilityName(name))
	}
	capabilities := func() []string { return nodeCaps }
	a.CreateSession = usecase.CreateSession{Coord: stores.Coord, Catalog: stores.Catalog, Clock: clock, IDs: ids, Placer: placer, Tokens: issuer, BaseModel: baseModel, ModelAPIs: modelAPIs, Modules: registry, Capabilities: capabilities, Settings: settingsWalk,
		Opening: modules, Following: modules, Dev: cfg.Dev, Faults: kernelFaults,
		// a split route's cohort draw, from the node's injected randomness
		// (set below, before any session is created)
		Ramp: func() int { return a.random.Intn(100) }}
	a.PostMessage = usecase.PostMessage{Coord: stores.Coord, Artifacts: stores.Artifacts, Clock: clock, IDs: ids, Dev: cfg.Dev}
	a.Roots = usecase.Roots{Coord: stores.Coord, Clock: clock, IDs: ids}
	a.Tail = usecase.Tail{Coord: stores.Coord, Ephemeral: stores.Ephemeral, Clock: clock}
	a.Blobs = usecase.Blobs{Artifacts: stores.Artifacts, Clock: clock}
	a.JoinParticipant = usecase.JoinParticipant{Coord: stores.Coord, Clock: clock, IDs: ids}
	a.LeaveParticipant = usecase.LeaveParticipant{Coord: stores.Coord, Clock: clock, IDs: ids}
	a.IdentifyParticipant = usecase.IdentifyParticipant{Coord: stores.Coord, Clock: clock, IDs: ids}
	a.ListParticipants = usecase.ListParticipants{}
	a.ListCalls = usecase.ListCalls{Coord: stores.Coord, Clock: clock, Dev: cfg.Dev}
	a.GetMessage = usecase.GetMessage{Coord: stores.Coord}
	a.TerminateSession = usecase.TerminateSession{Coord: stores.Coord, Clock: clock, Lifecycle: lifecycle}
	// the activities assembled over a session's ledger, kept once per
	// session and head for view/ledger's and the step read's links
	books := usecase.NewActivityBooks(deps.BooksBudget)
	books.Gate = usecase.NewAssemblyGate(1) // one oversized assembly at a time on the node
	if deps.BookFloor != nil {
		books.Floor = *deps.BookFloor
	}
	a.PurgeSession = usecase.PurgeSession{Coord: stores.Coord, Artifacts: stores.Artifacts, Ephemeral: stores.Ephemeral, Codec: archive.Codec{}, Lifecycle: lifecycle, Drain: lifecycle, Spend: lifecycle,
		Forget: books.Forget}
	if erase := traceErase(traces, tel); len(erase) > 0 {
		a.PurgeSession.Traces = erase
	}
	a.ArchiveSession = usecase.ArchiveSession{Coord: stores.Coord, Artifacts: stores.Artifacts, Codec: archive.Codec{}, Ephemeral: stores.Ephemeral, Lifecycle: lifecycle, Drain: lifecycle, Clock: clock}
	a.ArchiveFile = usecase.ArchiveFile{Coord: stores.Coord, Artifacts: stores.Artifacts, Codec: archive.Codec{}, Lifecycle: lifecycle, Clock: clock}
	if qualityArch != nil {
		qualityArch.bind(a.ArchiveFile)
	}
	a.ReadOutbound = usecase.ReadOutbound{}
	var services []func(context.Context)
	if outbound != nil {
		a.ReadOutbound.Outbound = outboundStatus{m: outbound}
		services = append(services, outbound.Run)
	}
	if scheds != nil {
		services = append(services, scheds.Run)
	}
	if qualityMod != nil {
		services = append(services, qualityMod.Run, qualityMod.WatchMonitors)
	}
	if codingMod != nil {
		services = append(services, codingMod.Run)
	}
	if connMod != nil {
		services = append(services, connMod.Run)
	}
	// another node's write to the plane drops this node's cache at once
	// (Postgres's notify); a lost watch starts again after a pause
	services = append(services, func(ctx context.Context) { secretChain.Watch(ctx, pause(timers, 5*time.Second)) })
	if fleetKeyState != nil {
		// the fleet's key ensured at boot, off the boot's path (ID7)
		services = append(services, fleetKeyState.run)
	}
	a.ApplyRetention = usecase.ApplyRetention{Catalog: stores.Catalog, Coord: stores.Coord, Archive: a.ArchiveSession, Purge: a.PurgeSession, Clock: clock}
	a.UnparkAgent = usecase.UnparkAgent{Coord: stores.Coord, Clock: clock, IDs: ids}
	a.SetInbox = usecase.SetInbox{Coord: stores.Coord, Clock: clock, IDs: ids}
	a.SetCaps = usecase.SetCaps{Coord: stores.Coord, Clock: clock, IDs: ids}
	a.GetSession = usecase.GetSession{Coord: stores.Coord}
	a.ReadCosts = usecase.ReadCosts{Coord: stores.Coord}
	a.ReadLogs = usecase.ReadLogs{Logs: SessionLogs(traces)}
	a.GetExchange = usecase.GetExchange{Artifacts: stores.Artifacts}
	a.GetHTTPExchange = usecase.GetHTTPExchange{Artifacts: stores.Artifacts}
	a.MintDevToken = usecase.MintDevToken{Dev: cfg.Dev, Tokens: issuer}
	a.ForkSession = usecase.ForkSession{Coord: stores.Coord, Clock: clock, IDs: ids, Dev: cfg.Dev, Lifecycle: lifecycle, Pins: a.CreateSession, ModelAPIs: modelAPIs, Faults: kernelFaults,
		States: usecase.StateDocs{Artifacts: stores.Artifacts}}
	a.ImportSession = usecase.ImportSession{Coord: stores.Coord, Codec: archive.Codec{}, Artifacts: stores.Artifacts, Code: catalog.CodeOf(stores.Catalog), Pins: a.CreateSession,
		Clock: clock, IDs: ids, Placer: placer, Dev: cfg.Dev, Lifecycle: lifecycle, ModelAPIs: modelAPIs, Faults: kernelFaults}
	a.ListPartitions = usecase.ListPartitions{Coord: stores.Coord, Catalog: stores.Catalog}
	// a partition erased whole: its sessions through the purge path, then
	// what each module keeps across it
	a.ErasePartition = usecase.ErasePartition{Coord: stores.Coord, Clock: clock, Purge: a.PurgeSession, Modules: partitionModules{r: registry}, Quiesce: partitionModules{r: registry}, Secrets: secretPlane}
	// a person's data erased: their scope of the secret plane and its key
	a.EraseParticipant = usecase.EraseParticipant{Secrets: secretPlane, Modules: participantModules{r: registry}}
	a.CheckConsistency = &usecase.ConsistencyCheck{Coord: stores.Coord, Blobs: stores.Artifacts, Archives: usecase.Archives{Artifacts: stores.Artifacts, Codec: archive.Codec{}},
		Ephemeral: stores.Ephemeral, Modules: checkModules{r: registry}, Clock: clock}
	a.GetPartition = usecase.GetPartition{Coord: stores.Coord, Catalog: stores.Catalog}
	if mem != nil {
		a.ListPartitions.Notes = partitionNotes{mem}
	}
	a.ListPrompts = usecase.ListPrompts{Prompts: stores.Catalog}
	a.GetPrompt = usecase.GetPrompt{Prompts: stores.Catalog}
	a.PutPrompt = usecase.PutPrompt{Prompts: stores.Catalog, Clock: clock}
	a.TagPrompt = usecase.TagPrompt{Prompts: stores.Catalog}
	a.PromptUsage = usecase.PromptUsage{Sessions: stores.Coord}
	a.FindSessions = usecase.FindSessions{Coord: stores.Coord}
	a.ParkedRoots = usecase.ParkedRoots{Coord: stores.Coord}
	archives := usecase.Archives{Artifacts: stores.Artifacts, Codec: archive.Codec{}}
	a.ReadLedger = usecase.ReadLedger{Coord: stores.Coord, Archives: archives}
	a.ReadOutbox = usecase.ReadOutbox{Coord: stores.Coord, Archives: archives}
	a.GetSession.Archives, a.ReadCosts.Archives, a.ListCalls.Archives, a.Roots.Archives = archives, archives, archives, archives
	a.FeedReplay = usecase.FeedReplay{Coord: stores.Coord, Archives: archives, Clock: clock, IDs: ids}
	a.AdvanceSessionClock = usecase.AdvanceSessionClock{Coord: stores.Coord, Clock: clock, Dev: cfg.Dev}
	a.CompareSessions = usecase.CompareSessions{Coord: stores.Coord, Archives: archives}
	a.ReadSnapshot = usecase.ReadSnapshot{Coord: stores.Coord, Archives: archives}
	if usersOn {
		a.Users = true
		a.ListIdentities = usecase.ListIdentities{Identities: stores.Directory}
		// identities:write hands out only what it holds: an invitee's
		// audience's scopes are the authorizer's (domain.MayHandOut)
		a.InviteIdentity = usecase.InviteIdentity{Identities: stores.Directory, Clock: clock, IDs: ids, Codes: RandomCode, Audiences: authorizer}
		a.RevokeIdentity = usecase.RevokeIdentity{Identities: stores.Directory, Clock: clock, Audiences: authorizer}
		a.ReissueIdentity = usecase.ReissueIdentity{Identities: stores.Directory, Clock: clock, Codes: RandomCode, Audiences: authorizer}
		a.RedeemInvite = usecase.RedeemInvite{Identities: stores.Directory, Clock: clock, Tokens: issuer}
		a.Bootstrap = usecase.Bootstrap{Identities: stores.Directory, Clock: clock, IDs: ids, Codes: RandomCode}
		a.WhoAmI = usecase.WhoAmI{Identities: stores.Directory}
	}
	validateSheet := func(raw []byte) (string, error) {
		s, err := price.ParseSheet(raw)
		if err != nil {
			return "", err
		}
		return s.Version(), nil
	}
	a.PutPriceSheet = usecase.PutPriceSheet{Store: stores.Catalog, Clock: clock, Validate: validateSheet}
	a.GetPriceSheet = usecase.GetPriceSheet{Store: stores.Catalog, Clock: clock, Effective: price.EffectiveSheet, BuiltIn: price.BuiltInYAML()}
	a.PutLabel = usecase.PutLabel{Coord: stores.Catalog, Clock: clock}
	a.DeleteLabel = usecase.DeleteLabel{Coord: stores.Catalog}
	a.ListLabels = usecase.ListLabels{Coord: stores.Catalog}
	a.ReadIngresses = usecase.ReadIngresses{Coord: stores.Catalog}
	admits := ingressKindAdmits()
	// the reasoning levels a model accepts, by its name, from the sheets the
	// gateway prices by (the built-in one on a node without an engine); read
	// when a configuration is checked, so the engine built below is seen
	builtInProfiles := price.BuiltIn()
	efforts := catalog.EffortsFunc(func(model string) ([]string, bool) {
		if a.Engine != nil && a.Engine.Profiles != nil {
			return a.Engine.Profiles.EffortsOf(context.Background(), model)
		}
		return builtInProfiles.EffortsOf(context.Background(), model)
	})
	a.PublishRevision = usecase.PublishRevision{Coord: stores.Catalog, Clock: clock, Modules: registry, Capabilities: capabilities, Admits: admits, Settings: settingsWalk, Efforts: efforts}
	a.GetDraft = usecase.GetDraft{Coord: stores.Catalog}
	a.StageDraft = usecase.StageDraft{Coord: stores.Catalog, Clock: clock, ModelAPIs: modelAPIs, Settings: settingsWalk}
	a.PatchDraft = usecase.PatchDraft{Coord: stores.Catalog, Clock: clock, ModelAPIs: modelAPIs, Capabilities: capabilities, Settings: settingsWalk, Efforts: efforts}
	a.ReviewDraft = usecase.ReviewDraft{Coord: stores.Catalog, Modules: registry, ModelAPIs: modelAPIs, Capabilities: capabilities, Admits: admits, Settings: settingsWalk, Efforts: efforts}
	a.PublishDraft = usecase.PublishDraft{Review: a.ReviewDraft, Clock: clock}
	a.DiscardDraft = usecase.DiscardDraft{Coord: stores.Catalog}
	a.GetBundleSource = usecase.GetBundleSource{Coord: stores.Catalog}
	a.GetBundleManifest = usecase.GetBundleManifest{Coord: stores.Catalog, Env: envProbe(deps.Secrets, envRefs, deps.EnvLookup), Capabilities: capabilities, Settings: settingsWalk}
	a.EnvRefs = envRefs
	a.PutRecipe = usecase.PutRecipe{Store: stores.Catalog, Clock: clock, EnvRefs: envRefs}
	a.PutAppSettings = usecase.PutAppSettings{Coord: stores.Catalog, Clock: clock, ModelAPIs: modelAPIs, Capabilities: capabilities, Settings: settingsWalk, Efforts: efforts}
	a.ReadSchedules = usecase.ReadSchedules{Source: scheduleSource}
	a.PauseSchedule = usecase.PauseSchedule{Settings: a.PutAppSettings, Source: scheduleSource}
	if scheds != nil {
		a.ReadSchedules.Runs = scheduleRuns{m: scheds}
		a.PauseSchedule.Kick = scheds.Kick
		a.PauseSchedule.Runs = schedulePauses{m: scheds}
		a.ErasePartition.Schedules = schedulePauses{m: scheds}
	}
	a.GetAppSettings = usecase.GetAppSettings{Coord: stores.Catalog}
	a.GetAppSettingsDoc = usecase.GetAppSettingsDoc{Coord: stores.Catalog}
	a.ListApps = usecase.ListApps{Coord: stores.Coord, Catalog: stores.Catalog, Modules: registry, A2ARoots: a2aRoots}
	a.Callers = usecase.Callers{Coord: stores.Coord, Apps: stores.Catalog, Catalog: registry}
	a.AnswerChildHold = usecase.AnswerChildHold{Agents: stores.Coord, Messages: stores.Coord, Callers: a.Callers, Post: a.PostMessage, Identity: domain.ServiceIdentity(usecase.RelaySubject)}
	a.ListBuilds = usecase.ListBuilds{Coord: stores.Catalog}
	a.ListReleases = usecase.ListReleases{Coord: stores.Catalog, Capabilities: capabilities, Settings: settingsWalk, Efforts: efforts}
	a.GetRelease = usecase.GetRelease{Coord: stores.Catalog, Capabilities: capabilities, Settings: settingsWalk, Efforts: efforts}
	a.DiffReleases = usecase.DiffReleases{Coord: stores.Catalog}
	a.CatalogViews = usecase.NewCatalogViews(stores.Catalog, capabilities).WithClock(clock).WithEnv(deps.EnvName).WithSettings(settingsWalk)
	a.ListRevisions = usecase.ListRevisions{Coord: stores.Coord, Catalog: stores.Catalog}
	a.GetRevision = usecase.GetRevision{Coord: stores.Coord, Catalog: stores.Catalog}
	// Every version is built here, from sources (model.md §6): the editor's
	// POST /v1/admin/build, `arbor deploy`, `arbor run` and the
	// boot path (--app) run the same pipeline as `arbor build` on a
	// per-build directory and store what it built.
	builder, err := newScriptBuilder(cfg, clock, ids)
	if err != nil {
		return nil, err
	}
	builder.bins = deps.TSCDirs
	builder.install = processInstall(builder.sdk)
	if deps.Install != nil {
		builder.install = *deps.Install
	}
	a.Install = builder.install
	// whether the node's own builds can be type-checked, said once at boot
	// and on every reflection (a build that cannot says so in its result)
	typecheck := newTypecheckProbe(ctx, logger, builder.sdk, builder.bins, builder.install)
	a.Build = usecase.Build{Builder: builder, Coord: stores.Catalog, Clock: clock, Modules: registry, Capabilities: capabilities,
		Packager: tsgenPackager{clientRange: clientRange()}, Artifacts: stores.Artifacts, Admits: admits, Settings: settingsWalk}
	a.CapabilitySheet = usecase.CapabilitySheet{Catalog: stores.Catalog, Tools: sheetTools{loader: builder.loader, reg: registry}, Env: envProbe(deps.Secrets, envRefs, deps.EnvLookup), Capabilities: capabilities, Settings: settingsWalk}
	a.SDKTypes = tsgen.Generate()
	if !a.SDKTypes.SDKEmbedded {
		logger.WarnContext(ctx, "SDK declarations not embedded (make sdk-types); the editor gets host-module typings only")
	}
	client, err := servedClient(clock.Now())
	if err != nil {
		return nil, fmt.Errorf("pack @arbor/client: %w", err)
	}
	if !client.Built {
		logger.WarnContext(ctx, "@arbor/client not embedded (make client); the registry answers unavailable.client_not_built for it")
	}
	a.Registry = usecase.Registry{Catalog: stores.Catalog, Artifacts: stores.Artifacts, Client: client, Manifests: &usecase.PackageManifests{}}

	// The node's live settings (domain.TunableKeys): the engine and the
	// exchange record read theirs through the node, built below; nothing
	// reads a knob before the node runs.
	var node *runtime.Node
	knob := func(key string) string {
		if node == nil {
			return ""
		}
		return node.Tunable(key)
	}
	// arbor:node calls the App's use cases, read when a call runs
	// (node_module.go): the last of them are wired below, before any turn
	deps.node = appNode{a}
	deps.relay = relayAnswerer{a}
	if deps.NodeAPI != nil {
		deps.node = deps.NodeAPI(deps.node)
	}
	deps.circuits = newCircuitBoard(clock)
	behavior, engine, err := newBehavior(ctx, cfg, deps, baseModel, stores, clock, ids, tel, logger, knob)
	if err != nil {
		return nil, err
	}
	a.Engine = engine
	a.Artifacts = arts
	if engine != nil && engine.Tools != nil {
		// a session whose guardrails pin signatures pins what the registry resolves
		a.CreateSession.Tools = engine.Tools
	}
	if engine != nil && engine.Prices != nil {
		live := engine.Prices
		a.PutPriceSheet.OnPut = func(ctx context.Context) { _ = live.Refresh(ctx) }
	}
	a.wireProviders(stores.Catalog, clock, modelAPIs, engine, deps)
	ncfg := runtime.DefaultConfig(cfg.NodeID)
	ncfg.LeaseTTL = cfg.LeaseTTL
	describe := deps.Describe
	if describe == nil {
		describe = DefaultDescriber()
	}
	ncfg.Version, ncfg.Hostname = describe(ctx), host
	ncfg.Placer = domain.PlacerByApp
	if deps.Placer != nil {
		ncfg.Placer = domain.PlacerCustom
	}
	codingNode, codingWarnings := codingFacts(codingMod)
	for _, w := range codingWarnings {
		logger.WarnContext(ctx, w.Reason, slog.String("warning", w.Code))
	}
	warnings = append(warnings, codingWarnings...)
	ncfg.Warnings, ncfg.Coding = warnings, codingNode
	sdkTypes := a.SDKTypes.SDKEmbedded
	ncfg.SDKTypes = &sdkTypes
	tunables := deps.Tunables
	if tunables == nil {
		switch cfg.Tunables {
		case "", "fleet":
			// the fleet's tunables are configuration: the catalog's, durable
			tunables = catalog.Tunables(stores.Catalog, clock)
		case "static":
			tunables = domain.NewStaticTunables(nil)
		default:
			return nil, domain.Invalid("unknown tunables store", domain.FieldDetail("tunables", "enum", cfg.Tunables+" (fleet|static)"))
		}
	}
	a.Tunables = tunables
	// The fleet view reads what every node writes at ReflectInterval; the
	// staleness verdict is measured against the same interval.
	a.ListNodes = usecase.ListNodes{Store: stores.Ephemeral, Clock: clock, Interval: ncfg.ReflectInterval}
	// The node sees the ephemeral store through two seams: the streams it
	// writes (outbox rows, deltas) and the fleet hash it reflects into.
	// The node's event window (Config.NodeEvents) is a third stream seam,
	// read back by ReadNodeEvents for the operator's node page.
	// --node-events off is the knob's boot value: the window exists either
	// way so the fleet can turn it on (node.events) without a restart.
	nodeEvents, exchanges := cfg.NodeEvents, cfg.Exchanges
	if nodeEvents == "" {
		nodeEvents = "stream"
	}
	if exchanges == "" {
		exchanges = "artifacts"
	}
	if _, err := domain.TunableKeys().Canonical(domain.TunableNodeEvents, nodeEvents); err != nil {
		return nil, domain.Invalid("unknown node-events mode", domain.FieldDetail("node_events", "enum", cfg.NodeEvents+" (stream|off)"))
	}
	ncfg.Knobs = map[string]string{domain.TunableNodeEvents: nodeEvents, domain.TunableExchanges: exchanges}
	activity := newNodeEventStream(stores.Ephemeral, cfg.NodeID, cfg.NodeEventsMaxLen, cfg.NodeEventsTTL, logger, tel.Instruments())
	a.ReadNodeEvents = usecase.ReadNodeEvents{Streams: stores.Ephemeral, Clock: clock}
	a.ReadMetricSeries = usecase.ReadMetricSeries{Reader: metricSeries, Clock: clock}
	a.ListMetrics = usecase.ListMetrics{Reader: metricSeries}
	a.ReadView = usecase.ReadView{Store: nodeMetrics{m: tel.Instruments(), clock: clock}, Fleet: a.ListNodes, Coord: stores.Coord, Clock: clock, Node: cfg.NodeID}
	a.AppStats = usecase.AppStats{Coord: stores.Coord, Spend: stores.Catalog, Metrics: nodeMetrics{m: tel.Instruments(), clock: clock}, Fleet: a.ListNodes, Clock: clock}
	consoleWiring.bind(a, authorizer)
	// The node's storage is a gauge on the reflect tick beside the process's
	// (telemetry.MetricNodeStorage): the root names what it opened.
	tel.Instruments().MeasureStorage(storageSources(opened, clock)...)
	// The Redis ephemeral store's two connection pools, the commands' and
	// the readers' (redis_pool_metrics.go): none for another store.
	if rp, ok := opened.Ephemeral.(redisPooler); ok {
		tel.Instruments().MeasureRedisPools(redisPoolCounts(rp))
	}
	// The SQLite store's queue (store_wait.go): its calls' totals as metrics
	// on the same tick, its account on the reflection, its long waits as
	// store_wait events; none for another store, or one with no clock.
	var storeWait func() *domain.NodeStoreWait
	var storeLongWaitsSince func(time.Duration) []domain.StoreLongWait
	if sq := timedSQLite(opened); sq != nil {
		tel.Instruments().MeasureStoreCalls(storeCallTotals(sq))
		storeWait, storeLongWaitsSince = storeWaitOf(sq), storeLongWaits(sq)
	}
	// How the node's Postgres is maintained (store_maintenance.go,
	// docs/read-write.md §4.6): never read in the boot; its service reads
	// when the node runs and again every five minutes by the node's clock
	// on its timers; its warnings are live. None on another store.
	maintenance := newStoreMaintenance(opened.Coord, clock, timers, logger)
	if maintenance != nil {
		services = append(services, maintenance.run)
	}
	// The SQLite store's statistics (store_optimize.go): the run its open
	// made is recorded when the node runs, then one run every six hours by
	// the node's clock on its timers, never from the boot or a commit. None
	// on another store.
	if opt := newStoreOptimize(opened.Coord, timers, logger, tel.Instruments().WithNode(cfg.NodeID).StoreOptimized); opt != nil {
		services = append(services, opt.run)
	}
	tel.Instruments().MeasureBooks(func() telemetry.BookCounts {
		r := books.Reflect()
		return telemetry.BookCounts{Held: int64(r.Held), Bytes: r.Bytes, Evictions: r.Evictions, Oversized: r.Oversized, Restarts: r.Restarts, Waiting: r.Waiting, Waits: r.Waits,
			Rebuilds: map[string]int64{telemetry.BooksCauseLate: r.Rebuilds.Late, telemetry.BooksCauseInconsistent: r.Rebuilds.Inconsistent},
			Reference: map[string]int64{telemetry.BooksCauseOpenWrite: r.Reference.OpenWrite, telemetry.BooksCauseOlderHead: r.Reference.OlderHead,
				telemetry.BooksCauseBroken: r.Reference.Broken, telemetry.BooksCauseFiltered: r.Reference.Filtered, telemetry.BooksCauseGrades: r.Reference.Grades,
				telemetry.BooksCauseGradesNoJudge: r.Reference.GradesNoJudge, telemetry.BooksCauseGradesNotPlaced: r.Reference.GradesNotPlaced,
				telemetry.BooksCauseOversized: r.Reference.Oversized}}
	})
	// the follows the edge opens (httpapi.Follows): counted on the
	// reflection, listed by the per-stream read
	a.Follows = httpapi.NewFollows()
	a.ReadSessionStreams = usecase.ReadSessionStreams{Coord: stores.Coord, Ephemeral: stores.Ephemeral, Clock: clock, Followers: a.Follows.Of}
	// the coordination store's own clock, when comparing with it means
	// something (storeClockFor): each renewal tick reports the node's
	// against it, and the lapse widens its margin by the skew
	storeClock := storeClockFor(stores.Coord)
	if deps.StoreClock != nil {
		storeClock = deps.StoreClock(storeClock)
	}
	if m, ok := stores.Coord.(*memory.CoordinationStore); ok {
		// the memory store runs in the node's process, so its clock is the
		// node's (a test skews it with SetClockOffset)
		m.SetClock(clock)
	}
	node = runtime.New(ncfg, runtime.Deps{
		StoreClock: storeClock,
		Coord:      stores.Coord, Streams: stores.Ephemeral, Fleet: stores.Ephemeral, Behavior: behavior, Clock: clock,
		Tracer: tel.Tracer("arbor.runtime"), Logger: logger, Metrics: tel.Instruments(), Activity: activity,
		Tunables: tunables, Lifecycle: lifecycle, Retention: retentionSweep{u: a.ApplyRetention, log: logger},
		Services: services, Timers: deps.RuntimeTimers, ReflectTimers: deps.ReflectTimers, CheckPrior: deps.CheckPrior, UnregisteredInTurn: deps.UnregisteredInTurn,
		// a step's state document, kept by its hash in the session's home
		// (docs/model.md §2.12 "State by its hash")
		States: stores.Artifacts,
		// the store probe and the open circuits ride on the reflection
		// (views/attention, console_views.go)
		Probes: storeProbes(stores, opened, addresses, clock), Circuits: deps.circuits.list,
		Issuer: issuerReflection(outsideIssuer, fleetKeyState),
		// the issuer's warning is live, from a failed fetch to the next
		// success, and the fleet key's, until the key is there; the
		// store's maintenance, from the read that finds it to the one
		// that does not
		LiveWarnings: liveWarnings(outsideIssuer, fleetKeyState, maintenance),
		StoreWait:    storeWait, StoreLongWaits: storeLongWaitsSince,
		Followers: a.Follows.Counts,
		// the activity books' held, bytes, evictions, oversized and restarts
		// (decision 8 of docs/2026-11-13-design-activity-assembler.md)
		Books: books.Reflect,
		// the node's own tsc, found at boot (typecheck.go)
		Typecheck: typecheck.Reflect,
		// an operator's unpark releases the model gateway's budget holds
		// for the actor's app on this node (docs/model.md §3.2 "Fallback")
		Unparked: releaseBudget(engine),
	})
	a.Node = node
	a.ReadConfig = usecase.ReadConfig{Tunables: tunables, Nodes: a.ListNodes}
	a.SetConfig = usecase.SetConfig{Tunables: tunables, Clock: clock, Read: a.ReadConfig}
	a.UnsetConfig = usecase.UnsetConfig{Tunables: tunables, Read: a.ReadConfig}
	offered := offeredCapabilities(cfg, deps, chain, usersOn, engine != nil, audiencesOf(authorizer))
	if outsideIssuer != nil {
		offered.Auth.Issuer, offered.Auth.SignIn = outsideIssuer.Config.Issuer, outsideIssuer.Config.SignIn
	}
	offered.Modules = registry.Infos()
	a.Capabilities = usecase.Capabilities{Offered: offered}
	// CreateSession and PostMessage are complete here (the engine's tools set)
	// the successor a closed session owes (docs/model.md §2.1): opened by
	// the module host after the close and on every sweep, and by a post to
	// the partition that finds it held
	a.OpenSuccessor = usecase.OpenSuccessor{Coord: stores.Coord, Create: a.CreateSession}
	modules.successors = a.OpenSuccessor
	a.PostToPartition = usecase.PostToPartition{Create: a.CreateSession, Callers: a.Callers, Post: a.PostMessage, Coord: stores.Coord, Roots: a.Roots, Join: a.JoinParticipant, Successors: a.OpenSuccessor}
	// a schedule's firing is a post to its partition (docs/2026-10-04-design-resource.md §6)
	a.FireSchedule = usecase.FireSchedule{Post: a.PostToPartition, Coord: stores.Coord, Events: stores.Coord, Clock: clock}
	if schedPoster != nil {
		schedPoster.bind(a.FireSchedule)
	}
	// a run drives the node through its use cases (docs/2026-10-21-design-eval.md §6)
	if codingHost != nil {
		a.hostsClose = codingHost.closeHosts
		codingHost.bind(a)
		if codingHost.bootstrap != nil {
			a.HostBootstrap = codingHost.bootstrap
		}
	}
	if connHost != nil {
		connHost.bind(a)
	}
	if qualityHost != nil {
		qualityHost.bind(a)
	}
	// the console's page views compose the reads above (console_views.go)
	traceURL, err := cfg.TraceURL()
	if err != nil {
		return nil, err
	}
	a.SessionViews = usecase.SessionViews{TraceURLTemplate: traceURL, Books: books, Answers: usecase.CallAnswers{Coord: stores.Coord, Clock: clock},
		Get: func(ctx context.Context, c domain.Caller) (usecase.GetSessionResult, error) {
			return a.GetSession.Do(ctx, c)
		},
		Costs: func(ctx context.Context, c domain.Caller) (usecase.ReadCostsResult, error) {
			return a.ReadCosts.Do(ctx, c)
		},
		ReadLedger: func(ctx context.Context, c domain.Caller, q usecase.ReadLedgerQuery) (usecase.ReadLedgerResult, error) {
			return a.ReadLedger.Do(ctx, c, q)
		},
		Bindings: stores.Coord.ListBindings, Clock: clock, Dev: cfg.Dev, Env: deps.EnvName,
		Logs: a.ReadLogs.Do, Outbound: a.ReadOutbound.Do,
		Exchange: func(ctx context.Context, c domain.Caller, ref string) (domain.Exchange, error) {
			return a.GetExchange.Do(ctx, c, usecase.GetExchangeQuery{Ref: ref})
		},
		States: usecase.StateDocs{Artifacts: stores.Artifacts}.Read,
	}
	if mem != nil {
		a.SessionViews.Notes = actorNotes(mem)
	}

	if traces != nil {
		a.SessionViews.Spans = traces.TraceSpans
	}
	if qualityMod != nil {
		a.SessionViews.Grades = sessionGrades(qualityMod)
		a.SessionViews.QualityOf = sessionQuality(qualityMod)
	}
	a.EnvViews = usecase.EnvViews{Apps: func(ctx context.Context) ([]usecase.AppSummary, error) { return a.ListApps.Do(ctx) },
		Nodes: a.ListNodes.Do, Coord: stores.Coord, Answers: usecase.CallAnswers{Coord: stores.Coord, Clock: clock}, Catalog: stores.Catalog, Clock: clock, Name: deps.EnvName, PublicURL: cfg.PublicURL}
	if a.Outbound != nil {
		a.EnvViews.Webhooks = deadLetters(a.Outbound)
	}
	if scheds != nil {
		a.EnvViews.Schedules = failingSchedules(scheds)
	}
	a.EnvViews.Events = a.ReadNodeEvents.Do
	a.EnvViews.Series = metricSeries
	a.EnvViews.Tunables = a.ReadConfig.Tunables.All
	a.EnvViews.Settings = usecase.EnvSettingsReads{Providers: a.ListProviders.Do, PriceSheet: a.GetPriceSheet.Do, Config: a.ReadConfig.Do,
		Capabilities: a.Capabilities.Do, Access: accessConfig(scopeTable, cfg.AudienceScopes, usersOn), SettingsFile: cfg.Settings, HTTPAllow: cfg.HTTPAllow, SchemaKeys: func() int { return schemaKeys(settingsWalk) }}
	if usersOn {
		a.EnvViews.Settings.Identities = a.ListIdentities.Do
	}
	a.EnvViews.Sheet = func(ctx context.Context, app string) (usecase.Sheet, error) {
		return a.CapabilitySheet.Do(ctx, usecase.SheetQuery{App: app})
	}
	a.AppViews = usecase.AppViews{Env: a.EnvViews, Coord: stores.Coord, Schedules: a.ReadSchedules.Do, Review: func(ctx context.Context, app string) (usecase.DraftReview, error) { return a.ReviewDraft.Do(ctx, app) }}
	a.AppViews.Capabilities = a.CatalogViews.Capabilities.Do
	if qualityMod != nil {
		a.AppViews.QualitySpend = qualitySpend(qualityMod)
	}
	apiDeps := httpapi.Deps{
		Settings:       settingsWalk,
		Version:        ncfg.Version.Version,
		Project:        cfg.Project,
		Authentication: authentication, Authorizer: authorizer,
		CreateSession: a.CreateSession, PostMessage: a.PostMessage, Roots: a.Roots, TerminateSession: a.TerminateSession, PurgeSession: a.PurgeSession, ArchiveSession: a.ArchiveSession, ArchiveFile: a.ArchiveFile, ReadOutbound: a.ReadOutbound, UnparkAgent: a.UnparkAgent, SetCaps: a.SetCaps, SetInbox: a.SetInbox,
		GetSession: a.GetSession, ReadCosts: a.ReadCosts, ReadLogs: a.ReadLogs, GetExchange: a.GetExchange, GetHTTPExchange: a.GetHTTPExchange, FindSessions: a.FindSessions, ParkedRoots: a.ParkedRoots, ReadLedger: a.ReadLedger, ReadOutbox: a.ReadOutbox,
		PutLabel: a.PutLabel, DeleteLabel: a.DeleteLabel, ListLabels: a.ListLabels,
		ReadIngresses:   a.ReadIngresses,
		GetBundleSource: a.GetBundleSource, GetBundleManifest: a.GetBundleManifest,
		ForkSession: a.ForkSession, ImportSession: a.ImportSession, FeedReplay: a.FeedReplay, AdvanceSessionClock: a.AdvanceSessionClock, CompareSessions: a.CompareSessions, ListPartitions: a.ListPartitions, ErasePartition: a.ErasePartition, EraseParticipant: a.EraseParticipant, ConsistencyCheck: a.CheckConsistency, HostBootstrap: a.HostBootstrap, PostToPartition: a.PostToPartition, GetPartition: a.GetPartition, ReadSchedules: a.ReadSchedules, PauseSchedule: a.PauseSchedule,
		ListPrompts: a.ListPrompts, GetPrompt: a.GetPrompt, PutPrompt: a.PutPrompt, TagPrompt: a.TagPrompt, PromptUsage: a.PromptUsage,
		PutPriceSheet: a.PutPriceSheet, GetPriceSheet: a.GetPriceSheet,
		Providers: &httpapi.Providers{List: a.ListProviders, Get: a.GetProvider, Models: a.ListProviderModels,
			Put: a.PutProvider, Delete: a.DeleteProvider, Refresh: a.RefreshProvider},
		Secrets: &httpapi.Secrets{List: usecase.ListSecrets{Records: secretPlane}, Get: usecase.GetSecret{Records: secretPlane},
			Put: usecase.PutSecret{Records: secretPlane}, Rotate: usecase.RotateSecret{Records: secretPlane}, Delete: usecase.DeleteSecret{Records: secretPlane}},
		Connections: a.connectionRoutes(),
		Recipes: &httpapi.Recipes{List: usecase.ListRecipes{Store: stores.Catalog}, Get: usecase.GetRecipe{Store: stores.Catalog},
			Put: a.PutRecipe, Delete: usecase.DeleteRecipe{Store: stores.Catalog}, Register: a.registerRecipe()},
		PutAppSettings: a.PutAppSettings, GetAppSettings: a.GetAppSettings, GetAppSettingsDoc: a.GetAppSettingsDoc,
		ListApps: a.ListApps, ListNodes: a.ListNodes, ReadNodeEvents: a.ReadNodeEvents,
		ReadConfig: a.ReadConfig, SetConfig: a.SetConfig, UnsetConfig: a.UnsetConfig,
		Build: a.Build, SDKTypes: a.SDKTypes, ReadView: a.ReadView, AppStats: a.AppStats, Registry: a.Registry,
		ListBuilds: a.ListBuilds, ListReleases: a.ListReleases, GetRelease: a.GetRelease, DiffReleases: a.DiffReleases,
		CatalogViews: &httpapi.CatalogViews{Configuration: a.CatalogViews.Configuration, Drift: a.CatalogViews.Drift, Capabilities: a.CatalogViews.Capabilities,
			Releases: a.CatalogViews.Releases, ReleaseTree: a.CatalogViews.ReleaseTree, ReleaseDiff: a.CatalogViews.ReleaseDiff},
		ConsoleViews:  &httpapi.ConsoleViews{Session: a.SessionViews, Env: a.EnvViews, App: a.AppViews},
		ListRevisions: a.ListRevisions, GetRevision: a.GetRevision, PublishRevision: a.PublishRevision,
		GetDraft: a.GetDraft, StageDraft: a.StageDraft, ReviewDraft: a.ReviewDraft, PublishDraft: a.PublishDraft, DiscardDraft: a.DiscardDraft, PatchDraft: a.PatchDraft,
		JoinParticipant: a.JoinParticipant, LeaveParticipant: a.LeaveParticipant, IdentifyParticipant: a.IdentifyParticipant, ListParticipants: a.ListParticipants, ListCalls: a.ListCalls, GetMessage: a.GetMessage,
		Coord: stores.Coord, Ephemeral: stores.Ephemeral, Artifacts: stores.Artifacts, Clock: clock,
		Tracer: tel.Tracer("arbor.http"), Logger: logger, Telemetry: traces, Metrics: tel, MetricSeries: a.ReadMetricSeries, ListMetrics: a.ListMetrics,
		Capabilities: a.Capabilities,
		Modules:      modules, Callers: a.Callers, Tail: a.Tail, Blobs: a.Blobs,
	}
	if usersOn {
		apiDeps.ListIdentities, apiDeps.InviteIdentity, apiDeps.RevokeIdentity = a.ListIdentities, a.InviteIdentity, a.RevokeIdentity
		apiDeps.ReissueIdentity, apiDeps.RedeemInvite, apiDeps.WhoAmI = a.ReissueIdentity, a.RedeemInvite, a.WhoAmI
	}
	apiDeps.CapabilitySheet = a.CapabilitySheet
	apiDeps.MintDevToken, apiDeps.Dev = a.MintDevToken, cfg.Dev
	apiDeps.PublicURL = cfg.PublicURL
	apiDeps.CORSOrigins = cfg.CORSOrigins
	apiDeps.Warnings = warnings
	// the tails' events (tail_healed, tail_gap) go into the node's window
	// as its own do
	apiDeps.NodeEvent = node.Event
	apiDeps.Follows, apiDeps.ReadSessionStreams = a.Follows, a.ReadSessionStreams
	apiDeps.LiveWarnings = liveWarnings(outsideIssuer, fleetKeyState, maintenance)
	if a.Outbound != nil {
		apiDeps.PushTargets = pushTargets{m: a.Outbound}
	}
	api := httpapi.New(apiDeps)
	// The UI sits beside the API on the same origin; / lands on it. In development --ui-dev proxies it
	// to a Vite dev server so the page hot-reloads on the node's own origin
	// (token, SSE and API unchanged).
	uiHandler := ui.Handler()
	if cfg.UIDev != "" {
		var err error
		if uiHandler, err = ui.DevProxy(cfg.UIDev, tel.StdLogger()); err != nil {
			return nil, domain.Invalid("ui-dev is not a URL", domain.FieldDetail("ui_dev", "format", err.Error()))
		}
		logger.InfoContext(ctx, "ui served from the dev server", slog.String("ui.dev", cfg.UIDev))
	}
	a.Handler = newMux(api, uiHandler)
	built = true
	return a, nil
}

// OpenStores backs the three abstractions per config (see Config.Store).
func OpenStores(ctx context.Context, cfg Config) (Stores, error) { return openStores(ctx, cfg, nil) }

// openStores is OpenStores with the tracer of a Postgres store's statements
// (StoreTracer; nil none) and the options a SQLite coordination store is
// opened with (a node's: its clock and its long-wait threshold).
func openStores(ctx context.Context, cfg Config, tr trace.Tracer, sqliteOpts ...sqlite.Option) (Stores, error) {
	store, eph := cfg.storeSpecs()
	var closers []func() error
	closeAll := func(context.Context) error {
		var errs []error
		for i := len(closers) - 1; i >= 0; i-- {
			errs = append(errs, closers[i]())
		}
		return errors.Join(errs...)
	}
	fail := func(err error) (Stores, error) {
		_ = closeAll(ctx)
		return Stores{}, err
	}

	coord, closer, err := openCoord(ctx, cfg, store, tr, sqlite.Open, sqliteOpts...)
	if err != nil {
		return Stores{}, err
	}
	closers = append(closers, closer)

	var ephemeral domain.EphemeralStore
	switch {
	case eph == "memory":
		ephemeral = memory.NewEphemeralStore()
	case strings.HasPrefix(eph, "redis:"):
		if cfg.RedisReaders < 0 {
			return fail(domain.Invalid("redis readers' pool is negative", domain.FieldDetail("redis_readers", "min", fmt.Sprint(cfg.RedisReaders))))
		}
		s, closer, err := openRedisPools(ctx, strings.TrimPrefix(eph, "redis:"), redisPools{Readers: cfg.RedisReaders}, nil)
		if err != nil {
			return fail(err)
		}
		closers = append(closers, closer)
		ephemeral = s
	default:
		return fail(domain.Invalid("unknown ephemeral store", domain.FieldDetail("ephemeral", "enum", eph+" (memory | redis:<addr>)")))
	}

	var arts domain.ArtifactStore = memory.NewArtifactStore()
	if cfg.Artifacts != "" {
		// the blob store on S3 (store/s3): s3://bucket/prefix, credentials
		// and an endpoint override from the AWS environment
		if cfg.ArtifactDir != "" {
			return fail(domain.Invalid("one blob store: --artifacts or --artifact-dir, not both",
				domain.FieldDetail("artifacts", "exclusive", "--artifacts "+cfg.Artifacts+" and --artifact-dir "+cfg.ArtifactDir)))
		}
		s, err := s3store.Open(ctx, cfg.Artifacts)
		if err != nil {
			return fail(err)
		}
		return Stores{Coord: coord, Ephemeral: ephemeral, Artifacts: s, Close: closeAll}, nil
	}
	dir := cfg.ArtifactDir
	if dir == "" && (store == "sqlite" || strings.HasPrefix(store, "sqlite:")) {
		dir = filepath.Join(cfg.dataDir(), "artifacts")
	}
	if dir != "" {
		fs, err := localfs.NewArtifactStore(dir, UUIDGen{})
		if err != nil {
			return fail(err)
		}
		arts = fs
	}
	return Stores{Coord: coord, Ephemeral: ephemeral, Artifacts: arts, Close: closeAll}, nil
}

// storeSpecs is the coordination store's and the ephemeral store's specs
// as cfg resolves them (--store, --ephemeral, --in-memory, the cluster
// profile's defaults).
func (c Config) storeSpecs() (store, eph string) {
	store, eph = c.Store, c.Ephemeral
	if c.InMemory {
		store, eph = "memory", "memory"
	}
	if store == "" {
		store = c.PostgresURL
	}
	if eph == "" {
		if isPostgres(store) {
			eph = "redis:" + c.RedisAddr
		} else {
			eph = "memory"
		}
	}
	return store, eph
}

// storeAddresses is where each store OpenStores opens for cfg is, by kind
// (domain.StoreCoordination, ...): host and database, the file, the
// bucket or the directory, never a credential (storeAddress); none for an
// in-process store.
func (c Config) storeAddresses() map[string]string {
	store, eph := c.storeSpecs()
	out := map[string]string{}
	if store == "sqlite" {
		store = "sqlite:" + filepath.Join(c.dataDir(), "arbor.db")
	}
	out[domain.StoreCoordination] = storeAddress(store)
	out[domain.StoreEphemeral] = storeAddress(eph)
	switch dir := c.ArtifactDir; {
	case c.Artifacts != "":
		out[domain.StoreArtifact] = storeAddress(c.Artifacts)
	case dir != "":
		out[domain.StoreArtifact] = dir
	case strings.HasPrefix(store, "sqlite:"):
		out[domain.StoreArtifact] = filepath.Join(c.dataDir(), "artifacts")
	}
	return out
}

// storeAddress is where a store spec points, without its credentials: a
// URL's host and path (postgres://, redis://, s3://; user, password and
// query dropped), a SQLite file's path, a redis:<addr>'s address; "" for
// memory.
func storeAddress(spec string) string {
	switch {
	case spec == "" || spec == "memory":
		return ""
	case strings.HasPrefix(spec, "sqlite:"):
		return strings.TrimPrefix(spec, "sqlite:")
	case strings.HasPrefix(spec, "redis:") && !strings.HasPrefix(spec, "redis://"):
		return storeAddress(strings.TrimPrefix(spec, "redis:"))
	}
	if strings.Contains(spec, "://") {
		u, err := url.Parse(spec)
		if err != nil {
			return ""
		}
		switch u.Scheme {
		case "postgres", "postgresql", "redis", "rediss":
			return u.Host + u.Path
		}
		return u.Scheme + "://" + u.Host + u.Path
	}
	if i := strings.LastIndex(spec, "@"); i >= 0 {
		return spec[i+1:] // user:password@host:port
	}
	return spec
}

// openCoord opens the coordination store a resolved --store names; open is
// how a SQLite file is opened (sqlite.Open for a node, sqlite.OpenBeside
// for an admin command beside one), with opts.
func openCoord(ctx context.Context, cfg Config, store string, tr trace.Tracer, open func(string, ...sqlite.Option) (*sqlite.Store, error), opts ...sqlite.Option) (domain.CoordinationStore, func() error, error) {
	switch {
	case store == "memory":
		return memory.NewCoordinationStore(), func() error { return nil }, nil
	case store == "sqlite" || strings.HasPrefix(store, "sqlite:"):
		path := strings.TrimPrefix(store, "sqlite:")
		if path == "" || path == "sqlite" {
			path = filepath.Join(cfg.dataDir(), "arbor.db")
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, nil, domain.Unavailable("create data dir", err)
		}
		s, err := open(path, opts...)
		if err != nil {
			return nil, nil, err
		}
		if err := checkSchema(ctx, s, "kernel"); err != nil {
			_ = s.Close()
			return nil, nil, err
		}
		return s, s.Close, nil
	case isPostgres(store):
		coord, closer, err := openPostgres(ctx, store, tr)
		if err != nil {
			return nil, nil, err
		}
		if err := checkSchema(ctx, coord, "kernel"); err != nil {
			_ = closer()
			return nil, nil, err
		}
		return coord, closer, nil
	default:
		return nil, nil, domain.Invalid("unknown store", domain.FieldDetail("store", "enum", store+" (memory | sqlite[:path] | postgres://...)"))
	}
}

func isPostgres(store string) bool {
	return strings.HasPrefix(store, "postgres://") || strings.HasPrefix(store, "postgresql://")
}

// dataDir is Config.DataDir, or ~/.arbor.
func (c Config) dataDir() string {
	if c.DataDir != "" {
		return c.DataDir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ".arbor"
	}
	return filepath.Join(home, ".arbor")
}

// Run serves HTTP on cfg.Listen and runs the node until ctx is done.
func (a *App) Run(ctx context.Context) error {
	if a.CredentialSources != nil {
		a.CredentialSources.watchHangup(ctx) // SIGHUP re-reads the credential sources file
	}
	// the node owns its coding home: one another running node holds
	// refuses the start, before anything is built or served
	release, err := a.HoldCodingHome(ctx)
	if err != nil {
		return err
	}
	defer release()
	if err := a.Boot(ctx); err != nil {
		return err
	}
	transport, err := transportFor(a.Cfg, fileExists)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", a.Cfg.Listen)
	if err != nil {
		return domain.Unavailable("listen "+a.Cfg.Listen, err)
	}
	srv := &http.Server{Handler: a.Handler, ReadHeaderTimeout: 10 * time.Second, ErrorLog: a.Telemetry.StdLogger()}
	scheme := "http"
	if transport.TLS {
		srv.TLSConfig = tlsConfig()
		scheme = "https"
	}
	// runCtx ends every component: the caller's cancel, or any component
	// ending on its own (the listener failing, the node failing to start).
	// Requests derive from it too, so SSE followers end with the node
	// instead of holding Shutdown open.
	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	srv.BaseContext = func(net.Listener) context.Context { return runCtx }
	log := a.Telemetry.Logger()
	cs := newComponents()
	cs.start("node", func() error { return a.Node.Run(runCtx) })
	cs.start("http", func() error {
		var err error
		if transport.TLS {
			err = srv.ServeTLS(ln, transport.CertFile, transport.KeyFile)
		} else {
			err = srv.Serve(ln)
		}
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	})
	log.InfoContext(ctx, "arbor node listening", slog.String("addr", scheme+"://"+ln.Addr().String()), slog.Bool("tls", transport.TLS), slog.String(string(telemetry.KeyNodeID), a.Cfg.NodeID))
	if err := a.printSetup(runCtx, a.Cfg.SetupOut, SetupBase(scheme, ln.Addr().String())); err != nil && runCtx.Err() == nil {
		log.WarnContext(ctx, "bootstrap invite failed", slog.String("error", err.Error()))
	}
	select {
	case <-ctx.Done():
	case <-cs.first():
	}
	stop()

	// One bound for the whole stop: the HTTP drain and every component,
	// waited on the root's timers (WithTimers), so a test runs it out.
	grace, cancelGrace := graceFor(a.timers, shutdownGrace)
	defer cancelGrace()
	if err := srv.Shutdown(grace); err != nil {
		_ = srv.Close() // past the deadline: drop the connections still open
	}
	if stuck := cs.wait(grace.Done()); len(stuck) > 0 {
		log.ErrorContext(ctx, "node shutdown exceeded its grace; returning with components still running",
			slog.Any("components", stuck), slog.Duration("grace", shutdownGrace), slog.String(string(telemetry.KeyNodeID), a.Cfg.NodeID))
	}
	runErr := cs.err()

	closing, cancelClosing := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelClosing()
	if a.OutsideIssuer != nil {
		a.OutsideIssuer.Provider.Close() // a key set fetch in flight stops
	}
	if a.tokenSrc != nil {
		a.tokenSrc.Close() // a token fetch in flight stops
	}
	if a.CredentialSources != nil {
		a.CredentialSources.Close() // so does a credential source's
	}
	var toolsErr error
	if a.Engine != nil && a.Engine.Close != nil {
		toolsErr = a.Engine.Close()
	}
	var hostsErr error
	if a.hostsClose != nil {
		hostsErr = a.hostsClose()
	}
	return errors.Join(runErr, toolsErr, hostsErr, a.Stores.Close(closing), a.Telemetry.Shutdown(closing))
}

// releaseBudget is the node's Unparked hook: the engine's gateway releases
// the app's budget holds; nil without an engine.
func releaseBudget(engine *Engine) func(context.Context, string) {
	if engine == nil || engine.Gateway == nil {
		return nil
	}
	return func(_ context.Context, app string) { engine.Gateway.ReleaseBudget(app) }
}

// storeClockFor is the clock a node compares its own with (runtime
// Deps.StoreClock), or nil to compare nothing and widen nothing. A SQLite
// store is one node's file on that node's machine: its clock is the node's,
// and no second node shares the store to disagree with, so the comparison has
// nothing to say there, and in a test whose injected clock has moved it would
// only measure the gap to the wall clock and widen every lapse to the cap.
// The memory and Postgres stores keep theirs (the memory store's is the
// node's clock, set by the root; Postgres's is the server's, which a fleet's
// nodes share).
func storeClockFor(coord domain.CoordinationStore) domain.StoreClock {
	if _, single := coord.(*sqlite.Store); single {
		return nil
	}
	c, _ := coord.(domain.StoreClock)
	return c
}
