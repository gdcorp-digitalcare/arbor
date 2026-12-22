package edge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"

	"github.com/loaapp/arbor/uplink"
)

// socket is one node's dial: its attachment (the last hello, its rules,
// when it was accepted), whether it was sent or sent goaway, the limits of
// its last welcome and its open streams.
type socket struct {
	e    *Edge
	obj  *object
	id   string
	seq  int64
	conn *websocket.Conn
	ctx  context.Context // the socket's, done when it ends
	stop context.CancelFunc

	accepted time.Time
	hello    *uplink.Hello
	rules    uplink.Rules
	welcomed bool
	goaway   bool
	limits   uplink.Limits
	streams  map[uint64]*stream
	closed   bool
	maxAge   uplink.Timer

	wmu       sync.Mutex // the order of the frames the edge sends; taken before e.mu
	closeOnce sync.Once
}

// dial serves the upgrade at an app's host (§2.1): the token, then the
// subprotocol, then the socket. The WebSocket is the library's
// (github.com/coder/websocket): the upgrade, the messages, the close
// codes; what the Uplink adds is checked here, before and after it.
func (e *Edge) dial(w http.ResponseWriter, r *http.Request, label, app, tenant string) {
	if r.Method != http.MethodGet || !headerHas(r.Header, "Upgrade", "websocket") {
		e.refuse(w, r, http.StatusBadRequest, "req.invalid.upgrade", "the dial is a WebSocket upgrade: a GET with Upgrade: websocket", false)
		return
	}
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	claims, valid := Claims{}, false
	if ok && tok != "" {
		claims, valid = e.o.Verify(r.Context(), tok, app, tenant)
	}
	if !valid {
		e.refuse(w, r, http.StatusUnauthorized, "auth.unauthenticated", "the dial needs a valid token of the tenant's issuer", false)
		return
	}
	if claims.App != app || claims.Tenant != tenant {
		e.refuse(w, r, http.StatusForbidden, "auth.forbidden", "the token is for another tenant or app than this host's", false)
		return
	}
	// the strict check (§2.1): uplink.1 exactly among what is offered (the
	// library matches without case, so it is handed only that)
	offered := false
	for _, v := range r.Header.Values("Sec-WebSocket-Protocol") {
		for _, p := range strings.Split(v, ",") {
			offered = offered || strings.TrimSpace(p) == uplink.Subprotocol
		}
	}
	if !offered {
		w.Header().Set("Sec-WebSocket-Protocol", uplink.Subprotocol)
		e.refuse(w, r, http.StatusUpgradeRequired, "req.invalid.subprotocol", "the dial offers the subprotocol "+uplink.Subprotocol, false)
		return
	}
	r.Header.Set("Sec-WebSocket-Protocol", uplink.Subprotocol)
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols: []string{uplink.Subprotocol},
		// the dial is authorized by its bearer token, never by a browser's
		// ambient credentials: the Origin check (a browser's guard) is not
		// the Uplink's
		InsecureSkipVerify: true,
		CompressionMode:    websocket.CompressionDisabled,
	})
	if err != nil {
		return // the library answered the upgrade's fault
	}
	// the library's bound is the document's; the socket reads one byte
	// past it itself, so a message past limits.frame is closed with 4413
	// before the library would refuse it with its own 1009
	conn.SetReadLimit(e.o.Limits.Frame)
	ctx, stop := context.WithCancel(context.Background())
	e.mu.Lock()
	e.seq++
	s := &socket{e: e, obj: e.objectLocked(label), id: e.o.IDs(), seq: e.seq, conn: conn, ctx: ctx, stop: stop, accepted: e.o.Clock.Now(), streams: map[uint64]*stream{}}
	s.obj.sockets = append(s.obj.sockets, s)
	e.mu.Unlock()
	s.read(r.Host)
}

func headerHas(h http.Header, name, token string) bool {
	for _, v := range h.Values(name) {
		for _, t := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(t), token) {
				return true
			}
		}
	}
	return false
}

// errTooLarge is a message past limits.frame.
var errTooLarge = errors.New("a message larger than limits.frame")

// next is the next message: whole, at most limits.frame bytes
// (errTooLarge past it, read no further).
func (s *socket) next() (text bool, msg []byte, err error) {
	typ, r, err := s.conn.Reader(s.ctx)
	if err != nil {
		return false, nil, err
	}
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(io.LimitReader(r, s.e.o.Limits.Frame+1)); err != nil {
		return false, nil, err
	}
	if int64(buf.Len()) > s.e.o.Limits.Frame {
		return false, nil, errTooLarge
	}
	return typ == websocket.MessageText, buf.Bytes(), nil
}

// read is the socket's life: every message until it ends, then every
// stream on it lost (§3.3). A close the edge decides on is sent after the
// socket is out of its object, so a node that reads it finds it gone.
func (s *socket) read(host string) {
	code, reason := uplink.CloseNormal, ""
	defer func() { s.end(code, reason) }()
	for {
		text, msg, err := s.next()
		if err != nil {
			switch c := websocket.CloseStatus(err); {
			case errors.Is(err, errTooLarge):
				code, reason = uplink.CloseTooLarge, "a message larger than limits.frame"
			case c != -1 && c != websocket.StatusNoStatusRcvd:
				code = int(c) // the peer's close, which the library answered
			}
			return
		}
		if text && !utf8.Valid(msg) {
			code, reason = uplink.CloseViolation, "a text message that is not UTF-8 is not a frame of uplink/1"
			return
		}
		// the platform's auto-response: the fixed ping is answered without
		// entering the object
		if text && string(msg) == uplink.PingText {
			if s.send(uplink.Pong{}) != nil {
				return
			}
			continue
		}
		s.e.mu.Lock()
		if s.closed {
			s.e.mu.Unlock()
			return
		}
		s.e.wakeLocked(s.obj)
		s.e.mu.Unlock()
		f, err := uplink.Decode(text, msg)
		if err != nil {
			var v *uplink.Violation
			errors.As(err, &v)
			code, reason = v.Close, v.Reason
			return
		}
		if !s.handle(f, host) {
			return
		}
	}
}

// handle is one frame from the node; false ends the socket.
func (s *socket) handle(f uplink.Frame, host string) bool {
	s.e.mu.Lock()
	welcomed := s.welcomed
	s.e.mu.Unlock()
	if h, ok := f.(uplink.Hello); ok {
		return s.onHello(h, host)
	}
	if !welcomed {
		s.closeWith(uplink.CloseViolation, "before welcome a node sends only hello and ping")
		return false
	}
	switch x := f.(type) {
	case uplink.Head, uplink.Data, uplink.End, uplink.Reset:
		return s.onStream(x)
	case uplink.Goaway:
		s.e.mu.Lock()
		s.goaway = true // the node drains: no new open on this socket
		s.e.mu.Unlock()
		return true
	}
	// welcome, open and pong are the edge's to send
	s.closeWith(uplink.CloseViolation, "a "+f.Name()+" is not a node's frame")
	return false
}

func (s *socket) onHello(h uplink.Hello, host string) bool {
	e := s.e
	e.mu.Lock()
	if s.hello != nil && !uplink.SameIdentity(*s.hello, h) {
		e.mu.Unlock()
		s.closeWith(uplink.CloseHello, "a repeated hello changed its node, app or fleet")
		return false
	}
	if h.App != s.obj.app {
		e.mu.Unlock()
		s.closeWith(uplink.CloseApp, "hello's app is not the token's and the host's")
		return false
	}
	if s.hello == nil {
		for _, o := range s.obj.sockets {
			if o != s && o.welcomed && !o.closed && o.hello.Fleet != h.Fleet {
				e.mu.Unlock()
				s.closeWith(uplink.CloseFleet, "another fleet holds the app")
				return false
			}
		}
	}
	att, _ := json.Marshal(struct {
		Node, App, Fleet string
		Routes           []string
		Accepted         int64
	}{h.Node, h.App, h.Fleet, h.Routes, s.accepted.UnixMilli()})
	if len(att) > uplink.MaxAttachment {
		e.mu.Unlock()
		s.closeWith(uplink.CloseHello, "the attachment would pass its bound")
		return false
	}
	rules, _ := uplink.ParseRules(h.Routes) // Decode checked them
	first := s.hello == nil
	hh := h
	s.hello, s.rules, s.limits = &hh, rules, e.o.Limits
	e.mu.Unlock()
	// the socket is routable before welcome goes, so a request the moment
	// the node reads welcome reaches it (§2.3), and its open waits behind
	// the welcome in the socket's order
	s.wmu.Lock()
	defer s.wmu.Unlock()
	e.mu.Lock()
	s.welcomed = true
	if first && !s.closed {
		s.maxAge = e.o.Clock.AfterFunc(time.Duration(e.o.Limits.MaxAgeMS)*time.Millisecond, func() {
			e.goaway(s, uplink.GoawayMaxAge, e.o.Grace)
		})
	}
	e.mu.Unlock()
	return s.write(uplink.Welcome{V: uplink.Version, Socket: s.id, Origin: e.o.Scheme + "://" + strings.ToLower(host), Limits: e.o.Limits}) == nil
}

// onStream is a stream's frame from the node: discarded for a stream not
// open, a violation where its state does not admit it (§3.2).
func (s *socket) onStream(f uplink.Frame) bool {
	id, _ := uplink.Stream(f)
	e := s.e
	e.mu.Lock()
	st := s.streams[id]
	if st == nil {
		e.mu.Unlock()
		return true
	}
	if _, err := st.state.Apply(uplink.FromNode, f); err != nil {
		e.mu.Unlock()
		var v *uplink.Violation
		errors.As(err, &v)
		s.closeWith(uplink.CloseViolation, v.Reason)
		return false
	}
	st.last = e.o.Clock.Now()
	var overflow bool
	switch x := f.(type) {
	case uplink.Head:
		hh := x
		st.head = &hh
	case uplink.Data:
		st.chunks = append(st.chunks, append([]byte(nil), x.Body...))
		st.held += int64(len(x.Body))
		if st.held > s.limits.ResponseBody {
			overflow = true
			st.state.Apply(uplink.FromEdge, uplink.Reset{S: id, Code: uplink.ResetOverflow})
			st.end = &ending{code: uplink.ResetOverflow, byEdge: true}
		}
	case uplink.End:
	case uplink.Reset:
		st.end = &ending{code: x.Code}
	}
	if st.state.Closed() {
		st.closeLocked()
	}
	e.mu.Unlock()
	st.wake()
	if overflow {
		_ = s.send(uplink.Reset{S: id, Code: uplink.ResetOverflow, Reason: "the caller reads slower than the node writes"})
	}
	return true
}

// send writes one frame to the node, in the socket's order.
func (s *socket) send(f uplink.Frame) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	return s.write(f)
}

// write writes one frame; the caller holds wmu.
func (s *socket) write(f uplink.Frame) error {
	text, msg, err := uplink.Encode(f)
	if err != nil {
		return err
	}
	typ := websocket.MessageBinary
	if text {
		typ = websocket.MessageText
	}
	return s.conn.Write(s.ctx, typ, msg)
}

// closeWith closes the socket with a code and a reason; end follows from
// its read.
//
// The library's close handshake runs on its own goroutine: it sends the
// close frame, then reads and drops what the node still sends (the rest
// of a message past the limit, say) until the node answers it and hangs
// up, so the close frame is not lost to a reset of a connection with
// unread data.
func (s *socket) closeWith(code int, reason string) {
	s.closeOnce.Do(func() {
		if len(reason) > maxCloseReason {
			reason = reason[:maxCloseReason]
		}
		go func() {
			_ = s.conn.Close(websocket.StatusCode(code), reason)
			s.stop()
		}()
	})
}

// maxCloseReason is what a close frame holds of a reason (RFC 6455 §5.5).
const maxCloseReason = 123

// end is the socket gone: out of its object, every stream on it lost,
// then closed with code (the peer's, when it closed: the library has
// answered it already).
func (s *socket) end(code int, reason string) {
	defer s.closeWith(code, reason)
	e := s.e
	e.mu.Lock()
	s.closed = true
	if s.maxAge != nil {
		s.maxAge.Stop()
	}
	for i, o := range s.obj.sockets {
		if o == s {
			s.obj.sockets = append(s.obj.sockets[:i:i], s.obj.sockets[i+1:]...)
			break
		}
	}
	var lost []*stream
	for _, st := range s.streams {
		if st.end == nil {
			st.end = &ending{lost: true}
		}
		lost = append(lost, st)
		st.closeLocked()
	}
	e.mu.Unlock()
	for _, st := range lost {
		st.wake()
	}
}

// goaway is the edge's goaway to one socket (§2.5): no new open on it,
// then after the grace every stream still open reset with going_away and
// the socket closed with 1000.
func (e *Edge) goaway(s *socket, reason string, grace time.Duration) {
	e.mu.Lock()
	if s.closed || !s.welcomed || s.goaway {
		e.mu.Unlock()
		return
	}
	s.goaway = true
	e.mu.Unlock()
	if s.send(uplink.Goaway{Reason: reason, GraceMS: grace.Milliseconds()}) != nil {
		return
	}
	e.o.Clock.AfterFunc(grace, func() {
		e.mu.Lock()
		var open []*stream
		for _, st := range s.streams {
			st.state.Apply(uplink.FromEdge, uplink.Reset{S: st.id, Code: uplink.ResetGoingAway})
			st.end = &ending{code: uplink.ResetGoingAway, byEdge: true}
			open = append(open, st)
			st.closeLocked()
		}
		e.mu.Unlock()
		for _, st := range open {
			_ = s.send(uplink.Reset{S: st.id, Code: uplink.ResetGoingAway, Reason: "the goaway's grace ended"})
			st.wake()
		}
		s.closeWith(uplink.CloseNormal, "the goaway's grace ended")
	})
}
