package uplinktest

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/uplink"
)

// The reasons a check, or a half of one, is the reference edge's alone.
const (
	whyDeploy  = "Loa's edge never sends goaway deploy (uplink-review.md §3; §2.5): the check exercises a client, and needs an edge that can be told to send it (the reference edge)"
	why1001    = "Loa's edge never sends the close code 1001 (§2.5, §5.1): the check exercises a client, and needs an edge that can be told to send it (the reference edge)"
	whyEvict   = "an edge's hibernation cannot be driven from outside: the reference edge only (§12)"
	whyRestart = "an edge's redeploy cannot be driven from outside: the reference edge only (§12)"
)

// refusedWith fails the check unless the dial was refused at the upgrade
// with status.
func (c *Case) refusedWith(what string, conn *websocket.Conn, err error, status int) {
	c.t.Helper()
	if err == nil {
		_ = conn.CloseNow()
		c.t.Errorf("%s: the edge should refuse the upgrade with %d; it upgraded the socket", what, status)
		return
	}
	var r *refusal
	if !errors.As(err, &r) {
		c.t.Errorf("%s: the edge should refuse the upgrade with %d; the dial failed before an answer: %v", what, status, err)
		return
	}
	if r.Status != status {
		c.t.Errorf("%s: the edge should refuse the upgrade with %d; it answered %d: %s", what, status, r.Status, clip(r.Body))
	}
}

// helloOf is the suite's hello for a node named name.
func (c *Case) helloOf(name string) uplink.Hello { return helloFor(c.app, name) }

// helloFor is the suite's hello for app's node named name.
func helloFor(app, name string) uplink.Hello {
	return uplink.Hello{V: uplink.Version, Node: name, App: app, Fleet: FleetID, Routes: Routes(app)}
}

// refusedHello dials, sends hello as given and expects the close code.
func (c *Case) refusedHello(what string, msg []byte, code int) {
	c.t.Helper()
	conn, err := c.rawDial(dialOpts{})
	require.NoError(c.t, err, "§2.1: the dial with a valid token")
	n := c.connect(conn)
	n.SendRaw(true, msg)
	n.ExpectClose(what, code)
}

func helloText(h uplink.Hello) []byte {
	if h.Routes == nil {
		h.Routes = []string{}
	}
	_, msg, err := uplink.Encode(h)
	if err == nil {
		return msg
	}
	// a hello out of its bounds does not encode: written by hand
	var b strings.Builder
	fmt.Fprintf(&b, `{"t":"hello","v":%q,"node":%q,"app":%q,"fleet":%q,"routes":[`, h.V, h.Node, h.App, h.Fleet)
	for i, r := range h.Routes {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, "%q", r)
	}
	b.WriteString("]}")
	return []byte(b.String())
}

func testDialWithoutToken(c *Case) {
	none := ""
	conn, err := c.rawDial(dialOpts{token: &none})
	c.refusedWith("§2.1: a dial with no Authorization header", conn, err, http.StatusUnauthorized)
	bad := c.edge.Token + "x"
	conn, err = c.rawDial(dialOpts{token: &bad})
	c.refusedWith("§2.1: a dial whose token is not valid (the given token with a byte added)", conn, err, http.StatusUnauthorized)
}

func testDialForAnotherApp(c *Case) {
	h := c.helloOf("conformance-a")
	h.App = c.otherApp()
	c.refusedHello("§2.2: a hello whose app is not the token's and the host's is closed with 4403", helloText(h), uplink.CloseApp)

	if !strings.EqualFold(c.dial.Host, c.host) {
		c.t.Skip("the dial's host is not the origin's (--dial): the 403 half, a dial at another app's host, was not checked; the 4403 half passed")
	}
	other := *c.dial
	other.Host = c.otherApp() + "--" + c.tenant + "." + c.domain
	if p := c.dial.Port(); p != "" {
		other.Host += ":" + p
	}
	conn, err := c.rawDial(dialOpts{url: other.String()})
	var r *refusal
	if err != nil && !errors.As(err, &r) && c.remote() {
		c.t.Skip(fmt.Sprintf("another app's host (%s) could not be reached (%v): the 403 half was not checked; the 4403 half passed", other.Host, err))
	}
	c.refusedWith("§2.1: a dial at another app's host ("+other.Host+") with this app's token", conn, err, http.StatusForbidden)
}

func testDialUnknownVersion(c *Case) {
	for _, offer := range [][]string{{"uplink.2"}, {}} {
		conn, err := c.rawDial(dialOpts{protocols: offer})
		c.refusedWith(fmt.Sprintf("§2.1: a dial offering the subprotocols %q is refused with 426", offer), conn, err, http.StatusUpgradeRequired)
	}
	if !c.remote() {
		conn, err := c.rawDial(dialOpts{protocols: []string{uplink.Version}})
		c.refusedWith("§2.1: the reference edge accepts only uplink.1 at the upgrade, so a dial offering uplink/1 is refused with 426", conn, err, http.StatusUpgradeRequired)
	}
	msg := fmt.Sprintf(`{"t":"hello","v":"uplink/2","node":"conformance-a","app":%q,"fleet":%q,"routes":[]}`, c.app, FleetID)
	c.refusedHello("§2.2: a hello whose v is not uplink/1 is closed with 4426", []byte(msg), uplink.CloseVersion)
}

func testHelloWelcome(c *Case) {
	n := c.node("conformance-a")
	assert.Equal(c.t, uplink.Subprotocol, n.conn.Subprotocol(), "§2.1: the edge answers the upgrade with the subprotocol %s", uplink.Subprotocol)
	w := n.Welcome
	assert.Equal(c.t, strings.TrimSuffix(strings.ToLower(c.edge.Origin), "/"), strings.TrimSuffix(strings.ToLower(w.Origin), "/"),
		"§2.3: welcome's origin is the app's public origin as the edge serves it")
	// Decode refused a welcome with a limit absent or not positive; the
	// rest is what the numbers must allow
	assert.GreaterOrEqual(c.t, w.Limits.Frame, int64(uplink.DataHeader+1), "§2.3: limits.frame carries a data frame")
	assert.LessOrEqual(c.t, len(w.Socket), uplink.MaxSocket, "§2.3: socket is at most 64 bytes")
}

func testHelloBounds(c *Case) {
	for _, bc := range helloBounds(c.app) {
		if bc.welcomed {
			n := c.nodeWith(bc.hello)
			n.Close()
			continue
		}
		c.refusedHello("§2.2: "+bc.what+" is closed with 4400", helloText(bc.hello), uplink.CloseHello)
	}
}

// boundCase is one hello of HelloBoundsEnforced: welcomed, or closed with
// 4400 for being past bound (rules, routes or node).
type boundCase struct {
	what     string
	hello    uplink.Hello
	welcomed bool
	bound    string
}

// helloBounds are HelloBoundsEnforced's hellos for app, each built from
// the bound it tests and none from the app's name, so that for any legal
// name (up to 30 characters) a case at a bound is exactly at it and one
// past is past it alone: the count's cases are short rules of their own,
// well within the bytes' bound, and the bytes' and the node's are one rule
// and one name of exactly the size.
func helloBounds(app string) []boundCase {
	var out []boundCase
	h := helloFor(app, "conformance-a")
	h.Routes = RulesOfCount(uplink.MaxRules)
	out = append(out, boundCase{what: "a hello of 32 rules", hello: h, welcomed: true})
	h.Routes = RulesOfCount(uplink.MaxRules + 1)
	out = append(out, boundCase{what: "a hello of 33 rules", hello: h, bound: "rules"})

	h = helloFor(app, strings.Repeat("n", uplink.MaxNode))
	h.Routes = RoutesOfSize(uplink.MaxRoutesBytes)
	out = append(out, boundCase{what: "a hello whose routes take 1,024 bytes and whose node is 64 bytes", hello: h, welcomed: true})
	h.Routes = RoutesOfSize(uplink.MaxRoutesBytes + 1)
	out = append(out, boundCase{what: "a hello whose routes take 1,025 bytes as JSON", hello: h, bound: "routes"})

	h = helloFor(app, strings.Repeat("n", uplink.MaxNode+1))
	out = append(out, boundCase{what: "a hello whose node is 65 bytes", hello: h, bound: "node"})
	return out
}

// RulesOfCount is n distinct rules (GET /r0, GET /r1, …), whatever the
// app: 33 of them take 354 bytes as JSON, well within MaxRoutesBytes.
func RulesOfCount(n int) []string {
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, fmt.Sprintf("GET /r%d", i))
	}
	return out
}

// RoutesOfSize is one rule taking exactly n bytes as compact JSON (n at
// least 10): ["GET /x…"] is the rule and four bytes of brackets and quotes.
func RoutesOfSize(n int) []string {
	return []string{"GET /" + strings.Repeat("x", n-9)}
}

func testRepeatedHello(c *Case) {
	h := c.helloOf("conformance-a")
	h.Routes = []string{"GET /v1/me"}
	n := c.nodeWith(h)
	held := c.async(c.req(http.MethodGet, "/v1/me", nil))
	o1 := n.Open("§2.2: a request the first hello's routes admit reaches the node")

	p := c.session("/x")
	a := c.do(c.req(http.MethodGet, p, nil))
	c.envelope("§2.2: before the repeated hello, a path its rules do not admit", a, http.StatusNotFound, uplink.CodeNotFoundRoute)

	n.Hello.Routes = []string{"* /v1/apps/" + c.app + "/sessions/"}
	n.Sync()
	c.served("§2.2: after the repeated hello, its routes admit the path", n, c.async(c.req(http.MethodGet, p, nil)), "now")
	a = c.do(c.req(http.MethodGet, "/v1/me", nil))
	c.envelope("§2.2: a repeated hello's routes replace the socket's: the old rule is gone", a, http.StatusNotFound, uplink.CodeNotFoundRoute)

	n.Answer(o1.S, 200, []uplink.Header{{"content-type", "text/plain"}}, []byte("still"))
	got := c.await("§2.2: a stream open before the repeated hello is not touched", held)
	c.status("§2.2: a stream open before the repeated hello is not touched", got, 200)
}

func testRepeatedHelloIdentity(c *Case) {
	for _, change := range []struct {
		what string
		f    func(*uplink.Hello)
	}{
		{"node", func(h *uplink.Hello) { h.Node = "conformance-z" }},
		{"fleet", func(h *uplink.Hello) { h.Fleet = OtherFleetID }},
	} {
		n := c.node("conformance-a")
		h := n.Hello
		change.f(&h)
		n.Send(h)
		n.ExpectClose("§2.2: a repeated hello that changes its "+change.what+" is closed with 4400", uplink.CloseHello)
	}
}

func testPing(c *Case) {
	conn, err := c.rawDial(dialOpts{})
	require.NoError(c.t, err, "§2.1: the dial")
	n := c.connect(conn)
	n.SendRaw(true, []byte(uplink.PingText))
	it := n.nextItem("§2.4: a ping before welcome is answered with pong", func(it item) bool { return true })
	assert.Equal(c.t, uplink.PongText, string(it.raw), "§2.4: the answer to ping is the fixed pong, byte for byte")
	n.Hello = c.helloOf("conformance-a")
	n.Send(n.Hello)
	_, ok := n.Next("§2.2: then hello is answered with welcome", func(it item) bool { return true }).(uplink.Welcome)
	require.True(c.t, ok, "§2.3: hello is answered with welcome")

	before := 0
	if !c.remote() {
		before = c.edge.Control.Handled(c.app)
	}
	for i := 0; i < 3; i++ {
		n.SendRaw(true, []byte(uplink.PingText))
		it := n.nextItem("§2.4: a ping is answered with pong", func(it item) bool { _, ok := it.frame.(uplink.Pong); return ok })
		assert.Equal(c.t, uplink.PongText, string(it.raw), "§2.4: the answer to ping is the fixed pong, byte for byte")
	}
	if !c.remote() {
		assert.Equal(c.t, before, c.edge.Control.Handled(c.app), "§2.4: a ping is answered without entering the app's object")
	}
}

func testPingSpelling(c *Case) {
	n := c.node("conformance-a")
	n.SendRaw(true, []byte(`{"t": "ping"}`))
	n.ExpectClose(`§2.4, §5.2: a ping spelled {"t": "ping"} is an unknown frame: the socket is closed with 4002`, uplink.CloseViolation)
}

func isGoaway(it item) bool { _, ok := it.frame.(uplink.Goaway); return ok }

func testGoawayDrains(c *Case) {
	n := c.node("conformance-a")
	first := c.async(c.req(http.MethodGet, c.session("/before"), nil))
	o1 := n.Open("§2.5: a request before the goaway reaches the node")
	n.Send(uplink.Goaway{Reason: uplink.GoawayDraining, GraceMS: 5000})
	n.Sync()
	a := c.do(c.req(http.MethodGet, c.session("/after"), nil))
	c.unavailable("§2.5: after the node's goaway the edge opens no new stream on its socket (and there is no other)", a)
	if f, ok := n.Poll(isOpen); ok {
		c.t.Errorf("§2.5: the edge sends a socket that sent goaway no new open; it sent %s", describe(f))
	}
	n.Answer(o1.S, 200, []uplink.Header{{"content-type", "text/plain"}}, []byte("drained"))
	got := c.await("§2.5: a stream open at the goaway finishes within the grace", first)
	c.status("§2.5: a stream open at the goaway finishes within the grace", got, 200)
	n.Close()

	if c.remote() {
		return // the edge's own goaway comes at max_age: the reference's half
	}
	m := c.node("conformance-b")
	one := c.async(c.req(http.MethodGet, c.session("/one"), nil))
	oa := m.Open("§2.5: a request before the edge's goaway")
	two := c.async(c.req(http.MethodGet, c.session("/two"), nil))
	ob := m.Open("§2.5: a second request before the edge's goaway")
	c.edge.Control.Goaway(uplink.GoawayMaxAge, 30*time.Second)
	g := m.Next("§2.5: the edge sends goaway", isGoaway).(uplink.Goaway)
	assert.Equal(c.t, uplink.Goaway{Reason: uplink.GoawayMaxAge, GraceMS: 30000}, g)
	a = c.do(c.req(http.MethodGet, c.session("/three"), nil))
	c.unavailable("§2.5: after the edge's goaway it opens no new stream on the socket", a)
	if f, ok := m.Poll(isOpen); ok {
		c.t.Errorf("§2.5: the sender of goaway opens no new stream; the edge sent %s", describe(f))
	}
	m.Answer(oa.S, 200, nil, []byte("in time"))
	c.status("§2.5: a stream that finishes within the grace", c.await("§2.5", one), 200)
	c.advance(30 * time.Second)
	m.Reset("§2.5: after the grace, a stream still open is reset with going_away", ob.S, uplink.ResetGoingAway)
	m.ExpectClose("§2.5: after the grace the socket is closed with 1000", uplink.CloseNormal)
	c.unavailable("§3.3: the GET reset with going_away before head is retried on another socket, and there is none", c.await("§3.3", two))
}

func testNewSocketPreferred(c *Case) {
	a := c.node("conformance-a")
	b := c.node("conformance-b")
	c.served("§2.7: of two sockets the most recently accepted takes the request", b, c.async(c.req(http.MethodGet, c.session("/1"), nil)), "b")
	b.Send(uplink.Goaway{Reason: uplink.GoawayDraining, GraceMS: 5000})
	b.Sync()
	c.served("§2.7: after its goaway the newer socket takes no request; the other does", a, c.async(c.req(http.MethodGet, c.session("/2"), nil)), "a")
	if f, ok := b.Poll(isOpen); ok {
		c.t.Errorf("§2.5: a socket that sent goaway is sent no new open; the edge sent %s", describe(f))
	}
	if c.remote() {
		return
	}
	c.edge.Control.Goaway(uplink.GoawayMaxAge, 30*time.Second)
	a.Next("§2.5: the edge sends goaway", isGoaway)
	d := c.node("conformance-d") // a node dials a fresh socket at once
	c.served("§2.7: the socket dialed after the edge's goaway takes the request", d, c.async(c.req(http.MethodGet, c.session("/3"), nil)), "d")
	if f, ok := a.Poll(isOpen); ok {
		c.t.Errorf("§2.7: a socket sent goaway is not picked; the edge sent it %s", describe(f))
	}
}

func testGoawayDeploy(c *Case) {
	c.needs(whyDeploy)
	a := c.node("conformance-a")
	c.edge.Control.Goaway(uplink.GoawayDeploy, 10*time.Second)
	g := a.Next("§2.5: the reference edge sends goaway deploy", isGoaway).(uplink.Goaway)
	assert.Equal(c.t, uplink.Goaway{Reason: uplink.GoawayDeploy, GraceMS: 10000}, g)
	b := c.node("conformance-b") // the node dials again, as for any goaway
	c.served("§2.5: the socket dialed after goaway deploy takes the request", b, c.async(c.req(http.MethodGet, c.session("/1"), nil)), "b")
	c.advance(10 * time.Second)
	a.ExpectClose("§2.5: after the grace the old socket is closed with 1000", uplink.CloseNormal)
	c.served("§2.5: the new socket serves on", b, c.async(c.req(http.MethodGet, c.session("/2"), nil)), "b again")
}

func testClose1001(c *Case) {
	c.needs(why1001)
	a := c.node("conformance-a")
	c.edge.Control.Close1001()
	a.ExpectClose("§5.1: the reference edge goes away with 1001", uplink.CloseGoingAway)
	b := c.node("conformance-b") // the node dials again with backoff
	c.served("§5.1: the socket dialed after 1001 takes the request", b, c.async(c.req(http.MethodGet, c.session("/1"), nil)), "b")
}
