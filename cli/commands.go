package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/auth"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
	codingmod "github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/ui"
	"github.com/loaapp/workspace/engine/sandbox"
)

func jsonEncoder(w io.Writer) *json.Encoder {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc
}

// codeUnknownCommand is a word a group does not know as one of its
// commands.
const codeUnknownCommand = "req.invalid.command"

// refuseUnknownCommands makes every group of the tree under c (a command
// with subcommands and no run of its own, c itself among them) refuse a
// word that is not one of its commands: req.invalid.command, exit 2, with
// the group's usage on stderr beside the prose (the envelope alone under
// --json, which every group accepts for that). A group given no word
// prints its help and succeeds, as before. NewRoot applies it once to the
// whole tree.
func refuseUnknownCommands(c *cobra.Command) {
	for _, s := range c.Commands() {
		refuseUnknownCommands(s)
	}
	if !c.HasSubCommands() || c.Runnable() {
		return
	}
	var asJSON bool
	c.Flags().BoolVar(&asJSON, "json", false, "print a failure as the error envelope (JSON) on stderr")
	_ = c.Flags().MarkHidden("json")
	// The decision is the args check, which cobra runs before a group's
	// required persistent flags are checked; help is pflag.ErrHelp, which
	// cobra answers with the help and success. RunE only makes the group runnable, so the check runs.
	c.RunE = func(*cobra.Command, []string) error { return nil }
	c.Args = func(cmd *cobra.Command, args []string) error {
		if len(args) == 0 {
			return pflag.ErrHelp
		}
		return unknownCommand(cmd, args[0], asJSON)
	}
}

// unknownCommand is a group's refusal of word, which is not one of its
// commands: req.invalid.command naming the commands it has, the group's
// usage on stderr beside it unless asJSON.
func unknownCommand(cmd *cobra.Command, word string, asJSON bool) error {
	var names []string
	for _, s := range cmd.Commands() {
		if s.IsAvailableCommand() {
			names = append(names, s.Name())
		}
	}
	if !asJSON {
		fmt.Fprint(cmd.ErrOrStderr(), cmd.UsageString())
	}
	return domain.New(codeUnknownCommand, fmt.Sprintf("`%s` is not a command of `%s`; its commands: %s",
		word, cmd.CommandPath(), strings.Join(names, ", "))).WithDetails(domain.FieldDetail("command", "unknown", word))
}

// ---- node -----------------------------------------------------------------

func newNodeCmd(cfg *cliConfig) *cobra.Command {
	c := &cobra.Command{
		Use:   "node",
		Short: "Run a runtime node: claims agents, executes turns, serves the client edge",
		RunE: func(cmd *cobra.Command, _ []string) error {
			hdrs, err := parseModelHeaders(cfg.modelHeaderPairs)
			if err != nil {
				return err
			}
			cfg.ModelHeaders = hdrs
			if err := parseAudienceFlags(cfg); err != nil {
				return err
			}
			cfg.LogWriter = os.Stderr
			cfg.SetupOut = cmd.ErrOrStderr()
			a, err := cfg.newNode(cmd.Context(), cfg.bootConfig())
			if err != nil {
				return err
			}
			return a.Run(cmd.Context())
		},
	}
	c.Flags().StringVar(&cfg.Listen, "listen", envOr("ARBOR_LISTEN", ":8080"), "HTTP listen address")
	addUIDevFlag(c, cfg)
	addTLSFlags(c, cfg)
	c.Flags().StringVar(&cfg.NodeID, "node-id", envOr("ARBOR_NODE_ID", ""), "node id (default hostname-pid-random)")
	addAppFlags(c, cfg)
	c.Flags().StringVar(&cfg.ArtifactDir, "artifact-dir", envOr("ARBOR_ARTIFACT_DIR", ""), "local artifact directory (empty = in-memory)")
	addArtifactsFlag(c, cfg)
	addIdentityFlags(c, cfg)
	c.Flags().DurationVar(&cfg.LeaseTTL, "lease-ttl", 30*time.Second, "agent lease TTL")
	addNodeEventFlags(c, cfg)
	addModelFlags(c, cfg)
	return c
}

// addUIDevFlag registers --ui-dev (serve, node, dev watch): proxy the
// console to a Vite dev server instead of the embedded build.
func addUIDevFlag(c *cobra.Command, cfg *cliConfig) {
	c.Flags().StringVar(&cfg.UIDev, "ui-dev", envOr("ARBOR_UI_DEV", ""), "proxy the operator console ("+ui.Prefix+") to a Vite dev server (e.g. http://localhost:5173, serving "+ui.Prefix+") instead of the embedded build")
	addCORSFlag(c, cfg)
}

// addCORSFlag registers --cors-origins (serve, node, dev watch, beside
// --ui-dev): the origins a browser app may call the API from.
func addCORSFlag(c *cobra.Command, cfg *cliConfig) {
	c.Flags().StringSliceVar(&cfg.CORSOrigins, "cors-origins", envList("ARBOR_CORS_ORIGINS"), "origins a browser app on another origin may call the API from, e.g. https://app.example.com (comma-separated or repeated; env ARBOR_CORS_ORIGINS; arbor.yaml dev.cors); credentials are allowed for a listed origin; * allows any origin without credentials, on a --dev node only; none by default, the console's own origin always")
}

// addAppFlags are the boot-time app flags (node, serve): the TypeScript app
// directories the node builds from sources and publishes as latest, and the
// settings put after them. Arbor never takes prebuilt code (model.md §6).
func addAppFlags(c *cobra.Command, cfg *cliConfig) {
	c.Flags().StringArrayVar(&cfg.Apps, "app", envList("ARBOR_APPS"), "TypeScript app directory (entry app.ts) to build from sources and publish as latest at boot, when its hash changed (repeatable; env ARBOR_APPS, comma-separated); a build error refuses the start")
	c.Flags().StringArrayVar(&cfg.Settings, "settings", nil, "app settings file (YAML or JSON) to put at boot, after the apps are built (repeatable)")
	addBootAppFlags(c, cfg)
}

// envDuration is a duration environment variable (0 when unset or not a
// duration: arbor dev watch applies the variable itself and refuses a bad one).
// envInt is the integer in the environment variable key, 0 when it is unset
// or not one.
func envInt(key string) int {
	n, err := strconv.Atoi(strings.TrimSpace(os.Getenv(key)))
	if err != nil {
		return 0
	}
	return n
}

func envDuration(key string) time.Duration {
	d, err := time.ParseDuration(strings.TrimSpace(os.Getenv(key)))
	if err != nil {
		return 0
	}
	return d
}

// sandboxHelper is this binary as bubblewrap's helper inside a sandbox
// (sandbox.HelperArg, which Main serves first); nil when the binary's path
// is unknown.
func sandboxHelper() []string {
	exe, err := os.Executable()
	if err != nil {
		return nil
	}
	return []string{exe, sandbox.HelperArg}
}

// envList is a comma-separated environment variable as a list (nil when unset).
func envList(key string) []string {
	var out []string
	for _, v := range strings.Split(os.Getenv(key), ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// addNodeEventFlags are the node event window's flags (node, serve): the
// rolling window of claims, holds, turns and polls the node page shows.
func addNodeEventFlags(c *cobra.Command, cfg *cliConfig) {
	c.Flags().StringVar(&cfg.PublicURL, "public-url", envOr("ARBOR_PUBLIC_URL", ""), "the node's base URL as the outside reaches it (https://agents.example.com): what an Agent2Agent card names as its endpoint; empty: the request's own scheme and host")
	c.Flags().StringVar(&cfg.TraceURLTemplate, "trace-url-template", envOr("ARBOR_TRACE_URL_TEMPLATE", ""), "the trace tool the node's spans are exported to, a link with {trace_id} where a trace's id goes (https://traces.example.com/trace/{trace_id}): the console's Open in trace tool (env ARBOR_TRACE_URL_TEMPLATE); empty: none")
	c.Flags().StringVar(&cfg.EnvName, "env-name", envOr("ARBOR_ENV_NAME", ""), "the environment's name, carried on every console view's head and in the recipes' --env (env ARBOR_ENV_NAME); empty: the console names the environment by its host")
	c.Flags().StringVar(&cfg.NodeEvents, "node-events", envOr("ARBOR_NODE_EVENTS", "stream"), "the node's event window (GET /v1/admin/nodes/{id}/events): stream (a short rolling window in the ephemeral store) | off")
	c.Flags().IntVar(&cfg.NodeEventsMaxLen, "node-events-max", 0, "events the window keeps (0 = 500)")
	c.Flags().StringVar(&cfg.TraceStore, "trace-store", envOr("ARBOR_TRACE_STORE", ""), "where the node reads traces and session logs (env ARBOR_TRACE_STORE): memory (this node's own, in memory) | redis (the fleet's, in the ephemeral store: a turn another node ran reads from any node); empty: redis where --ephemeral is Redis, memory otherwise")
	c.Flags().DurationVar(&cfg.TraceRetention, "trace-retention", 0, "how long the fleet's trace store keeps a trace and a session's logs after their last write (0 = 6h)")
	c.Flags().StringVar(&cfg.TraceRedis, "trace-redis", envOr("ARBOR_TRACE_REDIS", ""), "the address of a Redis or Valkey instance for the fleet's trace store alone (env ARBOR_TRACE_REDIS; a cluster's seeds comma-separated): traces then cannot fill the kernel's ephemeral instance; give it maxmemory and maxmemory-policy allkeys-lru. Empty: the traces share the --ephemeral instance, and the node warns at boot")
	c.Flags().BoolVar(&cfg.TraceStoreContent, "trace-store-content", envOr("ARBOR_TRACE_STORE_CONTENT", "") == "1", "keep a model call's prompt and reply (what --exchanges-otel content puts on its span) in the fleet's shared trace store (env ARBOR_TRACE_STORE_CONTENT=1); off by default, since the data rules keep personal data out of shared telemetry: the store keeps the span's structure, and this node's memory and the OTLP exporter still carry the content")
	c.Flags().BoolVar(&cfg.TraceStoreDetail, "trace-store-detail", envOr("ARBOR_TRACE_STORE_DETAIL", "") == "1", "keep every span in the shared trace store, the HTTP requests and every store and ephemeral call of a turn (env ARBOR_TRACE_STORE_DETAIL=1; ST-9: about 76 KB and 8 keys a turn with it, the lone requests alone 45% of the store); off by default, the store keeps a request's span only when it answered an error to an authenticated caller and a store call's only when it failed or took 10 ms, the dropped calls counted on their parent; this node's memory and the OTLP exporter keep every span either way")
	c.Flags().DurationVar(&cfg.NodeEventsTTL, "node-events-ttl", 0, "how long the window outlives its last event (0 = 1h)")
	c.Flags().StringVar(&cfg.Tunables, "tunables", envOr("ARBOR_TUNABLES", "fleet"), "the fleet's settings store (GET/PUT /v1/admin/config): fleet (operator-set knobs in the ephemeral store, applied live) | static (every node runs its flags)")
}

// addModelFlags are the engine and base-model flags every command that
// hosts agents takes (node, run).
func addModelFlags(c *cobra.Command, cfg *cliConfig) {
	c.Flags().StringVar(&cfg.Behavior, "behavior", envOr("ARBOR_BEHAVIOR", "script"), "agent engine: script (bundles over the loop engine) | echo (a test double)")
	c.Flags().StringVar(&cfg.Model, "model", envOr("ARBOR_MODEL", "qwen3.8:27b"), "base model: the name every agent runs on unless settings or the bundle say otherwise")
	c.Flags().StringVar(&cfg.ModelBaseURL, "model-base-url", envOr("ARBOR_MODEL_BASE_URL", "http://localhost:11434/v1"), "base model: API base URL")
	c.Flags().StringVar(&cfg.ModelAPIKey, "model-api-key", envOr("ARBOR_MODEL_API_KEY", ""), "base model: API key (optional for local models)")
	c.Flags().StringVar(&cfg.ModelAPI, "model-api", envOr("ARBOR_MODEL_API", "responses"), "base model: the API the server speaks: responses | chat (llama.cpp, mlx_lm, older vLLM) | anthropic")
	c.Flags().DurationVar(&cfg.ModelIdleTimeout, "model-idle-timeout", envDuration("ARBOR_MODEL_IDLE_TIMEOUT"), "base model: idle timeout, no event from the provider for this long fails an attempt over (env ARBOR_MODEL_IDLE_TIMEOUT; 0 = the policy default, 3m; local models under load need minutes)")
	c.Flags().StringArrayVar(&cfg.modelHeaderPairs, "model-header", envList("ARBOR_MODEL_HEADERS"), "base model: extra HTTP header to send with every request, header=value (repeatable; env ARBOR_MODEL_HEADERS, comma-separated header=value pairs; a value may itself contain '=' after the first, and may name the calling app with {app} or the session's partition with {partition}, substituted per call: x-loa-app={app}); gateways such as Cloudflare AI Gateway authenticate with one (cf-aig-gateway-id). An app's own settings model.headers merge over these, key by key (\"\" removes one); these headers and --model-api-key reach only the base URL's own origin (scheme, host, port): a settings layer that points base_url elsewhere gets neither")
	c.Flags().StringVar(&cfg.Tools, "tools", envOr("ARBOR_TOOLS", ""), "tool sources file (YAML or JSON): MCP servers a bundle's selectors resolve against")
	c.Flags().StringSliceVar(&cfg.HTTPAllow, "http-allow", envList("ARBOR_HTTP_ALLOW"), "what arbor:http may reach beyond the public internet over https: CIDRs and host:port pairs (comma-separated or repeated; env ARBOR_HTTP_ALLOW), for a private network or a development server; the node's own address stays refused")
	c.Flags().DurationVar(&cfg.HTTPMaxTimeout, "http-max-timeout", 0, "the longest one arbor:http call may take (0 = 60s)")
	c.Flags().StringVar(&cfg.MasterKeyRef, "master-key-ref", envOr("ARBOR_MASTER_KEY_REF", ""), "the environment's root key, the one secret from outside the secret plane: a reference (secret:<ref>, ${NAME}) to 32 bytes of base64 (env ARBOR_MASTER_KEY_REF; empty: secret:env/root, and with none the node stores secrets in clear and warns)")
	c.Flags().StringVar(&cfg.EnvRefs, "env-refs", envOr("ARBOR_ENV_REFS", ""), "the process variables an app's reference may read, \"${NAME}\" in a setting or a \"secret:NAME\" no secret record answers: exact names and PREFIX_* patterns, comma-separated (env ARBOR_ENV_REFS); empty lists none, and under --dev the variables the .env files define; ARBOR_*, the --master-key-ref variable and AWS_*, GOOGLE_*, GCP_*, AZURE_* are the node's own and refused here, at boot. Prefer the secret plane (arbor admin secret set env/<name>)")
	c.Flags().StringVar(&cfg.CredentialSources, "credential-sources", envOr("ARBOR_CREDENTIAL_SOURCES", ""), "the credential sources file, YAML or JSON (env ARBOR_CREDENTIAL_SOURCES; docs/configuration-model.md §11): the tokens the node mints for a model gateway, each with its kind, the hosts (host or host:port, https) it may be sent to and the apps that may name it; an app's model header writes ${credential:<name>}. Read at boot (a bad file refuses the boot) and again on SIGHUP (a bad file keeps the previous sources). It is configuration, never a secret store: no token belongs in it; empty: none")
	c.Flags().StringVar(&cfg.CredentialExecDir, "credential-exec-dir", envOr("ARBOR_CREDENTIAL_EXEC_DIR", ""), "the one directory a credential source of kind exec may run a command from, an absolute path (env ARBOR_CREDENTIAL_EXEC_DIR; docs/configuration-model.md §11): the command's absolute path, symlinks resolved, must be inside it. Empty: the exec kind is refused where it is written and where it is used; a setting alone never runs a program")
	c.Flags().DurationVar(&cfg.SecretGrace, "secret-grace", envDuration("ARBOR_SECRET_GRACE"), "how long a rotated secret's previous value stays readable (env ARBOR_SECRET_GRACE; 0 = 5m)")
	c.Flags().Int64Var(&cfg.HTTPMaxResponseBytes, "http-max-response-bytes", 0, "the largest response body an arbor:http call reads (0 = 5 MiB)")
	c.Flags().Int64Var(&cfg.HTTPMaxRequestBytes, "http-max-request-bytes", 0, "the largest request body an arbor:http call sends (0 = 1 MiB)")
	c.Flags().StringVar(&cfg.CodingHome, "coding-home", envOr("ARBOR_CODING_HOME", ""), "where the coding module keeps its repositories' mirrors and the workspaces' clones (env ARBOR_CODING_HOME; empty: <data dir>/coding, and no workspaces on a node with no data dir)")
	c.Flags().StringSliceVar(&cfg.CodingRoots, "coding-roots", envList("ARBOR_CODING_ROOTS"), "the directories a local workspace (coding.workspace.local) may name, comma-separated or repeated (env ARBOR_CODING_ROOTS); none: a local workspace is refused. arbor run adds the project's own directory")
	c.Flags().Int64Var(&cfg.CodingQuota, "coding-quota", 0, "the bytes one workspace's clone may hold (0 = 2 GiB)")
	c.Flags().StringSliceVar(&cfg.CodingSandbox, "coding-sandbox", envList("ARBOR_CODING_SANDBOX"), "the sandbox strategies an environment's coding.sandbox may choose, comma-separated or repeated (env ARBOR_CODING_SANDBOX): seatbelt (macOS), bubblewrap (Linux), none (no isolation: list it for a dev box only; the node warns); empty: seatbelt and bubblewrap")
	c.Flags().DurationVar(&cfg.CodingMaxTimeout, "coding-max-timeout", 0, "the longest a workspace's command may run before its timeout (0 = 10m): the ceiling over coding.shell.max_timeout")
	c.Flags().IntVar(&cfg.CodingMaxOutput, "coding-max-output", 0, "the most characters of a command's output returned inline (0 = what coding.shell.output_chars says): the ceiling over it")
	c.Flags().StringVar(&cfg.CodingBrowser, "coding-browser", envOr("ARBOR_CODING_BROWSER", ""), "the workspaces' browser runtime (env ARBOR_CODING_BROWSER): the command that runs playwright-mcp, the Node.js runtime then its cli.js (\"node /opt/pw/node_modules/@playwright/mcp/cli.js\"); its browsers where PLAYWRIGHT_BROWSERS_PATH says; empty: no browser")
	c.Flags().StringVar(&cfg.CodingDockerImage, "coding-docker-image", envOr("ARBOR_CODING_DOCKER_IMAGE", ""), "the Workspace image the Docker backend runs a workspace's host from (env ARBOR_CODING_DOCKER_IMAGE; scripts/workspace-image.sh builds it from the Workspace version this binary links). Empty: the node has no Docker backend and every workspace is local. An environment's coding.workspace.provisioner: docker then puts its workspaces in containers of the Docker on this machine (DOCKER_HOST; never pulled, never another machine's); a node with no image refuses such an open")
	c.Flags().StringVar(&cfg.CodingDockerSeccomp, "coding-docker-seccomp", envOr("ARBOR_CODING_DOCKER_SECCOMP", ""), "the Workspace deployment's bwrap-seccomp.json, the profile the image's hosts run under (env ARBOR_CODING_DOCKER_SECCOMP; scripts/workspace-image.sh writes it); required with --coding-docker-image")
	c.Flags().StringVar(&cfg.CodingDockerScope, "coding-docker-scope", envOr("ARBOR_CODING_DOCKER_SCOPE", ""), "the label this node's hosts carry, so nodes that share a Docker daemon never list or destroy each other's (env ARBOR_CODING_DOCKER_SCOPE; empty: arbor)")
	c.Flags().StringVar(&cfg.CodingAgentCoreRegion, "coding-agentcore-region", envOr("ARBOR_CODING_AGENTCORE_REGION", ""), "the AWS region of the AgentCore runtimes a workspace's host is a session of (env ARBOR_CODING_AGENTCORE_REGION); required with --coding-agentcore-runtime. The node signs its requests with its own AWS credentials (the SDK's default chain), never a setting's. An environment's coding.workspace.provisioner: agentcore then puts its workspaces on those runtimes")
	c.Flags().StringArrayVar(&cfg.CodingAgentCoreRuntimes, "coding-agentcore-runtime", nil, "an AgentCore runtime and what a session of it has, \"name=<short name>,arn=<runtime ARN>,cpus=N,memory_mib=N\" (repeatable: one per size; a host is made in the smallest that fits). The runtime is made beforehand in the operator's account from the Workspace image (docs/agentcore-workspaces.md). Empty: the node has no AgentCore backend")
	c.Flags().StringVar(&cfg.CodingAgentCoreScope, "coding-agentcore-scope", envOr("ARBOR_CODING_AGENTCORE_SCOPE", ""), "the label this node's AgentCore hosts carry in their ids, so nodes that share an account never touch each other's (env ARBOR_CODING_AGENTCORE_SCOPE; empty: arbor)")
	c.Flags().DurationVar(&cfg.CodingAgentCoreMaxLifetime, "coding-agentcore-max-lifetime", 0, "the runtimes' configured maximum session lifetime, which the node saves and recycles a host before (0 = AgentCore's default, 8h)")
	c.Flags().DurationVar(&cfg.CodingAgentCoreIdleTimeout, "coding-agentcore-idle-timeout", 0, "the runtimes' configured idle timeout, which the node's idle stop must fire before (0 = AgentCore's default, 15m)")
	c.Flags().Float64Var(&cfg.CodingHostMaxCPUs, "coding-host-max-cpus", 4, "the most cores a workspace's host may be made with: the ceiling over coding.workspace.host.cpus, and over the backend's default (0 = none)")
	c.Flags().Int64Var(&cfg.CodingHostMaxMemoryMiB, "coding-host-max-memory-mib", 8192, "the most memory, in MiB, a workspace's host may be made with: the ceiling over coding.workspace.host.memory_mib (0 = none)")
	c.Flags().Int64Var(&cfg.CodingHostMaxPIDs, "coding-host-max-pids", 1024, "the most processes a workspace's host may hold: the ceiling over coding.workspace.host.pids (0 = none)")
	c.Flags().DurationVar(&cfg.CodingHostDeadline, "coding-host-deadline", codingmod.DefaultProvisionDeadline, "how long a workspace's host may take to be ready before it is lost")
	c.Flags().DurationVar(&cfg.CodingHostReconcile, "coding-host-reconcile", codingmod.DefaultReconcileEvery, "how often the node looks at the hosts that need a move (made, set up, ready, lost)")
	c.Flags().DurationVar(&cfg.CodingHostPoll, "coding-host-poll", codingmod.DefaultProcessPollEvery, "how often the node reads the processes of a host whose workspace holds a wait or runs one")
	c.Flags().DurationVar(&cfg.CodingHostIdleStop, "coding-host-idle-stop", codingmod.DefaultIdleStop, "how long a workspace's host runs with nobody using it before it is saved and stopped, its disk kept; the next operation starts it again (negative: never)")
	c.Flags().DurationVar(&cfg.CodingHostOrphanEvery, "coding-host-orphan-every", codingmod.DefaultOrphanEvery, "how often the node looks for hosts no workspace claims")
	c.Flags().DurationVar(&cfg.CodingHostOrphanGrace, "coding-host-orphan-grace", codingmod.DefaultOrphanGrace, "how long a host must have been there before it is destroyed as one no workspace claims")
	c.Flags().BoolVar(&cfg.CodingHostAllowDevBuild, "coding-host-allow-dev-build", false, "open a host whose daemon is a build with no release version (dev, dryrun-<commit>): for a development node. Without it a host whose daemon is not the Workspace version this node links is lost")
	cfg.CodingHelper = sandboxHelper()
	c.Flags().BoolVar(&cfg.DemoTools, "demo-tools", envOr("ARBOR_DEMO_TOOLS", "") == "1", "offer the demo tools (echo, wait) to every agent; off by default so a real model does not waste calls on them")
	c.Flags().BoolVar(&cfg.Dev, "dev", envOr("ARBOR_DEV", "") == "1", "development mode: operators may fork sessions and act as a participant; never in production")
	c.Flags().StringVar(&cfg.Exchanges, "exchanges", envOr("ARBOR_EXCHANGES", "artifacts"), "record every model call's request and response: artifacts (stored in the session, readable at /v1/apps/{app}/sessions/{id}/exchanges/{ref}) | off")
	c.Flags().StringVar(&cfg.ExchangesOTel, "exchanges-otel", envOr("ARBOR_EXCHANGES_OTEL", "metadata"), "what each model call's span carries under the OpenTelemetry GenAI conventions (for --otlp, e.g. Langfuse): metadata (model, usage, cost, finish, error; no prompt text) | content (adds the prompt and the reply, capped; the fleet's shared trace store drops them unless --trace-store-content) | off")
	c.Flags().StringVar(&cfg.SDK, "sdk", envOr("ARBOR_SDK", ""), "the @arbor/sdk package every build on this node imports (--app at boot, POST /v1/admin/build, arbor run); default: sdk/src/index.ts found upward from the working directory")
}

// newServeCmd is `arbor serve`: a long-lived single node of the local
// profile (model.md §16), SQLite under the data dir and everything else in
// this process, no Postgres or Redis. The same flags as node otherwise; a
// kill mid-turn resumes from the journal on the next start.
func newServeCmd(cfg *cliConfig) *cobra.Command {
	c := &cobra.Command{
		Use:   "serve",
		Short: "Run one local node: SQLite under --data-dir, no Postgres or Redis; serves the API (and the UI) on --listen",
		RunE: func(cmd *cobra.Command, _ []string) error {
			hdrs, err := parseModelHeaders(cfg.modelHeaderPairs)
			if err != nil {
				return err
			}
			cfg.ModelHeaders = hdrs
			if err := parseAudienceFlags(cfg); err != nil {
				return err
			}
			cfg.LogWriter = os.Stderr
			if cfg.Store == "" && !cfg.InMemory {
				cfg.Store = "sqlite"
			}
			if cfg.Ephemeral == "" {
				cfg.Ephemeral = "memory"
			}
			if cfg.Auth == "" {
				cfg.Auth = "local,jwt"
			}
			cfg.SetupOut = cmd.ErrOrStderr()
			a, err := cfg.newNode(cmd.Context(), cfg.bootConfig())
			if err != nil {
				return err
			}
			return a.Run(cmd.Context())
		},
	}
	c.Flags().StringVar(&cfg.Listen, "listen", envOr("ARBOR_LISTEN", "127.0.0.1:8080"), "HTTP listen address")
	addUIDevFlag(c, cfg)
	addTLSFlags(c, cfg)
	c.Flags().StringVar(&cfg.NodeID, "node-id", envOr("ARBOR_NODE_ID", ""), "node id (default hostname-pid-random)")
	addAppFlags(c, cfg)
	c.Flags().DurationVar(&cfg.LeaseTTL, "lease-ttl", 30*time.Second, "agent lease TTL")
	addArtifactsFlag(c, cfg)
	addIdentityFlags(c, cfg)
	addNodeEventFlags(c, cfg)
	addModelFlags(c, cfg)
	return c
}

// addArtifactsFlag registers --artifacts (node, serve): the blob store on S3.
func addArtifactsFlag(c *cobra.Command, cfg *cliConfig) {
	c.Flags().StringVar(&cfg.Artifacts, "artifacts", envOr("ARBOR_ARTIFACTS", ""), "the blob store on S3: s3://bucket/prefix (env ARBOR_ARTIFACTS), credentials and region from the AWS environment (AWS_ACCESS_KEY_ID, AWS_SECRET_ACCESS_KEY, AWS_REGION, AWS_PROFILE), an S3-compatible endpoint from AWS_ENDPOINT_URL_S3 or AWS_ENDPOINT_URL (path-style); not with --artifact-dir")
}

// addIdentityFlags are the identity flags (node, serve): the outside
// issuer (--identity-issuer) and the managed identity flags (--auth
// names users).
func addIdentityFlags(c *cobra.Command, cfg *cliConfig) {
	c.Flags().DurationVar(&cfg.IdentityTokenTTL, "identity-token-ttl", 0, "lifetime of a managed identity's token (--auth users; 0 = 365 days); revoking ends one sooner")
	c.Flags().StringSliceVar(&cfg.operatorAudiences, "operator-audiences", envList("ARBOR_OPERATOR_AUDIENCES"), "audiences that hold the operator scopes sessions:read_all and admin:read (comma-separated; env ARBOR_OPERATOR_AUDIENCES; default employee,service; never anonymous)")
	c.Flags().StringVar(&cfg.IdentityIssuer, "identity-issuer", envOr("ARBOR_IDENTITY_ISSUER", ""), "the outside identity issuer's file, YAML or JSON (env ARBOR_IDENTITY_ISSUER; docs/2026-11-11-design-identity.md §4): one OIDC issuer whose access tokens make participants, checked at boot against --operator-audiences and --audience-scopes; its key set is fetched through the node's address guard (an issuer on a private or loopback address needs --http-allow); empty: none")
	c.Flags().StringVar(&cfg.IdentityClient, "identity-client", envOr("ARBOR_IDENTITY_CLIENT", ""), "the principal the fleet signs as at the outside issuer, service:<uuid> (env ARBOR_IDENTITY_CLIENT; docs/2026-11-11-design-identity.md §9.3): with --identity-issuer the node has a token source, its key the fleet's (made by the first node at boot, kept sealed in the secret plane, so it needs --master-key-ref; arbor admin fleet-key); no space or control character; refused without --identity-issuer; empty: none")
	c.Flags().StringVar(&cfg.audienceScopes, "audience-scopes", envOr("ARBOR_AUDIENCE_SCOPES", ""), "audience -> scopes rows over the defaults, e.g. dm=sessions:create+sessions:read+sessions:write,player=sessions:read (env ARBOR_AUDIENCE_SCOPES); an audience with no row holds sessions:create, sessions:read and sessions:write")
}

// parseAudienceFlags fills Config.OperatorAudiences and
// Config.AudienceScopes from their raw flags; a malformed entry fails the
// start (Build validates the table itself).
func parseAudienceFlags(cfg *cliConfig) error {
	if len(cfg.operatorAudiences) > 0 {
		cfg.OperatorAudiences = make([]domain.Audience, 0, len(cfg.operatorAudiences))
		for _, a := range cfg.operatorAudiences {
			if a = strings.TrimSpace(a); a != "" {
				cfg.OperatorAudiences = append(cfg.OperatorAudiences, domain.Audience(a))
			}
		}
	}
	rows, err := auth.ParseAudienceScopes(cfg.audienceScopes)
	if err != nil {
		return err
	}
	if len(rows) > 0 {
		cfg.AudienceScopes = rows
	}
	return nil
}

// nearestForkPoints adds to a fork refused inside a write the write ends
// on either side of the position (domain.ForkPointsOf), as the flags that
// would take them; any other error is returned as it is.
func nearestForkPoints(err error) error {
	before, after := domain.ForkPointsOf(err)
	var at []string
	for _, p := range []int64{before, after} {
		if p > 0 {
			at = append(at, fmt.Sprintf("--at %d", p))
		}
	}
	if len(at) == 0 {
		return err
	}
	return fmt.Errorf("%w; the nearest write ends: %s", err, strings.Join(at, " or "))
}

func kv(pairs []string) map[string]string {
	out := map[string]string{}
	for _, p := range pairs {
		k, v, _ := strings.Cut(p, "=")
		out[k] = v
	}
	return out
}

// parseModelHeaders turns --model-header's (or ARBOR_MODEL_HEADERS's) raw
// header=value pairs into a map for Config.ModelHeaders. Unlike kv, a pair
// with no "=" is a usage error rather than a silently empty value: a
// mistyped header should fail the start, not run as a bogus one. A value
// may itself contain "=" after the first (strings.Cut splits at the first
// occurrence only).
func parseModelHeaders(pairs []string) (map[string]string, error) {
	if len(pairs) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(pairs))
	for _, p := range pairs {
		k, v, ok := strings.Cut(p, "=")
		if !ok || k == "" {
			return nil, fmt.Errorf("--model-header %q: want header=value", p)
		}
		out[k] = v
	}
	return out, nil
}

// ---- admin ----------------------------------------------------------------

func newAdminCmd(cfg *cliConfig) *cobra.Command {
	c := &cobra.Command{Use: "admin", Short: "Operate the node: migrate, sessions, partitions, tokens, identities, tunables, prices, providers, recipes, secrets, the fleet's key"}

	migrate := &cobra.Command{
		Use:   "migrate",
		Short: "Apply the embedded SQL schema and procedures to the configured Postgres",
		RunE:  func(cmd *cobra.Command, _ []string) error { return arbor.Migrate(cmd.Context(), cfg.Config) },
	}

	sessionCmd := &cobra.Command{Use: "session", Short: "Act on one session as an operator: read its tree, watch it, unpark an agent, set an inbox control, read its outbound targets, terminate, archive, purge, advance its clock"}
	sessionCmd.AddCommand(newAdminSessionGetCmd(cfg), newWatchCmd(cfg), newAdminSessionUnparkCmd(cfg), newAdminSessionInboxCmd(cfg), newAdminSessionOutboundCmd(cfg))
	var terminateSession string
	terminateCmd := &cobra.Command{
		Use:   "terminate --session <id> --yes [--json]",
		Short: "Gracefully terminate a session as an operator, granted nothing on it",
		Long: `Terminates a session gracefully as an operator (POST
/v1/admin/sessions/{id}/terminate, admin:write): its agents close after the
step they are in. The operator acts as itself, so the session's grants are
not asked; a party the session grants session.terminate (its creator) ends
it with arbor session terminate (DELETE /v1/apps/{app}/sessions/{id}). A session that is not
running is nothing to do ("terminated": 0). Then archive or purge it. Prints
the route's body as JSON, {"terminated": <agents closed>}, with or without
--json.

  arbor admin session terminate --session s-1 --yes
  arbor admin session terminate --session s-1 --yes --json | jq .terminated`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var out map[string]any
			if err := cfg.operatorClient(cmd).do(cmd.Context(), "POST", "/v1/admin/sessions/"+url.PathEscape(terminateSession)+"/terminate", nil, &out); err != nil {
				return err
			}
			return printJSON(out)
		},
	}
	terminateCmd.Flags().StringVar(&terminateSession, "session", "", "session id (required)")
	addJSONFlag(terminateCmd, new(bool), jsonAsIs)
	_ = terminateCmd.MarkFlagRequired("session")
	destructive(terminateCmd, func(*cobra.Command, []string) string {
		return "terminate session " + terminateSession + " (its agents close and it never runs again)"
	})
	sessionCmd.AddCommand(terminateCmd)
	clockCmd := &cobra.Command{Use: "clock", Short: "A session's clock: advance a fork's, a replay's, or any on a node in development mode"}
	var clockSession, clockBy string
	clockAdvance := &cobra.Command{
		Use:   "advance --session <id> --by <duration> [--json]",
		Short: "Advance a session's clock, so its timers fire as it passes them",
		Long: `Advances one session's clock (POST /v1/admin/sessions/{id}/clock/advance,
admin:write; docs/model.md §2.11 "The session's clock"): every message of the
session not yet due has its due moved earlier by --by, so a wake an actor set
for itself, a join's deadline, an approval's or a held call's expiry, a retry
or any send scheduled for later fires as the session's time passes it, with
no node clock moved. The session's clock_offset_ms grows by --by (the session
read shows it) and a clock_advanced fact records it on the ledger. Only a
fork's, a replay's, or, on a node in development mode (arbor dev), any
session's: a live production session's time is never moved
(conflict.clock_fixed). --by is a duration of whole milliseconds above zero
("90s", "1h", "24h"). Prints the route's body as JSON, with or without --json:
{"session_id", "clock_offset_ms", "due"} (due: how many messages became due).

  arbor admin session clock advance --session s-1 --by 1h
  arbor admin session clock advance --session s-1 --by 24h --json | jq .due`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var out map[string]any
			body := map[string]string{"by": clockBy}
			if err := cfg.operatorClient(cmd).do(cmd.Context(), "POST", "/v1/admin/sessions/"+url.PathEscape(clockSession)+"/clock/advance", body, &out); err != nil {
				return err
			}
			return printJSON(out)
		},
	}
	clockAdvance.Flags().StringVar(&clockSession, "session", "", "session id (required)")
	clockAdvance.Flags().StringVar(&clockBy, "by", "", "how far to advance the clock, a duration such as 1h (required)")
	addJSONFlag(clockAdvance, new(bool), jsonAsIs)
	_ = clockAdvance.MarkFlagRequired("session")
	_ = clockAdvance.MarkFlagRequired("by")
	clockCmd.AddCommand(clockAdvance)
	sessionCmd.AddCommand(clockCmd)
	var archiveSession string
	var archiveForce bool
	archiveCmd := &cobra.Command{
		Use:   "archive --session <id>",
		Short: "Archive a closed session: its rows leave the kernel's tables for one archive file",
		Long: `Archive a closed session (docs/2026-10-04-design-archive.md): the session is read whole,
each resource module exports what it keeps for it, and one archive file
(gzip-compressed JSON Lines) is written to the session's home in the blob
store, beside its blobs. Then the kernel removes every row the session owns
but its own, which stays, archived, pointing at the file: the session is
still listed (?status=archived), and its ledger and outbox are read from the
file. A session that is not closed is refused (conflict.session_open):
terminate it first. Archiving an archived session again is a no-op
("archived": false). An app's retention.archive_after setting does the same
on every sweep. The file downloads from GET /v1/admin/sessions/{id}/archive.
While an outbound target still owes entries the archive is refused,
retryably (conflict.outbound_undelivered); --force (?force=true) drops what
is left instead, recording the drop on the target's cursor log, which the
archive file keeps. Prints the route's body as JSON, with or without --json:
{"session_id", "archived", "archive": {"ref", "size", "head", "at"}}.

  arbor admin session archive --session s-1
  arbor admin session archive --session s-1 --json | jq .archive.ref`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var out map[string]any
			path := "/v1/admin/sessions/" + url.PathEscape(archiveSession) + "/archive"
			if archiveForce {
				path += "?force=true"
			}
			if err := cfg.operatorClient(cmd).do(cmd.Context(), "POST", path, nil, &out); err != nil {
				return err
			}
			return printJSON(out)
		},
	}
	archiveCmd.Flags().StringVar(&archiveSession, "session", "", "session id (required)")
	archiveCmd.Flags().BoolVar(&archiveForce, "force", false, "drop what an outbound target still owes, on its cursor log, instead of being refused")
	addJSONFlag(archiveCmd, new(bool), jsonAsIs)
	_ = archiveCmd.MarkFlagRequired("session")
	sessionCmd.AddCommand(archiveCmd)

	var purgeSession string
	var purgeForce bool
	purgeCmd := &cobra.Command{
		Use:   "purge --session <id> --yes",
		Short: "Purge a closed or archived session: its row, ledger, blobs, archive file and module data",
		Long: `Purge a closed or archived session and everything it owns: its rows in the
kernel's store (its own included), its home in the blob store (exchanges,
large tool results, uploads, the artifacts module's content, its archive
file), its keys in the ephemeral store, its spans and log records in the
node's trace store, and what each resource module keeps for it
(session-scoped notes and artifacts; the partition's and the app's stay). A
quality case cut from the session is a deliberate copy that outlives a purge,
its prefix file with it: the purge names each module's outcome ("modules", with
"kept" listing such copies), and a case is removed by deleting it (arbor quality
case rm) or erasing its partition. A closed session may be purged without archiving it. A session that
is neither closed nor archived is refused (conflict.session_open): terminate
it first. Purging a session that is gone again is a no-op ("purged": false).
An app's retention.purge_after setting purges archived sessions on every
sweep. While an outbound target still owes entries the purge is refused,
retryably (conflict.outbound_undelivered); --force (?force=true) drops what
is left instead, recording the drop on the target's cursor log. Prints the
route's body as JSON, with or without --json:
{"session_id", "purged", "blobs", "keys", "traces_erased", "traces_error"?, "keys_error"?, "modules"?}
(traces_error when the trace store did not erase them: purge it again; keys_error
when the per-actor ephemeral keys of an archive of another version could not be
named and were not removed: purging again does not remove them).

  arbor admin session purge --session s-1 --yes
  arbor admin session purge --session s-1 --yes --json | jq .purged`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var out map[string]any
			path := "/v1/admin/sessions/" + url.PathEscape(purgeSession)
			if purgeForce {
				path += "?force=true"
			}
			if err := cfg.operatorClient(cmd).do(cmd.Context(), "DELETE", path, nil, &out); err != nil {
				return err
			}
			return printJSON(out)
		},
	}
	purgeCmd.Flags().StringVar(&purgeSession, "session", "", "session id (required)")
	purgeCmd.Flags().BoolVar(&purgeForce, "force", false, "drop what an outbound target still owes, on its cursor log, instead of being refused")
	addJSONFlag(purgeCmd, new(bool), jsonAsIs)
	_ = purgeCmd.MarkFlagRequired("session")
	destructive(purgeCmd, func(*cobra.Command, []string) string {
		return "purge session " + purgeSession + " and everything it owns (its row, ledger, blobs, archive file and module data)"
	})
	sessionCmd.AddCommand(purgeCmd)

	partitionCmd := &cobra.Command{Use: "partition", Short: "Act on one partition of an app as an operator"}
	eraseCmd := &cobra.Command{
		Use:   "erase <app> <partition> --yes",
		Short: "Erase a partition whole: every session of it purged, and what the modules keep across it",
		Long: `Erase one partition of an app whole (POST
/v1/admin/apps/{app}/partitions/{key}/erase, admin:write): every session of
the partition, archived ones and replays included, is purged as
arbor admin session purge does (its rows, ledger, blobs, archive file and
module data), and so is every import of the partition's archives (a session
in no partition of its own whose rows are a copy of the partition's ledger, a
quality replay of a case among them: found by the origin it recorded), then
each resource module removes what it keeps across the
partition (the memory module's partition notes, the artifacts module's
partition instances and their content). Before that the quality module cancels
the runs that hold the partition's content (a replay of a case cut from it, a
probe of it, a fresh start opened in it) and waits for them to settle, so a
run's own replays do not refuse the erase. The app's own notes and artifacts,
and every other partition, stay. A session of the partition that has not
ended, an import of the partition's archives included, refuses the erase
(conflict.partition_running, naming each), with no session, module state or
secret removed: terminate them first. The partition's schedules are paused
before that check, so no schedule opens a session mid-erase, and they stay
paused even when the erase is refused or fails after that (the error names
them in its details: schedules_paused, one per schedule; resume each with
arbor schedule resume). A failure part way is finished by erasing again. Prints the
route's body as JSON, with or without --json: {"app", "partition",
"sessions", "imported_sessions"?, "blobs", "secrets"?, "traces_kept"?,
"keys_kept"?, "schedules_paused"?, "module_failures"?, "complete"}; "sessions"
are the partition's own and "imported_sessions" the imports of its archives;
"module_failures" are a module's purge calls that failed for a purged session
or could not be confirmed, and "complete" is false when there are any: the
body is printed and the command exits 6 (unavailable), so a script does not
take the erase for a clean success. Each such call stays owed and the node's
sweep makes it again on its own; nothing needs to be run for it.

  arbor admin partition erase care acme --yes
  arbor admin partition erase care acme --yes --json | jq '.sessions | length'`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			var out map[string]any
			path := "/v1/admin/apps/" + url.PathEscape(args[0]) + "/partitions/" + url.PathEscape(args[1]) + "/erase"
			if err := cfg.operatorClient(cmd).do(cmd.Context(), "POST", path, nil, &out); err != nil {
				return err
			}
			if err := printJSON(out); err != nil {
				return err
			}
			// the body is printed either way; an erase whose purge calls did
			// not all succeed is not a success to mistake: exit 6, the
			// node's sweep finishes what is owed
			if done, ok := out["complete"].(bool); ok && !done {
				return domain.Unavailable("the erase went through, but a module's purge call failed or could not be confirmed (module_failures): "+
					"each stays owed and the node's sweep makes it again on its own; read the body above, or erase the partition again to see them settle", nil)
			}
			return nil
		},
	}
	addJSONFlag(eraseCmd, new(bool), jsonAsIs)
	destructive(eraseCmd, func(_ *cobra.Command, args []string) string {
		return "erase partition " + args[1] + " of app " + args[0] + " (every session of it purged, and what the modules keep across it)"
	})
	partitionCmd.AddCommand(eraseCmd)

	var subject, audience, partition string
	var tokenJSON bool
	var scopes []string
	var ttl time.Duration
	token := &cobra.Command{
		Use:   "token",
		Short: "Mint a user/service token with the configured secret (local development)",
		Long: `Mint a user/service token with the configured secret (local development).

Scopes (domain.Scope*; --scope is repeatable; admin:write is the union of
admin:read, bundles:publish, settings:write and identities:write — docs/model.md §6):
  sessions:create   create a session
  sessions:read     read a session, its logs, memory, exchanges
  sessions:read_all read any session, not only one that grants the caller read; fork a session (development mode)
  sessions:write    terminate a session, post messages, write a module's state (memory notes)
  admin:read        read apps, bundles, settings, fleet config, traces, metrics, a session's ledger and costs
  bundles:publish   build with publish:true; move or remove a label
  settings:write    put an app's settings or fleet config
  identities:write  invite, revoke and reissue managed identities, handing out only the scopes it holds
  admin:write       every scope above, for one token

Example roles:
  operator:  --audience employee --scope admin:read --scope settings:write --scope sessions:create --scope sessions:read --scope sessions:write
  developer: --audience employee --scope admin:read --scope bundles:publish --scope sessions:create --scope sessions:read --scope sessions:write

The audience is any id (^[a-z][a-z0-9_-]{0,31}$): anonymous and service are
reserved, every other name is the deployment's (docs/model.md §4). On top of
the token's own scopes the node grants the audience's row (--audience-scopes)
and, for its --operator-audiences (default employee,service), sessions:read_all
and admin:read.
  rpg dm:    --audience dm --scope sessions:read_all   (or --audience-scopes on the node)

--partition binds the token to one partition (the partition claim,
docs/2026-10-04-design-access.md §6): what a BFF decides once for a participant. The
node then refuses the token an open, a post, a session, a listing or a
module route in any other partition, and in no partition at all, whatever
its scopes (auth.forbidden); an app whose session declaration takes the
partition from identity.partition takes it from the token.
  customer of acme: --subject cust-7 --audience customer --partition acme

The token alone is printed on stdout, so TOKEN=$(arbor admin token …) takes
it; --json prints {"token", "subject", "audience", "scopes", "partition",
"expires_at"}.

  arbor admin token --subject pat --audience employee --scope admin:read
  arbor admin token --subject pat --json | jq -r .token
`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			clock := arbor.SystemClock{}
			iss := auth.NewIssuer([]byte(cfg.Secret), "arbor", clock)
			var opts []auth.TokenOption
			if partition != "" {
				opts = append(opts, auth.InPartition(partition))
			}
			expires := clock.Now().Add(ttl).UTC()
			tok, err := iss.MintUserToken(cmd.Context(), subject, domain.Audience(audience), scopes, ttl, opts...)
			if err != nil {
				return err
			}
			if tokenJSON {
				if scopes == nil {
					scopes = []string{}
				}
				return writeJSON(os.Stdout, map[string]any{"token": tok, "subject": subject, "audience": audience, "scopes": scopes, "partition": partition, "expires_at": expires})
			}
			fmt.Println(tok)
			return nil
		},
	}
	addJSONFlag(token, &tokenJSON, `print {"token", "subject", "audience", "scopes", "partition", "expires_at"} instead of the token alone`)
	token.Flags().StringVar(&subject, "subject", "dev", "token subject")
	token.Flags().StringVar(&audience, "audience", string(domain.AudienceService), "audience: any ^[a-z][a-z0-9_-]{0,31}$ (anonymous and service are reserved; the node's --operator-audiences and --audience-scopes decide what it may do)")
	token.Flags().StringArrayVar(&scopes, "scope", nil, "extra scope (repeatable)")
	token.Flags().DurationVar(&ttl, "ttl", 24*time.Hour, "token lifetime")
	token.Flags().StringVar(&partition, "partition", "", "bind the token to this partition (the partition claim); none by default")

	var bootstrapBase string
	var bootstrapJSON bool
	bootstrap := &cobra.Command{
		Use:   "bootstrap",
		Short: "Mint a one-time setup URL for a new admin identity, from the box (the data dir or --store, not the API)",
		Long: `Mint a one-time setup URL (10 minutes) whose redeem creates a new admin
identity: an employee with admin:write (docs/model.md §4 "Bootstrap"). For
when the admin is lost; a node running --auth users prints one by itself on
its first start. It opens the store directly (SQLite under --data-dir by
default, or --store), so it works beside a running node and without a
token. The URL is printed on stdout; --json prints {"url", "expires_at"}.

  arbor admin bootstrap --base https://arbor.example:8443
  arbor admin bootstrap --json | jq -r .url`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c := cfg.Config
			if c.Store == "" && !c.InMemory {
				c.Store = "sqlite"
			}
			base := bootstrapBase
			if base == "" {
				base = cfg.operatorClient(cmd).server
			}
			url, inv, err := arbor.AdminBootstrap(cmd.Context(), c, base)
			if err != nil {
				return err
			}
			return emit(cmd.OutOrStdout(), bootstrapJSON, map[string]any{"url": url, "expires_at": inv.ExpiresAt.UTC()}, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "setup: %s (one time, expires %s)\n", url, inv.ExpiresAt.UTC().Format(time.RFC3339))
				return err
			})
		},
	}
	bootstrap.Flags().StringVar(&bootstrapBase, "base", "", "the node's base URL the setup link points at (default --server)")
	addJSONFlag(bootstrap, &bootstrapJSON, `print {"url", "expires_at"}`)

	priceCmd := &cobra.Command{Use: "price", Short: "Manage the fleet's live price sheet (a set every node picks up, no deploy)"}
	pricePut := &cobra.Command{
		Use:   "set <sheet.yaml> [--json]",
		Short: "Validate and store the price sheet for the fleet",
		Long: `Validates and stores the fleet's price sheet (PUT /v1/admin/price): every
node picks it up without a deploy. Prints the route's body as JSON, with or
without --json.

  arbor admin price set prices.yaml
  arbor admin price set prices.yaml --json | jq .version`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			raw, err := os.ReadFile(args[0])
			if err != nil {
				return domain.Invalid("cannot read sheet", domain.FieldDetail("sheet", "io", err.Error()))
			}
			var out map[string]any
			if err := cfg.operatorClient(cmd).doRaw(cmd.Context(), "PUT", "/v1/admin/price", "application/yaml", raw, &out); err != nil {
				return err
			}
			return printJSON(out)
		},
	}
	addJSONFlag(pricePut, new(bool), jsonAsIs)
	var priceJSON bool
	priceGet := &cobra.Command{
		Use:   "get [--json]",
		Short: "Print the effective price sheet: the live one, or the built-in one when none was put",
		Long: `Prints the price sheet the node bills by (GET /v1/admin/price): the live
sheet as it was put, with each cache rate it leaves out written in at the
entry's input rate ("# assumed: the input rate"), or, when no live sheet
was put, the built-in sheet shipped in the binary, which then prices every
call (stderr says so). The route's body is YAML, not JSON: --json prints
{"sheet": "<the YAML>", "version": "<v>", "source": "live" | "builtin"}.

  arbor admin price get > prices.yaml
  arbor admin price get --json | jq -r .sheet`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			raw, hdr, err := cfg.operatorClient(cmd).getWithHeader(cmd.Context(), "/v1/admin/price")
			if err != nil {
				return err
			}
			source := hdr.Get(httpapi.PriceSheetHeader)
			if priceJSON {
				return writeJSON(cmd.OutOrStdout(), map[string]string{"sheet": string(raw), "version": hdr.Get("X-Arbor-Price-Sheet-Version"), "source": source})
			}
			if source == httpapi.PriceSheetBuiltIn {
				fmt.Fprintln(cmd.ErrOrStderr(), "no live sheet: the built-in sheet applies (arbor admin price set <sheet.yaml> to configure one)")
			}
			fmt.Fprint(cmd.OutOrStdout(), string(raw))
			return nil
		},
	}
	addJSONFlag(priceGet, &priceJSON, `print {"sheet": "<the YAML>", "version": "<v>", "source": "live" | "builtin"}`)
	priceCmd.AddCommand(pricePut, priceGet)

	c.AddCommand(migrate, sessionCmd, partitionCmd, token, bootstrap, priceCmd, newProviderCmd(cfg), newSecretCmd(cfg), newRecipeCmd(cfg))
	c.AddCommand(newAdminCloneCmd(cfg), newTunableCmd(cfg), newIdentityCmd(cfg), newFleetKeyCmd(cfg), newAdminCheckCmd(cfg), newAdminHostCmd(cfg))
	return c
}

// ---- the session commands moved from admin ------------------------------

// newAdminSessionGetCmd is `arbor admin session get`: a session and its
// agent tree, the operator's read.
func newAdminSessionGetCmd(cfg *cliConfig) *cobra.Command {
	var forestSession, forestApp string
	var forestJSON bool
	forest := &cobra.Command{
		Use:   "get --session <id> [--json]",
		Short: "Show a session and its agent tree",
		Long: `Shows a session and its agents as a tree (the operator's read of
GET /v1/apps/{app}/sessions/{id}/ledger?limit=1: an admin token needs no grant on the
session). --json prints that route's body: {session, agents: [{id,
parent_id, definition_urn, status, phase, epoch, …}], entries, steps, next}.

  arbor admin session get --session s-1
  arbor admin session get --session s-1 --json | jq '.agents[] | {id, parent_id, status}'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// the operator's read model, not the client's session view: an
			// admin token needs no grant on the session
			var out struct {
				Session map[string]any `json:"session"`
				Agents  []struct {
					ID            string `json:"id"`
					ParentID      string `json:"parent_id"`
					DefinitionURN string `json:"definition_urn"`
					Status        string `json:"status"`
					Phase         string `json:"phase"`
					Epoch         int64  `json:"epoch"`
				} `json:"agents"`
			}
			ref, cl, err := resolveSessionCmd(cmd, cfg.operatorClient(cmd), forestApp, forestSession)
			if err != nil {
				return err
			}
			var raw json.RawMessage
			if err := cl.do(cmd.Context(), "GET", ref.path("/ledger?limit=1"), nil, &raw); err != nil {
				return err
			}
			if forestJSON {
				return writeJSON(os.Stdout, raw)
			}
			if err := json.Unmarshal(raw, &out); err != nil {
				return domain.Internal("read the session", err)
			}
			fmt.Printf("session %s  app=%v  version=%v  status=%v\n", forestSession, out.Session["app"], out.Session["release"], out.Session["status"])
			if pred, ok := out.Session["predecessor"].(string); ok && pred != "" {
				fmt.Printf("  continued from %s\n", pred)
			}
			if succ, ok := out.Session["successor"].(string); ok && succ != "" {
				fmt.Printf("  continues as %s\n", succ)
			}
			children := map[string][]int{}
			for i, a := range out.Agents {
				children[a.ParentID] = append(children[a.ParentID], i)
			}
			var walk func(parent, indent string)
			walk = func(parent, indent string) {
				for _, i := range children[parent] {
					a := out.Agents[i]
					phase := ""
					if a.Phase != "" {
						phase = " phase=" + a.Phase
					}
					fmt.Printf("%s%s  %s  %s epoch=%d%s\n", indent, a.ID, a.DefinitionURN, a.Status, a.Epoch, phase)
					walk(a.ID, indent+"  ")
				}
			}
			walk("", "  ")
			return nil
		},
	}
	forest.Flags().StringVar(&forestSession, "session", "", "session id (required)")
	addAppFlag(forest, &forestApp)
	addJSONFlag(forest, &forestJSON, "print the route's body as JSON")
	_ = forest.MarkFlagRequired("session")

	return forest
}

// newSessionListCmd is `arbor session list`: sessions, newest first, by
// app, status and labels (GET /v1/sessions).
func newSessionListCmd(cfg *cliConfig) *cobra.Command {
	var findApp, findStatus, findAfter string
	var findLabels []string
	var findLimit int
	var findJSON bool
	sessions := &cobra.Command{
		Use:   "list [--app <app>] [--status <status>] [--label k=v]... [--limit <n>] [--after <next>] [--json]",
		Short: "List sessions, newest first, by app, status, and labels",
		Long: `Lists sessions (GET /v1/sessions), newest first, a line each: id,
app@release, status, created, labels and the successor's links. A page stops
at --limit (default 100); when it is full, the human form says "more sessions
(--after <next>)" on stderr, and --after continues past its last session,
whatever was created since. Narrow it by --app, --status or --label. --json
prints the route's body: {sessions: [{id, app, release, status, labels,
created_at, …}], next}, next "" on the last page.

  arbor session list --app care --status running
  arbor session list --env play --json | jq '.sessions[] | {id, status}'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			q := url.Values{}
			if findApp != "" {
				q.Set("app", findApp)
			}
			if findStatus != "" {
				q.Set("status", findStatus)
			}
			for _, l := range findLabels {
				q.Add("label", l)
			}
			if findLimit > 0 {
				q.Set("limit", strconv.Itoa(findLimit))
			}
			if findAfter != "" {
				q.Set("after", findAfter)
			}
			var out struct {
				Next     string `json:"next"`
				Sessions []struct {
					ID        string            `json:"id"`
					App       string            `json:"app"`
					Release   string            `json:"release"`
					Status    string            `json:"status"`
					Labels    map[string]string `json:"labels"`
					CreatedAt time.Time         `json:"created_at"`
					// the successor's links (model.md §2.1)
					Successor   string `json:"successor"`
					Predecessor string `json:"predecessor"`
				} `json:"sessions"`
			}
			path := "/v1/sessions"
			if len(q) > 0 {
				path += "?" + q.Encode()
			}
			var raw json.RawMessage
			if err := cfg.operatorClient(cmd).do(cmd.Context(), "GET", path, nil, &raw); err != nil {
				return err
			}
			if findJSON {
				return writeJSON(os.Stdout, raw)
			}
			if err := json.Unmarshal(raw, &out); err != nil {
				return domain.Internal("read the sessions", err)
			}
			for _, s := range out.Sessions {
				keys := make([]string, 0, len(s.Labels))
				for k := range s.Labels {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				labels := make([]string, 0, len(keys))
				for _, k := range keys {
					labels = append(labels, k+"="+s.Labels[k])
				}
				links := ""
				if s.Predecessor != "" {
					links += "  continued from " + s.Predecessor
				}
				if s.Successor != "" {
					links += "  continues as " + s.Successor
				}
				fmt.Printf("%s  %s@%s  %-8s %s  %s%s\n", s.ID, s.App, s.Release, s.Status, s.CreatedAt.UTC().Format(time.RFC3339), strings.Join(labels, " "), links)
			}
			if out.Next != "" {
				fmt.Fprintf(cmd.ErrOrStderr(), "more sessions (--after %s)\n", out.Next)
			}
			return nil
		},
	}
	sessions.Flags().StringVar(&findApp, "app", "", "only this app")
	sessions.Flags().StringVar(&findStatus, "status", "", "running | closing | closed")
	sessions.Flags().StringArrayVar(&findLabels, "label", nil, "k=v the session must carry (repeatable; all must match)")
	sessions.Flags().IntVar(&findLimit, "limit", 0, fmt.Sprintf("at most this many (default %d)", domain.DefaultFindLimit))
	sessions.Flags().StringVar(&findAfter, "after", "", "continue past this position (an earlier page's next)")
	addJSONFlag(sessions, &findJSON, "print the route's body as JSON")

	return sessions
}

// newSessionTerminateCmd is `arbor session terminate`: a session ended as
// a party to it (DELETE /v1/apps/{app}/sessions/{id}).
func newSessionTerminateCmd(cfg *cliConfig) *cobra.Command {
	var partyTerminateSession, partyTerminateApp string
	terminate := &cobra.Command{
		Use:   "terminate --session <id> --yes [--json]",
		Short: "Gracefully terminate a session the token may terminate (its creator's, a granted role's)",
		Long: `Terminates a session gracefully (DELETE /v1/apps/{app}/sessions/{id}) as a party to it:
the token must be one the session grants session.terminate (its creator's, or a
role's the app grants it). Its agents close after the step they are in. An
operator the session grants nothing ends it with arbor admin session
terminate. Prints the route's body as JSON, {"terminated": <agents closed>},
with or without --json.

  arbor session terminate --session s-1 --yes
  arbor session terminate --session s-1 --yes --json | jq .terminated`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ref, cl, err := resolveSessionCmd(cmd, cfg.operatorClient(cmd), partyTerminateApp, partyTerminateSession)
			if err != nil {
				return err
			}
			var out map[string]any
			if err := cl.do(cmd.Context(), "DELETE", ref.path(""), nil, &out); err != nil {
				return err
			}
			return printJSON(out)
		},
	}
	terminate.Flags().StringVar(&partyTerminateSession, "session", "", "session id (required)")
	addAppFlag(terminate, &partyTerminateApp)
	addJSONFlag(terminate, new(bool), jsonAsIs)
	_ = terminate.MarkFlagRequired("session")
	destructive(terminate, func(*cobra.Command, []string) string {
		return "terminate session " + partyTerminateSession + " (its agents close and it never runs again)"
	})
	return terminate
}

// newAdminSessionUnparkCmd is `arbor admin session unpark`: a parked agent
// returned to service.
func newAdminSessionUnparkCmd(cfg *cliConfig) *cobra.Command {
	var unparkSession, unparkAgent, unparkApp string
	unpark := &cobra.Command{
		Use:   "unpark --session <id> --agent <id> [--json]",
		Short: "Return a parked agent to service (what parked it must be fixed first)",
		Long: `Returns a parked agent to service (POST
/v1/apps/{app}/sessions/{id}/agents/{agent}/unpark): fix what parked it first, or it
parks again. Prints the route's body as JSON, with or without --json.

  arbor admin session unpark --session s-1 --agent a-2`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ref, cl, err := resolveSessionCmd(cmd, cfg.operatorClient(cmd), unparkApp, unparkSession)
			if err != nil {
				return err
			}
			var out map[string]any
			if err := cl.do(cmd.Context(), "POST", ref.path("/agents/"+url.PathEscape(unparkAgent)+"/unpark"), nil, &out); err != nil {
				return err
			}
			return printJSON(out)
		},
	}
	unpark.Flags().StringVar(&unparkSession, "session", "", "session id (required)")
	addAppFlag(unpark, &unparkApp)
	unpark.Flags().StringVar(&unparkAgent, "agent", "", "the parked agent's id (required)")
	addJSONFlag(unpark, new(bool), jsonAsIs)
	_ = unpark.MarkFlagRequired("session")
	_ = unpark.MarkFlagRequired("agent")

	return unpark
}

// ---- trace ----------------------------------------------------------------

func newTraceCmd(cfg *cliConfig) *cobra.Command {
	c := &cobra.Command{Use: "trace", Short: "Query traces and logs by domain facet"}
	mk := func(use, short, param, example string) *cobra.Command {
		var asJSON bool
		c := &cobra.Command{
			Use: use + " <id> [--json]", Short: short, Args: cobra.ExactArgs(1),
			Long: short + ` (GET /v1/admin/traces?` + param + `=<id>): each trace's spans as a
tree, with their durations, status and facets and the logs under each.
--json prints the route's body: {spans: [{trace_id, span_id, parent_id, name,
start, end, status, attributes}], logs: [{trace_id, span_id, time, severity,
body, attributes}]}.

  arbor trace ` + use + ` ` + example + `
  arbor trace ` + use + ` ` + example + ` --json | jq '.spans[] | {name, status}'`,
			RunE: func(cmd *cobra.Command, args []string) error {
				return showTraces(cmd, cfg, param+"="+url.QueryEscape(args[0]), asJSON)
			},
		}
		addJSONFlag(c, &asJSON, "print the route's body as JSON")
		return c
	}
	c.AddCommand(
		mk("session", "Show spans and logs for a session", "session_id", "s-1"),
		mk("agent", "Show spans and logs for an agent", "agent_id", "a-2"),
		mk("id", "Show a trace by trace id", "trace_id", "4bf92f3577b34da6a3ce929d0e0e4736"),
	)
	return c
}

type spanRow struct {
	TraceID    string            `json:"trace_id"`
	SpanID     string            `json:"span_id"`
	ParentID   string            `json:"parent_id"`
	Name       string            `json:"name"`
	Start      time.Time         `json:"start"`
	End        time.Time         `json:"end"`
	Status     string            `json:"status"`
	Attributes map[string]string `json:"attributes"`
}

type logRow struct {
	TraceID    string            `json:"trace_id"`
	SpanID     string            `json:"span_id"`
	Time       time.Time         `json:"time"`
	Severity   string            `json:"severity"`
	Body       string            `json:"body"`
	Attributes map[string]string `json:"attributes"`
}

func showTraces(cmd *cobra.Command, cfg *cliConfig, query string, asJSON bool) error {
	ctx := cmd.Context()
	var out struct {
		Spans []spanRow `json:"spans"`
		Logs  []logRow  `json:"logs"`
	}
	var raw json.RawMessage
	if err := cfg.operatorClient(cmd).do(ctx, "GET", "/v1/admin/traces?"+query, nil, &raw); err != nil {
		return err
	}
	if asJSON {
		return writeJSON(os.Stdout, raw)
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return domain.Internal("read the traces", err)
	}
	byTrace := map[string][]spanRow{}
	var order []string
	for _, s := range out.Spans {
		if _, ok := byTrace[s.TraceID]; !ok {
			order = append(order, s.TraceID)
		}
		byTrace[s.TraceID] = append(byTrace[s.TraceID], s)
	}
	logsBySpan := map[string][]logRow{}
	for _, l := range out.Logs {
		logsBySpan[l.SpanID] = append(logsBySpan[l.SpanID], l)
	}
	for _, tid := range order {
		spans := byTrace[tid]
		sort.Slice(spans, func(i, j int) bool { return spans[i].Start.Before(spans[j].Start) })
		fmt.Printf("trace %s\n", tid)
		children := map[string][]spanRow{}
		for _, s := range spans {
			children[s.ParentID] = append(children[s.ParentID], s)
		}
		var walk func(parent, indent string)
		walk = func(parent, indent string) {
			for _, s := range children[parent] {
				fmt.Printf("%s%s  %s  %s  %s\n", indent, s.Name, s.End.Sub(s.Start).Round(time.Microsecond), s.Status, facets(s.Attributes))
				for _, l := range logsBySpan[s.SpanID] {
					fmt.Printf("%s    · %s %s\n", indent, l.Severity, l.Body)
				}
				walk(s.SpanID, indent+"  ")
			}
		}
		walk("", "  ")
		// spans whose parent is in another trace or unknown
		seen := map[string]bool{}
		for _, s := range spans {
			seen[s.SpanID] = true
		}
		for _, s := range spans {
			if s.ParentID != "" && !seen[s.ParentID] {
				fmt.Printf("  %s  %s  %s  %s\n", s.Name, s.End.Sub(s.Start).Round(time.Microsecond), s.Status, facets(s.Attributes))
			}
		}
	}
	if len(order) == 0 {
		fmt.Println("no spans")
	}
	return nil
}

func facets(attrs map[string]string) string {
	keys := make([]string, 0, len(attrs))
	for k := range attrs {
		if strings.HasPrefix(k, "session.") || strings.HasPrefix(k, "agent.") || strings.HasPrefix(k, "turn.") || strings.HasPrefix(k, "message.") {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+attrs[k])
	}
	return strings.Join(parts, " ")
}

// addTLSFlags: TLS whenever a certificate is at hand (mkcert files in
// certs/ are found without flags); plain HTTP off loopback must be asked
// for in as many words.
func addTLSFlags(c *cobra.Command, cfg *cliConfig) {
	c.Flags().StringVar(&cfg.TLSCert, "tls-cert", envOr("ARBOR_TLS_CERT", ""), "PEM certificate; with --tls-key serves HTTPS (default: certs/localhost.pem when present)")
	c.Flags().StringVar(&cfg.TLSKey, "tls-key", envOr("ARBOR_TLS_KEY", ""), "PEM private key (default: certs/localhost-key.pem when present)")
	c.Flags().BoolVar(&cfg.InsecureHTTP, "insecure-http", envOr("ARBOR_INSECURE_HTTP", "") == "1", "allow plain HTTP on a non-loopback listen address")
	c.Flags().StringVar(&cfg.TLS, "tls", envOr("ARBOR_TLS", ""), "auto | off | empty (env ARBOR_TLS): auto generates and maintains a local CA and server certificate under <data-dir>/tls/, printing a one-time trust command (client commands trust it automatically); off allows plain HTTP off loopback only together with --insecure-http; empty is today's behavior (--tls-cert/--tls-key, the certs/ mkcert default, or the loopback guard)")
	c.Flags().StringArrayVar(&cfg.TLSSAN, "tls-san", envList("ARBOR_TLS_SAN"), "extra SAN (DNS name or IP) the --tls auto certificate must cover, beyond localhost/127.0.0.1/::1/the hostname/the machine's interface IPs (repeatable; env ARBOR_TLS_SAN, comma-separated)")
}
