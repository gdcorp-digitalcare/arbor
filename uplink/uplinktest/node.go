package uplinktest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/uplink"
)

// Node is the suite's scripted node: one socket to the edge, every frame
// the edge sends kept in arrival order until a check takes it.
type Node struct {
	c       *Case
	conn    *websocket.Conn
	Hello   uplink.Hello
	Welcome uplink.Welcome

	mu     sync.Mutex
	queue  []item
	signal chan struct{}
	done   chan struct{}
	closed *closed
	stop   chan struct{}
	once   sync.Once
}

// item is one message from the edge, as it came and as it decoded.
type item struct {
	text  bool
	raw   []byte
	frame uplink.Frame
	err   error
}

// closed is how the socket ended: the edge's close code, or none (a drop).
type closed struct {
	code  int
	frame bool
	err   error
}

// dialOpts shape a dial: the token ("" none), the subprotocols offered
// (nil: uplink.1 alone), the URL (nil: the edge's).
type dialOpts struct {
	token     *string
	protocols []string
	url       string
}

// refusal is the edge's answer to the upgrade other than 101: its status
// and the start of its body.
type refusal struct {
	Status int
	Body   []byte
}

func (r *refusal) Error() string {
	return fmt.Sprintf("the upgrade was answered %d: %s", r.Status, strings.TrimSpace(string(r.Body)))
}

// rawDial dials the edge through the library and answers the connection,
// or the edge's refusal of the upgrade (*refusal), or the network's
// failure. The subprotocols go as one header, exactly as given (the
// library checks nothing of them, so a check may offer uplink/1, which is
// not a token).
func (c *Case) rawDial(o dialOpts) (*websocket.Conn, error) {
	tok := c.edge.Token
	if o.token != nil {
		tok = *o.token
	}
	h := http.Header{}
	if tok != "" {
		h.Set("Authorization", "Bearer "+tok)
	}
	protocols := o.protocols
	if protocols == nil {
		protocols = []string{uplink.Subprotocol}
	}
	u := o.url
	if u == "" {
		u = c.dial.String()
	}
	conn, resp, err := websocket.Dial(c.ctx, u, &websocket.DialOptions{HTTPClient: c.dialer, HTTPHeader: h, Subprotocols: protocols, CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		if resp != nil && resp.StatusCode != http.StatusSwitchingProtocols {
			r := &refusal{Status: resp.StatusCode}
			if resp.Body != nil {
				r.Body, _ = io.ReadAll(io.LimitReader(resp.Body, 1024))
			}
			return nil, r
		}
		return nil, err
	}
	return conn, nil
}

// connect is a node on a fresh socket, its frames read from now on, closed
// when the check ends.
func (c *Case) connect(conn *websocket.Conn) *Node {
	n := &Node{c: c, conn: conn, signal: make(chan struct{}, 1), done: make(chan struct{}), stop: make(chan struct{})}
	conn.SetReadLimit(1 << 30)
	go n.read()
	c.t.Cleanup(n.Close)
	return n
}

// node is a node dialed, its hello sent with the suite's routes and its
// welcome read: the check fails when any step does.
func (c *Case) node(name string) *Node {
	c.t.Helper()
	return c.nodeWith(uplink.Hello{V: uplink.Version, Node: name, App: c.app, Fleet: FleetID, Routes: Routes(c.app)})
}

// nodeWith is a node dialed with hello h, welcomed.
func (c *Case) nodeWith(h uplink.Hello) *Node {
	c.t.Helper()
	conn, err := c.rawDial(dialOpts{})
	require.NoError(c.t, err, "§2.1: the dial with a valid token and the subprotocol %s should be upgraded", uplink.Subprotocol)
	n := c.connect(conn)
	n.Hello = h
	n.Send(h)
	f := n.Next("§2.3: the edge answers hello with welcome", func(it item) bool { return true })
	w, ok := f.(uplink.Welcome)
	require.True(c.t, ok, "§2.3: the edge's answer to hello is welcome; it sent %s", describe(f))
	n.Welcome = w
	if c.remote() && w.Limits.PingMS > 0 {
		go n.ping(time.Duration(w.Limits.PingMS) * time.Millisecond)
	}
	return n
}

// ping sends ping every interval, as a node does (§2.4).
func (n *Node) ping(every time.Duration) {
	tk := time.NewTicker(every)
	defer tk.Stop()
	for {
		select {
		case <-tk.C:
			if n.conn.Write(context.Background(), websocket.MessageText, []byte(uplink.PingText)) != nil {
				return
			}
		case <-n.stop:
			return
		case <-n.done:
			return
		}
	}
}

func (n *Node) read() {
	defer close(n.done)
	for {
		typ, msg, err := n.conn.Read(context.Background())
		if err != nil {
			// the edge's close (the library has answered it), or a drop
			cl := &closed{code: -1, err: err}
			var ce websocket.CloseError
			if errors.As(err, &ce) {
				cl.code, cl.frame = int(ce.Code), true
			}
			n.mu.Lock()
			n.closed = cl
			n.mu.Unlock()
			_ = n.conn.CloseNow()
			n.wake()
			return
		}
		text := typ == websocket.MessageText
		f, derr := uplink.Decode(text, msg)
		n.mu.Lock()
		n.queue = append(n.queue, item{text: text, raw: msg, frame: f, err: derr})
		n.mu.Unlock()
		n.wake()
	}
}

func (n *Node) wake() {
	select {
	case n.signal <- struct{}{}:
	default:
	}
}

// Close ends the socket with 1000 and waits for it to end.
func (n *Node) Close() {
	n.once.Do(func() {
		close(n.stop)
		select {
		case <-n.done:
			return
		default:
		}
		go func() { _ = n.conn.Close(websocket.StatusNormalClosure, "") }()
		t := time.NewTimer(10 * time.Second)
		defer t.Stop()
		select {
		case <-n.done:
		case <-t.C:
			_ = n.conn.CloseNow()
		}
	})
}

// Drop cuts the socket with no close frame.
func (n *Node) Drop() { _ = n.conn.CloseNow() }

// Send sends a frame; the check fails when it cannot.
func (n *Node) Send(f uplink.Frame) {
	n.c.t.Helper()
	text, msg, err := uplink.Encode(f)
	require.NoError(n.c.t, err, "the suite's own %s frame", f.Name())
	require.NoError(n.c.t, n.write(text, msg), "sending %s to the edge", f.Name())
}

// write sends one message, text or binary.
func (n *Node) write(text bool, msg []byte) error {
	typ := websocket.MessageBinary
	if text {
		typ = websocket.MessageText
	}
	return n.conn.Write(context.Background(), typ, msg)
}

// SendRaw sends a message as is.
func (n *Node) SendRaw(text bool, msg []byte) {
	n.c.t.Helper()
	require.NoError(n.c.t, n.write(text, msg), "sending a message to the edge")
}

// Next is the first frame from the edge that want admits, taken from the
// queue (the others stay); the check fails, saying what, when the socket
// ends or the check's time runs out first, or the edge sends a message
// that is not a frame.
func (n *Node) Next(what string, want func(item) bool) uplink.Frame {
	n.c.t.Helper()
	return n.nextItem(what, want).frame
}

// nextItem is Next's item: the frame and the message it came as.
func (n *Node) nextItem(what string, want func(item) bool) item {
	n.c.t.Helper()
	it, ok := n.wait(want)
	if !ok {
		n.mu.Lock()
		cl := n.closed
		n.mu.Unlock()
		if cl != nil {
			n.c.t.Errorf("%s; the socket ended first (%s)", what, cl.describe())
		} else {
			n.c.t.Errorf("%s; it did not come within the check's time", what)
		}
		n.c.t.FailNow()
	}
	if it.err != nil {
		n.c.t.Errorf("%s; the edge sent a message that is not a frame of uplink/1 (%v): %s", what, it.err, clip(it.raw))
		n.c.t.FailNow()
	}
	return it
}

// wait takes the first item want admits (an undecodable one always
// matches, so the check sees it), or false when the socket ended or the
// context did.
func (n *Node) wait(want func(item) bool) (item, bool) {
	for {
		n.mu.Lock()
		for i, it := range n.queue {
			if it.err != nil || want(it) {
				n.queue = append(n.queue[:i:i], n.queue[i+1:]...)
				n.mu.Unlock()
				return it, true
			}
		}
		ended := n.closed != nil
		n.mu.Unlock()
		if ended {
			return item{}, false
		}
		select {
		case <-n.signal:
		case <-n.c.ctx.Done():
			return item{}, false
		}
	}
}

// Poll is the first frame want admits if one has come, without waiting.
func (n *Node) Poll(want func(item) bool) (uplink.Frame, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for i, it := range n.queue {
		if it.err == nil && want(it) {
			n.queue = append(n.queue[:i:i], n.queue[i+1:]...)
			return it.frame, true
		}
	}
	return nil, false
}

// Open is the next open from the edge.
func (n *Node) Open(what string) uplink.Open {
	n.c.t.Helper()
	return n.Next(what, isOpen).(uplink.Open)
}

// For is the next frame for stream s.
func (n *Node) For(what string, s uint64) uplink.Frame {
	n.c.t.Helper()
	return n.Next(what, func(it item) bool { id, ok := uplink.Stream(it.frame); return ok && id == s })
}

// Reset is the next reset of stream s, its code checked.
func (n *Node) Reset(what string, s uint64, code uplink.ResetCode) {
	n.c.t.Helper()
	f := n.Next(what, func(it item) bool { r, ok := it.frame.(uplink.Reset); return ok && r.S == s })
	r := f.(uplink.Reset)
	if r.Code != code {
		n.c.t.Errorf("%s: the edge reset stream %d with %q", what, s, r.Code)
	}
}

// Body is what the edge sends of stream s's request: its data until its
// end (or a reset, which fails the check).
func (n *Node) Body(what string, s uint64) []byte {
	n.c.t.Helper()
	var out []byte
	for {
		switch x := n.For(what, s).(type) {
		case uplink.Data:
			out = append(out, x.Body...)
		case uplink.End:
			return out
		default:
			n.c.t.Errorf("%s: the edge sent %s for the stream before its end", what, describe(x))
			n.c.t.FailNow()
		}
	}
}

// Answer sends a response on stream s: head, the body in data frames of
// the welcome's chunk, end.
func (n *Node) Answer(s uint64, status int, headers []uplink.Header, body []byte) {
	n.c.t.Helper()
	n.Send(uplink.Head{S: s, Status: status, Headers: headers, End: len(body) == 0})
	if len(body) == 0 {
		return
	}
	n.SendBody(s, body)
	n.Send(uplink.End{S: s})
}

// SendBody sends body on stream s in data frames of the welcome's chunk.
func (n *Node) SendBody(s uint64, body []byte) {
	n.c.t.Helper()
	chunk := n.Welcome.Limits.Chunk()
	for len(body) > 0 {
		k := min(chunk, len(body))
		n.Send(uplink.Data{S: s, Body: body[:k]})
		body = body[k:]
	}
}

// Sync is a barrier: the hello again, its welcome read, so every frame
// sent before it has been handled by the edge (an object handles a
// socket's messages in order).
func (n *Node) Sync() {
	n.c.t.Helper()
	n.Send(n.Hello)
	f := n.Next("§2.2: a repeated hello is answered with welcome", func(it item) bool { _, ok := it.frame.(uplink.Welcome); return ok })
	n.Welcome = f.(uplink.Welcome)
}

// Ended is how the socket ended, waiting for it: the edge's close code, or
// -1 for a drop with no close frame; false when the check's time ran out.
func (n *Node) Ended() (int, bool) {
	select {
	case <-n.done:
	case <-n.c.ctx.Done():
		return 0, false
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.closed.code, true
}

// ExpectClose fails the check unless the edge closes the socket with code.
func (n *Node) ExpectClose(what string, code int) {
	n.c.t.Helper()
	got, ok := n.Ended()
	if !ok {
		n.c.t.Errorf("%s: the edge should close the socket with %d; it was still open when the check's time ran out", what, code)
		return
	}
	if got != code {
		n.mu.Lock()
		cl := n.closed
		n.mu.Unlock()
		n.c.t.Errorf("%s: the edge should close the socket with %d; it %s", what, code, cl.describe())
	}
}

func (cl *closed) describe() string {
	if cl.frame {
		return fmt.Sprintf("closed it with %d", cl.code)
	}
	return fmt.Sprintf("dropped it with no close frame (%v)", cl.err)
}

func isOpen(it item) bool { _, ok := it.frame.(uplink.Open); return ok }

func describe(f uplink.Frame) string {
	if f == nil {
		return "nothing"
	}
	if d, ok := f.(uplink.Data); ok {
		return fmt.Sprintf("data for stream %d (%d bytes)", d.S, len(d.Body))
	}
	_, msg, err := uplink.Encode(f)
	if err != nil {
		return f.Name()
	}
	return string(clip(msg))
}

func clip(b []byte) []byte {
	if len(b) > 300 {
		return append(append([]byte{}, b[:300]...), "…"...)
	}
	return b
}

// header is a header's value in h, or "".
func header(h []uplink.Header, name string) (string, bool) {
	for _, kv := range h {
		if kv[0] == name {
			return kv[1], true
		}
	}
	return "", false
}

// headerCount is how many times name appears.
func headerCount(h []uplink.Header, name string) int {
	n := 0
	for _, kv := range h {
		if strings.EqualFold(kv[0], name) {
			n++
		}
	}
	return n
}
