package uplinktest_test

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/loaapp/arbor/uplink"
	"github.com/loaapp/arbor/uplink/uplinktest"
)

// scripted is an edge by URL that does one thing with every request past
// the dial: it reads the caller's whole body, then acts it out (frames to
// the node's socket, an answer to the caller). It holds the conformance
// suite's ChunkedBodyPastLimitReset to what §2.3 allows a chunked body
// past request_body, and to nothing else: each act below is either one of
// the two conformant ways or one wrong way.
type scripted struct {
	lim    uplink.Limits
	act    func(s *scripted, w http.ResponseWriter, r *http.Request, body []byte)
	ready  chan struct{}
	once   sync.Once
	conn   atomic.Pointer[websocket.Conn]
	next   atomic.Uint64
	opened atomic.Int64
}

var scriptedLimits = uplink.Limits{Frame: 16 << 10, RequestBody: 64 << 10, ResponseBody: 64 << 10, Streams: 8, PingMS: 30000, IdleMS: 120000, MaxAgeMS: 3600000}

const scriptedOrigin = "http://support--acme.uplink.test"

func (s *scripted) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == uplink.DialPath {
		s.socket(w, r)
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return
	}
	select {
	case <-s.ready:
	case <-r.Context().Done():
		return
	}
	s.act(s, w, r, body)
}

// socket welcomes every hello and answers every ping, and nothing more.
func (s *scripted) socket(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{uplink.Subprotocol}})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(1 << 20)
	for {
		typ, msg, err := conn.Read(r.Context())
		if err != nil {
			return
		}
		f, err := uplink.Decode(typ == websocket.MessageText, msg)
		if err != nil {
			continue
		}
		switch f.(type) {
		case uplink.Hello:
			s.write(conn, uplink.Welcome{V: uplink.Version, Socket: "ws_1", Origin: scriptedOrigin, Limits: s.lim})
			s.conn.Store(conn)
			s.once.Do(func() { close(s.ready) })
		case uplink.Ping:
			s.write(conn, uplink.Pong{})
		}
	}
}

func (s *scripted) write(conn *websocket.Conn, f uplink.Frame) {
	text, msg, err := uplink.Encode(f)
	if err != nil {
		panic(err)
	}
	typ := websocket.MessageBinary
	if text {
		typ = websocket.MessageText
	}
	_ = conn.Write(context.Background(), typ, msg)
}

func (s *scripted) send(f uplink.Frame) { s.write(s.conn.Load(), f) }

// open sends r's open and n bytes of its body as data: the stream's id.
func (s *scripted) open(r *http.Request, body []byte, n int64) uint64 {
	id := s.next.Add(1)
	s.opened.Add(1)
	s.send(uplink.Open{S: id, Method: r.Method, Path: r.URL.EscapedPath(), Query: r.URL.RawQuery, End: false})
	body = body[:min(n, int64(len(body)))]
	for len(body) > 0 {
		k := min(s.lim.Chunk(), len(body))
		s.send(uplink.Data{S: id, Body: body[:k]})
		body = body[k:]
	}
	return id
}

func refuse(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(uplink.Envelope{Code: code, Reason: "the body is larger than the edge carries", Details: []any{}})
}

// The two conformant ways, and the wrong ways the brief names.
var (
	refuseWhole = func(s *scripted, w http.ResponseWriter, r *http.Request, body []byte) {
		refuse(w, http.StatusRequestEntityTooLarge, uplink.CodeTooLarge)
	}
	streamThenReset = func(s *scripted, w http.ResponseWriter, r *http.Request, body []byte) {
		id := s.open(r, body, s.lim.RequestBody)
		s.send(uplink.Reset{S: id, Code: uplink.ResetTooLarge, Reason: "past request_body"})
		refuse(w, http.StatusRequestEntityTooLarge, uplink.CodeTooLarge)
	}
)

// Against an edge by URL, ChunkedBodyPastLimitReset passes an edge that
// refuses a body past request_body without opening a stream, and one that
// opens, sends at most request_body and resets too_large, and fails every
// other edge: the wrong status, the wrong code, more than request_body
// sent, an open never reset, a reset of another code, the request
// delivered whole.
func TestTheChunkedBodyCheckAdmitsBothWaysAndNoOther(t *testing.T) {
	for _, c := range []struct {
		name    string
		act     func(s *scripted, w http.ResponseWriter, r *http.Request, body []byte)
		pass    bool
		opens   bool
		timeout time.Duration
		says    string
	}{
		{"refused without a stream", refuseWhole, true, false, 0, ""},
		{"opened, request_body sent, reset too_large", streamThenReset, true, true, 0, ""},
		{"a 413 of another code", func(s *scripted, w http.ResponseWriter, r *http.Request, body []byte) {
			refuse(w, http.StatusRequestEntityTooLarge, "req.invalid.params")
		}, false, false, 0, "req.invalid.params"},
		{"a 400", func(s *scripted, w http.ResponseWriter, r *http.Request, body []byte) {
			refuse(w, http.StatusBadRequest, uplink.CodeTooLarge)
		}, false, false, 0, "answered 400"},
		{"more than request_body sent", func(s *scripted, w http.ResponseWriter, r *http.Request, body []byte) {
			id := s.open(r, body, s.lim.RequestBody+int64(s.lim.Chunk()))
			s.send(uplink.Reset{S: id, Code: uplink.ResetTooLarge, Reason: "past request_body"})
			refuse(w, http.StatusRequestEntityTooLarge, uplink.CodeTooLarge)
		}, false, true, 0, "at most request_body"},
		{"opened and never reset", func(s *scripted, w http.ResponseWriter, r *http.Request, body []byte) {
			s.open(r, body, s.lim.RequestBody)
			refuse(w, http.StatusRequestEntityTooLarge, uplink.CodeTooLarge)
		}, false, true, 3 * time.Second, "then reset with too_large"},
		{"reset with cancel", func(s *scripted, w http.ResponseWriter, r *http.Request, body []byte) {
			id := s.open(r, body, s.lim.RequestBody)
			s.send(uplink.Reset{S: id, Code: uplink.ResetCancel, Reason: "gone"})
			refuse(w, http.StatusRequestEntityTooLarge, uplink.CodeTooLarge)
		}, false, true, 0, "reset with too_large"},
		{"delivered whole", func(s *scripted, w http.ResponseWriter, r *http.Request, body []byte) {
			id := s.open(r, body, int64(len(body)))
			s.send(uplink.End{S: id})
			<-r.Context().Done() // the node never answers; the check ends the call
		}, false, true, 0, `{"t":"end"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := &scripted{lim: scriptedLimits, act: c.act, ready: make(chan struct{})}
			srv := httptest.NewServer(s)
			t.Cleanup(srv.Close)
			addr := srv.Listener.Addr().String()
			e := uplinktest.Edge{Origin: scriptedOrigin, Token: "tok", NetDial: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "tcp", addr)
			}}
			timeout := c.timeout
			if timeout == 0 {
				timeout = 30 * time.Second
			}
			res, err := uplinktest.Check(context.Background(), e, uplinktest.Options{Only: []string{"ChunkedBodyPastLimitReset"}, Timeout: timeout})
			if err != nil {
				t.Fatal(err)
			}
			if len(res) != 1 {
				t.Fatalf("one result: %v", res)
			}
			r := res[0]
			if c.pass {
				if r.Status != uplinktest.StatusPass {
					t.Errorf("%s: %s %v", r.Name, r.Status, r.Failures)
				}
			} else if r.Status != uplinktest.StatusFail || !strings.Contains(strings.Join(r.Failures, "\n"), c.says) {
				t.Errorf("%s should fail against an edge that does %q, saying %q: %s %v", r.Name, c.name, c.says, r.Status, r.Failures)
			}
			if got := s.opened.Load() > 0; got != c.opens {
				t.Errorf("the scripted edge opened a stream: %v, want %v", got, c.opens)
			}
		})
	}
}
