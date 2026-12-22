package edge

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/loaapp/arbor/uplink"
)

// call is one caller's request as the edge forwards it: the app's object,
// the method, the path and query as received, and whether it is a
// tenant's callback (forwarded undeclared, only a redirect relayed).
type call struct {
	label, method, path, query string
	callback                   bool
}

// ending is how a stream ended other than by both halves completing: a
// reset (by the edge or the node) or the socket lost.
type ending struct {
	code   uplink.ResetCode
	byEdge bool
	lost   bool
}

// stream is one exchange on a socket, as the caller's goroutine and the
// socket's reader share it (under the edge's lock).
type stream struct {
	e      *Edge
	id     uint64
	sock   *socket
	state  *uplink.StreamState
	head   *uplink.Head
	chunks [][]byte
	held   int64
	end    *ending
	last   time.Time
	idle   uplink.Timer
	inMap  bool
	notify chan struct{}
}

func (st *stream) wake() {
	select {
	case st.notify <- struct{}{}:
	default:
	}
}

// closeLocked takes the stream off its socket: a later frame for it is
// discarded.
func (st *stream) closeLocked() {
	if st.inMap {
		delete(st.sock.streams, st.id)
		st.inMap = false
	}
	if st.idle != nil {
		st.idle.Stop()
	}
}

// reqBody is a request's body as the first attempt read it, kept whole
// for a retry (it is at most request_body).
type reqBody struct {
	mu   sync.Mutex
	buf  []byte
	done bool
}

// outcome is how an attempt ended for the caller.
type outcome int

const (
	answered    outcome = iota // the caller has its answer (or went away)
	lostRetry                  // lost before head, safe to retry
	lostRefused                // refused before head: retry when the body is whole
	lostUnsafe                 // lost before head, the method not safe: 502
	resetBefore                // the node reset before head: answered by its code
)

// call serves a caller's request through a socket of the app (§3, §6).
func (e *Edge) call(w http.ResponseWriter, r *http.Request, c call) {
	if !c.callback {
		if p := uplink.PathProblem(c.path); p != "" {
			e.refuse(w, r, http.StatusBadRequest, uplink.CodeBadPath, "the path is refused before the rules ("+p+")", false)
			return
		}
	}
	for _, vs := range r.Header {
		for _, v := range vs {
			if !utf8.ValidString(v) {
				e.refuse(w, r, http.StatusBadRequest, uplink.CodeBadHeader, "a header value that is not UTF-8 cannot be carried", false)
				return
			}
		}
	}
	lim := e.o.Limits
	if r.ContentLength > lim.RequestBody {
		e.refuse(w, r, http.StatusRequestEntityTooLarge, uplink.CodeTooLarge, "the body is larger than the edge carries ("+strconv.FormatInt(lim.RequestBody, 10)+" bytes)", false)
		return
	}
	hasBody := r.Body != nil && r.Body != http.NoBody && r.ContentLength != 0
	if hasBody {
		// the node may answer before the request ends, and the edge reads
		// the rest while it holds the answer (§3.2)
		_ = http.NewResponseController(w).EnableFullDuplex()
	}
	headers := e.requestHeaders(r)
	body := &reqBody{}
	tried := map[*socket]bool{}
	safe := (r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions) && !hasBody
	for attempt := 0; attempt < 2; attempt++ {
		s, status := e.pick(c, tried)
		if s == nil {
			if status == http.StatusNotFound {
				e.refuse(w, r, http.StatusNotFound, uplink.CodeNotFoundRoute, "no route of the app admits this request", false)
			} else {
				e.refuse(w, r, http.StatusServiceUnavailable, uplink.CodeUnavailable, "no socket of the app can take the request", true)
			}
			return
		}
		tried[s] = true
		out, code := e.exchange(w, r, c, s, headers, hasBody, body, attempt == 0)
		switch out {
		case answered:
			return
		case resetBefore:
			switch code {
			case uplink.ResetNotExposed:
				e.refuse(w, r, http.StatusNotFound, uplink.CodeNotFoundRoute, "the node does not expose this request", false)
			case uplink.ResetTooLarge:
				e.refuse(w, r, http.StatusRequestEntityTooLarge, uplink.CodeTooLarge, "the body is larger than the node takes", false)
			default:
				e.refuse(w, r, http.StatusBadGateway, uplink.CodeUnavailable, "the node ended the request before answering ("+string(code)+")", false)
			}
			return
		case lostUnsafe:
			e.refuse(w, r, http.StatusBadGateway, uplink.CodeUnavailable, "the request was lost before an answer; the node may have acted on it", true)
			return
		case lostRefused:
			body.mu.Lock()
			whole := !hasBody || body.done
			body.mu.Unlock()
			if !whole {
				e.refuse(w, r, http.StatusServiceUnavailable, uplink.CodeUnavailable, "the node refused the request and its body is not whole to retry", true)
				return
			}
		case lostRetry:
			if !safe {
				e.refuse(w, r, http.StatusBadGateway, uplink.CodeUnavailable, "the request was lost before an answer; the node may have acted on it", true)
				return
			}
		}
	}
	e.refuse(w, r, http.StatusServiceUnavailable, uplink.CodeUnavailable, "the request was lost before an answer, retried once", true)
}

// pick is the socket for a request (§2.7): a welcomed one of the app, not
// sent or sending goaway, not tried, whose rules admit it (a callback
// needs none), with a stream free, the most recently accepted. With none:
// 404 when no live socket's rules admit it, else 503.
func (e *Edge) pick(c call, tried map[*socket]bool) (*socket, int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	obj := e.objects[c.label]
	if obj == nil {
		return nil, http.StatusServiceUnavailable
	}
	var best *socket
	live, admits := false, false
	for _, s := range obj.sockets {
		if !s.welcomed || s.closed {
			continue
		}
		live = true
		if !c.callback && !s.rules.Admits(c.method, c.path) {
			continue
		}
		admits = true
		if s.goaway || tried[s] || int64(len(s.streams)) >= s.limits.Streams {
			continue
		}
		if best == nil || s.seq > best.seq {
			best = s
		}
	}
	switch {
	case best != nil:
		return best, 0
	case live && !admits:
		return nil, http.StatusNotFound
	}
	return nil, http.StatusServiceUnavailable
}

// requestHeaders are what open carries (§3.1): lower-case names sorted, a
// repeated header joined with ", ", hop-by-hop and the platform's own
// dropped, x-forwarded-for, x-forwarded-proto and x-request-id the edge's,
// accept-encoding identity, host the public host.
func (e *Edge) requestHeaders(r *http.Request) []uplink.Header {
	var out []uplink.Header
	for name, vs := range r.Header {
		n := strings.ToLower(name)
		switch {
		case uplink.HopByHop(n), uplink.PlatformHeader(n):
			continue
		case n == "x-forwarded-for", n == "x-forwarded-proto", n == "x-request-id", n == "accept-encoding", n == "host", n == "content-length":
			continue
		}
		out = append(out, uplink.Header{n, strings.Join(vs, ", ")})
	}
	addr, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		addr = r.RemoteAddr
	}
	out = append(out, uplink.Header{"host", strings.ToLower(r.Host)}, uplink.Header{"x-forwarded-for", addr},
		uplink.Header{"x-forwarded-proto", e.o.Scheme}, uplink.Header{"x-request-id", e.o.IDs()}, uplink.Header{"accept-encoding", "identity"})
	if r.ContentLength > 0 {
		out = append(out, uplink.Header{"content-length", strconv.FormatInt(r.ContentLength, 10)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i][0] < out[j][0] })
	return out
}

// pumpResult is how the request's body ended going down.
type pumpResult int

const (
	pumpComplete pumpResult = iota // sent whole, then end
	pumpStopped                    // the stream closed first
	pumpTooLarge                   // past request_body
	pumpGone                       // the caller's body failed: it went away
)

// exchange is one attempt on one socket.
func (e *Edge) exchange(w http.ResponseWriter, r *http.Request, c call, s *socket, headers []uplink.Header, hasBody bool, body *reqBody, first bool) (outcome, uplink.ResetCode) {
	e.mu.Lock()
	if s.closed {
		e.mu.Unlock()
		return lostRetry, ""
	}
	e.wakeLocked(s.obj)
	o := uplink.Open{S: s.obj.nextIDLocked(), Method: c.method, Path: c.path, Query: c.query, Headers: headers, End: !hasBody}
	st := &stream{e: e, id: o.S, sock: s, state: uplink.Begin(o), last: e.o.Clock.Now(), inMap: true, notify: make(chan struct{}, 1)}
	s.streams[o.S] = st
	st.idle = e.armIdle(st, time.Duration(s.limits.IdleMS)*time.Millisecond)
	lim := s.limits
	e.mu.Unlock()
	if err := s.send(o); err != nil {
		s.closeWith(uplink.CloseNormal, "")
	}
	pumped := make(chan pumpResult, 1)
	if hasBody {
		var src io.Reader = r.Body
		if !first {
			body.mu.Lock()
			src = bytes.NewReader(body.buf)
			body.mu.Unlock()
		}
		go func() { pumped <- e.pump(st, src, body, first, lim) }()
	}
	wrote := false
	for {
		e.mu.Lock()
		head, end := st.head, st.end
		reqDone := st.state.Request == uplink.RequestComplete
		respDone := st.state.Response == uplink.ResponseComplete
		nodeCancel := end != nil && !end.byEdge && !end.lost && end.code == uplink.ResetCancel && respDone
		released := head != nil && (reqDone || nodeCancel)
		var chunks [][]byte
		if released {
			chunks, st.chunks = st.chunks, nil
		}
		e.mu.Unlock()

		if head == nil && end != nil {
			return beforeHead(end)
		}
		if end != nil && !nodeCancel {
			if end.byEdge && end.code == uplink.ResetTooLarge && !wrote {
				e.refuse(w, r, http.StatusRequestEntityTooLarge, uplink.CodeTooLarge, "the body is larger than the edge carries", false)
				return answered, ""
			}
			if end.byEdge && end.code == uplink.ResetCancel {
				return answered, "" // the caller went away
			}
			if !wrote {
				e.refuse(w, r, http.StatusBadGateway, uplink.CodeUnavailable, "the response was cut before it reached the caller", false)
				return answered, ""
			}
			panic(http.ErrAbortHandler) // a cut the caller can see where a length was promised (§3.4)
		}
		if released {
			if c.callback {
				e.relayCallback(w, head)
				if !respDone || !reqDone {
					e.resetFromEdge(st, uplink.ResetCancel, "the edge relays only a redirect")
				}
				return answered, ""
			}
			if !wrote {
				writeHead(w, head)
				wrote = true
				if f, ok := w.(http.Flusher); ok && !respDone {
					f.Flush() // a stream's head reaches the caller before its body
				}
			}
			for _, ch := range chunks {
				if _, err := w.Write(ch); err != nil {
					e.resetFromEdge(st, uplink.ResetCancel, "the caller went away")
					return answered, ""
				}
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
				e.mu.Lock()
				st.held -= int64(len(ch))
				e.mu.Unlock()
			}
			e.mu.Lock()
			finished := respDone && len(st.chunks) == 0
			e.mu.Unlock()
			if finished {
				if !reqDone && !nodeCancel {
					e.resetFromEdge(st, uplink.ResetCancel, "the response is complete")
				}
				return answered, ""
			}
			if len(chunks) > 0 {
				continue
			}
		}
		select {
		case <-st.notify:
		case res := <-pumped:
			switch res {
			case pumpTooLarge:
				e.resetFromEdge(st, uplink.ResetTooLarge, "the body is past request_body")
			case pumpGone:
				e.resetFromEdge(st, uplink.ResetCancel, "the caller went away")
			}
			pumped = nil
		case <-r.Context().Done():
			e.resetFromEdge(st, uplink.ResetCancel, "the caller went away")
			return answered, ""
		}
	}
}

// beforeHead is the outcome of a stream that ended before head (§3.3).
func beforeHead(end *ending) (outcome, uplink.ResetCode) {
	switch {
	case end.lost:
		return lostRetry, ""
	case end.code == uplink.ResetRefused:
		return lostRefused, ""
	case end.code == uplink.ResetGoingAway, end.code == uplink.ResetIdle, end.code == uplink.ResetOverflow:
		return lostRetry, ""
	case end.byEdge && end.code == uplink.ResetCancel:
		return answered, ""
	case end.byEdge && end.code == uplink.ResetTooLarge:
		return resetBefore, uplink.ResetTooLarge
	}
	return resetBefore, end.code
}

// resetFromEdge resets an open stream from the edge's side.
func (e *Edge) resetFromEdge(st *stream, code uplink.ResetCode, reason string) {
	e.mu.Lock()
	if st.state.Closed() || st.end != nil {
		e.mu.Unlock()
		return
	}
	st.state.Apply(uplink.FromEdge, uplink.Reset{S: st.id, Code: code})
	st.end = &ending{code: code, byEdge: true}
	st.closeLocked()
	e.mu.Unlock()
	_ = st.sock.send(uplink.Reset{S: st.id, Code: code, Reason: reason})
	st.wake()
}

// pump sends the request's body down the stream in data frames of at most
// limits.frame, then end; it keeps the first attempt's bytes for a retry.
func (e *Edge) pump(st *stream, src io.Reader, body *reqBody, first bool, lim uplink.Limits) pumpResult {
	buf := make([]byte, lim.Chunk())
	var total int64
	for {
		n, err := src.Read(buf)
		if n > 0 {
			total += int64(n)
			if first {
				body.mu.Lock()
				body.buf = append(body.buf, buf[:n]...)
				body.mu.Unlock()
			}
			if total > lim.RequestBody {
				return pumpTooLarge
			}
			e.mu.Lock()
			if st.state.Closed() || st.state.Request != uplink.RequestOpen {
				e.mu.Unlock()
				return pumpStopped
			}
			st.state.Apply(uplink.FromEdge, uplink.Data{S: st.id, Body: buf[:1]})
			st.last = e.o.Clock.Now()
			e.mu.Unlock()
			if st.sock.send(uplink.Data{S: st.id, Body: append([]byte(nil), buf[:n]...)}) != nil {
				return pumpStopped
			}
		}
		if err == io.EOF {
			if first {
				body.mu.Lock()
				body.done = true
				body.mu.Unlock()
			}
			e.mu.Lock()
			if st.state.Closed() || st.state.Request != uplink.RequestOpen {
				e.mu.Unlock()
				return pumpStopped
			}
			st.state.Apply(uplink.FromEdge, uplink.End{S: st.id})
			st.last = e.o.Clock.Now()
			if st.state.Closed() {
				st.closeLocked()
			}
			e.mu.Unlock()
			_ = st.sock.send(uplink.End{S: st.id})
			st.wake()
			return pumpComplete
		}
		if err != nil {
			return pumpGone
		}
	}
}

// armIdle resets the stream with idle once no frame has passed for
// idle_ms (§2.3).
func (e *Edge) armIdle(st *stream, d time.Duration) uplink.Timer {
	return e.o.Clock.AfterFunc(d, func() {
		e.mu.Lock()
		if !st.inMap {
			e.mu.Unlock()
			return
		}
		idle := time.Duration(st.sock.limits.IdleMS) * time.Millisecond
		if since := e.o.Clock.Now().Sub(st.last); since < idle {
			st.idle = e.armIdle(st, idle-since)
			e.mu.Unlock()
			return
		}
		e.mu.Unlock()
		e.resetFromEdge(st, uplink.ResetIdle, "no frame for idle_ms")
	})
}

// writeHead is the node's status and headers to the caller: hop-by-hop
// dropped, each set-cookie its own header without Domain (§11).
func writeHead(w http.ResponseWriter, h *uplink.Head) {
	out := w.Header()
	for _, kv := range h.Headers {
		if uplink.HopByHop(kv[0]) {
			continue
		}
		v := kv[1]
		if kv[0] == "set-cookie" {
			v = stripDomain(v)
		}
		out.Add(kv[0], v)
	}
	w.WriteHeader(h.Status)
}

// stripDomain drops a cookie's Domain attribute: tunnels are kept apart by
// host.
func stripDomain(cookie string) string {
	parts := strings.Split(cookie, ";")
	out := parts[:1]
	for _, p := range parts[1:] {
		name, _, _ := strings.Cut(strings.TrimSpace(p), "=")
		if strings.EqualFold(name, "domain") {
			continue
		}
		out = append(out, p)
	}
	return strings.Join(out, ";")
}

// relayCallback is the edge's answer to a tenant's callback (§10.1): a
// redirect passed with its Location alone, anything else the edge's own
// page by the node's status.
func (e *Edge) relayCallback(w http.ResponseWriter, h *uplink.Head) {
	if h.Status >= 300 && h.Status < 400 {
		for _, kv := range h.Headers {
			if kv[0] == "location" {
				w.Header().Set("Location", kv[1])
				w.WriteHeader(h.Status)
				return
			}
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if h.Status >= 200 && h.Status < 300 {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "<!doctype html><title>Connected</title><p>The connection succeeded. You may close this page.</p>\n")
		return
	}
	w.WriteHeader(h.Status)
	_, _ = io.WriteString(w, "<!doctype html><title>Not connected</title><p>The connection did not succeed.</p>\n")
}
