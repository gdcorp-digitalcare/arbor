// Package uplinktest is the Uplink's conformance suite (docs/uplink-protocol.md
// §12): every check the document names of an edge, each a scenario over a
// small T, run against Arbor's reference edge in process and against any
// edge by its addresses (Loa Edge Services' Worker among them). A check
// plays both ends against the edge: a scripted node (Node) that dials with
// a token and answers what the check scripts, and a caller over HTTP at the
// app's public host. An edge passes every check, or it is not uplink/1.
//
// One list of scenarios, two entry points: Run, the tests' (a fresh edge
// per scenario, its Control driving what only the reference can be told:
// its clock, a deploy's goaway, a 1001, a restart, an eviction), and Check
// (check.go), a run outside a test against one long-lived edge, which
// `arbor uplink-edge conformance` drives. A check that needs the Control
// is skipped against an edge without one, with the document's reason, and
// so is the half of one that needs what was not given (the tenant's
// callback URL).
//
// The checks of the node's client (SubprotocolIsAToken, LengthPromised,
// UnmarkedIngressNotExposed, and the client halves of the faults) come
// with uplink/client: this suite holds an edge to the protocol.
package uplinktest

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/loaapp/arbor/uplink"
)

// T is what a scenario needs of its test: what testify's assertions use
// (Errorf, FailNow, Helper), and Name, Skip and Cleanup. *testing.T
// satisfies it, and so does Check's recorder, whose FailNow and Skip end
// the scenario alone.
type T interface {
	Errorf(format string, args ...any)
	FailNow()
	Helper()
	Name() string
	Skip(args ...any)
	Cleanup(func())
}

var _ T = (*testing.T)(nil)

// Edge is an edge under test, by its addresses.
type Edge struct {
	// Origin is the app's public origin through the tunnel,
	// scheme://<app>--<tenant>.<tunnel domain>[:port]: the callers' base,
	// and the app and tenant every check names.
	Origin string
	// Dial is the dial's WebSocket URL ("": the origin's host at
	// /.well-known/loa-uplink, ws or wss by the origin's scheme).
	Dial string
	// Token is a dial token for the origin's app (audience edge:uplink, the
	// scope edge.uplink:connect, identity-protocol.md §3).
	Token string
	// Callback is the tenant's OAuth callback URL at the edge (callback/1,
	// §10.1); "": the forward half of CallbackForwardedUndeclared is not
	// checked.
	Callback string
	// NetDial opens every connection the suite makes, callers' and dials'
	// (nil: the network, by each URL's host).
	NetDial func(ctx context.Context, network, addr string) (net.Conn, error)
	// TLS is the configuration of https and wss (nil: the system's).
	TLS *tls.Config
	// Control is what only an edge in process can be told (nil: an edge by
	// URL, its checks that need it skipped).
	Control Control
}

// Control is the reference edge's side door, for the checks a remote
// edge cannot be driven through.
type Control interface {
	// Advance moves the edge's clock, firing its timers that come due.
	Advance(d time.Duration)
	// Goaway sends goaway with reason and grace to every socket.
	Goaway(reason string, grace time.Duration)
	// Close1001 closes every socket with 1001.
	Close1001()
	// Restart drops every socket with no close frame and forgets every
	// object: a redeploy.
	Restart()
	// Evict puts the app's object to sleep (false: a stream is open).
	Evict(app string) bool
	// Handled is how many messages and requests the app's object handled.
	Handled(app string) int
}

// RunTimeout bounds one scenario of Run: a guard against a hang only.
const RunTimeout = 30 * time.Second

// Open is a fresh edge for one scenario.
type Open func(t *testing.T) Edge

// Run runs every scenario against fresh edges from open: the tests' entry.
func Run(t *testing.T, open Open) {
	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			e := open(t)
			if sc.reference != "" && e.Control == nil {
				t.Skip(sc.reference)
			}
			// a hang guard: a check waits on what the edge does, never on time
			ctx, cancel := context.WithTimeout(context.Background(), RunTimeout)
			defer cancel()
			c, err := newCase(t, ctx, e, sc.name)
			if err != nil {
				t.Fatal(err)
			}
			sc.run(c)
		})
	}
}

// scenario is one named check: the document's section it holds an edge
// to, what it verifies (for a reader of its failure), and, for a check
// that needs the reference's Control, the reason an edge by URL skips it.
type scenario struct {
	name      string
	section   string
	about     string
	reference string
	run       func(c *Case)
}

// Names are the checks' names in the order they run.
func Names() []string {
	out := make([]string, 0, len(scenarios))
	for _, sc := range scenarios {
		out = append(out, sc.name)
	}
	return out
}

// Case is one scenario's run: its T, its context, the edge, and the app
// and hosts the edge's origin names.
type Case struct {
	t      T
	ctx    context.Context
	edge   Edge
	name   string
	scheme string // the origin's
	host   string // the origin's host, with its port
	app    string
	tenant string
	domain string
	dial   *url.URL
	client *http.Client
	dialer *http.Client // the nodes' dials: HTTP/1.1, the upgrade's

	mu     sync.Mutex
	bodies []io.Closer // started responses' bodies, closed when the check ends
}

// FleetID is the fleet every node of a run declares (one for every run, so
// that a run's sockets never meet another run's as a second fleet); the
// TwoFleets check's second node declares OtherFleetID.
const (
	FleetID      = "uplink-conformance"
	OtherFleetID = "uplink-conformance-b"
)

// ParseOrigin is the app, tenant and tunnel domain an origin names, its
// host <app>--<tenant>.<domain>.
func ParseOrigin(origin string) (scheme, host, app, tenant, domain string, err error) {
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" {
		return "", "", "", "", "", fmt.Errorf("the origin %q is not scheme://<app>--<tenant>.<domain>", origin)
	}
	label, rest, ok := strings.Cut(strings.ToLower(u.Hostname()), ".")
	a, tn, ok2 := strings.Cut(label, "--")
	if !ok || !ok2 || a == "" || tn == "" || rest == "" || strings.Contains(tn, "--") {
		return "", "", "", "", "", fmt.Errorf("the origin's host %q is not <app>--<tenant>.<domain> (uplink-edge.md §1)", u.Hostname())
	}
	return u.Scheme, strings.ToLower(u.Host), a, tn, rest, nil
}

func newCase(t T, ctx context.Context, e Edge, name string) (*Case, error) {
	scheme, host, app, tenant, domain, err := ParseOrigin(e.Origin)
	if err != nil {
		return nil, err
	}
	dial := e.Dial
	if dial == "" {
		ws := "wss"
		if scheme == "http" {
			ws = "ws"
		}
		dial = ws + "://" + host + uplink.DialPath
	}
	du, err := url.Parse(dial)
	if err != nil || (du.Scheme != "ws" && du.Scheme != "wss") || du.Host == "" {
		return nil, fmt.Errorf("the dial %q is not a ws or wss URL", dial)
	}
	tr := &http.Transport{TLSClientConfig: e.TLS, ForceAttemptHTTP2: true, MaxIdleConnsPerHost: 16, DisableCompression: false}
	if e.NetDial != nil {
		tr.DialContext = e.NetDial
	} else {
		tr.DialContext = (&net.Dialer{Timeout: 30 * time.Second}).DialContext
	}
	client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	dt := &http.Transport{TLSClientConfig: e.TLS, DialContext: tr.DialContext, TLSNextProto: map[string]func(string, *tls.Conn) http.RoundTripper{}}
	dialer := &http.Client{Transport: dt, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	c := &Case{t: t, ctx: ctx, edge: e, name: name, scheme: scheme, host: host, app: app, tenant: tenant, domain: domain, dial: du, client: client, dialer: dialer}
	t.Cleanup(func() {
		c.mu.Lock()
		bodies := c.bodies
		c.mu.Unlock()
		for _, b := range bodies {
			_ = b.Close()
		}
		tr.CloseIdleConnections()
		dt.CloseIdleConnections()
	})
	return c, nil
}

// remote says the edge is one by URL, with no Control.
func (c *Case) remote() bool { return c.edge.Control == nil }

// needs skips the check against an edge without a Control.
func (c *Case) needs(why string) {
	c.t.Helper()
	if c.remote() {
		c.t.Skip(why)
	}
}

// advance moves the reference edge's clock; against an edge by URL time
// passes by itself, and the check waits on what the edge does.
func (c *Case) advance(d time.Duration) {
	if c.edge.Control != nil {
		c.edge.Control.Advance(d)
	}
}

// Routes is what the suite's nodes declare for app (the rules of §6.2 for
// one marked http ingress, latest, and one a2a ingress, agents).
func Routes(app string) []string {
	return []string{"* /v1/apps/" + app + "/sessions/", "POST /v1/apps/" + app + "/ingress/latest/", "GET,POST /v1/apps/" + app + "/ingress/agents/roots/",
		"GET,POST,DELETE /v1/apps/" + app + "/connections/", "* /v1/apps/" + app + "/m/", "GET /v1/apps/" + app + "/partitions/", "GET /v1/me", "GET /v1/capabilities"}
}

// session is a path under the check's own session: every request a check
// makes is under /v1/apps/<app>/sessions/<check>/.
func (c *Case) session(rest string) string {
	return "/v1/apps/" + c.app + "/sessions/" + strings.ToLower(c.name) + rest
}

// otherApp is an app name that is not the origin's.
func (c *Case) otherApp() string {
	if c.app == "uplink-other" {
		return "uplink-another"
	}
	return "uplink-other"
}
