// Package arbor is the composition root: the wiring the arbor binary and the
// test harness (arbortest) share. New takes options for what a node is built
// with (its stores, clock, ids, prices, providers, tool sources or auth), so
// a test can put in fakes; an application on Arbor is a service above it,
// reaching a node through the API and @arbor/client, never an extension of
// this package. Nothing here is any one company's.
package arbor

import (
	"context"
	"io/fs"
	"net/http"
	"time"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/credentials/awsfed"
	"github.com/loaapp/arbor/directory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/model/price"
	"github.com/loaapp/arbor/model/providers"
	codingmod "github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/provision"
	connmod "github.com/loaapp/arbor/module/connections"
	outmod "github.com/loaapp/arbor/module/outbound"
	qualitymod "github.com/loaapp/arbor/module/quality"
	schedmod "github.com/loaapp/arbor/module/schedules"
	"github.com/loaapp/arbor/nodemod"
	"github.com/loaapp/arbor/runtime"
	"github.com/loaapp/arbor/script/build"
	"github.com/loaapp/arbor/script/httpmod"
	"github.com/loaapp/arbor/secrets"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// Option fills one seam of a node under construction.
type Option func(*Deps)

// New builds a node from its config and options. It is Build with the seams
// open: every option is optional, and what is not given comes from cfg.
func New(ctx context.Context, cfg Config, opts ...Option) (*App, error) {
	var deps Deps
	for _, o := range opts {
		if o != nil {
			o(&deps)
		}
	}
	return BuildWith(ctx, cfg, deps)
}

// WithStores brings every store at once (a test's in-memory set, a
// deployment's own drivers); close is called at shutdown and may be nil.
func WithStores(coord domain.CoordinationStore, ephemeral domain.EphemeralStore, artifacts domain.ArtifactStore, close func(context.Context) error) Option {
	return func(d *Deps) {
		d.Stores = &Stores{Coord: coord, Ephemeral: ephemeral, Artifacts: artifacts, Close: close}
	}
}

// WithStoreClock replaces the clock the node compares its own with at each
// renewal tick (runtime Deps.StoreClock; nil compares nothing): f is handed
// the root's choice (storeClockFor: the store's own clock, none for SQLite)
// and returns the one the node uses. It is the tests' seam and production
// never sets it: a binary runs the root's choice. A test whose clock is
// injected keeps a nil choice nil and replaces any other with one that
// follows its clock (arbortest's default), so a clock the test moved is not
// read as a skew against the database's wall clock.
func WithStoreClock(f func(chosen domain.StoreClock) domain.StoreClock) Option {
	return func(d *Deps) { d.StoreClock = f }
}

// WithTraceEphemeral brings the instance the fleet's trace store runs on, in
// place of --trace-redis: what a test faults the trace store through without
// touching the kernel's own ephemeral store.
func WithTraceEphemeral(e domain.EphemeralStore) Option {
	return func(d *Deps) { d.TraceEphemeral = e }
}

// WithCatalog brings the catalog's store (docs/2026-10-04-design-catalog.md 5b): the
// builds, releases, revisions, labels, ingresses, settings, prompts and the fleet's
// configuration. Without it the catalog lives beside the coordination store
// (CatalogStore).
func WithCatalog(c catalog.Store) Option { return func(d *Deps) { d.Catalog = c } }

// WithDirectory brings the directory's store (docs/2026-10-04-design-catalog.md 5c):
// managed identities and invites. Without it the directory lives beside the
// coordination store (DirectoryStore).
func WithDirectory(s directory.Store) Option { return func(d *Deps) { d.Directory = s } }

// WithSecretStore brings the secret plane's store
// (docs/configuration-model.md §7): its records and wrapped keys. Without
// it the plane lives beside the coordination store (SecretStore).
func WithSecretStore(s secrets.Store) Option { return func(d *Deps) { d.SecretStore = s } }

// WithDocs gives the node the documentation the binary ships, at its
// repository paths (the docs package's FS, which only the binary's main
// imports): the console module's read_guide serves docs/scripting.md from
// it, and the CLI's arbor docs reads it from the same option.
func WithDocs(fsys fs.FS) Option { return func(d *Deps) { d.Docs = fsys } }

// WithClock replaces the system clock (tests never sleep).
func WithClock(c domain.Clock) Option { return func(d *Deps) { d.Clock = c } }

// WithTimers replaces the timers of the root's own waits: pause, the
// wait of the fleet key's boot service before it ensures the key again
// after a store failure (fleetKeyRetry) and of the secret chain's watch
// before it starts again (secrets.Chain.Watch), and the shutdown's grace
// (App.Run: shutdownGrace, ten seconds). It covers no other wait:
// the model calls' and the loop's timers (behavior.go) and the
// runtime's stay their own. nil = SystemTimers.
func WithTimers(t runtime.TimerSource) Option { return func(d *Deps) { d.Timers = t } }

// WithRuntimeTimers replaces the timers the node's own loops arm on (the
// claim poll, the lease renewal, the sweeper and the pump's re-pump, the
// reflect loop unless WithReflectTimers names its own, the turn watchdog,
// a resident's linger and hold, the node's cancellable timers, the reopen
// backoff of a lost store watch: runtime.Deps.Timers). It is the tests'
// seam (arbortest.WithFakeRuntimeTimers); a real node never sets it, and
// nil is the runtime's real timers.
func WithRuntimeTimers(t runtime.TimerSource) Option {
	return func(d *Deps) { d.RuntimeTimers = t }
}

// WithPriorCheck hands every turn's Activation.Prior, with the store's own
// steps of that epoch, to check (runtime.Deps.CheckPrior): an error withholds
// the prior, and the turn walks its ledger. It is the tests' seam
// (arbortest's prior hook); a real node never sets it.
func WithPriorCheck(check func(ctx context.Context, given, stored []domain.TurnStep) error) Option {
	return func(d *Deps) { d.CheckPrior = check }
}

// WithUnregisteredInTurn tells f of a resident that left the node's table
// with its turn still running (runtime.Deps.UnregisteredInTurn), which no
// path does; the node logs it at Error either way. It is the tests' seam
// (arbortest fails the test on it); a real node never sets it.
func WithUnregisteredInTurn(f func(agentID string)) Option {
	return func(d *Deps) { d.UnregisteredInTurn = f }
}

// WithCallTimers replaces the timers a model call is watched on (its
// heartbeat to the turn and its deadline, and the gateway's waits), which
// are the runtime's (WithRuntimeTimers) when only those are given. A test's
// seam (arbortest.WithFakeRuntimeTimers hands the loop the same fake timers,
// counting the arms, so a step can wait for the heartbeat); a real node
// never sets it.
func WithCallTimers(t loop.Timers) Option {
	return func(d *Deps) { d.CallTimers = t }
}

// WithReflectTimers replaces the timer the node's reflect loop alone arms
// its tick on (the reflection, the tunables read and the metrics sampled
// every ReflectInterval). It is the tests' seam (arbortest fires it by an
// explicit call); a real node never sets it, and nil arms the loop on the
// runtime's own timers as every other loop is.
func WithReflectTimers(t runtime.TimerSource) Option {
	return func(d *Deps) { d.ReflectTimers = t }
}

// WithIDs replaces the UUID generator.
func WithIDs(g domain.IDGen) Option { return func(d *Deps) { d.IDs = g } }

// WithPlacer replaces the placer (docs/2026-11-07-design-placement.md): the function
// of the app and the partition whose answer places a new session and
// prefixes its id (domain.PlacedID). The default places by app
// (domain.PlaceByApp). A deployment chooses it at boot and never changes
// it: its answer is written into every session id.
func WithPlacer(p domain.Placer) Option { return func(d *Deps) { d.Placer = p } }

// WithTelemetry brings an already configured telemetry set (a test's
// in-memory exporter, a shared tracer provider).
func WithTelemetry(t *telemetry.Telemetry) Option { return func(d *Deps) { d.Telemetry = t } }

// WithProviders replaces the model provider registry: a company gateway, a
// provider the framework does not ship, a fake for tests.
func WithProviders(r *providers.Registry) Option { return func(d *Deps) { d.Providers = r } }

// WithSecretResolver replaces how a settings "secret:<ref>" value resolves
// at use (a model config's api_key or a header): another secret
// store (a test's fake; Vault, SSM, a secret manager) in place of the env-backed
// default, secrets.Env (docs/tasks.md §8a). Applied to the provider
// registry whether it is the default one or a WithProviders of the
// caller's own. Arbor guarantees no app reference equal to the root key's
// (--master-key-ref, or the convention secret:env/root) reaches it
// (domain.NamesRootKey); it does not model the resolver's aliases. A
// resolver that can reach the same secret under another name (a versioned
// path, a parent path) must not be given the root key: use WithCipher, or a
// root key in the node's environment, which no app reference reads.
func WithSecretResolver(r domain.SecretResolver) Option { return func(d *Deps) { d.Secrets = r } }

// WithCipher replaces what seals a value at rest under its scope's key
// (docs/configuration-model.md §7, the second seam): a deployment's own
// library, wired in its own Go main as a custom placer is. The secret
// plane stores every value through it; when it implements
// domain.Destroyer, an erase destroys the scope's key through it. Default:
// the envelope cipher of the key hierarchy when the node has a root key
// (--master-key-ref), else domain.IdentityCipher (in clear, with a warning
// at boot).
func WithCipher(c domain.Cipher) Option { return func(d *Deps) { d.Cipher = c } }

// WithHTTPTransport sends the node's outbound HTTP through rt instead of
// the default guarded transport (a test's fake, an egress proxy):
// arbor:http's calls and the outbound target's webhooks alike, one egress
// policy for what the node sends out. The address guard still checks
// every request's resolved address first.
func WithHTTPTransport(rt http.RoundTripper) Option { return func(d *Deps) { d.HTTPTransport = rt } }

// WithHTTPResolver resolves the hosts of the node's outbound HTTP
// (arbor:http's, the webhooks') for the address guard
// (net.DefaultResolver when not given).
func WithHTTPResolver(r httpmod.Resolver) Option { return func(d *Deps) { d.HTTPResolver = r } }

// WithOutboundStore is the outbound module's store (outbound_module.go)
// in place of the one beside the kernel's tables (OutboundStore): a test's
// in-memory store it shares across a restart, or provokes failures on.
func WithOutboundStore(s outmod.Store) Option { return func(d *Deps) { d.OutboundStore = s } }

// WithSchedulesStore is the schedules module's store (schedules_module.go)
// in place of the one beside the kernel's tables (SchedulesStore): a
// test's in-memory store with its failure modes.
func WithSchedulesStore(s schedmod.Store) Option { return func(d *Deps) { d.SchedulesStore = s } }

// WithQualityStore is the quality module's store (quality_module.go) in place of
// the one beside the kernel's tables (QualityStore): a test's in-memory store
// with its failure modes.
func WithQualityStore(s qualitymod.Store) Option { return func(d *Deps) { d.QualityStore = s } }

// WithCodingStore is the coding module's store (coding_module.go) in place
// of the one beside the kernel's tables (CodingStore): a test's in-memory
// store with its failure modes.
func WithCodingStore(s codingmod.Store) Option { return func(d *Deps) { d.CodingStore = s } }

// WithCodingBrowser is the coding module's browser runtime in place of the
// one --coding-browser names (a test's, which runs no browser).
func WithCodingBrowser(b codingmod.Browser) Option { return func(d *Deps) { d.CodingBrowser = b } }

// CodingHosts is what a test gives the coding module so it can place a
// workspace on a host: the backends' provisioners, the token a host takes at
// a generation (with its SHA-256, hex) and how long a host may take to
// become ready (0: the module's default).
type CodingHosts struct {
	Provisioners      map[string]provision.Provisioner
	HostToken         func(ctx context.Context, workspaceID string, generation int) (token, tokenSHA256 string, err error)
	ProvisionDeadline time.Duration
	// Signers are the signers of the hosts whose Access names one, by kind
	// (provision.SignByBackend): the node's own, never an application's. A host
	// whose kind has none here is refused before a request is sent.
	Signers map[provision.SignerKind]provision.Signer
	// After is the coding module's own loop wait (its sweep of the hosts, its watcher, its prune; the engine's deadlines keep the wall's): a test that makes each pass itself, beside an
	// injected clock, gives one that never fires, so that no pass lands between its moves and its reads (docs/flakes.md, "a real timer beside
	// an injected clock"). Nil: the wall's time.After, as a served node's.
	After func(time.Duration) <-chan time.Time
}

// WithCodingHosts is a test seam: it gives the coding module hosts to place
// workspaces on. No configuration selects a workspace on a host yet; the
// production wiring comes with the slice that turns remote workspaces on.
func WithCodingHosts(h CodingHosts) Option { return func(d *Deps) { d.CodingHosts = &h } }

// WithModuleAfter is the wait of the schedules, quality, connections and outbound modules' own loops (their polls, their sweeps, their
// stream waits) in place of the wall's time.After: the tests' seam, as WithCodingAfter is the coding module's (arbortest gives every node one
// that never fires; a test that wants a pass calls it: Pass, Kick, Sweep). A run's replays in the quality host keep the wall's, since
// they run on it. A real node never sets it.
func WithModuleAfter(after func(time.Duration) <-chan time.Time) Option {
	return func(d *Deps) { d.ModuleAfter = after }
}

// WithCodingAfter is the coding module's own wait (its sweep of the hosts, its watcher, its prune, its orphan look) in place of the
// wall's time.After: the tests' seam, as WithRuntimeTimers is the runtime's (arbortest gives every node one that never fires, so that no
// pass of the module lands beside an injected clock; docs/flakes.md, "a real timer beside an injected clock"). A real node never sets it.
// CodingHosts.After, when set, wins.
func WithCodingAfter(after func(time.Duration) <-chan time.Time) Option {
	return func(d *Deps) { d.CodingAfter = after }
}

// WithConnectionsStore is the connections module's store
// (connections_module.go) in place of the one beside the kernel's tables
// (ConnectionsStore): a test's in-memory store with its failure modes.
func WithConnectionsStore(s connmod.Store) Option { return func(d *Deps) { d.ConnectionsStore = s } }

// WithConnectionsTransport carries the connections module's calls to a
// provider's token and revocation endpoints: a test's fake provider.
func WithConnectionsTransport(rt http.RoundTripper) Option {
	return func(d *Deps) { d.ConnectionsTransport = rt }
}

// WithMCPTransport carries the tools file's MCP servers' calls (their
// streamable HTTP) through rt: a test's in-process server.
func WithMCPTransport(rt http.RoundTripper) Option {
	return func(d *Deps) { d.MCPTransport = rt }
}

// WithNodeAPI wraps what arbor:node calls (the node's use cases,
// docs/2026-10-11-design-node.md): a test counts the calls through it, a decorator may
// audit them. The policy is checked before the wrapped Node is reached.
func WithNodeAPI(wrap func(nodemod.Node) nodemod.Node) Option {
	return func(d *Deps) { d.NodeAPI = wrap }
}

// WithPricer asks p for a model call's price before the live sheet and the
// built-in rates (a config system, a contract's rates).
func WithPricer(p price.Pricer) Option { return func(d *Deps) { d.Pricer = p } }

// WithToolPricer is WithPricer for tool calls that did not report their cost.
func WithToolPricer(p price.ToolPricer) Option { return func(d *Deps) { d.ToolPricer = p } }

// WithToolSource offers another source of tools beside the tools file's
// registry (a company registry, an in-process toolkit).
func WithToolSource(src loop.ToolSource) Option {
	return func(d *Deps) { d.ToolSources = append(d.ToolSources, src) }
}

// WithToolSearcher replaces how tool_search ranks an agent's tools under
// progressive loading (tools.Lexical by default): embeddings over the
// descriptions, a company registry's own search.
func WithToolSearcher(s domain.ToolSearcher) Option { return func(d *Deps) { d.ToolSearcher = s } }

// WithExchangeSink gives another sink a copy of every model call as made
// (domain.Exchange): a company's own trace store. It runs after
// the artifact record, so it sees the record's Ref.
func WithExchangeSink(s domain.ExchangeSink) Option {
	return func(d *Deps) {
		if s != nil {
			d.ExchangeSinks = append(d.ExchangeSinks, s)
		}
	}
}

// WithAuthenticator adds a to the chain Config.Auth names
// (docs/2026-11-11-design-identity.md §2.5): after users, before jwt and local, in the
// order given; the node advertises it as custom and the custom tier. It
// may not produce the reserved audiences (service among them), which only
// the node's own authenticators answer: the chain refuses such an identity
// as internal.authenticator. A composer that wants only its own names
// --auth none and adds it.
func WithAuthenticator(a domain.Authenticator) Option {
	return func(d *Deps) {
		if a != nil {
			d.Authenticators = append(d.Authenticators, a)
		}
	}
}

// WithAuthorizer replaces how coarse scopes are decided from an identity
// (auth.ScopeTable by default).
func WithAuthorizer(z httpapi.Authorizer) Option {
	return func(d *Deps) {
		if z != nil {
			d.Authorizer = z
		}
	}
}

// WithTunables brings the fleet's settings store (a test's, or a
// config or feature-flag system); a store that is not Writable is static.
func WithTunables(t domain.Tunables) Option { return func(d *Deps) { d.Tunables = t } }

// WithBookFloor sets the floor on how often a session's activity book is
// assembled again (usecase.BookFloor; default usecase.DefaultBookFloor).
// The zero BookFloor is off: every new head assembles at once, as the
// test harness runs (its clock is moved by the test, not by work).
func WithBookFloor(f usecase.BookFloor) Option { return func(d *Deps) { d.BookFloor = &f } }

// WithBooksBudget sets how many bytes of activity books a node keeps (their
// estimates' sum, usecase.ActivityBooks); zero or less is
// usecase.DefaultBooksBudget, 256 MB. There is no unbounded setting.
func WithBooksBudget(n int64) Option { return func(d *Deps) { d.BooksBudget = n } }

// WithTSCDirs replaces the directories every build on the node looks in
// for tsc after the app's and the SDK's node_modules (the default,
// build.DefaultBinDirs, is PATH's then Homebrew's); the boot's own search
// (the reflection's typecheck) looks in them too. A test hands one with no
// tsc to run a node that cannot type-check.
func WithTSCDirs(f func() []string) Option { return func(d *Deps) { d.TSCDirs = f } }

// WithInstall says how the node was installed (build.Install), which fits
// the remedy a missing tsc is met with (the start log, a build's skipped
// check, arbor dev watch's line); without it the node reads its own process
// (install.go). A test hands one so none depends on where its binary lives.
func WithInstall(k build.Install) Option { return func(d *Deps) { d.Install = &k } }

// WithDescriber replaces how the node says what it runs (its build and
// platform) on its fleet reflection.
func WithDescriber(f Describer) Option { return func(d *Deps) { d.Describe = f } }

// WithCapability adds a feature to GET /v1/capabilities, with the
// coarse scope that uses it ("" = anyone), so the UI can wire a panel for
// it without the core knowing the feature.
func WithCapability(c domain.Capability) Option {
	return func(d *Deps) {
		if c.Name != "" {
			d.Capabilities = append(d.Capabilities, c)
		}
	}
}

// WithEnvLookup replaces how the node reads its process environment (the
// tests' seam, as WithClock is: a counting lookup proves what was never
// read). Only the node's own reads and secrets.Env, bound by the operator's
// list (Config.EnvRefs), call it.
func WithEnvLookup(f func(name string) (string, bool)) Option {
	return func(d *Deps) { d.EnvLookup = f }
}

// WithAWSFederation replaces the AWS configuration the aws_web_identity
// credential kind signs with, and the STS endpoint it calls (a test's
// stand-in; the endpoint must not be the global one). A node never sets it.
func WithAWSFederation(load awsfed.Loader, endpoint string) Option {
	return func(d *Deps) { d.AWSConfig, d.STSEndpoint = load, endpoint }
}

// WithDevEnvRefs lists the variables a --dev node lets an app's reference
// read when --env-refs is empty: what its .env files filled (cli.Main).
// The node's own variables are dropped from it (domain.NodeEnvNames).
func WithDevEnvRefs(names []string) Option {
	return func(d *Deps) { d.DevEnvRefs = append([]string(nil), names...) }
}
