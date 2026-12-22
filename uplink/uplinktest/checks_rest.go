package uplinktest

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/uplink"
)

// ---- exposure (§6)

func testOutsideRules(c *Case) {
	c.node("conformance-a")
	r := c.req(http.MethodGet, "/v1/admin/nodes", nil)
	r.Header.Set("Traceparent", traceparent)
	env := c.envelope("§6.2, §6.4: a path outside the rules (GET /v1/admin/nodes)", c.do(r), http.StatusNotFound, uplink.CodeNotFoundRoute)
	if env != nil {
		assert.Equal(c.t, uplink.TraceID(traceparent), env["traceId"], "§6.4: the envelope's traceId is the request's traceparent's trace id")
	}
	c.envelope("§6.1: the operator's listing (GET /v1/sessions) is never exposed", c.do(c.req(http.MethodGet, "/v1/sessions", nil)), http.StatusNotFound, uplink.CodeNotFoundRoute)
	c.envelope("§6.1: /healthz is never exposed", c.do(c.req(http.MethodGet, "/healthz", nil)), http.StatusNotFound, uplink.CodeNotFoundRoute)
}

func testPrefixBare(c *Case) {
	n := c.node("conformance-a")
	base := "/v1/apps/" + c.app + "/connections"
	for _, p := range []string{base, base + "/github/authorize"} {
		ch := c.async(c.req(http.MethodGet, p, nil))
		o := n.Open("§6.2: GET " + p + " is admitted by the rule GET,POST,DELETE " + base + "/")
		assert.Equal(c.t, p, o.Path)
		n.Answer(o.S, 204, nil, nil)
		c.await(p, ch)
	}
	c.envelope("§6.2: a prefix admits the path without its last /, not a longer name ("+base+"x)", c.do(c.req(http.MethodGet, base+"x", nil)), http.StatusNotFound, uplink.CodeNotFoundRoute)
}

func testMethodList(c *Case) {
	n := c.node("conformance-a")
	part := "/v1/apps/" + c.app + "/partitions/k1"
	c.envelope("§6.2: POST to a path whose rule lists only GET", c.do(c.req(http.MethodPost, part, strings.NewReader("{}"))), http.StatusNotFound, uplink.CodeNotFoundRoute)
	c.served("§6.2: GET to the same path", n, c.async(c.req(http.MethodGet, part, nil)), "partition")
	conn := "/v1/apps/" + c.app + "/connections/github"
	c.envelope("§6.2: PUT to a path whose rule lists GET, POST and DELETE", c.do(c.req(http.MethodPut, conn, strings.NewReader("{}"))), http.StatusNotFound, uplink.CodeNotFoundRoute)
	c.served("§6.2: DELETE to the same path", n, c.async(c.req(http.MethodDelete, conn, nil)), "deleted")
}

// answerOrOpen waits for whichever comes first: the caller's answer, or
// an open at the node.
func (c *Case) answerOrOpen(n *Node, ch <-chan answer) (answer, *uplink.Open) {
	c.t.Helper()
	for {
		if f, ok := n.Poll(isOpen); ok {
			o := f.(uplink.Open)
			return answer{}, &o
		}
		select {
		case a := <-ch:
			return a, nil
		case <-n.signal:
			n.wake() // keep the signal for the node's next wait
			if f, ok := n.Poll(isOpen); ok {
				o := f.(uplink.Open)
				return answer{}, &o
			}
		case <-c.ctx.Done():
			c.t.Errorf("neither an answer nor an open came within the check's time")
			c.t.FailNow()
		}
	}
}

func testTrickPaths(c *Case) {
	n := c.node("conformance-a")
	for _, p := range []string{c.session("/a%2Fb"), c.session("/a%2fb")} {
		c.status("§6.2: an encoded / in a segment ("+p+") is refused with 400", c.do(c.req(http.MethodGet, p, nil)), http.StatusBadRequest)
	}
	empty := c.session("//x")
	c.status("§6.2: an empty segment ("+empty+") is refused with 400", c.do(c.req(http.MethodGet, empty, nil)), http.StatusBadRequest)

	sessions := "/v1/apps/" + c.app + "/sessions/"
	for _, p := range []string{sessions + "../../../admin/nodes", sessions + "%2E%2E/%2e%2E/%2E%2e/admin/nodes"} {
		a, o := c.answerOrOpen(n, c.async(c.req(http.MethodGet, p, nil)))
		if o != nil {
			c.t.Errorf("§6.2: %s resolves to /v1/admin/nodes, outside the rules; the edge forwarded it as %s", p, o.Path)
			n.Send(uplink.Reset{S: o.S, Code: uplink.ResetNotExposed, Reason: ""})
			continue
		}
		if a.status != http.StatusBadRequest {
			c.envelope("§6.2: "+p+" is refused with 400, or judged by the rules as resolved (/v1/admin/nodes, outside them: 404)", a, http.StatusNotFound, uplink.CodeNotFoundRoute)
		}
	}
	inside := "/v1/me/.." + strings.TrimPrefix(c.session("/x"), "/v1")
	ch := c.async(c.req(http.MethodGet, inside, nil))
	a, o := c.answerOrOpen(n, ch)
	if o != nil {
		assert.Equal(c.t, c.session("/x"), o.Path, "§6.2: the edge matches the string it forwards: %s reaches the node resolved, never with its dot segments", inside)
		n.Answer(o.S, 204, nil, nil)
		c.await(inside, ch)
	} else {
		c.status("§6.2: "+inside+" is refused with 400, or forwarded resolved", a, http.StatusBadRequest)
	}
}

func testNodeRefuses(c *Case) {
	n := c.node("conformance-a")
	ch := c.async(c.req(http.MethodPost, c.session("/fork"), strings.NewReader("{}")))
	o := n.Open("§6.2: a path the coarse rules admit reaches the node")
	n.Send(uplink.Reset{S: o.S, Code: uplink.ResetNotExposed, Reason: "an operator's route"})
	c.envelope("§5.3, §6.2: a stream the node resets not_exposed before head is answered 404", c.await("§5.3", ch), http.StatusNotFound, uplink.CodeNotFoundRoute)
}

func testAnotherApp(c *Case) {
	n := c.node("conformance-a")
	p := "/v1/apps/" + c.otherApp() + "/sessions/s1/outbox"
	c.envelope("§6.2: a session path naming another app ("+p+") is outside the rules", c.do(c.req(http.MethodGet, p, nil)), http.StatusNotFound, uplink.CodeNotFoundRoute)
	if f, ok := n.Poll(isOpen); ok {
		c.t.Errorf("§6.2: another app's path never reaches the node; the edge sent %s", describe(f))
	}
}

func testCallback(c *Case) {
	n := c.node("conformance-a")
	q := "state=" + c.app + ".conformance-state&code=abc%2Fdef"
	c.envelope("§10.1: the callback path from a caller at the app's host is outside the rules", c.do(c.req(http.MethodGet, uplink.CallbackPath+"?"+q, nil)), http.StatusNotFound, uplink.CodeNotFoundRoute)
	if c.edge.Callback == "" {
		c.t.Skip("no tenant callback URL was given (--callback): the forward half was not checked; the app host's 404 passed")
	}
	ch := c.async(c.reqAt(c.edge.Callback, http.MethodGet, "?"+q, nil))
	o := n.Open("§10.1: the tenant's callback is forwarded down the app's tunnel though no rule declares it")
	assert.Equal(c.t, http.MethodGet, o.Method)
	assert.Equal(c.t, uplink.CallbackPath, o.Path, "§10.1: forwarded to the node's callback route")
	assert.Equal(c.t, q, o.Query, "§10.1: the query unchanged")
	const where = "https://app.example/done?connection=github"
	n.Answer(o.S, 302, []uplink.Header{{"location", where}, {"set-cookie", "sid=1; Path=/"}, {"content-type", "text/plain"}}, []byte("node-body-marker"))
	a := c.await("§10.1", ch)
	c.status("§10.1: a redirect is relayed", a, 302)
	assert.Equal(c.t, where, a.header.Get("Location"), "§10.1: the redirect's Location is passed")
	assert.Empty(c.t, a.header.Values("Set-Cookie"), "§10.1: every Set-Cookie from the node is dropped")
	assert.NotContains(c.t, string(a.body), "node-body-marker", "§10.1: the node's body is dropped")

	ch = c.async(c.reqAt(c.edge.Callback, http.MethodGet, "?"+q, nil))
	o = n.Open("§10.1: a second callback")
	n.Answer(o.S, 400, []uplink.Header{{"content-type", "application/json"}}, []byte(`{"code":"req.invalid.params","marker":"node-body-marker"}`))
	a = c.await("§10.1", ch)
	assert.NotContains(c.t, string(a.body), "node-body-marker", "§10.1: an answer other than a redirect is replaced by the edge's own page")
}

// ---- limits (§8)

// unsized hides a reader's length, so the request is sent chunked.
type unsized struct{ io.Reader }

func testBodyPast413(c *Case) {
	n := c.node("conformance-a")
	lim := n.Welcome.Limits
	r := c.req(http.MethodPost, c.session("/big"), bytes.NewReader(make([]byte, lim.RequestBody+1)))
	c.envelope("§2.3: a request whose Content-Length passes request_body", c.do(r), http.StatusRequestEntityTooLarge, uplink.CodeTooLarge)
	ch := c.async(c.req(http.MethodGet, c.session("/after"), nil))
	o := n.Open("§2.3: the next request")
	assert.Equal(c.t, c.session("/after"), o.Path, "§2.3: the edge answers 413 without opening a stream: the node's next open is the next request's")
	n.Answer(o.S, 204, nil, nil)
	c.await("§2.3", ch)
}

// whole is a request body that says when the caller has sent all of it.
type whole struct {
	r    io.Reader
	once sync.Once
	done chan struct{}
}

func newWhole(r io.Reader) *whole { return &whole{r: r, done: make(chan struct{})} }

func (w *whole) Read(p []byte) (int, error) {
	k, err := w.r.Read(p)
	if err == io.EOF {
		w.once.Do(func() { close(w.done) })
	}
	return k, err
}

// sentOrAnswered waits until the caller has sent its whole body, or was
// answered first (an edge may answer before it reads all of a body, as
// for one past request_body): the answer, or nil when the body was sent.
// Against an edge by URL a check that needs a request at the node sends a
// finite body and waits here before it waits on the node, since an edge
// MAY deliver a request only once it has the whole body (§3.2, §8).
func (c *Case) sentOrAnswered(what string, body *whole, ch <-chan answer) *answer {
	c.t.Helper()
	select {
	case <-body.done:
		return nil
	case a := <-ch:
		return &a
	case <-c.ctx.Done():
		c.t.Errorf("%s: the caller neither sent its whole body nor was answered within the check's time", what)
		c.t.FailNow()
	}
	return nil
}

// testChunkedPast holds an edge to §2.3's rule for a body past
// request_body sent with no length: the caller is answered 413
// req.invalid.too_large, and the node either sees nothing of the request
// (an edge that has the whole body before it opens a stream refuses as it
// does a declared Content-Length) or sees open, at most request_body of
// data, then reset too_large (an edge that learns the length while it
// streams). The reference edge streams, so against it the check asks for
// the second. Against an edge by URL the caller's answer ends the wait for
// an open: a hello's welcome then (Sync, a round trip through the edge)
// lets an open already sent arrive, and none means the node saw nothing.
func testChunkedPast(c *Case) {
	n := c.node("conformance-a")
	lim := n.Welcome.Limits
	sent := newWhole(bytes.NewReader(make([]byte, lim.RequestBody+2*int64(lim.Chunk()))))
	ch := c.async(c.req(http.MethodPost, c.session("/chunked"), unsized{sent}))
	caller := func(a answer) {
		if c.remote() {
			c.envelope("§2.3, §5.3: the caller of a chunked body past request_body", a, http.StatusRequestEntityTooLarge, uplink.CodeTooLarge)
		}
	}
	var o *uplink.Open
	answered := false
	if c.remote() {
		early := c.sentOrAnswered("§2.3: the caller sends its whole chunked body", sent, ch)
		if early == nil {
			a, op := c.answerOrOpen(n, ch)
			if op == nil {
				early = &a
			}
			o = op
		}
		if early != nil {
			caller(*early)
			answered = true
			if o == nil {
				n.Sync()
				f, ok := n.Poll(isOpen)
				if !ok {
					return // refused without a stream: the node saw nothing
				}
				op := f.(uplink.Open)
				o = &op
			}
		}
	}
	if o == nil {
		op := n.Open("§2.3: a chunked request reaches the node")
		o = &op
	}
	assert.Equal(c.t, c.session("/chunked"), o.Path, "§2.3: the open is the chunked request's")
	var total int64
	for done := false; !done; {
		switch x := n.For("§2.3: an edge that opens a stream for a chunked body past request_body sends at most request_body of data, then reset with too_large", o.S).(type) {
		case uplink.Data:
			total += int64(len(x.Body))
		case uplink.Reset:
			assert.Equal(c.t, uplink.ResetTooLarge, x.Code, "§2.3: a chunked body past request_body is reset with too_large")
			done = true
		default:
			c.t.Errorf("§2.3: a chunked body past request_body is reset with too_large; the edge sent %s (after %d bytes of data)", describe(x), total)
			c.t.FailNow()
		}
	}
	assert.LessOrEqual(c.t, total, lim.RequestBody, "§2.3: the total of a request's data is at most request_body")
	if !answered {
		caller(c.await("§2.3", ch))
	}
}

func isResetOf(s uint64) func(item) bool {
	return func(it item) bool { r, ok := it.frame.(uplink.Reset); return ok && r.S == s }
}

func testSlowCaller(c *Case) {
	n := c.node("conformance-a")
	lim := n.Welcome.Limits
	st := c.start(c.req(http.MethodGet, c.session("/slow"), nil))
	o := n.Open("§8: a follow reaches the node")
	n.Send(uplink.Head{S: o.S, Status: 200, Headers: []uplink.Header{{"content-type", "application/octet-stream"}}})
	c.head("§8: its head reaches the caller, who then reads nothing", st)
	chunk := pattern(lim.Chunk())
	limit := 16*lim.ResponseBody + 64<<20
	var sent int64
	reset := false
	for sent < limit && !reset {
		n.Send(uplink.Data{S: o.S, Body: chunk})
		sent += int64(len(chunk))
		_, reset = n.Poll(isResetOf(o.S))
	}
	if !reset {
		f := n.Next(fmt.Sprintf("§8: the edge resets a stream whose caller reads slower than the node writes with overflow (sent %d bytes to a caller that read none)", sent), isResetOf(o.S))
		assert.Equal(c.t, uplink.ResetOverflow, f.(uplink.Reset).Code, "§8: the reset's code")
	}
	c.served("§8: the other streams on the socket continue", n, c.async(c.req(http.MethodGet, c.session("/fast"), nil)), "fast")
}

func testLongStream(c *Case) {
	n := c.node("conformance-a")
	lim := n.Welcome.Limits
	total := 3*lim.ResponseBody + 1
	st := c.start(c.req(http.MethodGet, c.session("/long"), nil))
	o := n.Open("§8: a follow reaches the node")
	n.Send(uplink.Head{S: o.S, Status: 200, Headers: []uplink.Header{{"content-type", "application/octet-stream"}}})
	resp := c.head("§8: its head reaches the caller", st)
	var read atomic.Int64
	progress := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		buf := make([]byte, 64<<10)
		for {
			k, err := resp.Body.Read(buf)
			read.Add(int64(k))
			select {
			case progress <- struct{}{}:
			default:
			}
			if err != nil {
				if err == io.EOF {
					err = nil
				}
				done <- err
				return
			}
		}
	}()
	chunk := pattern(lim.Chunk())
	var sent int64
	for sent < total {
		for read.Load() < sent { // a follower that keeps up: the node writes as the caller reads
			select {
			case <-progress:
			case err := <-done:
				c.t.Errorf("§8: a follower that keeps up reads more than response_body in total; its body ended after %d bytes: %v", read.Load(), err)
				c.t.FailNow()
			case <-c.ctx.Done():
				c.t.Errorf("§8: the caller did not read what the node sent within the check's time (%d of %d)", read.Load(), sent)
				c.t.FailNow()
			}
		}
		k := min(int64(len(chunk)), total-sent)
		n.Send(uplink.Data{S: o.S, Body: chunk[:k]})
		sent += k
	}
	n.Send(uplink.End{S: o.S})
	select {
	case err := <-done:
		require.NoError(c.t, err, "§8: the long stream ends cleanly")
	case <-c.ctx.Done():
		c.t.Errorf("§8: the long stream did not end within the check's time")
		c.t.FailNow()
	}
	assert.Equal(c.t, total, read.Load(), "§8: a follower that keeps up reads more than response_body (%d) in total", lim.ResponseBody)
	if f, ok := n.Poll(isResetOf(o.S)); ok {
		c.t.Errorf("§8: a response streamed to a caller who keeps up has no total bound; the edge sent %s", describe(f))
	}
}

// ---- the faults (§12)

func testDropped(c *Case) {
	a := c.node("conformance-a")
	b := c.node("conformance-b")
	x := c.async(c.req(http.MethodGet, c.session("/x"), nil))
	b.Open("§12: a GET reaches the newer socket")
	y := c.async(c.req(http.MethodPost, c.session("/y"), strings.NewReader("{}")))
	oy := b.Open("§12: a POST reaches the newer socket")
	b.Body("§12: the POST's body", oy.S)
	zs := c.start(c.req(http.MethodGet, c.session("/z"), nil))
	oz := b.Open("§12: a third request reaches the newer socket")
	b.Send(uplink.Head{S: oz.S, Status: 200, Headers: []uplink.Header{{"content-length", "100"}, {"content-type", "text/plain"}}})
	b.Send(uplink.Data{S: oz.S, Body: []byte("0123456789")})
	z := c.head("§12: the third's head reaches the caller", zs)
	b.Drop()

	o := a.Open("§3.3: the GET lost before head is retried once on another live socket")
	assert.Equal(c.t, c.session("/x"), o.Path, "§3.3: the retried GET")
	a.Answer(o.S, 200, []uplink.Header{{"content-type", "text/plain"}}, []byte("retried"))
	ax := c.await("§3.3", x)
	c.status("§3.3: the retried GET succeeds", ax, 200)
	env := c.envelope("§3.3: the POST lost before head is not retried", c.await("§3.3", y), http.StatusBadGateway, uplink.CodeUnavailable)
	if env != nil {
		assert.Equal(c.t, true, env["retryable"], "§3.3: the 502 for a lost POST is retryable: true (only the caller knows whether repeating is safe)")
	}
	if _, err := c.readAll("§3.4", z); err == nil {
		c.t.Errorf("§3.4: the third's head carried content-length: its caller sees an aborted response, never a clean end")
	}
}

func testNoSocket(c *Case) {
	a := c.node("conformance-a")
	a.Drop()
	a.Ended()
	c.unavailable("§3.3: the app's only socket dropped: a request is answered 503", c.do(c.req(http.MethodGet, c.session("/none"), nil)))
	b := c.node("conformance-b")
	c.served("§2.7: after the node dials again the next request succeeds", b, c.async(c.req(http.MethodGet, c.session("/again"), nil)), "again")
}

func testOversized(c *Case) {
	n := c.node("conformance-a")
	f := n.Welcome.Limits.Frame
	msg := make([]byte, f+1)
	msg[0] = uplink.KindData
	msg[8] = 1
	_ = n.write(false, msg) // the edge may close before the message is all written
	n.ExpectClose(fmt.Sprintf("§5.1: a message of limits.frame + 1 (%d bytes) closes the socket with 4413", f+1), uplink.CloseTooLarge)
}

func testUnknownFrame(c *Case) {
	for i, bad := range []struct {
		what string
		text bool
		msg  func(s uint64) []byte
	}{
		{`a text frame with t "window"`, true, func(uint64) []byte { return []byte(`{"t":"window","s":1}`) }},
		{"a binary frame whose first byte is 0x02", false, func(s uint64) []byte {
			_, m, _ := uplink.Encode(uplink.Data{S: s, Body: []byte("x")})
			m[0] = 0x02
			return m
		}},
		{"a known frame with a field added", true, func(s uint64) []byte { return []byte(fmt.Sprintf(`{"t":"end","s":%d,"x":true}`, s)) }},
		{`a reset with the code "later"`, true, func(s uint64) []byte {
			return []byte(fmt.Sprintf(`{"t":"reset","s":%d,"code":"later","reason":""}`, s))
		}},
	} {
		n := c.node(fmt.Sprintf("conformance-u%d", i))
		ch := c.async(c.req(http.MethodGet, c.session(fmt.Sprintf("/u%d", i)), nil))
		o := n.Open("§5.2: a request reaches the node")
		n.SendRaw(bad.text, bad.msg(o.S))
		n.ExpectClose("§5.2: "+bad.what+" closes the socket with 4002", uplink.CloseViolation)
		c.unavailable("§5.2: the streams on a socket closed for a violation are lost as by a drop (a GET, no other socket)", c.await("§5.2", ch))
	}
}

func testResetRace(c *Case) {
	n := c.node("conformance-a")
	ctx, cancel := context.WithCancel(c.ctx)
	ch := c.async(c.req(http.MethodGet, c.session("/race"), nil).WithContext(ctx))
	o := n.Open("§12: the request reaches the node")
	cancel()
	n.Send(uplink.Reset{S: o.S, Code: uplink.ResetInternal, Reason: "both sides at once"})
	n.Send(uplink.Data{S: o.S, Body: []byte("late")})
	n.Send(uplink.End{S: o.S})
	c.await("§12", ch)
	n.Sync() // nothing more happens: no violation, the socket stays up
	ch = c.async(c.req(http.MethodGet, c.session("/next"), nil))
	o2 := n.Open("§12: the next request")
	assert.NotEqual(c.t, o.S, o2.S, "§4.2: no frame for a new stream is mistaken for the reset one: a new id")
	n.Answer(o2.S, 200, nil, []byte("next"))
	c.status("§12: the next request is served", c.await("§12", ch), 200)
}

func testStaleID(c *Case) {
	c.needs(whyEvict)
	n := c.node("conformance-a")
	ch := c.async(c.req(http.MethodGet, c.session("/first"), nil))
	o1 := n.Open("§4.2: a first request")
	n.Answer(o1.S, 200, nil, []byte("first"))
	c.await("§4.2", ch)
	require.True(c.t, c.edge.Control.Evict(c.app), "the reference edge evicts an object with no stream open")
	c.advance(time.Second)
	before := c.edge.Control.Handled(c.app)
	n.Send(uplink.Data{S: o1.S, Body: []byte("late")})
	n.Sync()
	assert.Greater(c.t, c.edge.Control.Handled(c.app), before, "the late data woke the object")
	ch = c.async(c.req(http.MethodGet, c.session("/second"), nil))
	o2 := n.Open("§4.2: the late data was discarded and the socket stays up")
	assert.NotEqual(c.t, o1.S, o2.S, "§4.2: the next open after a wake does not reuse an id")
	n.Answer(o2.S, 204, nil, nil)
	c.await("§4.2", ch)
}

func testTwoFleets(c *Case) {
	a := c.node("conformance-a")
	hb := c.helloOf("conformance-b")
	hb.Fleet = OtherFleetID
	c.refusedHello("§2.8: a node of another fleet dials an app a fleet holds: closed with 4409", helloText(hb), uplink.CloseFleet)
	a.Close()
	var b *Node
	for {
		conn, err := c.rawDial(dialOpts{})
		require.NoError(c.t, err, "§2.1: the dial")
		n := c.connect(conn)
		n.Hello = hb
		n.Send(hb)
		it, ok := n.wait(func(item) bool { return true })
		if ok && it.err == nil {
			if w, isW := it.frame.(uplink.Welcome); isW {
				n.Welcome, b = w, n
				break
			}
		}
		code, _ := n.Ended()
		if code != uplink.CloseFleet || c.ctx.Err() != nil {
			c.t.Errorf("§2.8: after every socket of fleet A closes, a node of fleet B connects; the edge answered %s", n.closedOr(it))
			c.t.FailNow()
		}
		// An edge may learn of the close a moment after it answered it: the
		// WebSocket close handshake is answered before the edge's own reader
		// returns, on the reference edge as on any other. A 4409 is retried
		// until the check's time ends; any other answer fails at once.
	}
	c.served("§2.8: the node of fleet B serves the app", b, c.async(c.req(http.MethodGet, c.session("/b"), nil)), "b")
}

func (n *Node) closedOr(it item) string {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed != nil {
		return n.closed.describe()
	}
	return describe(it.frame)
}

func testRedeploy(c *Case) {
	c.needs(whyRestart)
	a := c.node("conformance-a")
	b := c.node("conformance-b")
	c.edge.Control.Restart()
	for _, n := range []*Node{a, b} {
		code, ok := n.Ended()
		require.True(c.t, ok, "§12: a redeploy drops every socket")
		assert.Equal(c.t, -1, code, "§2.7: a redeploy is an abrupt close, with no close frame")
	}
	c.unavailable("§12: after the redeploy no socket of before is routed to", c.do(c.req(http.MethodGet, c.session("/gap"), nil)))
	d := c.node("conformance-d")
	c.served("§12: the node reconnects and is served", d, c.async(c.req(http.MethodGet, c.session("/back"), nil)), "back")
}
