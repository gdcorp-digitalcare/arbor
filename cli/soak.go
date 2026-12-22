package cli

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/cli/soak"
	"github.com/loaapp/arbor/domain"
)

// soakAPI is the CLI client as the soak runner calls it.
type soakAPI struct{ c *client }

func (a soakAPI) Do(ctx context.Context, method, path string, body, out any) error {
	return a.c.do(ctx, method, path, body, out)
}

func (a soakAPI) Get(ctx context.Context, path string) ([]byte, error) { return a.c.get(ctx, path) }

func (a soakAPI) Stream(ctx context.Context, path string, opened func(), frame func(event, id, data string)) error {
	return a.c.streamOpened(ctx, path, opened, frame)
}

// pooled is a client like c whose transport keeps n idle connections per
// host: a load holds a request or a tail open per session and follower,
// and the default two idle per host would open a new connection for
// nearly every request.
func pooled(c *http.Client, n int) *http.Client {
	base, ok := c.Transport.(*http.Transport)
	if !ok || base == nil {
		base = http.DefaultTransport.(*http.Transport)
	}
	tr := base.Clone()
	tr.MaxIdleConns, tr.MaxIdleConnsPerHost = n, n
	dial := tr.DialContext
	if dial == nil {
		dial = (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	}
	tr.DialContext = limitDials(dial, loadDials)
	return &http.Client{Transport: tr, Timeout: c.Timeout}
}

// loadDials bounds the load client's connects in flight: a burst past the
// node's listen backlog (128 on macOS, kern.ipc.somaxconn) is reset.
const loadDials = 32

// limitDials is dial with at most n connects in flight at once.
func limitDials(dial func(ctx context.Context, network, addr string) (net.Conn, error), n int) func(ctx context.Context, network, addr string) (net.Conn, error) {
	slots := make(chan struct{}, n)
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		defer func() { <-slots }()
		return dial(ctx, network, addr)
	}
}

// runLoad is `arbor soak --load`: the sessions spread over --server and
// every --servers node, as one token.
func runLoad(cmd *cobra.Command, cl *client, opts soak.Options, lo soak.LoadOptions, servers []string) error {
	lo.App, lo.Root, lo.Turns, lo.Params, lo.Live, lo.OutDir, lo.TurnTimeout, lo.Log =
		opts.App, opts.Root, opts.Turns, opts.Params, opts.Live, opts.OutDir, opts.TurnTimeout, cmd.ErrOrStderr()
	lo.Sessions, lo.TurnsPerSession = opts.Sessions, opts.MaxTurns
	hc := pooled(cl.http, 2*(lo.Sessions+lo.Followers)+16)
	var apis []soak.Streamer
	for _, s := range append([]string{cl.server}, servers...) {
		c := *cl
		c.server, c.http = strings.TrimRight(s, "/"), hc
		apis = append(apis, soakAPI{&c})
		lo.Servers = append(lo.Servers, c.server)
	}
	rep, err := soak.RunLoad(cmd.Context(), apis, lo)
	if rep != nil {
		soak.LoadSummary(cmd.OutOrStdout(), rep)
	}
	return err
}

// newSoakCmd is `arbor soak`: drive scripted conversations through a node's
// API and report latency, cost, calls, events, prefix stability and
// findings (docs/soak.md).
func newSoakCmd(cfg *cliConfig) *cobra.Command {
	var turnsFile, params, out string
	var load bool
	var servers []string
	opts := soak.Options{}
	lo := soak.LoadOptions{}
	c := &cobra.Command{
		Use:   "soak --app <app> [--root <root>] [--turns file] [--sessions N] [--stop-micros N] [--out dir] [--params json] [--live]",
		Short: "Drive scripted conversations through a node and report latency, cost, calls, cache-friendliness and anomalies",
		Long: `Opens --sessions sessions on --app (in parallel), sends each line of
--turns as a user message to the session's entry agent, and waits for the
reply by polling the session ledger for the entry agent's next reply row
(or a park, or --turn-timeout). After each turn it reads the session's
spend and stops that session once spent_micros passes --stop-micros.

Each session is snapshotted under --out/<session>/ (ledger, costs, memory,
session, the driver's turns, and every entry-agent model exchange, api keys
redacted) and analyzed: report.md and report.json land in --out, and a
summary with the findings prints here. See docs/soak.md.

Without --live, the soak refuses a node whose model is a real provider:
a server that is not on loopback, app settings that pin a network model,
or a first session whose pinned model config is one (that session is
terminated before any message). A soak that spends money must be explicit.

The token needs sessions:create, sessions:write, admin:read, and
sessions:read_all (an operator's: the ledger and the session's notes).

With --load it measures a node instead (docs/soak.md "Load"): --sessions
sessions opened at once (spread over --server and every --servers node),
each driven through --max-turns turns (the turns cycled), each reply waited
for on the root's SSE tail, --followers passive tails beside them; it
reports opens, posts, turns and steps per second and their latency, from
the driver's clock and the nodes' own metrics (GET /v1/admin/metrics before
and after; the token also needs admin:read), into --out/load.md and
load.json. --label names the run and each --note adds a line to its method.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cl := cfg.operatorClient(cmd)
			opts.Server = cl.server
			opts.Turns = soak.DefaultTurns()
			if turnsFile != "" {
				raw, err := os.ReadFile(turnsFile)
				if err != nil {
					return domain.Invalid("cannot read the turns file", domain.FieldDetail("turns", "io", err.Error()))
				}
				opts.Turns = soak.ParseTurns(string(raw))
			}
			if params != "" {
				if !json.Valid([]byte(params)) || params[0] != '{' {
					return domain.Invalid("params must be a JSON object", domain.FieldDetail("params", "type.object", params))
				}
				opts.Params = json.RawMessage(params)
			}
			if out == "" {
				out = filepath.Join("soak-out", time.Now().UTC().Format("20060102-150405"))
			}
			opts.OutDir = out
			opts.Log = cmd.ErrOrStderr()
			if load {
				return runLoad(cmd, cl, opts, lo, servers)
			}
			res, err := soak.Run(cmd.Context(), soakAPI{cl}, opts)
			if res != nil {
				soak.Summary(cmd.OutOrStdout(), res)
			}
			return err
		},
	}
	f := c.Flags()
	f.StringVar(&opts.App, "app", "", "the app to soak (required)")
	f.StringVar(&opts.Root, "root", "", "the root the sessions talk to, through the ingress latest (default: the first the app exposes)")
	f.StringVar(&turnsFile, "turns", "", "a file of user messages, one per line (# comments and blank lines skipped); default: the built-in customer-care conversation")
	f.IntVar(&opts.Sessions, "sessions", 1, "sessions to drive at once, each through every turn")
	f.IntVar(&opts.MaxTurns, "max-turns", 0, "send at most this many turns per session (0 = the whole file)")
	f.Int64Var(&opts.StopMicros, "stop-micros", 800000, "stop a session once its spent_micros passes this (0 = never)")
	f.Int64Var(&opts.BudgetMicros, "budget-micros", 0, "the session budget to ask for at create (0 = the app's)")
	f.StringVar(&params, "params", "", `session params, a JSON object (e.g. '{"customer_id":"C-1001"}' for care)`)
	f.StringVar(&out, "out", "", "where snapshots and the report go (default ./soak-out/<UTC timestamp>)")
	f.BoolVar(&opts.Live, "live", false, "allow a node whose model is a real provider: this spends real money")
	f.DurationVar(&opts.TurnTimeout, "turn-timeout", 2*time.Minute, "how long one turn may take to reply before it counts as unanswered")
	f.DurationVar(&opts.Poll, "poll", 500*time.Millisecond, "how often the ledger is polled while waiting for a reply")
	f.BoolVar(&load, "load", false, "measure the node(s) instead: throughput and latency of many sessions at once (docs/soak.md \"Load\")")
	f.IntVar(&lo.Followers, "followers", 0, "with --load: passive SSE tails on the sessions' roots, one per session in order (wrapping)")
	f.StringSliceVar(&servers, "servers", nil, "with --load: more nodes (base URLs, the same token) the sessions are spread over beside --server")
	f.IntVar(&lo.OpenConcurrency, "open-concurrency", 64, "with --load: opens and tail connects in flight at once (a burst past the listener's backlog is reset)")
	f.StringVar(&lo.Label, "label", "", "with --load: the run's name in the report")
	f.StringArrayVar(&lo.Notes, "note", nil, "with --load: a line of the method for the report (what ran where, what was mocked); repeatable")
	_ = c.MarkFlagRequired("app")
	return c
}
