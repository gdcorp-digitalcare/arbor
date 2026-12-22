package cli

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/uplink"
	"github.com/loaapp/arbor/uplink/edge"
	"github.com/loaapp/arbor/uplink/uplinktest"
)

// CodeConformanceFailed is how `arbor uplink-edge conformance` ends when a
// check failed (exit 1).
const CodeConformanceFailed = "conformance.failed"

// CodeEdgeUnreachable is how `arbor uplink-edge conformance` ends when the
// edge's origin does not answer at all (exit 6).
const CodeEdgeUnreachable = "unavailable.uplink_edge"

// systemClock is the uplink packages' clock on the wall clock.
type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

func (systemClock) AfterFunc(d time.Duration, f func()) uplink.Timer { return time.AfterFunc(d, f) }

// referenceEdgeOptions are what `arbor uplink-edge` serves the reference
// edge with.
type referenceEdgeOptions struct {
	domain, callbackHost, token string
}

// newReferenceEdge is the reference edge as `arbor uplink-edge` runs it:
// plain HTTP (an origin http://<app>--<tenant>.<domain>), the document's
// limits, the wall clock, uuids. A dial token is <app>--<tenant>:<secret>,
// naming the app it is for, its secret the token (any secret when the token
// is empty, which only a loopback listener allows).
func newReferenceEdge(o referenceEdgeOptions) (*edge.Edge, error) {
	verify := func(_ context.Context, tok, _, _ string) (edge.Claims, bool) {
		label, secret, ok := strings.Cut(tok, ":")
		app, tenant, ok2 := strings.Cut(label, "--")
		if !ok || !ok2 || app == "" || tenant == "" {
			return edge.Claims{}, false
		}
		if o.token != "" && subtle.ConstantTimeCompare([]byte(secret), []byte(o.token)) != 1 {
			return edge.Claims{}, false
		}
		return edge.Claims{App: app, Tenant: tenant}, true
	}
	return edge.New(edge.Options{Domain: o.domain, Scheme: "http", CallbackHost: o.callbackHost, Verify: verify, Clock: systemClock{},
		IDs: func() string { return "ws_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16] }})
}

// newUplinkEdgeCmd is `arbor uplink-edge`: the Uplink's reference edge
// (docs/uplink-protocol.md §13.1) on a loopback port, for a person to try
// a client against, and its one command, conformance.
func newUplinkEdgeCmd() *cobra.Command {
	var listen, domainName, callbackHost, tokenEnv string
	c := &cobra.Command{
		Use:   "uplink-edge [--listen 127.0.0.1:7444] [--domain uplink.localhost] [--callback-host id.uplink.localhost] [--token-env ARBOR_UPLINK_EDGE_TOKEN]",
		Short: "Serve the Uplink's reference edge (uplink/1) on a loopback port",
		Long: `Serves the reference edge of the Uplink protocol, uplink/1
(docs/uplink-protocol.md), in one process over plain HTTP: a node (or any
client of the protocol) dials ws://<app>--<tenant>.<domain>:<port>/.well-known/loa-uplink
and callers reach the app at http://<app>--<tenant>.<domain>:<port>. Every
host of the domain is an app's (*.localhost resolves to this machine on
most systems; else use curl --connect-to or an /etc/hosts line). A tenant's
OAuth callback is http://<callback host>:<port>/t/<tenant>/callback.

A dial's bearer is <app>--<tenant>:<secret>, the app it is for (a dial at
another app's host is 403) and a secret that must be the value of the
variable --token-env names; with it unset or empty any secret is admitted,
which only a loopback --listen allows.
The edge keeps nothing on disk: a restart drops every socket.

Its one command, conformance, runs the protocol's conformance suite against
an edge (arbor uplink-edge conformance --help).

  arbor uplink-edge
  ARBOR_UPLINK_EDGE_TOKEN=$(openssl rand -hex 16) arbor uplink-edge --listen 127.0.0.1:7444`,
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return unknownCommand(cmd, args[0], jsonSet(cmd))
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
			token := os.Getenv(tokenEnv)
			host, _, err := net.SplitHostPort(listen)
			if err != nil {
				return domain.Invalid("--listen is host:port", domain.FieldDetail("listen", "format", listen))
			}
			if token == "" && host != "127.0.0.1" && host != "localhost" && host != "::1" {
				return domain.Invalid("a reference edge off loopback needs its dial token: set the variable --token-env names",
					domain.FieldDetail("token_env", "required", tokenEnv))
			}
			e, err := newReferenceEdge(referenceEdgeOptions{domain: domainName, callbackHost: callbackHost, token: token})
			if err != nil {
				return domain.Invalid(err.Error())
			}
			srv := &http.Server{Addr: listen, Handler: e, ReadHeaderTimeout: 10 * time.Second}
			go func() {
				<-ctx.Done()
				shut, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				_ = srv.Shutdown(shut)
			}()
			logger.InfoContext(ctx, "uplink-edge: serving uplink/1", "listen", listen, "hosts", "<app>--<tenant>."+domainName, "callback", callbackHost)
			if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				return domain.Unavailable("the reference edge stopped", err)
			}
			return nil
		},
	}
	c.Flags().StringVar(&listen, "listen", "127.0.0.1:7444", "the address to serve on")
	c.Flags().StringVar(&domainName, "domain", "uplink.localhost", "the tunnel domain: an app's host is <app>--<tenant>.<domain>")
	c.Flags().StringVar(&callbackHost, "callback-host", "id.uplink.localhost", "the host of the tenants' OAuth callback (/t/<tenant>/callback)")
	c.Flags().StringVar(&tokenEnv, "token-env", "ARBOR_UPLINK_EDGE_TOKEN", "the environment variable holding the secret a dial token must carry (unset or empty: any, on loopback only)")
	c.Flags().Bool("json", false, "print a failure as the error envelope (JSON) on stderr")
	_ = c.Flags().MarkHidden("json")
	c.AddCommand(newUplinkConformanceCmd())
	return c
}

// newUplinkConformanceCmd is `arbor uplink-edge conformance`: the Uplink's
// conformance suite (uplink/uplinktest) against any edge that claims
// uplink/1, for an implementer who has the binary and the document, not
// Arbor's source.
func newUplinkConformanceCmd() *cobra.Command {
	var endpoint, dial, tokenEnv, callback, connect string
	var checks []string
	var asJSON bool
	var timeout time.Duration
	c := &cobra.Command{
		Use:   "conformance --endpoint <tunnel origin> [--dial <wss url>] [--token-env ARBOR_UPLINK_TOKEN] [--callback <url>] [--connect host:port] [--check <name>]... [--timeout 3m] [--json]",
		Short: "Run the Uplink's conformance suite against an edge",
		Long: `Runs the conformance suite of uplink/1 (docs/uplink-protocol.md §12, "How to
run it") against the edge serving --endpoint, an app's tunnel origin
(https://<app>--<tenant>.<tunnel domain>), and reports each check by name:
ok, FAIL with what the protocol expected and what the edge did (and the
document's section), or skip with its reason. The suite plays both ends: a
scripted node that dials the edge (at --dial, by default the origin's host at
/.well-known/loa-uplink) and answers what each check scripts, and a caller
over HTTP at the origin. The checks run one after another; every node a check
dials is closed when it ends, pass or fail. Run it against an app no real node
serves: the suite's nodes take its requests.

The dial token, a token of the tenant's issuer for the origin's app
(audience edge:uplink, scope edge.uplink:connect), is read from the variable
--token-env names, never a flag value. --callback is the tenant's OAuth
callback URL at the edge (callback/1); without it the forward half of
CallbackForwardedUndeclared is skipped. --connect opens every connection to
one address whatever its host (an edge before its DNS, a local one), TLS
still naming the URL's host.

Four checks need an edge that can be driven from inside (the reference's
clock, a deploy, a 1001, a restart, an eviction) and are skipped against any
other with the document's reason; IdleStreamReset waits out the edge's
idle_ms, so --timeout must exceed it by 20 seconds (the default does for the
document's two minutes).

Exit 0 when every check passed or was skipped, 1 when one failed
(conformance.failed); an origin that does not answer at all is
unavailable.uplink_edge (exit 6). --json prints {endpoint, dial, callback,
checks: [{name, status, failures, section, about, reason}], passed, failed,
skipped}.

With the token in ARBOR_UPLINK_TOKEN (or the variable --token-env names):

  arbor uplink-edge conformance --endpoint https://support--acme.example-tunnel.net
  arbor uplink-edge conformance --endpoint https://support--acme.example-tunnel.net --callback https://id.example/t/<tenant id>/callback
  arbor uplink-edge conformance --endpoint https://support--acme.example-tunnel.net --check TwoFleets --check UnknownFrame
  arbor uplink-edge conformance --endpoint http://support--acme.uplink.localhost:7444 --connect 127.0.0.1:7444
  arbor uplink-edge conformance --endpoint https://support--acme.example-tunnel.net --json | jq '.checks[] | select(.status == "fail")'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			if endpoint == "" {
				return domain.Invalid("--endpoint is required: the app's tunnel origin, https://<app>--<tenant>.<domain>", domain.FieldDetail("endpoint", "required", "a URL"))
			}
			if _, _, _, _, _, err := uplinktest.ParseOrigin(strings.TrimSuffix(endpoint, "/")); err != nil {
				return domain.Invalid("--endpoint: "+err.Error(), domain.FieldDetail("endpoint", "format", endpoint))
			}
			if dial != "" {
				if u, err := url.Parse(dial); err != nil || (u.Scheme != "ws" && u.Scheme != "wss") || u.Host == "" {
					return domain.Invalid("--dial is a ws or wss URL", domain.FieldDetail("dial", "format.url", dial))
				}
			}
			if callback != "" {
				if u, err := url.Parse(callback); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
					return domain.Invalid("--callback is an http(s) URL", domain.FieldDetail("callback", "format.url", callback))
				}
			}
			names := uplinktest.Names()
			for _, n := range checks {
				known := false
				for _, k := range names {
					known = known || k == n
				}
				if !known {
					return domain.Invalid(fmt.Sprintf("%q is not a check of the suite; its checks: %s", n, strings.Join(names, ", ")),
						domain.FieldDetail("check", "unknown", n))
				}
			}
			token := os.Getenv(tokenEnv)
			if token == "" {
				return domain.Invalid("--token-env names a variable that is unset or empty: the suite's nodes dial with that token",
					domain.FieldDetail("token_env", "required", tokenEnv))
			}
			ep := uplinktest.Endpoint{Origin: strings.TrimSuffix(endpoint, "/"), Dial: dial, Token: token, Callback: callback}
			if connect != "" {
				if _, _, err := net.SplitHostPort(connect); err != nil {
					return domain.Invalid("--connect is host:port", domain.FieldDetail("connect", "format", connect))
				}
				ep.NetDial = func(ctx context.Context, network, _ string) (net.Conn, error) {
					var d net.Dialer
					return d.DialContext(ctx, network, connect)
				}
			}
			rep, err := uplinktest.CheckEndpoint(ctx, ep, uplinktest.Options{Only: checks, Timeout: timeout})
			if err != nil {
				var un *uplinktest.Unreachable
				if errors.As(err, &un) {
					return domain.New(CodeEdgeUnreachable, err.Error()).WithRetryable(true)
				}
				return domain.Invalid(err.Error())
			}
			passed, failed, skipped := rep.Counts()
			body := map[string]any{"endpoint": rep.Origin, "dial": dialOf(rep), "callback": rep.Callback, "checks": rep.Results,
				"passed": passed, "failed": failed, "skipped": skipped}
			if err := emit(cmd.OutOrStdout(), asJSON, body, func(w io.Writer) error { return printUplinkConformance(w, rep) }); err != nil {
				return err
			}
			if failed > 0 {
				return domain.New(CodeConformanceFailed, fmt.Sprintf("%d of %d checks failed against %s", failed, len(rep.Results), rep.Origin))
			}
			return nil
		},
	}
	c.Flags().StringVar(&endpoint, "endpoint", "", "the app's tunnel origin, https://<app>--<tenant>.<tunnel domain> (required)")
	c.Flags().StringVar(&dial, "dial", "", "the dial's WebSocket URL (default the origin's host at "+uplink.DialPath+")")
	c.Flags().StringVar(&tokenEnv, "token-env", "ARBOR_UPLINK_TOKEN", "the environment variable holding a dial token for the origin's app (required)")
	c.Flags().StringVar(&callback, "callback", "", "the tenant's OAuth callback URL at the edge (empty: the callback's forward is not checked)")
	c.Flags().StringVar(&connect, "connect", "", "open every connection to this host:port whatever its URL's host")
	c.Flags().StringArrayVar(&checks, "check", nil, "run only this check (repeatable): "+strings.Join(uplinktest.Names(), ", "))
	c.Flags().DurationVar(&timeout, "timeout", uplinktest.DefaultTimeout, "how long one check may run")
	addJSONFlag(c, &asJSON, "print {endpoint, dial, callback, checks, passed, failed, skipped}")
	return c
}

// dialOf is the dial the run used.
func dialOf(rep uplinktest.Report) string {
	if rep.Dial != "" {
		return rep.Dial
	}
	ws := "wss"
	if strings.HasPrefix(rep.Origin, "http://") {
		ws = "ws"
	}
	return ws + "://" + strings.SplitN(rep.Origin, "://", 2)[1] + uplink.DialPath
}

// printUplinkConformance is the run in lines: the addresses, a line per
// check (its failures indented under it), the summary.
func printUplinkConformance(w io.Writer, rep uplinktest.Report) error {
	fmt.Fprintf(w, "%s: dialed at %s\n", rep.Origin, dialOf(rep))
	for _, r := range rep.Results {
		switch r.Status {
		case uplinktest.StatusPass:
			fmt.Fprintf(w, "ok   %s\n", r.Name)
		case uplinktest.StatusSkip:
			fmt.Fprintf(w, "skip %s: %s\n", r.Name, r.Reason)
		default:
			fmt.Fprintf(w, "FAIL %s (%s): %s\n", r.Name, r.Section, r.About)
			for _, f := range r.Failures {
				for i, line := range strings.Split(f, "\n") {
					mark := "  - "
					if i > 0 {
						mark = "    "
					}
					fmt.Fprintf(w, "    %s%s\n", mark, line)
				}
			}
		}
	}
	passed, failed, skipped := rep.Counts()
	fmt.Fprintf(w, "%d passed, %d failed, %d skipped\n", passed, failed, skipped)
	return nil
}
