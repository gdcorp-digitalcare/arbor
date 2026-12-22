package httpapi

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/loaapp/arbor/domain"
)

// A JSON answer is marshalled before its header goes out and carries its
// length, so a body cut in transit is a short read the caller sees
// (docs/uplink-protocol.md §3.4). The body is what json.Encoder wrote before:
// HTML escaped, one trailing newline.
func TestWriteJSONSetsTheLengthOfTheBodyItWrites(t *testing.T) {
	rec := httptest.NewRecorder()
	writeJSON(rec, http.StatusCreated, map[string]any{"a": "<b> & c", "n": 1})

	assert.Equal(t, http.StatusCreated, rec.Code)
	assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
	assert.Equal(t, "{\"a\":\"\\u003cb\\u003e \\u0026 c\",\"n\":1}\n", rec.Body.String())
	assert.Equal(t, strconv.Itoa(rec.Body.Len()), rec.Header().Get("Content-Length"))

	var want bytes.Buffer
	require.NoError(t, json.NewEncoder(&want).Encode(map[string]any{"a": "<b> & c", "n": 1}))
	assert.Equal(t, want.String(), rec.Body.String(), "byte for byte what the encoder wrote")
}

// An error envelope goes through the same writer, so it carries its length too.
func TestTheErrorEnvelopeCarriesItsLength(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteError(rec, httptest.NewRequest(http.MethodGet, "/v1/x", nil), domain.NotFound("session", "s1"))
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Equal(t, strconv.Itoa(rec.Body.Len()), rec.Header().Get("Content-Length"))
	assert.JSONEq(t, `{"code":"not_found.session","reason":"session \"s1\" not found","details":[],"retryable":false,"trace_id":""}`, rec.Body.String())
}

// A value that cannot be marshalled answers the internal envelope, never a
// 200 with a truncated body: the failure comes before the header.
func TestAValueThatCannotBeEncodedAnswersInternal(t *testing.T) {
	rec := httptest.NewRecorder()
	writeJSON(rec, http.StatusOK, map[string]any{"x": math.Inf(1)})

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Equal(t, strconv.Itoa(rec.Body.Len()), rec.Header().Get("Content-Length"))
	var env Envelope
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env))
	assert.Equal(t, domain.CodeInternal, env.Code)
	assert.NotNil(t, env.Details)
	assert.False(t, env.Retryable)
}

// Behind the route middleware the failure is logged with the request's
// context, and the envelope carries the request's trace id.
func TestAnEncodingFailureIsLoggedWithTheRequestsContext(t *testing.T) {
	var logs bytes.Buffer
	s := &Server{
		deps:       Deps{Tracer: noop.NewTracerProvider().Tracer("t"), Logger: slog.New(slog.NewJSONHandler(&logs, nil))},
		propagator: propagation.TraceContext{},
	}
	h := s.otel("test", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"x": math.NaN()})
	}))
	req := httptest.NewRequest(http.MethodGet, "/v1/x", nil)
	req.Header.Set("traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	var env Envelope
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env))
	assert.Equal(t, domain.CodeInternal, env.Code)
	assert.Equal(t, "4bf92f3577b34da6a3ce929d0e0e4736", env.TraceID)

	var line map[string]any
	require.NoError(t, json.Unmarshal(logs.Bytes(), &line), logs.String())
	assert.Equal(t, "ERROR", line["level"])
	assert.Equal(t, "http response could not be encoded", line["msg"])
	assert.Equal(t, "/v1/x", line["path"])
	assert.Contains(t, line["err"], "unsupported value")
}
