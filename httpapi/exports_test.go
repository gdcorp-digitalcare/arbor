package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
)

// WriteError answers errors the way the node's routes do: the
// envelope, the status from the code's category, the request span's trace
// id, and nothing of the cause.
func TestWriteErrorIsTheNodesEnvelope(t *testing.T) {
	tp := sdktrace.NewTracerProvider()
	ctx, span := tp.Tracer("t").Start(context.Background(), "req")
	defer span.End()
	req := httptest.NewRequest(http.MethodGet, "/api/game/x", nil).WithContext(ctx)

	rec := httptest.NewRecorder()
	httpapi.WriteError(rec, req, domain.Invalid("bad name", domain.FieldDetail("name", "required", "a name")))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	var env httpapi.Envelope
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env))
	assert.Equal(t, "req.invalid.params", env.Code)
	assert.Equal(t, "bad name", env.Reason)
	require.Len(t, env.Details, 1)
	assert.Equal(t, "name", env.Details[0].Field)
	assert.Equal(t, span.SpanContext().TraceID().String(), env.TraceID)

	rec = httptest.NewRecorder()
	httpapi.WriteError(rec, req, errors.New("db password is hunter2"))
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.NotContains(t, rec.Body.String(), "hunter2", "a cause is never sent")
	assert.Contains(t, rec.Body.String(), `"code":"internal"`)

	rec = httptest.NewRecorder()
	httpapi.WriteError(rec, req, domain.New(domain.CodeUnauthenticated, "who are you"))
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Equal(t, "Bearer", rec.Header().Get("WWW-Authenticate"))

	for err, want := range map[error]int{
		domain.Invalid("x"):                    http.StatusBadRequest,
		domain.Forbidden("x"):                  http.StatusForbidden,
		domain.NotFound("session", "s"):        http.StatusNotFound,
		domain.New("conflict.stale_epoch", ""): http.StatusConflict,
		domain.Unavailable("x", nil):           http.StatusServiceUnavailable,
		errors.New("plain"):                    http.StatusInternalServerError,
	} {
		assert.Equal(t, want, httpapi.StatusOf(err), "%v", err)
	}
}

// DecodeJSON is the edge's shape check: one JSON value, bounded, a body
// required unless allowed empty; every failure a req.invalid on "body".
func TestDecodeJSON(t *testing.T) {
	decode := func(body string, allowEmpty bool) (map[string]any, error) {
		var v map[string]any
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		return v, httpapi.DecodeJSON(httptest.NewRecorder(), req, &v, allowEmpty)
	}
	v, err := decode(`{"a":1}`, false)
	require.NoError(t, err)
	assert.Equal(t, float64(1), v["a"])
	_, err = decode(``, true)
	assert.NoError(t, err)
	for _, body := range []string{``, `{`, `{} {}`} {
		_, err = decode(body, false)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%q: %v", body, err)
		assert.Equal(t, "body", domain.As(err).Details[0].Field)
	}
	_, err = decode(`"`+strings.Repeat("x", 2<<20)+`"`, false)
	assert.Equal(t, http.StatusRequestEntityTooLarge, httpapi.StatusOf(err))

	rec := httptest.NewRecorder()
	httpapi.WriteJSON(rec, http.StatusCreated, map[string]int{"n": 1})
	assert.Equal(t, http.StatusCreated, rec.Code)
	assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
	assert.JSONEq(t, `{"n":1}`, rec.Body.String())
}

// NewSSE is the node's event-stream writer: the headers, frames with ids
// and multi-line data, JSON frames, and the ping.
func TestNewSSE(t *testing.T) {
	rec := httptest.NewRecorder()
	out := httpapi.NewSSE(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	require.NoError(t, out.Frame("item", "7", "line one\nline two"))
	require.NoError(t, out.JSON("item", "", map[string]int{"pos": 8}))
	require.NoError(t, out.Ping())
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "text/event-stream", rec.Header().Get("Content-Type"))
	assert.Equal(t, "no-cache", rec.Header().Get("Cache-Control"))
	assert.Equal(t, "event: item\nid: 7\ndata: line one\ndata: line two\n\nevent: item\ndata: {\"pos\":8}\n\n: ping\n\n", rec.Body.String())
	assert.True(t, rec.Flushed)
}
