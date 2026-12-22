package a2a_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi/a2a"
)

// A call is one JSON-RPC 2.0 request: a body that is not JSON is a parse
// error, a batch or a malformed call an invalid request.
func TestParseRequest(t *testing.T) {
	req, err := a2a.ParseRequest([]byte(`{"jsonrpc":"2.0","id":"7","method":"GetTask","params":{"id":"s1"}}`))
	require.Nil(t, err)
	assert.Equal(t, "GetTask", req.Method)
	assert.JSONEq(t, `"7"`, string(req.ID))
	_, err = a2a.ParseRequest([]byte(`{"jsonrpc":"2.0","id":3,"method":"GetTask"}`))
	assert.Nil(t, err, "a numeric id")

	for body, code := range map[string]int{
		`{not json`: a2a.CodeParseError,
		`[{"jsonrpc":"2.0","id":1,"method":"GetTask"}]`:     a2a.CodeInvalidRequest,
		`{"jsonrpc":"1.0","id":1,"method":"GetTask"}`:       a2a.CodeInvalidRequest,
		`{"jsonrpc":"2.0","id":1}`:                          a2a.CodeInvalidRequest,
		`{"jsonrpc":"2.0","id":{"x":1},"method":"GetTask"}`: a2a.CodeInvalidRequest,
		`"just a string"`:                                   a2a.CodeInvalidRequest,
	} {
		_, err := a2a.ParseRequest([]byte(body))
		require.NotNil(t, err, body)
		assert.Equal(t, code, err.Code, body)
	}
}

// An answer carries its call's id (null when the call had none), and a
// result or an error.
func TestResponses(t *testing.T) {
	raw, _ := json.Marshal(a2a.Result(json.RawMessage(`"7"`), map[string]string{"ok": "yes"}))
	assert.JSONEq(t, `{"jsonrpc":"2.0","id":"7","result":{"ok":"yes"}}`, string(raw))
	raw, _ = json.Marshal(a2a.Failure(nil, a2a.Errorf(a2a.CodeParseError, "bad")))
	assert.JSONEq(t, `{"jsonrpc":"2.0","id":null,"error":{"code":-32700,"message":"bad"}}`, string(raw))
}

// The node speaks 1.0: the header, else the query parameter, names it; a
// patch is ignored; absent (0.3 to the protocol) or another is
// VersionNotSupportedError.
func TestCheckVersion(t *testing.T) {
	assert.Nil(t, a2a.CheckVersion("1.0", ""))
	assert.Nil(t, a2a.CheckVersion("", "1.0"))
	assert.Nil(t, a2a.CheckVersion(" 1.0.3 ", ""))
	assert.Nil(t, a2a.CheckVersion("1.0", "0.3"), "the header wins")
	for _, v := range [][2]string{{"", ""}, {"0.3", ""}, {"2.0", ""}, {"1", ""}, {"", "1.1"}} {
		err := a2a.CheckVersion(v[0], v[1])
		require.NotNil(t, err, v)
		assert.Equal(t, a2a.CodeVersionNotSupported, err.Code, v)
	}
}

// A domain error maps by its code: a session that is not there is
// TaskNotFoundError, an ended one UnsupportedOperationError, a refusal or
// a bad request InvalidParamsError, the rest InternalError; the reason is
// the message and the envelope the data.
func TestFromDomain(t *testing.T) {
	cases := map[int]error{
		a2a.CodeTaskNotFound:         domain.NotFound("session", "s1"),
		a2a.CodeUnsupportedOperation: domain.Conflict(domain.CodeSessionClosing, "closed"),
		a2a.CodeInvalidParams:        domain.Invalid("bad", domain.FieldDetail("x", "required", "x")),
		a2a.CodeInternalError:        domain.Internal("boom", nil),
	}
	for code, err := range cases {
		got := a2a.FromDomain(err)
		assert.Equal(t, code, got.Code, err.Error())
		assert.Equal(t, domain.As(err).Reason, got.Message)
	}
	assert.Equal(t, a2a.CodeUnsupportedOperation, a2a.FromDomain(domain.ErrSessionArchived("s1")).Code)
	got := a2a.FromDomain(domain.Invalid("bad", domain.FieldDetail("x", "required", "x")))
	raw, _ := json.Marshal(got)
	assert.Contains(t, string(raw), `"code":"req.invalid`)
	assert.Contains(t, string(raw), `"details"`)
	own := a2a.Errorf(a2a.CodeContentTypeNotSupported, "no raw parts")
	assert.Same(t, own, a2a.FromDomain(own), "the binding's own error passes as it is")
	assert.Nil(t, a2a.FromDomain(nil))
}
