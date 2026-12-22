package edge_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/uplink"
	"github.com/loaapp/arbor/uplink/edge"
	"github.com/loaapp/arbor/uplink/uplinktest"
)

var handLimits = uplink.Limits{Frame: 16 << 10, RequestBody: 64 << 10, ResponseBody: 64 << 10, Streams: 8, PingMS: 30000, IdleMS: 120000, MaxAgeMS: 3600000}

func verifyHand(_ context.Context, token, _, _ string) (edge.Claims, bool) {
	parts := strings.Split(token, ":")
	if len(parts) != 4 || parts[0] != "tok" || parts[3] != "ok" {
		return edge.Claims{}, false
	}
	return edge.Claims{Tenant: parts[1], App: parts[2]}, true
}

func TestNewRefusesWhatItCannotRunWith(t *testing.T) {
	clock := uplinktest.NewManualClock(time.Time{})
	ids := func() string { return "x" }
	for name, o := range map[string]edge.Options{
		"no domain": {Verify: verifyHand, Clock: clock, IDs: ids},
		"no verify": {Domain: "d", Clock: clock, IDs: ids},
		"no clock":  {Domain: "d", Verify: verifyHand, IDs: ids},
		"no ids":    {Domain: "d", Verify: verifyHand, Clock: clock},
	} {
		_, err := edge.New(o)
		assert.Error(t, err, name)
	}
	e, err := edge.New(edge.Options{Domain: "d", Verify: verifyHand, Clock: clock, IDs: ids})
	require.NoError(t, err)
	assert.Equal(t, uplink.DefaultLimits(), e.Limits(), "zero limits are the document's")
	assert.Equal(t, "support--acme.d", e.Host("support", "acme"))
}

// handEdge is an edge on a test server and a dial to it through the
// library, offering protos.
type handEdge struct {
	t       *testing.T
	e       *edge.Edge
	ctx     context.Context
	netDial func(ctx context.Context, _, _ string) (net.Conn, error)
}

func newHandEdge(t *testing.T) *handEdge {
	clock := uplinktest.NewManualClock(time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC))
	e, err := edge.New(edge.Options{Domain: "uplink.test", Scheme: "http", Verify: verifyHand, Limits: handLimits, Clock: clock, IDs: func() string { return "ws_1" }})
	require.NoError(t, err)
	srv := httptest.NewServer(e)
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return &handEdge{t: t, e: e, ctx: ctx, netDial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", srv.Listener.Addr().String())
	}}
}

// dial is the upgrade with tok, offering protos (as one header, as given):
// the connection, or the refusal's status.
func (h *handEdge) dial(tok string, protos ...string) (*websocket.Conn, int, error) {
	client := &http.Client{Transport: &http.Transport{DialContext: h.netDial}}
	conn, resp, err := websocket.Dial(h.ctx, "ws://support--acme.uplink.test"+uplink.DialPath, &websocket.DialOptions{
		HTTPClient: client, HTTPHeader: http.Header{"Authorization": {"Bearer " + tok}}, Subprotocols: protos})
	if err != nil {
		if resp != nil {
			return nil, resp.StatusCode, err
		}
		return nil, 0, err
	}
	h.t.Cleanup(func() { _ = conn.CloseNow() })
	return conn, http.StatusSwitchingProtocols, nil
}

const handToken = "tok:acme:support:ok"

func (h *handEdge) send(conn *websocket.Conn, f uplink.Frame) {
	text, msg, err := uplink.Encode(f)
	require.NoError(h.t, err)
	typ := websocket.MessageBinary
	if text {
		typ = websocket.MessageText
	}
	require.NoError(h.t, conn.Write(h.ctx, typ, msg))
}

func (h *handEdge) recv(conn *websocket.Conn) uplink.Frame {
	typ, msg, err := conn.Read(h.ctx)
	require.NoError(h.t, err)
	f, err := uplink.Decode(typ == websocket.MessageText, msg)
	require.NoError(h.t, err)
	return f
}

// welcomed is a socket dialed, its hello sent and its welcome read.
func (h *handEdge) welcomed() *websocket.Conn {
	conn, status, err := h.dial(handToken, uplink.Subprotocol)
	require.NoError(h.t, err)
	require.Equal(h.t, http.StatusSwitchingProtocols, status)
	h.send(conn, uplink.Hello{V: uplink.Version, Node: "n1", App: "support", Fleet: "f", Routes: []string{"GET /v1/me"}})
	_, ok := h.recv(conn).(uplink.Welcome)
	require.True(h.t, ok)
	return conn
}

// closedWith is the close code the edge ended conn with.
func (h *handEdge) closedWith(conn *websocket.Conn) websocket.StatusCode {
	for {
		_, _, err := conn.Read(h.ctx)
		if err != nil {
			return websocket.CloseStatus(err)
		}
	}
}

// One exchange by hand, under the suite: a dial, hello, welcome, a
// caller's GET framed down the socket and its answer back.
func TestOneExchangeByHand(t *testing.T) {
	h := newHandEdge(t)
	_, status, _ := h.dial("nope", uplink.Subprotocol)
	assert.Equal(t, 401, status)
	_, status, _ = h.dial("tok:acme:other:ok", uplink.Subprotocol)
	assert.Equal(t, 403, status)
	_, status, _ = h.dial(handToken, "uplink/1")
	assert.Equal(t, 426, status)

	conn := h.welcomed()
	assert.Equal(t, 1, h.e.Sockets("support"))

	client := &http.Client{Transport: &http.Transport{DialContext: h.netDial}}
	got := make(chan string, 1)
	go func() {
		resp, err := client.Get("http://support--acme.uplink.test/v1/me")
		if err != nil {
			got <- err.Error()
			return
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		got <- resp.Status + " " + string(b)
	}()
	o := h.recv(conn).(uplink.Open)
	assert.Equal(t, "/v1/me", o.Path)
	assert.True(t, o.End)
	h.send(conn, uplink.Head{S: o.S, Status: 200, Headers: []uplink.Header{{"content-type", "text/plain"}}})
	h.send(conn, uplink.Data{S: o.S, Body: []byte("me")})
	h.send(conn, uplink.End{S: o.S})
	assert.Equal(t, "200 OK me", <-got)
}

// The subprotocol is checked exactly, whatever the library would match:
// a case variant alone is refused, and beside uplink.1 the answer is
// uplink.1 as the document spells it.
func TestTheSubprotocolIsExact(t *testing.T) {
	h := newHandEdge(t)
	_, status, _ := h.dial(handToken, "UPLINK.1")
	assert.Equal(t, 426, status, "a case variant of uplink.1 is not uplink.1")
	conn, status, err := h.dial(handToken, "UPLINK.1", uplink.Subprotocol)
	require.NoError(t, err)
	require.Equal(t, 101, status)
	assert.Equal(t, uplink.Subprotocol, conn.Subprotocol(), "the edge answers uplink.1 as spelled")
}

// limits.frame is the largest message: one of exactly frame bytes is
// read, one byte more closes the socket with 4413 (never the library's
// own 1009); a text message that is not UTF-8 is not a frame (4002).
func TestTheMessageLimitAndText(t *testing.T) {
	h := newHandEdge(t)
	conn := h.welcomed()
	conn.SetReadLimit(1 << 20)
	at := make([]byte, handLimits.Frame)
	at[0] = uplink.KindData
	at[8] = 7 // a data frame for a stream never opened: discarded
	require.NoError(t, conn.Write(h.ctx, websocket.MessageBinary, at))
	h.send(conn, uplink.Hello{V: uplink.Version, Node: "n1", App: "support", Fleet: "f", Routes: []string{"GET /v1/me"}})
	_, ok := h.recv(conn).(uplink.Welcome)
	require.True(t, ok, "a message of exactly limits.frame bytes is read, and the socket stays up")

	over := make([]byte, handLimits.Frame+1)
	over[0] = uplink.KindData
	over[8] = 7
	_ = conn.Write(h.ctx, websocket.MessageBinary, over)
	assert.Equal(t, websocket.StatusCode(uplink.CloseTooLarge), h.closedWith(conn))

	// a reset for a stream never opened, its reason not UTF-8: the JSON
	// would decode (the bad byte read as U+FFFD), so only the text check
	// refuses it
	conn = h.welcomed()
	require.NoError(t, conn.Write(h.ctx, websocket.MessageText, []byte("{\"t\":\"reset\",\"s\":7,\"code\":\"cancel\",\"reason\":\"\xff\"}")))
	assert.Equal(t, websocket.StatusCode(uplink.CloseViolation), h.closedWith(conn))
}
