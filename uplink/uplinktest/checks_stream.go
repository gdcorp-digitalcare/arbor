package uplinktest

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/uplink"
)

const traceparent = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"

func testRoundTrip(c *Case) {
	n := c.node("conformance-a")
	target := c.session("/messages/caf%C3%A9%20x") + "?b=2&a=%20&a=1"
	r := c.req(http.MethodPost, target, strings.NewReader(`{"text":"hi"}`))
	r.Header.Set("Authorization", "Bearer abc.def")
	r.Header.Set("Content-Type", "application/json")
	r.Header.Add("X-Conformance", "one")
	r.Header.Add("X-Conformance", "two")
	r.Header.Set("Keep-Alive", "timeout=5")
	r.Header.Set("Proxy-Conformance", "x")
	r.Header.Set("Cf-Conformance", "198.51.100.9")
	r.Header.Set("Cdn-Loop", "conformance")
	r.Header.Set("X-Forwarded-For", "198.51.100.7")
	r.Header.Set("X-Request-Id", "from-the-caller")
	r.Header.Set("Accept-Encoding", "gzip")
	r.Header.Set("Traceparent", traceparent)
	ch := c.async(r)
	o := n.Open("§3.1: the request reaches the node as an open")
	path, query, _ := strings.Cut(target, "?")
	assert.Equal(c.t, http.MethodPost, o.Method, "§3.1: open's method")
	assert.Equal(c.t, path, o.Path, "§3.1: open's path is the path as received, its percent-encoding kept")
	assert.Equal(c.t, query, o.Query, "§3.1: open's query is the raw query without ?")
	assert.False(c.t, o.End, "§3.1: a request with a body is open with end false")
	for _, kv := range o.Headers {
		if uplink.HopByHop(kv[0]) {
			c.t.Errorf("§3.1: hop-by-hop headers are dropped; open carries %q", kv[0])
		}
		if uplink.PlatformHeader(kv[0]) {
			c.t.Errorf("§3.1: the platform's own headers (cf-*, cdn-loop) are dropped; open carries %q", kv[0])
		}
		if headerCount(o.Headers, kv[0]) != 1 {
			c.t.Errorf("§3.1: a repeated header is carried once, its values joined; open carries %q %d times", kv[0], headerCount(o.Headers, kv[0]))
		}
	}
	want := map[string]string{"authorization": "Bearer abc.def", "content-type": "application/json", "x-conformance": "one, two",
		"traceparent": traceparent, "accept-encoding": "identity", "x-forwarded-proto": "https", "host": c.host}
	if c.scheme == "http" {
		want["x-forwarded-proto"] = "http" // an edge in process serves plain HTTP
	}
	for name, v := range want {
		got, ok := header(o.Headers, name)
		if !ok {
			c.t.Errorf("§3.1: open carries %s", name)
			continue
		}
		if name == "host" {
			got = strings.ToLower(got)
		}
		assert.Equal(c.t, v, got, "§3.1: open's %s", name)
	}
	if xff, ok := header(o.Headers, "x-forwarded-for"); !ok || xff == "" {
		c.t.Errorf("§3.1: the edge adds x-forwarded-for")
	} else if strings.Contains(xff, "198.51.100.7") {
		c.t.Errorf("§3.1: x-forwarded-for is derived from the caller's address, never passed on from the caller; open carries %q", xff)
	}
	if rid, ok := header(o.Headers, "x-request-id"); !ok || rid == "" || rid == "from-the-caller" {
		c.t.Errorf("§3.1: the edge adds x-request-id of its own; open carries %q", rid)
	}
	assert.Equal(c.t, `{"text":"hi"}`, string(n.Body("§3.1: the request's body", o.S)), "§3.1: the request's body")

	n.Answer(o.S, 201, []uplink.Header{{"content-type", "application/json"}, {"x-answer", "yes"}}, []byte(`{"ok":true}`))
	a := c.await("§3.1: the response reaches the caller", ch)
	c.status("§3.1: the node's status", a, 201)
	assert.Equal(c.t, "yes", a.header.Get("X-Answer"), "§3.1: the node's headers reach the caller")
	assert.Equal(c.t, `{"ok":true}`, string(a.body), "§3.1: the node's body reaches the caller")
}

func testPathNotRewritten(c *Case) {
	n := c.node("conformance-a")
	for _, target := range []string{c.session("/a%20b/c"), c.session("/%7Euser/x;y=1"), c.session("/A/B/"), c.session("/q") + "?q=a%2Fb&r&s=%E2%9C%93"} {
		ch := c.async(c.req(http.MethodGet, target, nil))
		o := n.Open("§1.1: the request " + target + " reaches the node")
		path, query, _ := strings.Cut(target, "?")
		assert.Equal(c.t, path, o.Path, "§1.1: the path is never rewritten: no prefix added or stripped, percent-encoding unchanged")
		assert.Equal(c.t, query, o.Query, "§1.1: the query passes as received")
		assert.True(c.t, o.End, "§3.1: a GET with no body is open with end true")
		n.Answer(o.S, 204, nil, nil)
		c.status("§3.1: a 204", c.await(target, ch), 204)
	}
}

// pattern is n bytes of every byte value in turn.
func pattern(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i * 7 % 256)
	}
	return b
}

func testBodyUntransformed(c *Case) {
	n := c.node("conformance-a")
	lim := n.Welcome.Limits
	size := int(min(lim.RequestBody, lim.ResponseBody, 256<<10)) / 2
	body := append(pattern(size/2), bytes.Repeat([]byte("compressible "), size/26)...)
	r := c.req(http.MethodPost, c.session("/bytes"), bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/octet-stream")
	ch := c.async(r)
	o := n.Open("§1.1: the request reaches the node")
	got := n.Body("§1.1: the request's body", o.S)
	assert.True(c.t, bytes.Equal(body, got), "§1.1: a request body of every byte value arrives byte for byte (sent %d bytes, the node got %d)", len(body), len(got))
	resp := append(bytes.Repeat([]byte("{\"event\":\"compressible\"}\n"), size/50), pattern(size/2)...)
	n.Answer(o.S, 200, []uplink.Header{{"content-type", "application/octet-stream"}}, resp)
	a := c.await("§1.1: the response", ch)
	c.status("§1.1: the response", a, 200)
	assert.True(c.t, bytes.Equal(resp, a.body), "§1.1: a response body of every byte value arrives byte for byte (sent %d bytes, the caller read %d)", len(resp), len(a.body))

	text := bytes.Repeat([]byte("data: the same line again and again\n\n"), size/40)
	ch = c.async(c.req(http.MethodGet, c.session("/text"), nil))
	o = n.Open("§1.1: a second request")
	n.Answer(o.S, 200, []uplink.Header{{"content-type", "text/plain"}}, text)
	a = c.await("§1.1: a compressible text response", ch)
	c.status("§1.1: a compressible text response", a, 200)
	assert.True(c.t, bytes.Equal(text, a.body), "§1.1: a compressible text body reaches the caller as the node sent it (a coding the platform applies for the caller is undone by the caller)")
}

func testSetCookie(c *Case) {
	n := c.node("conformance-a")
	ch := c.async(c.req(http.MethodGet, c.session("/cookies"), nil))
	o := n.Open("§3.1: the request reaches the node")
	n.Answer(o.S, 200, []uplink.Header{{"set-cookie", "a=1; Path=/"}, {"set-cookie", "b=2; Path=/; HttpOnly"}, {"content-type", "text/plain"}}, []byte("ok"))
	a := c.await("§3.1: the response", ch)
	c.status("§3.1: the response", a, 200)
	got := a.header.Values("Set-Cookie")
	if assert.Len(c.t, got, 2, "§3.1: two set-cookie in head reach the caller as two headers: %q", got) {
		assert.True(c.t, strings.HasPrefix(got[0], "a=1"), "§3.1: the first set-cookie: %q", got[0])
		assert.True(c.t, strings.HasPrefix(got[1], "b=2"), "§3.1: the second set-cookie: %q", got[1])
	}
}

func testAuthorization(c *Case) {
	n := c.node("conformance-a")
	const v = "Bearer eyJhbGciOiJFUzI1NiJ9.eyJzdWIiOiJ1cGxpbmsifQ.c2lnLV9-Ky8_="
	r := c.req(http.MethodGet, c.session("/auth"), nil)
	r.Header.Set("Authorization", v)
	ch := c.async(r)
	o := n.Open("§3.1: the request reaches the node")
	got, _ := header(o.Headers, "authorization")
	assert.Equal(c.t, v, got, "§3.1, §11: authorization passes untouched")
	n.Answer(o.S, 204, nil, nil)
	c.await("§3.1", ch)
}

func testChunkedWithinFrame(c *Case) {
	n := c.node("conformance-a")
	lim := n.Welcome.Limits
	size := int(min(3*lim.Frame, lim.RequestBody))
	body := pattern(size)
	ch := c.async(c.req(http.MethodPost, c.session("/frames"), bytes.NewReader(body)))
	o := n.Open("§3.1: the request reaches the node")
	var got []byte
	frames := 0
	for {
		it := n.nextItem("§3.1: the request's body in data frames", func(it item) bool { id, ok := uplink.Stream(it.frame); return ok && id == o.S })
		if d, ok := it.frame.(uplink.Data); ok {
			frames++
			if int64(len(it.raw)) > lim.Frame {
				c.t.Errorf("§3.1, §8: a data frame is at most limits.frame (%d bytes, its header included); the edge sent %d", lim.Frame, len(it.raw))
			}
			got = append(got, d.Body...)
			continue
		}
		if _, ok := it.frame.(uplink.End); !ok {
			c.t.Errorf("§3.1: the request's body ends with end; the edge sent %s", describe(it.frame))
		}
		break
	}
	assert.True(c.t, bytes.Equal(body, got), "§8: a body split into data frames arrives whole")
	assert.Greater(c.t, frames, 1, "§8: a body larger than a frame is split into several")

	resp := pattern(3 * lim.Chunk()) // three frames of exactly limits.frame
	resp = resp[:min(int64(len(resp)), lim.ResponseBody)]
	n.Answer(o.S, 200, []uplink.Header{{"content-type", "application/octet-stream"}}, resp)
	a := c.await("§8: a response in data frames of exactly limits.frame", ch)
	c.status("§8: a response in data frames of exactly limits.frame", a, 200)
	assert.True(c.t, bytes.Equal(resp, a.body), "§8: a response in frames of exactly limits.frame arrives whole")
	n.Sync() // a frame of exactly the limit is not a violation
}

func testInterleave(c *Case) {
	n := c.node("conformance-a")
	slow := c.async(c.req(http.MethodGet, c.session("/slow"), nil))
	o1 := n.Open("§3: the first request")
	n.Send(uplink.Head{S: o1.S, Status: 200, Headers: []uplink.Header{{"content-type", "text/plain"}}})
	n.Send(uplink.Data{S: o1.S, Body: []byte("first ")})
	c.served("§3: a second stream completes while the first is stalled", n, c.async(c.req(http.MethodGet, c.session("/fast"), nil)), "fast")
	n.Send(uplink.Data{S: o1.S, Body: []byte("last")})
	n.Send(uplink.End{S: o1.S})
	a := c.await("§3: the stalled stream then completes", slow)
	c.status("§3: the stalled stream", a, 200)
	assert.Equal(c.t, "first last", string(a.body), "§3: the stalled stream's body")
}

// whyOpenRequest is the reference-only half of ResponseBeforeRequestEnds.
const whyOpenRequest = "the half with the request still open when head arrives was not checked: an edge MAY deliver a request to the node only once it has the whole body (§3.2; Loa's edge does, its front door holding the request until then, uplink-review.md), so against an edge by URL the caller sends its whole body first and the request still open is the reference edge's alone (§12); a head sent before the node read the body, the body carried after it, and the answer, passed"

func testEarlyAnswer(c *Case) {
	n := c.node("conformance-a")
	if c.remote() {
		testEarlyAnswerWhole(c, n)
		return
	}
	pr, pw := io.Pipe()
	defer pw.Close()
	r := c.req(http.MethodPost, c.session("/upload"), pr)
	ch := c.async(r)
	write := func(s string) {
		go func() { _, _ = pw.Write([]byte(s)) }()
	}
	write("part one;")
	o := n.Open("§3.2: a request whose body is still coming reaches the node")
	readUntil := func(want string) {
		var got []byte
		for len(got) < len(want) {
			d, ok := n.For("§3.2: the request's data", o.S).(uplink.Data)
			if !ok {
				c.t.Errorf("§3.2: the edge should carry the request's data; it sent another frame")
				c.t.FailNow()
			}
			got = append(got, d.Body...)
		}
		assert.Equal(c.t, want, string(got), "§3.2: the request's data")
	}
	readUntil("part one;")
	n.Send(uplink.Head{S: o.S, Status: 200, Headers: []uplink.Header{{"content-type", "text/plain"}}})
	n.Send(uplink.Data{S: o.S, Body: []byte("early")})
	write("part two;")
	readUntil("part two;") // a head while the request is open is accepted: the edge goes on carrying it
	n.Send(uplink.End{S: o.S})
	n.Send(uplink.Reset{S: o.S, Code: uplink.ResetCancel, Reason: "answered before the request ended"})
	a := c.await("§3.2: a cancel of the request half releases a held answer at once (the caller's upload is still open)", ch)
	c.status("§3.2: the early answer", a, 200)
	assert.Equal(c.t, "early", string(a.body), "§3.2: the early answer's body")
	n.Sync()
}

// testEarlyAnswerWhole is ResponseBeforeRequestEnds against an edge by
// URL: the caller sends a finite body and finishes it before the check
// waits on the node, which answers before it reads the body, then reads
// it whole after its head, then ends its response.
func testEarlyAnswerWhole(c *Case, n *Node) {
	const body = "part one;part two;"
	sent := newWhole(strings.NewReader(body))
	ch := c.async(c.req(http.MethodPost, c.session("/upload"), unsized{sent}))
	if a := c.sentOrAnswered("§3.2: the caller sends its whole body", sent, ch); a != nil {
		c.t.Errorf("§3.2: a request the node has not answered is not answered by the edge; it answered %d: %s", a.status, clip(a.body))
		c.t.FailNow()
	}
	o := n.Open("§3.2: the request reaches the node")
	n.Send(uplink.Head{S: o.S, Status: 200, Headers: []uplink.Header{{"content-type", "text/plain"}}})
	n.Send(uplink.Data{S: o.S, Body: []byte("early")})
	assert.Equal(c.t, body, string(n.Body("§3.2: a head before the node read the request's body is accepted: the edge goes on carrying the body", o.S)), "§3.2: the request's body")
	n.Send(uplink.End{S: o.S})
	a := c.await("§3.2: the answer the node sent before reading the body", ch)
	c.status("§3.2: the early answer", a, 200)
	assert.Equal(c.t, "early", string(a.body), "§3.2: the early answer's body")
	n.Sync()
	c.t.Skip(whyOpenRequest)
}

func testCancelFromCaller(c *Case) {
	n := c.node("conformance-a")
	ctx, cancel := context.WithCancel(c.ctx)
	r := c.req(http.MethodGet, c.session("/wait"), nil).WithContext(ctx)
	ch := c.async(r)
	o := n.Open("§3.3: the request reaches the node")
	cancel()
	n.Reset("§3.3: a caller that goes away before head makes the edge reset the stream with cancel", o.S, uplink.ResetCancel)
	c.await("§3.3", ch)

	ctx2, cancel2 := context.WithCancel(c.ctx)
	defer cancel2()
	st := c.start(c.req(http.MethodGet, c.session("/follow"), nil).WithContext(ctx2))
	o = n.Open("§3.3: a follow reaches the node")
	n.Send(uplink.Head{S: o.S, Status: 200, Headers: []uplink.Header{{"content-type", "text/event-stream"}}})
	n.Send(uplink.Data{S: o.S, Body: []byte(": open\n\n")})
	c.head("§3.3: the follow's head reaches the caller", st)
	cancel2()
	n.Reset("§3.3: a caller that goes away after head makes the edge reset the stream with cancel", o.S, uplink.ResetCancel)
}

// readAll reads a started response's body in its own goroutine, bounded
// by the check's time.
func (c *Case) readAll(what string, resp *http.Response) ([]byte, error) {
	c.t.Helper()
	type res struct {
		b   []byte
		err error
	}
	out := make(chan res, 1)
	go func() {
		b, err := io.ReadAll(resp.Body)
		out <- res{b, err}
	}()
	select {
	case r := <-out:
		return r.b, r.err
	case <-c.ctx.Done():
		c.t.Errorf("%s: the caller's body neither ended nor failed within the check's time", what)
		c.t.FailNow()
	}
	return nil, nil
}

func testCancelFromNode(c *Case) {
	n := c.node("conformance-a")
	st := c.start(c.req(http.MethodGet, c.session("/promised"), nil))
	o := n.Open("§3.3: the request reaches the node")
	n.Send(uplink.Head{S: o.S, Status: 200, Headers: []uplink.Header{{"content-length", "100"}, {"content-type", "text/plain"}}})
	n.Send(uplink.Data{S: o.S, Body: []byte("0123456789")})
	resp := c.head("§3.4: the head reaches the caller", st)
	n.Send(uplink.Reset{S: o.S, Code: uplink.ResetInternal, Reason: "the handler failed"})
	b, err := c.readAll("§3.4", resp)
	if err == nil {
		c.t.Errorf("§3.3, §3.4: a response whose head carried content-length and was reset after it reaches the caller as a reset connection or stream, never a clean end; the caller read %d bytes and a clean end", len(b))
	}

	st = c.start(c.req(http.MethodGet, c.session("/unpromised"), nil))
	o = n.Open("§3.3: a second request reaches the node")
	n.Send(uplink.Head{S: o.S, Status: 200, Headers: []uplink.Header{{"content-type", "text/event-stream"}}})
	n.Send(uplink.Data{S: o.S, Body: []byte(": one\n\n")})
	resp = c.head("§3.4: the head reaches the caller", st)
	n.Send(uplink.Reset{S: o.S, Code: uplink.ResetInternal, Reason: "the handler failed"})
	_, _ = c.readAll("§3.4: a response without a length ends, cleanly or not (nothing is asserted of what the caller sees)", resp)
	n.Sync()
}

func testIdle(c *Case) {
	n := c.node("conformance-a")
	idle := time.Duration(n.Welcome.Limits.IdleMS) * time.Millisecond
	if c.remote() {
		if dl, ok := c.ctx.Deadline(); ok && time.Until(dl) < idle+20*time.Second {
			c.t.Skip("the check waits limits.idle_ms (" + idle.String() + ") for the edge's reset: give it a --timeout above " + (idle + 20*time.Second).String())
		}
	}
	ch := c.async(c.req(http.MethodGet, c.session("/idle"), nil))
	o := n.Open("§2.3: the request reaches the node")
	c.advance(idle)
	n.Reset("§2.3: a stream with no frame for idle_ms is reset by the edge with idle", o.S, uplink.ResetIdle)
	c.unavailable("§3.3: a GET reset with idle before head, with no other socket to retry on", c.await("§3.3", ch))
}

func testStreamsBound(c *Case) {
	n := c.node("conformance-a")
	max := int(n.Welcome.Limits.Streams)
	if max > 256 {
		c.t.Skip("limits.streams is above 256: the check opens that many requests at once and does not")
	}
	var chans []<-chan answer
	var opens []uplink.Open
	for i := 0; i < max; i++ {
		chans = append(chans, c.async(c.req(http.MethodGet, c.session("/s"), nil)))
		opens = append(opens, n.Open("§2.3: a stream within limits.streams"))
	}
	a := c.do(c.req(http.MethodGet, c.session("/extra"), nil))
	c.unavailable("§2.3: a request past limits.streams on the app's one socket is answered 503: the edge opens no more", a)
	if f, ok := n.Poll(isOpen); ok {
		c.t.Errorf("§2.3: the edge opens no stream past limits.streams (%d); it sent %s", max, describe(f))
	}
	for i, o := range opens {
		n.Answer(o.S, 204, nil, nil)
		c.await("§2.3", chans[i])
	}
	c.served("§2.3: with streams free again a request is served", n, c.async(c.req(http.MethodGet, c.session("/after"), nil)), "after")
}
