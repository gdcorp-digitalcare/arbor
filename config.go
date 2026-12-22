// Package app composes domain use cases with concrete implementations. It is
// the only package that knows about every other package.
package arbor

import (
	"io"
	"net/url"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// Config is the process configuration, populated from flags and environment
// by the CLI.
type Config struct {
	ServiceName  string
	NodeID       string
	Project      string // the project this node serves (dev watch sets it): X-Arbor-Project on every response; empty names none and is never checked
	Listen       string // node HTTP listen address
	UIDev        string // a Vite dev server to proxy the console (/ui/) to instead of the embedded build (development)
	TLSCert      string // PEM certificate for the listener; with TLSKey turns TLS on (default: certs/localhost.pem when present)
	TLSKey       string // PEM private key
	InsecureHTTP bool   // allow plain HTTP on a non-loopback listen address
	// TLS selects how the listener is set up (docs/model.md §16 "TLS"):
	// "auto" generates and maintains a local CA and server certificate
	// under <data-dir>/tls/ (localtls.go), printing a one-time trust
	// command; "off" allows plain HTTP off loopback only together with
	// InsecureHTTP; empty is today's behavior (TLSCert/TLSKey, the certs/
	// mkcert default, or the loopback/InsecureHTTP guard).
	TLS string
	// TLSSAN is extra Subject Alternative Names (DNS names or IP
	// literals) a --tls auto server certificate must cover, beyond
	// localhost/127.0.0.1/::1/the hostname/the machine's non-loopback
	// interface IPs.
	TLSSAN       []string
	Secret       string // HS256 secret for tokens
	PostgresURL  string
	RedisAddr    string
	OTLPEndpoint string
	// Store selects the CoordinationStore (model.md §16): "memory",
	// "sqlite" (arbor.db under DataDir), "sqlite:<path>", or a postgres://
	// URL. Empty means PostgresURL, the cluster profile's default.
	Store string
	// RedisReaders is the size of the connection pool blocking reads use on a
	// Redis ephemeral store (--redis-readers): one connection for each tail
	// the node has open, apart from the commands' pool so a command never
	// waits behind one. 0 is DefaultRedisReaders; negative is refused.
	RedisReaders int
	// Ephemeral selects the EphemeralStore: "memory" or "redis:<addr>".
	// Empty means Redis beside Postgres and memory beside anything else.
	Ephemeral string
	// DataDir is where the local profile keeps state: arbor.db and
	// artifacts/. Empty means ~/.arbor when something needs it.
	DataDir string
	// InMemory is --store memory --ephemeral memory: every store in-process,
	// nothing survives the process. Kept for tests and quick runs.
	InMemory    bool
	ArtifactDir string // local artifact root; empty = DataDir/artifacts when a DataDir is in play, else in-memory
	// Artifacts puts the blob store on S3 (store/s3): s3://bucket/prefix,
	// the credentials, region and an endpoint override (MinIO,
	// AWS_ENDPOINT_URL_S3 or AWS_ENDPOINT_URL) from the AWS environment.
	// Empty: ArtifactDir's rule. Both set is refused.
	Artifacts string
	// Apps are TypeScript app directories (the entry is app.ts) the node
	// builds at boot through the build use case and publishes as "latest"
	// when the hash differs (model.md §6: Arbor compiles; it never accepts
	// prebuilt code). A build error refuses the start.
	Apps     []string
	Settings []string // app settings files (YAML or JSON) put at boot, after the apps are built
	// AppSources are apps given as file trees rather than directories (a
	// go:embed of a bundle, such as the quality app's; apps.go): built at boot exactly as
	// Apps are (each --app directory maps onto one, AppDir), after them,
	// each with its own settings file put once every app is built.
	AppSources []AppSource
	LeaseTTL   time.Duration
	// Auth is the authenticator chain, in order, comma-separated: users
	// (managed identities, model.md §4 tier 2: invites, redeemed for
	// long-lived revocable tokens; always run first), jwt (Arbor's tokens),
	// local (the data dir's static token, and trusted callers on loopback
	// when Listen is loopback), none. Empty = jwt; the local profile's
	// commands default to local,jwt.
	Auth string
	// OperatorAudiences are the audiences the default authorizer treats as
	// operators: they hold sessions:read_all and admin:read on top of their
	// row (auth.ScopeTable; model.md §4 "Audiences are the authenticator's
	// vocabulary"). Nil = employee, service (auth.DefaultOperatorAudiences);
	// anonymous is refused.
	OperatorAudiences []domain.Audience
	// AudienceScopes are explicit audience → scope rows over the default
	// table (anonymous, customer: the user scopes; employee: + admin:read;
	// service: + admin:read, admin:write); an audience with no row holds
	// the user scopes. --audience-scopes dm=sessions:create+sessions:read.
	AudienceScopes map[domain.Audience][]string
	// IdentityIssuer is the outside identity issuer's file
	// (--identity-issuer, docs/2026-11-11-design-identity.md §4): YAML or JSON, read
	// and checked at boot (oidc.ParseConfig, Config.Check against the
	// operator audiences and the audience scopes; any failure refuses the
	// boot). Its tokens make participants. One issuer per node; "" none,
	// and nothing about the node changes.
	IdentityIssuer string
	// IdentityClient is the principal the fleet signs as at the outside
	// issuer (service:<uuid>, docs/2026-11-11-design-identity.md §9.3): with
	// IdentityIssuer set, the node builds its token source (App.TokenSource)
	// over the fleet's key in the secret plane. "" builds none. Its flag,
	// --identity-client, is enrolment's (ID7); tests set it directly.
	IdentityClient string
	// IdentityTokenTTL is how long a managed identity's token lives (0 =
	// 365 days); revocation, not expiry, is how one normally ends.
	IdentityTokenTTL time.Duration
	// SetupOut is where Run prints the bootstrap setup URL when the chain
	// has users and no identity exists yet (the CLI's stderr); nil prints
	// nothing and mints nothing at start.
	SetupOut  io.Writer
	LogWriter io.Writer // text logs (nil = telemetry store only)
	Behavior  string    // script (default) | echo (a test double)
	// The node's model flags are the base layer of every agent's model
	// policy (docs/model.md §6): settings and bundles refine them, and an
	// agent that pins nothing runs on exactly these.
	Model            string        // model name
	ModelBaseURL     string        // API base URL
	ModelAPIKey      string        // optional key
	ModelAPI         string        // responses (default) | chat | anthropic, or an API a WithProviders registry adds
	ModelIdleTimeout time.Duration // the base model's idle timeout: no event from the provider for this long fails an attempt over (0 = the policy default, 3m)
	// ModelHeaders are sent with every request to the base model's endpoint,
	// the same as an app's settings `model.headers` (domain.ModelConfig):
	// gateways authenticate with them (Cloudflare AI Gateway:
	// cf-aig-gateway-id). A value may name a "${VAR}" reference, resolved at
	// provider construction (secrets.ResolveRef), never earlier, and the
	// call-context placeholders {app} and {partition}, substituted per
	// call (secrets.ResolveTemplate). An
	// app's own model.headers merge over these key by key
	// (domain.ModelConfig.Merge); an app with no model block inherits them
	// as given.
	ModelHeaders map[string]string
	// Tools is the node's tool sources file (ToolsFile): MCP servers a
	// bundle's selectors resolve against. Empty = built-ins and bundle tools only.
	Tools string
	// DemoTools offers the demo tools (echo, wait) to every agent. They
	// exist for demos and failover tests; a real model wastes calls on them.
	DemoTools bool
	// HTTPAllow is what arbor:http may reach beyond the public internet
	// over https (docs/2026-10-10-design-http.md §4): CIDRs and host:port pairs, a
	// private network or a development server. The node's own address
	// stays refused.
	HTTPAllow []string
	// PublicURL is the node's base URL as the outside reaches it
	// (https://agents.example.com): what an Agent2Agent card names as its
	// interface's URL. Empty: the request's own scheme and host.
	PublicURL string
	// EnvName is the environment's name as the console's views carry it on
	// every head (`--env-name`; WithEnvironmentName sets it on Deps and
	// wins). Empty: the views carry none and the console names the
	// environment by its host.
	EnvName string
	// TraceURLTemplate is the trace tool the node's spans are exported to,
	// as a link with {trace_id} where a trace's id goes
	// (`--trace-url-template`, ARBOR_TRACE_URL_TEMPLATE): view/diagnostics'
	// exporter and each turn's trace_url. Empty: the views name none.
	TraceURLTemplate string
	// CORSOrigins are the origins a browser app on another origin may call
	// the API from (httpapi/cors.go; --cors-origins, ARBOR_CORS_ORIGINS,
	// arbor.yaml's dev.cors): origins (https://app.example.com), or "*"
	// on a development node only. Empty: none, but the console's own.
	CORSOrigins []string
	// SecretGrace is how long a rotated secret's previous value stays
	// readable (--secret-grace; 0 = secrets.DefaultGrace, five minutes);
	// SecretCacheTTL how long a node serves a secret it read before it
	// reads the record's version again (0 = secrets.DefaultCacheTTL).
	SecretGrace    time.Duration
	SecretCacheTTL time.Duration
	// MasterKeyRef names the environment's root key, the one value from
	// outside the secret plane (--master-key-ref: "secret:<ref>" or
	// "${NAME}", resolved by the node's environment or what
	// WithSecretResolver wired, never by the plane itself): 32 bytes,
	// base64. Empty: "secret:env/root" by convention, and when that does
	// not resolve the node stores secrets in clear (domain.IdentityCipher)
	// and warns at boot. A WithCipher replaces it all.
	MasterKeyRef string
	// EnvRefs lists the process variables an app's reference may read
	// ("${NAME}" in a configuration value, or a "secret:NAME" no secret
	// record answers): exact names and PREFIX_* patterns, comma-separated
	// (--env-refs, env ARBOR_ENV_REFS). Empty lists none; a node under
	// --dev lists the variables its .env files filled (WithDevEnvRefs). The
	// node's own variables (domain.NodeEnvNames: ARBOR_*, the master key's,
	// the cloud credentials') are never readable, and a list that names or
	// covers one is refused at boot.
	EnvRefs string
	// CredentialSources is the operator's file of credential sources
	// (--credential-sources, env ARBOR_CREDENTIAL_SOURCES;
	// docs/2026-12-20-design-credential-sources.md): YAML or JSON,
	// {sources: {<name>: {kind, hosts, apps, ...}}}, read and checked at boot
	// (a bad file refuses the boot) and again on SIGHUP (a bad file keeps the
	// sources there). A model header in an app's settings names a source
	// here as ${credential:<name>}; the sources are never a setting. The file
	// is configuration, not a secret store: no token or password belongs in it.
	CredentialSources string
	// CredentialExecDir is the one directory the node's exec credential
	// sources may run a command from (--credential-exec-dir, env
	// ARBOR_CREDENTIAL_EXEC_DIR; docs/2026-12-20-design-credential-sources.md): a
	// source of kind exec names an absolute command whose path, symlinks
	// resolved, is inside it. Empty: the kind is refused where it is written
	// and where it is used, since a setting alone never runs a program.
	CredentialExecDir string
	// HTTPMaxTimeout bounds one outbound call (0 = 60s);
	// HTTPMaxResponseBytes and HTTPMaxRequestBytes its bodies (0 = 5 MiB
	// and 1 MiB).
	HTTPMaxTimeout       time.Duration
	HTTPMaxResponseBytes int64
	HTTPMaxRequestBytes  int64
	// CodingHome is where the coding module keeps its mirrors and clones
	// (--coding-home; empty: ~/.arbor/coding, or a temporary directory on
	// an in-memory node). CodingRoots are the directories a local
	// workspace may name (--coding-roots; none: a local workspace is
	// refused). CodingQuota bounds one clone's bytes (--coding-quota; 0:
	// 2 GiB). docs/2026-11-09-design-coding-tools.md §1.
	CodingHome  string
	CodingRoots []string
	CodingQuota int64
	// CodingSandbox are the sandbox strategies an environment's
	// coding.sandbox may choose (--coding-sandbox: seatbelt, bubblewrap,
	// none; empty: seatbelt and bubblewrap, never none). CodingHelper is
	// the argv of bubblewrap's helper (the arbor binary and
	// sandbox.HelperArg; the binary sets it; empty: a bubblewrap command
	// has no network).
	CodingSandbox []string
	CodingHelper  []string
	// CodingMaxTimeout and CodingMaxOutput are the node's ceilings over a
	// command's timeout and the characters returned inline
	// (--coding-max-timeout, --coding-max-output; 0: 10 minutes, and
	// coding.shell.output_chars as the environment sets it).
	CodingMaxTimeout time.Duration
	CodingMaxOutput  int
	// The Docker backend of workspaces on a host (docs/2026-12-15-design-remote-workspaces.md
	// §4; the environment's setting coding.workspace.provisioner: docker chooses it, a
	// node that was given none refuses). CodingDockerImage is the Workspace image the
	// hosts run (--coding-docker-image; empty: the node has no Docker backend, and
	// nothing of the remote path runs), CodingDockerSeccomp the path of that
	// deployment's bwrap-seccomp.json (--coding-docker-seccomp), CodingDockerScope
	// what the node labels its hosts with so nodes that share a Docker daemon never
	// touch each other's (--coding-docker-scope; "": arbor). Docker is reached
	// through the environment the node runs in (DOCKER_HOST), on the node's own
	// machine, and the image is never pulled.
	CodingDockerImage   string
	CodingDockerSeccomp string
	CodingDockerScope   string
	// The AgentCore backend of workspaces on a host (docs/agentcore-workspaces.md; the
	// environment's setting coding.workspace.provisioner: agentcore chooses it). A host is a
	// session of a runtime the operator made in their AWS account, reached over SigV4 with the
	// node's own credentials (the AWS SDK's default chain: never a setting, never stored).
	// CodingAgentCoreRegion is the region of the runtimes (--coding-agentcore-region);
	// CodingAgentCoreRuntimes name a runtime per size, each "name=<short name>,arn=<runtime ARN>,cpus=N,memory_mib=N"
	// (--coding-agentcore-runtime, repeatable), a host being made in the smallest that fits;
	// CodingAgentCoreScope labels this node's hosts (--coding-agentcore-scope; "": arbor); the
	// last two say the runtimes' own maximum lifetime and idle timeout, which the node's idle stop
	// and recycle are arithmetic over (--coding-agentcore-max-lifetime, --coding-agentcore-idle-timeout;
	// 0: AgentCore's documented defaults, 8h and 15m). With none of these set the node has no
	// AgentCore backend.
	CodingAgentCoreRegion      string
	CodingAgentCoreRuntimes    []string
	CodingAgentCoreScope       string
	CodingAgentCoreMaxLifetime time.Duration
	CodingAgentCoreIdleTimeout time.Duration
	// CodingHost* are what a workspace on a host is bounded and timed by, the
	// operator's about the machine and never an environment's setting
	// (--coding-host-*; 0: the module's default, which is also each flag's default
	// value): the ceilings over coding.workspace.host (cores, MiB, processes),
	// how long a host may take to be ready, how often the node looks at hosts that
	// need a move, how often it reads the processes of a workspace that holds a wait
	// or a running process, how long a host idles before it is saved and stopped
	// (negative: never), how often it looks for hosts no workspace claims and how
	// long a host must have been there to be destroyed as one.
	CodingHostMaxCPUs      float64
	CodingHostMaxMemoryMiB int64
	CodingHostMaxPIDs      int64
	CodingHostDeadline     time.Duration
	CodingHostReconcile    time.Duration
	CodingHostPoll         time.Duration
	CodingHostIdleStop     time.Duration
	CodingHostOrphanEvery  time.Duration
	CodingHostOrphanGrace  time.Duration
	// CodingHostAllowDevBuild lets a host whose daemon is a build with no release
	// version (dev, dryrun-<commit>) open (--coding-host-allow-dev-build): for a
	// development node. By default a host whose daemon is not the Workspace version
	// this node links is refused and lost.
	CodingHostAllowDevBuild bool
	// CodingBrowser is the workspaces' browser runtime (--coding-browser):
	// the command that runs playwright-mcp, the Node.js runtime and its
	// cli.js ("node /opt/pw/node_modules/@playwright/mcp/cli.js"); empty:
	// none, and every browser operation is unavailable.browser.
	CodingBrowser string
	// Exchanges records every model call as made (domain.Exchange): the
	// request sent and the response, as an artifact of the call's session,
	// its ref on the step's cost record. "artifacts" (the default when
	// empty) | "off". Sinks added with WithExchangeSink get a copy
	// either way.
	Exchanges string
	// ExchangesOTel is what each model call's span carries under the
	// OpenTelemetry GenAI conventions, for the OTLP exporter (Langfuse's
	// OTel endpoint is how Langfuse is reached, or any backend): "metadata" (the default when empty:
	// model, parameters, usage, cost, finish, error; no prompt text) |
	// "content" (adds the instructions, input and output messages, each
	// cut to a cap) | "off". Independent of Exchanges. Wired into
	// loop.Config.ExchangesOTel via ExchangesOTelMode.
	ExchangesOTel string
	// Dev enables what only a development or test node may do: editing
	// working memory and notes from the UI, and forking a session
	// (POST /v1/apps/{app}/sessions/{id}/fork, model.md §20). Never on in production.
	Dev bool
	// NodeEvents is the node's rolling window of what it did (claims,
	// holds, turns, hibernations, coalesced poll ticks: domain.NodeEvent),
	// read at GET /v1/admin/nodes/{id}/events. "stream" (the default when
	// empty) writes it to the ephemeral store; "off" writes nothing.
	NodeEvents string
	// NodeEventsMaxLen and NodeEventsTTL bound the window: entries kept
	// (0 = DefaultNodeEventsMaxLen, 500) and how long the window outlives
	// its last write (0 = DefaultNodeEventsTTL, 1h).
	NodeEventsMaxLen int
	NodeEventsTTL    time.Duration
	// TraceStore is where the node's trace read reads (docs/
	// 2026-11-10-design-telemetry-read.md §4): "memory" (this node's in-memory store
	// alone), "redis" (the fleet's shared store on the ephemeral store, every
	// node's turns readable from any node), or empty: redis where the
	// ephemeral store is Redis, memory otherwise.
	TraceStore string
	// TraceRedis is the address of a Redis or Valkey instance for the
	// fleet's trace store alone (--trace-redis; seeds comma-separated, an
	// optional redis: prefix): traces then neither fill nor evict the
	// kernel's ephemeral instance. Empty: the trace store shares it, and
	// the boot warns. Metric series stay on the ephemeral store.
	TraceRedis string
	// TraceRetention is how long the shared trace store keeps a trace, a
	// session's index and its logs after their last write (0 =
	// fleet.DefaultTraceRetention, 6h).
	TraceRetention time.Duration
	// TraceStoreContent keeps a model call's content attributes
	// (telemetry.ContentAttributes, stamped by ExchangesOTel "content") in
	// the fleet's shared trace store; false (the default) drops them at its
	// write, since the data rules keep personal data out of shared
	// telemetry. The node's own memory and the OTLP exporter keep them
	// either way.
	TraceStoreContent bool
	// TraceStoreDetail keeps every span in the fleet's shared trace store;
	// false (the default) keeps what a person reads a trace for
	// (telemetry.TraceFilter: a request's span only when it answered an
	// error to an authenticated caller, a store call's only when it failed
	// or was slow, the dropped calls counted on their parent). The node's
	// own memory and the OTLP exporter keep every span either way.
	TraceStoreDetail bool
	// Tunables is the fleet's settings store (model.md §16): "fleet" (the
	// default when empty) keeps operator-set knobs in the ephemeral store,
	// read by every node each reflect interval; "static" takes no writes
	// and every node runs its flags.
	Tunables string
	// SDK is the @arbor/sdk package (its directory or src/index.ts) every
	// build on this node (Apps at boot, POST /v1/admin/build) resolves
	// imports against. Empty = sdk/src/index.ts found upward from the
	// working directory, if any, else the copy of the SDK sources embedded
	// in the binary (sdk.go), so a binary run outside a checkout still builds.
	SDK string
}

// TraceURL reads TraceURLTemplate: empty is none; otherwise an absolute
// http(s) URL holding {trace_id}, else req.invalid.
func (c Config) TraceURL() (string, error) {
	tpl := strings.TrimSpace(c.TraceURLTemplate)
	if tpl == "" {
		return "", nil
	}
	u, err := url.Parse(strings.ReplaceAll(tpl, usecase.TraceIDPlaceholder, "x"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || !strings.Contains(tpl, usecase.TraceIDPlaceholder) {
		return "", domain.Invalid("bad trace url template",
			domain.FieldDetail("trace_url_template", "format", "an http(s) URL holding "+usecase.TraceIDPlaceholder))
	}
	return tpl, nil
}

// ExchangesOTelMode reads ExchangesOTel: empty is metadata, anything but
// content, metadata or off is req.invalid.
func (c Config) ExchangesOTelMode() (telemetry.GenAIMode, error) {
	m, err := telemetry.ParseGenAIMode(c.ExchangesOTel)
	if err != nil {
		return "", domain.Invalid("unknown exchanges-otel mode",
			domain.FieldDetail("exchanges_otel", "one_of", "content, metadata or off"))
	}
	return m, nil
}
