package uplink

import (
	"bytes"
	"encoding/binary"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func hello() Hello {
	return Hello{V: Version, Node: "arbor-7f3a-41822", App: "support", Fleet: "0b9d6c1e-3f2a-4c55-9a77-2f1e5b8d4c10",
		Routes: []string{"* /v1/apps/support/sessions/", "POST /v1/apps/support/ingress/latest/", "GET /v1/me"}}
}

// Every frame encodes and decodes to itself, text frames as text and data
// as binary.
func TestEveryFrameRoundTrips(t *testing.T) {
	for _, f := range []Frame{
		hello(),
		Welcome{V: Version, Socket: "ws_3kq9", Origin: "https://support--acme.example-tunnel.net", Limits: DefaultLimits()},
		Open{S: 4213, Method: "POST", Path: "/v1/apps/support/ingress/agents/roots/helpdesk/a2a", Query: "a=%20b",
			Headers: []Header{{"accept-encoding", "identity"}, {"authorization", "Bearer x"}}, End: false},
		Open{S: MaxStreamID, Method: "GET", Path: "/", Query: "", Headers: []Header{}, End: true},
		Head{S: 4213, Status: 200, Headers: []Header{{"content-type", "text/event-stream"}}, End: false},
		Head{S: 1, Status: 204, Headers: []Header{}, End: true},
		Data{S: 4213, Body: []byte{0, 1, 2, 0xff}},
		End{S: 4213},
		Reset{S: 4213, Code: ResetOverflow, Reason: "the caller read 4 MiB behind"},
		Reset{S: 9, Code: ResetCancel, Reason: ""},
		Ping{}, Pong{},
		Goaway{Reason: GoawayMaxAge, GraceMS: 30000},
		Goaway{Reason: GoawayDraining, GraceMS: 0},
	} {
		t.Run(f.Name(), func(t *testing.T) {
			text, msg, err := Encode(f)
			require.NoError(t, err)
			_, isData := f.(Data)
			assert.Equal(t, !isData, text)
			got, err := Decode(text, msg)
			require.NoError(t, err, string(msg))
			assert.Equal(t, f, got)
		})
	}
}

// ping and pong are the fixed texts, byte for byte.
func TestPingAndPongAreFixed(t *testing.T) {
	_, msg, err := Encode(Ping{})
	require.NoError(t, err)
	assert.Equal(t, `{"t":"ping"}`, string(msg))
	_, msg, err = Encode(Pong{})
	require.NoError(t, err)
	assert.Equal(t, `{"t":"pong"}`, string(msg))
	for _, s := range []string{`{"t": "ping"}`, `{"t":"ping" }`, ` {"t":"ping"}`, `{"t":"ping","x":1}`, `{"t":"pong","s":1}`, "{\"t\":\"ping\"}\n"} {
		_, err := Decode(true, []byte(s))
		assertClose(t, err, CloseViolation, s)
	}
}

// The data frame's header: 0x01, the stream id big-endian, at least one
// byte of body.
func TestTheDataFrameHeader(t *testing.T) {
	_, msg, err := Encode(Data{S: 0x0102030405, Body: []byte("x")})
	require.NoError(t, err)
	assert.Equal(t, []byte{1, 0, 0, 0, 1, 2, 3, 4, 5, 'x'}, msg)

	for name, b := range map[string][]byte{
		"empty":                 {},
		"the kind alone":        {1},
		"a truncated header":    {1, 0, 0, 0, 0, 0, 0, 1},
		"a header and no body":  {1, 0, 0, 0, 0, 0, 0, 0, 1},
		"another kind":          {2, 0, 0, 0, 0, 0, 0, 0, 1, 'x'},
		"stream zero":           {1, 0, 0, 0, 0, 0, 0, 0, 0, 'x'},
		"a stream past 2^53-1":  append([]byte{1}, append(be(MaxStreamID+1), 'x')...),
		"the largest uint64 id": append([]byte{1}, append(be(^uint64(0)), 'x')...),
	} {
		_, err := Decode(false, b)
		assertClose(t, err, CloseViolation, name)
	}
	_, _, err = Encode(Data{S: 1})
	assert.Error(t, err, "an empty data frame is never sent")
}

func be(n uint64) []byte {
	b := make([]byte, 8)
	binary.BigEndian.PutUint64(b, n)
	return b
}

// A field a frame does not define is a violation, for every frame; a hello's
// is the hello's close code.
func TestAnUnknownFieldIsAViolation(t *testing.T) {
	for _, f := range []Frame{hello(), Welcome{V: Version, Socket: "s", Origin: "https://o", Limits: DefaultLimits()},
		Open{S: 1, Method: "GET", Path: "/", End: true}, Head{S: 1, Status: 200}, End{S: 1}, Reset{S: 1, Code: ResetIdle}, Goaway{Reason: GoawayDeploy}} {
		_, msg, err := Encode(f)
		require.NoError(t, err)
		added := append(bytes.TrimSuffix(msg, []byte("}")), []byte(`,"window":1}`)...)
		_, err = Decode(true, added)
		want := CloseViolation
		if f.Name() == "hello" {
			want = CloseHello
		}
		assertClose(t, err, want, f.Name())
	}
	// welcome's limits are closed too
	_, err := Decode(true, []byte(`{"t":"welcome","v":"uplink/1","socket":"s","origin":"https://o","limits":{"frame":1048576,"request_body":1,"response_body":1,"streams":1,"ping_ms":1,"idle_ms":1,"max_age_ms":1,"window":1}}`))
	assertClose(t, err, CloseViolation, "an unknown limit")
}

// Every field a frame defines is required.
func TestEveryFieldIsRequired(t *testing.T) {
	for _, f := range []Frame{hello(), Welcome{V: Version, Socket: "s", Origin: "https://o", Limits: DefaultLimits()},
		Open{S: 1, Method: "GET", Path: "/", End: true}, Head{S: 1, Status: 200}, End{S: 1}, Reset{S: 1, Code: ResetIdle}, Goaway{Reason: GoawayDeploy}} {
		_, msg, err := Encode(f)
		require.NoError(t, err)
		fields, err := object(msg)
		require.NoError(t, err)
		for name := range fields {
			if name == "t" {
				continue
			}
			without := map[string]any{}
			for k, v := range fields {
				if k != name {
					without[k] = v
				}
			}
			b, err := compact(without)
			require.NoError(t, err)
			_, err = Decode(true, b)
			want := CloseViolation
			if f.Name() == "hello" {
				want = CloseHello
			}
			assertClose(t, err, want, f.Name()+" without "+name)
		}
	}
	for _, l := range []string{"frame", "request_body", "response_body", "streams", "ping_ms", "idle_ms", "max_age_ms"} {
		lim := `{"frame":1048576,"request_body":1,"response_body":1,"streams":1,"ping_ms":1,"idle_ms":1,"max_age_ms":1}`
		lim = strings.Replace(lim, `"`+l+`":`, `"x`+l+`":`, 1)
		_, err := Decode(true, []byte(`{"t":"welcome","v":"uplink/1","socket":"s","origin":"https://o","limits":`+lim+`}`))
		assertClose(t, err, CloseViolation, "welcome without limits."+l)
	}
}

// A text frame outside the nine, or not one JSON object with a t, is an
// unknown frame.
func TestAnUnknownFrameIsAViolation(t *testing.T) {
	for _, s := range []string{
		`{"t":"window","s":1}`, `{"t":"data","s":1}`, `{"t":"HELLO"}`, `{"s":1}`, `{"t":1}`, `[]`, `"hello"`, ``, `{`,
		`{"t":"end","s":1}{"t":"end","s":1}`, "\xef\xbb\xbf{\"t\":\"end\",\"s\":1}", `{"t":"end","s":1,"s":2}`, `null`,
	} {
		_, err := Decode(true, []byte(s))
		assertClose(t, err, CloseViolation, s)
	}
}

// Values out of their bounds or of the wrong type.
func TestValuesAreHeldToTheirBounds(t *testing.T) {
	for _, s := range []string{
		`{"t":"end","s":0}`, `{"t":"end","s":-1}`, `{"t":"end","s":9007199254740992}`, `{"t":"end","s":1.0}`, `{"t":"end","s":1e3}`, `{"t":"end","s":"1"}`,
		`{"t":"reset","s":1,"code":"later","reason":""}`, `{"t":"reset","s":1,"code":"cancel","reason":"` + strings.Repeat("x", 257) + `"}`,
		`{"t":"goaway","reason":"bored","grace_ms":0}`, `{"t":"goaway","reason":"deploy","grace_ms":60001}`, `{"t":"goaway","reason":"deploy","grace_ms":-1}`,
		`{"t":"head","s":1,"status":101,"headers":[],"end":true}`, `{"t":"head","s":1,"status":600,"headers":[],"end":true}`,
		`{"t":"head","s":1,"status":200,"headers":[["Content-Type","x"]],"end":true}`, `{"t":"head","s":1,"status":200,"headers":[["a"]],"end":true}`,
		`{"t":"head","s":1,"status":200,"headers":[["a",1]],"end":true}`, `{"t":"head","s":1,"status":200,"headers":{},"end":true}`,
		`{"t":"head","s":1,"status":200,"headers":[],"end":1}`, `{"t":"open","s":1,"method":"G T","path":"/","query":"","headers":[],"end":true}`,
		`{"t":"open","s":1,"method":"GET","path":"x","query":"","headers":[],"end":true}`, `{"t":"open","s":1,"method":"GET","path":"/","query":null,"headers":[],"end":true}`,
		`{"t":"welcome","v":"uplink/2","socket":"s","origin":"o","limits":{"frame":1048576,"request_body":1,"response_body":1,"streams":1,"ping_ms":1,"idle_ms":1,"max_age_ms":1}}`,
		`{"t":"welcome","v":"uplink/1","socket":"","origin":"o","limits":{"frame":1048576,"request_body":1,"response_body":1,"streams":1,"ping_ms":1,"idle_ms":1,"max_age_ms":1}}`,
		`{"t":"welcome","v":"uplink/1","socket":"s","origin":"o","limits":{"frame":9,"request_body":1,"response_body":1,"streams":1,"ping_ms":1,"idle_ms":1,"max_age_ms":1}}`,
		`{"t":"welcome","v":"uplink/1","socket":"s","origin":"o","limits":{"frame":1048576,"request_body":0,"response_body":1,"streams":1,"ping_ms":1,"idle_ms":1,"max_age_ms":1}}`,
	} {
		_, err := Decode(true, []byte(s))
		assertClose(t, err, CloseViolation, s)
	}
}

// A hello is the version first (4426), then every rule of its own (4400):
// node, fleet, app, and the declaration's bounds.
func TestHelloIsCheckedWhole(t *testing.T) {
	enc := func(h Hello) []byte {
		if h.Routes == nil {
			h.Routes = []string{}
		}
		b, err := compact(struct {
			T string `json:"t"`
			Hello
		}{"hello", h})
		require.NoError(t, err)
		return b
	}
	_, err := Decode(true, []byte(`{"t":"hello","v":"uplink/2","whatever":true}`))
	assertClose(t, err, CloseVersion, "another version, whatever else it holds")

	h := hello()
	h.Node = strings.Repeat("n", 64)
	_, err = Decode(true, enc(h))
	assert.NoError(t, err, "a 64-byte node")
	h.Node += "n"
	_, err = Decode(true, enc(h))
	assertClose(t, err, CloseHello, "a 65-byte node")
	h = hello()
	h.Node = "arbor 1"
	_, err = Decode(true, enc(h))
	assertClose(t, err, CloseHello, "a node with a space")
	h = hello()
	h.Fleet = ""
	_, err = Decode(true, enc(h))
	assertClose(t, err, CloseHello, "no fleet")
	h = hello()
	h.App = ""
	_, err = Decode(true, enc(h))
	assertClose(t, err, CloseHello, "no app")

	h = hello()
	h.Routes = nil
	for i := 0; i < 32; i++ {
		h.Routes = append(h.Routes, "GET /a")
	}
	_, err = Decode(true, enc(h))
	assert.NoError(t, err, "32 rules")
	h.Routes = append(h.Routes, "GET /a")
	_, err = Decode(true, enc(h))
	assertClose(t, err, CloseHello, "33 rules")

	h.Routes = RoutesOfSize(MaxRoutesBytes)
	require.Equal(t, MaxRoutesBytes, RoutesSize(h.Routes))
	_, err = Decode(true, enc(h))
	assert.NoError(t, err, "1,024 bytes")
	h.Routes = RoutesOfSize(MaxRoutesBytes + 1)
	require.Equal(t, MaxRoutesBytes+1, RoutesSize(h.Routes))
	_, err = Decode(true, enc(h))
	assertClose(t, err, CloseHello, "1,025 bytes")

	h.Routes = []string{"GET  /a"}
	_, err = Decode(true, enc(h))
	assertClose(t, err, CloseHello, "a rule that does not parse")
}

// RoutesOfSize is one rule taking exactly n bytes as JSON (n at least 10):
// ["GET /x…"] is the rule and four bytes of brackets and quotes.
func RoutesOfSize(n int) []string {
	return []string{"GET /" + strings.Repeat("x", n-9)}
}

func TestSameIdentity(t *testing.T) {
	a := hello()
	b := a
	b.Routes = []string{"GET /v1/me"}
	assert.True(t, SameIdentity(a, b), "routes may change")
	for _, change := range []func(*Hello){func(h *Hello) { h.Node = "other" }, func(h *Hello) { h.App = "other" }, func(h *Hello) { h.Fleet = "other" }, func(h *Hello) { h.V = "uplink/2" }} {
		c := a
		change(&c)
		assert.False(t, SameIdentity(a, c))
	}
}

// The names: the subprotocol is a token, the version string is not.
func TestTheTwoNames(t *testing.T) {
	assert.True(t, Token(Subprotocol))
	assert.False(t, Token(Version), "uplink/1 is not a token: strict WebSocket clients refuse to send it")
	assert.Equal(t, "uplink.1", Subprotocol)
	assert.Equal(t, "uplink/1", Version)
}

func TestResetCodes(t *testing.T) {
	retryable := map[ResetCode]bool{ResetCancel: false, ResetRefused: true, ResetNotExposed: false, ResetTooLarge: false,
		ResetOverflow: true, ResetIdle: true, ResetGoingAway: true, ResetOverBudget: false, ResetInternal: false}
	require.Len(t, ResetCodes, len(retryable))
	for _, c := range ResetCodes {
		assert.True(t, c.Known())
		assert.Equal(t, retryable[c], c.Retryable(), c)
	}
	assert.False(t, ResetCode("later").Known())
	// the document's order (§5.3), over_budget before internal
	assert.Equal(t, []ResetCode{ResetCancel, ResetRefused, ResetNotExposed, ResetTooLarge, ResetOverflow, ResetIdle, ResetGoingAway, ResetOverBudget, ResetInternal}, ResetCodes)
	assert.Equal(t, ResetCode("over_budget"), ResetOverBudget)
	f, err := Decode(true, []byte(`{"t":"reset","s":1,"code":"over_budget","reason":"the tenant's budget is spent"}`))
	require.NoError(t, err, "over_budget is a code of the list: a reset carrying it is not a violation")
	assert.Equal(t, Reset{S: 1, Code: ResetOverBudget, Reason: "the tenant's budget is spent"}, f)
	assert.True(t, Permanent(CloseHello) && Permanent(CloseApp) && Permanent(CloseVersion))
	assert.False(t, Permanent(CloseFleet) || Permanent(CloseViolation) || Permanent(CloseNormal) || Permanent(CloseGoingAway) || Permanent(CloseTooLarge))
}

func TestTraceID(t *testing.T) {
	assert.Equal(t, "4bf92f3577b34da6a3ce929d0e0e4736", TraceID("00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"))
	assert.Equal(t, "", TraceID("00-xyz-00f067aa0ba902b7-01"))
	assert.Equal(t, "", TraceID(""))
}

func assertClose(t *testing.T, err error, code int, what string) {
	t.Helper()
	var v *Violation
	if assert.True(t, errors.As(err, &v), "%s: want a violation, got %v", what, err) {
		assert.Equal(t, code, v.Close, "%s: %s", what, v.Reason)
	}
}

// FuzzDecode: the decoder never panics, and what it accepts encodes back
// to a message that decodes to the same frame.
func FuzzDecode(f *testing.F) {
	for _, fr := range []Frame{hello(), Open{S: 1, Method: "GET", Path: "/", End: true}, Head{S: 2, Status: 200}, End{S: 3},
		Reset{S: 4, Code: ResetIdle}, Goaway{Reason: GoawayDeploy, GraceMS: 5}, Data{S: 5, Body: []byte("ab")}, Ping{}, Pong{},
		Welcome{V: Version, Socket: "s", Origin: "https://o", Limits: DefaultLimits()}} {
		text, msg, err := Encode(fr)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(text, msg)
	}
	f.Add(true, []byte(`{"t":"window"}`))
	f.Add(false, []byte{2, 0, 0})
	f.Fuzz(func(t *testing.T, text bool, msg []byte) {
		fr, err := Decode(text, msg)
		if err != nil {
			var v *Violation
			if !errors.As(err, &v) {
				t.Fatalf("a refusal that is not a violation: %v", err)
			}
			return
		}
		t2, again, err := Encode(fr)
		if err != nil {
			t.Fatalf("an accepted frame %#v does not encode: %v", fr, err)
		}
		fr2, err := Decode(t2, again)
		if err != nil {
			t.Fatalf("an accepted frame's encoding does not decode: %v", err)
		}
		assert.Equal(t, fr, fr2)
	})
}
