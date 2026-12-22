package uplink

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
)

// Frame is one of the ten frames (§1, §3.1): Hello, Welcome, Open, Head,
// Data, End, Reset, Ping, Pong, Goaway.
type Frame interface {
	// Name is the frame's t (data's is "data").
	Name() string
}

// Header is one header as a name and value pair, the name in lower case.
type Header [2]string

// Hello is the node's first frame, and its declaration again when what it
// exposes changes (§2.2).
type Hello struct {
	V      string   `json:"v"`
	Node   string   `json:"node"`
	App    string   `json:"app"`
	Fleet  string   `json:"fleet"`
	Routes []string `json:"routes"`
}

// Welcome is the edge's answer to every hello (§2.3).
type Welcome struct {
	V      string `json:"v"`
	Socket string `json:"socket"`
	Origin string `json:"origin"`
	Limits Limits `json:"limits"`
}

// Open is a request beginning (edge to node, §3.1).
type Open struct {
	S       uint64   `json:"s"`
	Method  string   `json:"method"`
	Path    string   `json:"path"`
	Query   string   `json:"query"`
	Headers []Header `json:"headers"`
	End     bool     `json:"end"`
}

// Head is a response's status and headers (node to edge, §3.1).
type Head struct {
	S       uint64   `json:"s"`
	Status  int      `json:"status"`
	Headers []Header `json:"headers"`
	End     bool     `json:"end"`
}

// Data is a piece of a body, either way: a binary frame (§3.1).
type Data struct {
	S    uint64
	Body []byte
}

// End says this side's body is complete (§3.1).
type End struct {
	S uint64 `json:"s"`
}

// Reset ends a stream now, abnormally (§3.1, §5.3).
type Reset struct {
	S      uint64    `json:"s"`
	Code   ResetCode `json:"code"`
	Reason string    `json:"reason"`
}

// Ping and Pong are the fixed keepalive frames (§2.4).
type (
	Ping struct{}
	Pong struct{}
)

// Goaway says the sender opens no new stream on the socket and closes it
// after the grace (§2.5).
type Goaway struct {
	Reason  string `json:"reason"`
	GraceMS int64  `json:"grace_ms"`
}

func (Hello) Name() string   { return "hello" }
func (Welcome) Name() string { return "welcome" }
func (Open) Name() string    { return "open" }
func (Head) Name() string    { return "head" }
func (Data) Name() string    { return "data" }
func (End) Name() string     { return "end" }
func (Reset) Name() string   { return "reset" }
func (Ping) Name() string    { return "ping" }
func (Pong) Name() string    { return "pong" }
func (Goaway) Name() string  { return "goaway" }

// Stream is the stream a stream frame names, and whether f is one.
func Stream(f Frame) (uint64, bool) {
	switch x := f.(type) {
	case Open:
		return x.S, true
	case Head:
		return x.S, true
	case Data:
		return x.S, true
	case End:
		return x.S, true
	case Reset:
		return x.S, true
	}
	return 0, false
}

// Violation is a message the receiver refuses, and the close code it
// closes the socket with: CloseViolation for a violation (§5.2),
// CloseHello for a malformed or out-of-bounds hello (§2.2), CloseVersion
// for a hello of another version.
type Violation struct {
	Close  int
	Frame  string // the frame's t when it was known, else ""
	Reason string
}

func (v *Violation) Error() string {
	if v.Frame != "" {
		return fmt.Sprintf("uplink: %s frame: %s (close %d)", v.Frame, v.Reason, v.Close)
	}
	return fmt.Sprintf("uplink: %s (close %d)", v.Reason, v.Close)
}

// Encode is f as the WebSocket message it is sent as: text for every frame
// but data, binary for data. A frame that would not decode on the other
// side is refused here, so a side never sends one.
func Encode(f Frame) (text bool, msg []byte, err error) {
	switch x := f.(type) {
	case Ping, *Ping:
		return true, []byte(PingText), nil
	case Pong, *Pong:
		return true, []byte(PongText), nil
	case Data:
		if x.S == 0 || x.S > MaxStreamID {
			return false, nil, &Violation{Close: CloseViolation, Frame: "data", Reason: "the stream id is not between 1 and 2^53-1"}
		}
		if len(x.Body) == 0 {
			return false, nil, &Violation{Close: CloseViolation, Frame: "data", Reason: "a data frame carries at least one byte"}
		}
		out := make([]byte, DataHeader+len(x.Body))
		out[0] = KindData
		binary.BigEndian.PutUint64(out[1:DataHeader], x.S)
		copy(out[DataHeader:], x.Body)
		return false, out, nil
	case nil:
		return false, nil, &Violation{Close: CloseViolation, Reason: "no frame"}
	}
	var body any
	switch x := f.(type) {
	case Hello:
		if x.Routes == nil {
			x.Routes = []string{}
		}
		body = struct {
			T string `json:"t"`
			Hello
		}{"hello", x}
	case Welcome:
		body = struct {
			T string `json:"t"`
			Welcome
		}{"welcome", x}
	case Open:
		if x.Headers == nil {
			x.Headers = []Header{}
		}
		body = struct {
			T string `json:"t"`
			Open
		}{"open", x}
	case Head:
		if x.Headers == nil {
			x.Headers = []Header{}
		}
		body = struct {
			T string `json:"t"`
			Head
		}{"head", x}
	case End:
		body = struct {
			T string `json:"t"`
			End
		}{"end", x}
	case Reset:
		body = struct {
			T string `json:"t"`
			Reset
		}{"reset", x}
	case Goaway:
		body = struct {
			T string `json:"t"`
			Goaway
		}{"goaway", x}
	default:
		return false, nil, &Violation{Close: CloseViolation, Reason: fmt.Sprintf("%T is not a frame of uplink/1", f)}
	}
	msg, err = compact(body)
	if err != nil {
		return false, nil, err
	}
	if _, err := Decode(true, msg); err != nil {
		return false, nil, err
	}
	return true, msg, nil
}

// compact is v as compact JSON without HTML escaping.
func compact(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// RoutesSize is the bytes routes take as compact JSON without HTML
// escaping, the form MaxRoutesBytes bounds (JavaScript's JSON.stringify
// gives the same for the characters a rule may hold).
func RoutesSize(routes []string) int {
	if routes == nil {
		routes = []string{}
	}
	b, _ := compact(routes)
	return len(b)
}

// Decode reads one WebSocket message as a frame of uplink/1 and refuses,
// as a *Violation, anything else (§4.1, §5.2): a binary message that is
// not a data frame, a text message that is not one JSON object with a
// known t, a field a frame does not define, a required field absent, a
// number that is not an integer, a value out of its bounds, a reset code
// outside the list, a ping or pong spelled any way but the fixed one. A
// hello is checked whole (its version first, CloseVersion; every other
// rule CloseHello), but for what only the edge knows (its app against the
// token's and the host's, the fleet). Every field a frame defines is
// required.
func Decode(text bool, msg []byte) (Frame, error) {
	if !text {
		return decodeData(msg)
	}
	switch string(msg) {
	case PingText:
		return Ping{}, nil
	case PongText:
		return Pong{}, nil
	}
	fields, err := object(msg)
	if err != nil {
		return nil, &Violation{Close: CloseViolation, Reason: err.Error()}
	}
	traw, ok := fields["t"]
	if !ok {
		return nil, &Violation{Close: CloseViolation, Reason: "a text frame has no t"}
	}
	var t string
	if json.Unmarshal(traw, &t) != nil {
		return nil, &Violation{Close: CloseViolation, Reason: "t is not a string"}
	}
	r := &reader{fields: fields, frame: t, close: CloseViolation}
	switch t {
	case "hello":
		return decodeHello(r)
	case "welcome":
		r.only("t", "v", "socket", "origin", "limits")
		w := Welcome{V: r.str("v"), Socket: r.str("socket"), Origin: r.str("origin"), Limits: r.limits("limits")}
		if r.err == nil && w.V != Version {
			r.fail("v is %q, not %q", w.V, Version)
		}
		if r.err == nil && (len(w.Socket) == 0 || len(w.Socket) > MaxSocket) {
			r.fail("socket is 1 to %d bytes", MaxSocket)
		}
		if r.err == nil && w.Origin == "" {
			r.fail("origin is empty")
		}
		return w, r.err
	case "open":
		r.only("t", "s", "method", "path", "query", "headers", "end")
		o := Open{S: r.stream("s"), Method: r.str("method"), Path: r.str("path"), Query: r.str("query"), Headers: r.headers("headers"), End: r.boolean("end")}
		if r.err == nil && !token(o.Method) {
			r.fail("method %q is not an HTTP token", o.Method)
		}
		if r.err == nil && (o.Path == "" || o.Path[0] != '/') {
			r.fail("path %q does not start with /", o.Path)
		}
		return o, r.err
	case "head":
		r.only("t", "s", "status", "headers", "end")
		h := Head{S: r.stream("s"), Status: int(r.integer("status")), Headers: r.headers("headers"), End: r.boolean("end")}
		if r.err == nil && (h.Status < 200 || h.Status > 599) {
			r.fail("status %d is not between 200 and 599 (an informational status is never sent)", h.Status)
		}
		return h, r.err
	case "end":
		r.only("t", "s")
		return End{S: r.stream("s")}, r.err
	case "reset":
		r.only("t", "s", "code", "reason")
		x := Reset{S: r.stream("s"), Code: ResetCode(r.str("code")), Reason: r.str("reason")}
		if r.err == nil && !x.Code.Known() {
			r.fail("code %q is not one of the reset codes", x.Code)
		}
		if r.err == nil && len(x.Reason) > MaxReason {
			r.fail("reason is longer than %d bytes", MaxReason)
		}
		return x, r.err
	case "goaway":
		r.only("t", "reason", "grace_ms")
		g := Goaway{Reason: r.str("reason"), GraceMS: r.integer("grace_ms")}
		if r.err == nil {
			known := false
			for _, k := range GoawayReasons {
				known = known || g.Reason == k
			}
			if !known {
				r.fail("reason %q is not one of max_age, deploy, draining, version", g.Reason)
			}
		}
		if r.err == nil && (g.GraceMS < 0 || g.GraceMS > MaxGraceMS) {
			r.fail("grace_ms %d is not between 0 and %d", g.GraceMS, MaxGraceMS)
		}
		return g, r.err
	case "ping", "pong":
		return nil, &Violation{Close: CloseViolation, Frame: t, Reason: "a " + t + " is the fixed text " + map[string]string{"ping": PingText, "pong": PongText}[t] + ", byte for byte: any other spelling is an unknown frame"}
	}
	return nil, &Violation{Close: CloseViolation, Reason: fmt.Sprintf("t %q is not a text frame of uplink/1", t)}
}

func decodeData(msg []byte) (Frame, error) {
	if len(msg) < DataHeader+1 {
		return nil, &Violation{Close: CloseViolation, Reason: fmt.Sprintf("a binary frame of %d bytes is shorter than a data frame (ten bytes at least)", len(msg))}
	}
	if msg[0] != KindData {
		return nil, &Violation{Close: CloseViolation, Reason: fmt.Sprintf("a binary frame whose first byte is 0x%02x is not a data frame of uplink/1", msg[0])}
	}
	s := binary.BigEndian.Uint64(msg[1:DataHeader])
	if s == 0 || s > MaxStreamID {
		return nil, &Violation{Close: CloseViolation, Frame: "data", Reason: "the stream id is not between 1 and 2^53-1"}
	}
	return Data{S: s, Body: msg[DataHeader:]}, nil
}

var nodeRE = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func decodeHello(r *reader) (Frame, error) {
	// the version first, whatever else the hello holds: a hello of another
	// version is that version's to define (§2.2)
	if raw, ok := r.fields["v"]; ok {
		var v string
		if json.Unmarshal(raw, &v) == nil && v != Version {
			return nil, &Violation{Close: CloseVersion, Frame: "hello", Reason: fmt.Sprintf("v is %q: this edge speaks %s", v, Version)}
		}
	}
	r.close = CloseHello
	r.only("t", "v", "node", "app", "fleet", "routes")
	h := Hello{V: r.str("v"), Node: r.str("node"), App: r.str("app"), Fleet: r.str("fleet"), Routes: r.strings("routes")}
	if r.err != nil {
		return h, r.err
	}
	switch {
	case len(h.Node) == 0 || len(h.Node) > MaxNode || !nodeRE.MatchString(h.Node):
		r.fail("node is 1 to %d bytes of [A-Za-z0-9._-]", MaxNode)
	case len(h.Fleet) == 0 || len(h.Fleet) > MaxFleet || !nodeRE.MatchString(h.Fleet):
		r.fail("fleet is 1 to %d bytes of [A-Za-z0-9._-]", MaxFleet)
	case h.App == "":
		r.fail("app is empty")
	default:
		if err := CheckRoutes(h.Routes); err != nil {
			r.fail("%s", err.Error())
		}
	}
	return h, r.err
}

// SameIdentity says a repeated hello b keeps a's v, node, app and fleet
// (§2.2); else the edge closes with CloseHello.
func SameIdentity(a, b Hello) bool {
	return a.V == b.V && a.Node == b.Node && a.App == b.App && a.Fleet == b.Fleet
}

// object reads msg as exactly one JSON object, its fields raw.
func object(msg []byte) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(msg))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return nil, fmt.Errorf("a text frame is one JSON object")
	}
	out := map[string]json.RawMessage{}
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("a text frame is one JSON object")
		}
		name, _ := k.(string)
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, fmt.Errorf("a text frame is one JSON object")
		}
		if _, dup := out[name]; dup {
			return nil, fmt.Errorf("the field %q appears twice", name)
		}
		out[name] = v
	}
	if _, err := dec.Token(); err != nil {
		return nil, fmt.Errorf("a text frame is one JSON object")
	}
	if _, err := dec.Token(); err == nil {
		return nil, fmt.Errorf("a text frame is one JSON object, with nothing after it")
	}
	return out, nil
}

// reader reads a frame's fields, keeping its first failure.
type reader struct {
	fields map[string]json.RawMessage
	frame  string
	close  int
	err    error
}

func (r *reader) fail(format string, args ...any) {
	if r.err == nil {
		r.err = &Violation{Close: r.close, Frame: r.frame, Reason: fmt.Sprintf(format, args...)}
	}
}

// only refuses a field the frame does not define.
func (r *reader) only(names ...string) {
	for k := range r.fields {
		known := false
		for _, n := range names {
			known = known || k == n
		}
		if !known {
			r.fail("the field %q is not one of %s's", k, r.frame)
			return
		}
	}
}

func (r *reader) raw(name string) (json.RawMessage, bool) {
	v, ok := r.fields[name]
	if !ok {
		r.fail("the field %q is required", name)
		return nil, false
	}
	return v, r.err == nil
}

func (r *reader) str(name string) string {
	raw, ok := r.raw(name)
	if !ok {
		return ""
	}
	var s string
	if len(raw) == 0 || raw[0] != '"' || json.Unmarshal(raw, &s) != nil {
		r.fail("%s is not a string", name)
	}
	return s
}

func (r *reader) boolean(name string) bool {
	raw, ok := r.raw(name)
	if !ok {
		return false
	}
	switch string(raw) {
	case "true":
		return true
	case "false":
		return false
	}
	r.fail("%s is not a boolean", name)
	return false
}

var intRE = regexp.MustCompile(`^-?(0|[1-9][0-9]*)$`)

func (r *reader) integer(name string) int64 {
	raw, ok := r.raw(name)
	if !ok {
		return 0
	}
	if !intRE.Match(raw) {
		r.fail("%s is not an integer", name)
		return 0
	}
	n, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil {
		r.fail("%s is out of range", name)
	}
	return n
}

func (r *reader) stream(name string) uint64 {
	n := r.integer(name)
	if r.err == nil && (n < 1 || n > MaxStreamID) {
		r.fail("%s %d is not between 1 and 2^53-1", name, n)
	}
	return uint64(n)
}

func (r *reader) headers(name string) []Header {
	raw, ok := r.raw(name)
	if !ok {
		return nil
	}
	var pairs [][]json.RawMessage
	if len(raw) == 0 || raw[0] != '[' || json.Unmarshal(raw, &pairs) != nil {
		r.fail("%s is not a list of [name, value] pairs", name)
		return nil
	}
	out := make([]Header, 0, len(pairs))
	for _, p := range pairs {
		var n, v string
		if len(p) != 2 || len(p[0]) == 0 || p[0][0] != '"' || len(p[1]) == 0 || p[1][0] != '"' ||
			json.Unmarshal(p[0], &n) != nil || json.Unmarshal(p[1], &v) != nil {
			r.fail("%s is not a list of [name, value] pairs of strings", name)
			return nil
		}
		if !token(n) || !lower(n) {
			r.fail("the header name %q is not a lower-case token", n)
			return nil
		}
		out = append(out, Header{n, v})
	}
	return out
}

func (r *reader) strings(name string) []string {
	raw, ok := r.raw(name)
	if !ok {
		return nil
	}
	var items []json.RawMessage
	if len(raw) == 0 || raw[0] != '[' || json.Unmarshal(raw, &items) != nil {
		r.fail("%s is not a list of strings", name)
		return nil
	}
	out := make([]string, 0, len(items))
	for _, it := range items {
		var s string
		if len(it) == 0 || it[0] != '"' || json.Unmarshal(it, &s) != nil {
			r.fail("%s is not a list of strings", name)
			return nil
		}
		out = append(out, s)
	}
	return out
}

func (r *reader) limits(name string) Limits {
	raw, ok := r.raw(name)
	if !ok {
		return Limits{}
	}
	fields, err := object(raw)
	if err != nil {
		r.fail("%s is not an object", name)
		return Limits{}
	}
	sub := &reader{fields: fields, frame: r.frame, close: r.close}
	sub.only("frame", "request_body", "response_body", "streams", "ping_ms", "idle_ms", "max_age_ms")
	l := Limits{Frame: sub.integer("frame"), RequestBody: sub.integer("request_body"), ResponseBody: sub.integer("response_body"),
		Streams: sub.integer("streams"), PingMS: sub.integer("ping_ms"), IdleMS: sub.integer("idle_ms"), MaxAgeMS: sub.integer("max_age_ms")}
	if sub.err == nil {
		for _, v := range []struct {
			n string
			v int64
		}{{"frame", l.Frame}, {"request_body", l.RequestBody}, {"response_body", l.ResponseBody}, {"streams", l.Streams}, {"ping_ms", l.PingMS}, {"idle_ms", l.IdleMS}, {"max_age_ms", l.MaxAgeMS}} {
			if v.v < 1 {
				sub.fail("limits.%s is not a positive integer", v.n)
			}
		}
		if sub.err == nil && l.Frame < DataHeader+1 {
			sub.fail("limits.frame %d cannot carry a data frame of one byte", l.Frame)
		}
	}
	if sub.err != nil {
		r.fail("%s", sub.err.(*Violation).Reason)
	}
	return l
}

// token says s is an HTTP token (RFC 9110 §5.6.2).
func token(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case bytes.IndexByte([]byte("!#$%&'*+-.^_`|~"), c) >= 0:
		default:
			return false
		}
	}
	return true
}

// Token says s is an HTTP token (RFC 9110 §5.6.2), as a WebSocket
// subprotocol must be (RFC 6455 §4.1).
func Token(s string) bool { return token(s) }

func lower(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 'A' && s[i] <= 'Z' {
			return false
		}
	}
	return true
}
