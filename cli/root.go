// Package cli is Arbor's command line: the cobra command tree the arbor
// binary runs, with its flags, their environment defaults and the .env
// loader. Three groups: the project's commands (init, env, dev, deploy,
// release, revision, label, ingress, settings, draft, pull, npm, session,
// schedule, connection, quality, docs: docs/2026-10-10-design-application.md §6),
// which find the project from the working directory and a node by
// --env; the node's (serve, node, run); and the operator's (admin, trace,
// stats, soak, seed, build), which resolve --env the same way inside a
// project and take --server and --token over it. Commands are
// thin: they parse flags, build the node or an HTTP client, and call use
// cases or routes. cmd/arbor's main is Main.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script/tsgen"
	"github.com/loaapp/workspace/engine/sandbox"
)

// cliConfig is everything the command tree needs: node config plus client
// connection details.
type cliConfig struct {
	arbor.Config
	Server string
	Token  string
	CA     string // extra root certificate for client commands (mkcert's rootCA.pem)
	// Env is --env (a root flag): the environment a project command, and an
	// operator command inside a project, talks to.
	Env string

	// modelHeaderPairs is --model-header's raw k=v pairs (addModelFlags);
	// parseModelHeaders turns them into Config.ModelHeaders once flags are
	// parsed, so a malformed pair fails the command instead of running with
	// a bogus header.
	modelHeaderPairs []string
	// operatorAudiences and audienceScopes are --operator-audiences and
	// --audience-scopes raw (addIdentityFlags); parseAudienceFlags turns
	// them into Config.OperatorAudiences and Config.AudienceScopes.
	operatorAudiences []string
	audienceScopes    string
	// noQualityApp is --no-quality-app (serve, node, dev watch): leave the evals
	// app out of the boot apps (bootConfig).
	noQualityApp bool
	// replayPoll is how often session replay looks at its fork (0: 250ms).
	replayPoll time.Duration
	// devTick is dev watch's poll tick (nil: a 500ms ticker); a test hands
	// its own, an unbuffered channel, so a send returns once the loop took
	// it and the pass before it is done.
	devTick <-chan time.Time

	// arborOpts are NewRoot's options, handed to every node a command
	// builds (newNode).
	arborOpts []arbor.Option
	// docs is the shipped documentation the options carry (arbor.WithDocs:
	// the binary's main hands the docs package's FS); nil = none, and arbor
	// docs answers unavailable.docs.
	docs fs.FS
}

// newNode builds a node the way every command does (serve, node, run, dev
// watch): arbor.New with NewRoot's options.
func (c *cliConfig) newNode(ctx context.Context, cfg arbor.Config) (*arbor.App, error) {
	return arbor.New(ctx, cfg, c.arborOpts...)
}

// Main runs the command tree NewRoot builds on args (without the
// program name) and returns the process exit code: 0, or by the error's
// category (2 req, 3 auth, 4 not_found, 5 conflict, 6 unavailable, 7 limit, 130
// interrupted, 1 otherwise). .env (or --env-file) is loaded first, so
// every flag's environment default sees it. SIGINT and SIGTERM cancel the
// command's context. opts are handed to NewRoot: the binary's main passes
// arbor.WithDocs with the docs package's FS, so the CLI itself embeds no
// document (CLAUDE.md "Test inputs").
func Main(args []string, opts ...arbor.Option) int {
	// inside a bubblewrap sandbox this binary is the coding module's helper
	// (docs/2026-11-09-design-coding-tools.md §3), never the CLI
	if len(args) > 0 && args[0] == sandbox.HelperArg {
		return sandbox.HelperMain(args[1:])
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// .env (or --env-file) is loaded before newRoot() builds the flag set,
	// never after: see dotenv.go's package comment for why the ordering is
	// load-then-build, not build-then-load.
	if err := loadDotEnvFiles(args, slog.New(slog.NewTextHandler(os.Stderr, nil))); err != nil {
		printError(os.Stderr, err, false)
		return ExitCode(err)
	}
	// a --dev node lets an app's reference read what its .env files define
	opts = append(opts, arbor.WithDevEnvRefs(dotEnvNames(args)))
	return execute(ctx, NewRoot(opts...), args, os.Stderr)
}

// execute runs root on args and returns the exit code, printing a failure
// on stderr: the error envelope as one JSON object when the failing
// command ran with --json, prose otherwise. The exit code is the error's
// category either way.
func execute(ctx context.Context, root *cobra.Command, args []string, stderr io.Writer) int {
	root.SetArgs(args)
	cmd, err := root.ExecuteContextC(ctx)
	if err != nil {
		printError(stderr, err, jsonSet(cmd))
		return ExitCode(err)
	}
	return 0
}

// ExitCode maps error categories to process exit codes. This is the CLI's
// edge mapping, the counterpart of HTTP status mapping in httpapi
// (httpapi.StatusOf). Exported so the shipped page's table of exit codes
// (docs/agent.md §4) is checked against it from tests/shipped, outside cli.
func ExitCode(err error) int {
	switch domain.Category(err) {
	case "req":
		return 2
	case "auth":
		return 3
	case "not_found":
		return 4
	case "conflict":
		return 5
	case "unavailable":
		return 6
	case "limit":
		return 7
	default:
		if errors.Is(err, context.Canceled) {
			return 130
		}
		return 1
	}
}

// The binary's name and its one-line description.
const (
	binaryName  = "arbor"
	binaryShort = "Arbor: durable, message-driven conversational agents"
)

// binaryLong is arbor --help's description: the page a coding agent reads
// first, and the output contract every command keeps (cli/output.go).
const binaryLong = binaryShort + `.

A coding agent drives Arbor through this CLI: read arbor docs get docs/agent.md
first. Every command but those that run or load a node (serve, node, soak,
seed, admin migrate) takes --json and prints the route's body as JSON on
stdout; under --json a failure is the error envelope as one JSON object on
stderr ({"code", "reason", "details", "retryable", "trace_id"}), and the exit
code follows its category (2 req, 3 auth, 4 not_found, 5 conflict,
6 unavailable, 7 limit, 1 otherwise). A list that pages takes --limit and --after, and
its JSON carries next. A destructive command (rm, purge, erase, discard,
terminate, revoke, kill, reset and their like) runs only with --yes: without
it a terminal is asked once, and a pipe, a script or --json is refused
(req.invalid.params, exit 2) before anything is sent. Nothing else prompts,
nothing pages, and colour appears only on a terminal without NO_COLOR.

  arbor docs get docs/agent.md
  arbor session list --env play --json | jq '.sessions[] | {id, status}'`

// The help's command groups.
const (
	groupProject  = "project"
	groupNode     = "node"
	groupOperator = "operator"
)

// newRoot is the arbor binary's tree.
func newRoot() *cobra.Command { return NewRoot() }

// NewRoot builds the command tree: Arbor's commands and flags. The
// environment must already hold what .env sets (Main loads it first): flag
// defaults read it here. opts are the tests' seam (Main passes none): they
// are applied to every node a command builds (serve, node, run, dev watch),
// so a test can hand the CLI's node a scripted provider registry. The
// documentation arbor docs reads is the one arbor.WithDocs among them gives.
func NewRoot(opts ...arbor.Option) *cobra.Command {
	return rootOf(&cliConfig{arborOpts: opts, docs: docsOf(opts)})
}

// rootOf is NewRoot over a config the caller made (the tests' seams).
func rootOf(cfg *cliConfig) *cobra.Command {
	root := &cobra.Command{
		Use:           binaryName,
		Short:         binaryShort,
		Long:          binaryLong,
		SilenceUsage:  true,
		SilenceErrors: true,
		Version:       versionString(),
	}
	root.SetVersionTemplate(binaryName + " {{.Version}}\n")
	pf := root.PersistentFlags()
	// --env-file has already taken effect by the time cobra parses it: Main
	// pre-scans argv for it and loads the file(s) before newRoot() (this
	// function) runs, so that every envOr(...) default below sees what it
	// set. It is registered here only so --help documents it and an unknown
	// flag error is never raised for it; var is otherwise unused.
	var envFile []string
	pf.StringArrayVar(&envFile, "env-file", nil, "dotenv file to load before anything reads the environment (repeatable; env ARBOR_ENV_FILE; default: .env in the working directory when present); existing environment variables always win over the file")
	pf.StringVar(&cfg.PostgresURL, "postgres", envOr("ARBOR_POSTGRES_URL", "postgres://localhost/arbor?sslmode=disable"), "Postgres connection URL")
	pf.StringVar(&cfg.RedisAddr, "redis", envOr("ARBOR_REDIS_ADDR", "localhost:6379"), "Redis/MemoryDB address")
	pf.IntVar(&cfg.RedisReaders, "redis-readers", envInt("ARBOR_REDIS_READERS"), fmt.Sprintf("Redis: the pool of connections for blocking reads, one for each tail (an open event stream) the node has, apart from the commands' pool so a command never waits behind a tail (env ARBOR_REDIS_READERS; 0 = %d). A fixed number, not a multiple of the CPUs, since tails do not scale with cores. Read it against the server's client limit (maxclients, 10,000 by default): each node holds this many plus ten connections a CPU for its commands. When tails outnumber it they wait for each other, never a command", arbor.DefaultRedisReaders))
	pf.StringVar(&cfg.OTLPEndpoint, "otlp", envOr("ARBOR_OTLP_ENDPOINT", ""), "OTLP/HTTP collector: host:port (plain HTTP) or a base URL such as https://cloud.langfuse.com/api/public/otel; headers from OTEL_EXPORTER_OTLP_HEADERS, OTEL_LOGS_EXPORTER=none / OTEL_METRICS_EXPORTER=none skip a signal (empty disables)")
	pf.StringVar(&cfg.Store, "store", envOr("ARBOR_STORE", ""), "coordination store: memory | sqlite[:path] | postgres://... (default: --postgres)")
	pf.StringVar(&cfg.Ephemeral, "ephemeral", envOr("ARBOR_EPHEMERAL", ""), "ephemeral store: memory | redis:<addr> (default: redis beside postgres, memory otherwise)")
	pf.StringVar(&cfg.DataDir, "data-dir", envOr("ARBOR_DATA_DIR", ""), "where the local profile keeps arbor.db and artifacts/ (default ~/.arbor)")
	pf.BoolVar(&cfg.InMemory, "in-memory", envOr("ARBOR_IN_MEMORY", "") == "1", "--store memory --ephemeral memory: nothing survives the process")
	pf.StringVar(&cfg.Secret, "secret", envOr("ARBOR_SECRET", "dev-secret-change-me"), "HS256 secret for tokens")
	pf.StringVar(&cfg.Auth, "auth", envOr("ARBOR_AUTH", ""), "authenticator chain, in order: users | jwt | local | none (default jwt; serve and run default to local,jwt). users = managed identities (invites redeemed for revocable tokens, a setup URL on first start); it always runs first, e.g. users,local,jwt")
	pf.StringVar(&cfg.Env, "env", localEnv, "the environment to talk to: local (this project's dev node, arbor dev watch) or a name arbor.yaml lists (arbor env set); --server and --token override")
	pf.StringVar(&cfg.Server, "server", envOr("ARBOR_SERVER", ""), "node base URL for the operator's commands (default: the project's --env; outside a project "+defaultServer+"); on a project's command, overrides --env's host")
	pf.StringVar(&cfg.Token, "token", envOr("ARBOR_TOKEN", ""), "bearer token for the operator's commands; on a project's command, overrides --env's stored token")
	pf.StringVar(&cfg.CA, "ca", envOr("ARBOR_CA", ""), "PEM root certificate to trust for client commands (e.g. mkcert's rootCA.pem; default: certs/rootCA.pem when present)")

	root.AddGroup(
		&cobra.Group{ID: groupProject, Title: "Project: build an app in a directory, ship it to environments, talk to it (--env)"},
		&cobra.Group{ID: groupNode, Title: "Node: run Arbor"},
		&cobra.Group{ID: groupOperator, Title: "Operator: a node's shell (--env inside a project, or --server and --token)"},
	)
	group := func(id string, cmds ...*cobra.Command) {
		for _, c := range cmds {
			c.GroupID = id
			root.AddCommand(c)
		}
	}
	group(groupProject, newInitCmd(), newEnvCmd(cfg), newDevCmd(cfg), newDeployCmd(cfg), newReleaseCmd(cfg), newRevisionCmd(cfg), newLabelCmd(cfg), newIngressCmd(cfg), newSettingsCmd(cfg), newDraftCmd(cfg),
		newPullCmd(cfg), newNpmCmd(), newSessionCmd(cfg), newScheduleCmd(cfg), newConnectionCmd(cfg), newQualityCmd(cfg), newDocsCmd(cfg))
	group(groupNode, newServeCmd(cfg), newNodeCmd(cfg), newRunCmd(cfg), newUplinkEdgeCmd())
	group(groupOperator, newAdminCmd(cfg), newTraceCmd(cfg), newStatsCmd(cfg), newMetricsCmd(cfg), newSoakCmd(cfg), newSeedCmd(cfg), newBuildCmd())
	refuseUnknownCommands(root)
	return root
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func printJSON(v any) error {
	enc := jsonEncoder(os.Stdout)
	return enc.Encode(v)
}

// versionString is what --version prints: the build's version, commit and
// time (ldflags, or the VCS stamp Go embeds), and whether the SDK's
// declarations (make sdk-types) were embedded, which a release's smoke
// step can check.
func versionString() string {
	return buildString() + "; " + sdkTypesString(len(tsgen.SDKDeclarations()) > 0)
}

// sdkTypesString is --version's word for the SDK's declarations.
func sdkTypesString(embedded bool) string {
	if embedded {
		return "sdk-types: embedded"
	}
	return "sdk-types: missing (make sdk-types)"
}

// buildString is the build's version, commit and time.
func buildString() string {
	v := arbor.NewDescriber(func(string) string { return "" }, nil)(context.Background())
	out := v.Version
	if v.Commit != "" {
		out += " (" + v.Commit
		if v.BuiltAt != "" {
			out += ", " + v.BuiltAt
		}
		out += ")"
	}
	return out
}
