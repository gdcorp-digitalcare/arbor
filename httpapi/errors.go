package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"go.opentelemetry.io/otel/trace"

	"github.com/loaapp/arbor/domain"
)

// Edge-owned error codes: shape failures the protocol layer detects itself.
const (
	codeBody             = "req.invalid.body"
	codeTooLarge         = "req.invalid.too_large"
	codeMethodNotAllowed = "req.invalid.method"
)

// maxJSONBody bounds JSON request bodies; artifacts have their own limit.
const maxJSONBody = 1 << 20

// Envelope is the wire shape of every error response (CLAUDE.md "Error
// model"): what WriteError writes, and what a client of the node reads back.
type Envelope struct {
	Code      string          `json:"code"`
	Reason    string          `json:"reason"`
	Details   []domain.Detail `json:"details"`
	Retryable bool            `json:"retryable"`
	TraceID   string          `json:"trace_id"`
}

// StatusOf is the HTTP status an error answers with: its code's category
// (req 400, auth 401/403, not_found 404, conflict 409, unavailable 503,
// limit 429, limit.budget 402,
// anything else 500), with the few codes that have a more specific status
// of their own. A non-domain error is internal (500).
func StatusOf(err error) int {
	if de := domain.As(err); de != nil {
		return statusOf(de.Code)
	}
	return http.StatusInternalServerError
}

// statusOf maps an error code to an HTTP status by category, with the few
// codes that have a more specific status of their own.
func statusOf(code string) int {
	switch code {
	case domain.CodeUnsupportedMime:
		return http.StatusUnsupportedMediaType
	case codeTooLarge:
		return http.StatusRequestEntityTooLarge
	case codeMethodNotAllowed:
		return http.StatusMethodNotAllowed
	case domain.CodeLimitBudget:
		return http.StatusPaymentRequired
	case domain.CodeConnectionProvider:
		return http.StatusBadGateway
	}
	switch domain.Category(domain.New(code, "")) {
	case "req":
		return http.StatusBadRequest
	case "auth":
		if domain.HasCode(domain.New(code, ""), domain.CodeUnauthenticated) {
			return http.StatusUnauthorized
		}
		return http.StatusForbidden
	case "not_found":
		return http.StatusNotFound
	case "conflict":
		return http.StatusConflict
	case "unavailable":
		return http.StatusServiceUnavailable
	case "limit":
		return http.StatusTooManyRequests
	default:
		return http.StatusInternalServerError
	}
}

// writeError is the edge's one way an error becomes an HTTP response
// (WriteError, logged with the server's logger).
func (s *Server) writeError(w http.ResponseWriter, r *http.Request, err error) {
	WriteErrorLog(w, r, err, s.deps.Logger)
}

// WriteError writes err as the error envelope ({code, reason, details,
// retryable, trace_id}) with the status StatusOf gives it: a domain error
// by its code, anything else as an opaque internal error. The trace id is
// the request span's. Causes are never sent. Every route answers through it, and so
// does nodemod's edge.
func WriteError(w http.ResponseWriter, r *http.Request, err error) {
	WriteErrorLog(w, r, err, nil)
}

// WriteErrorLog is WriteError that also logs the failure on logger (nil
// logs nothing): at error level for a 5xx, debug otherwise, cause included.
func WriteErrorLog(w http.ResponseWriter, r *http.Request, err error, logger *slog.Logger) {
	env := Envelope{Code: domain.CodeInternal, Reason: "internal error", Details: []domain.Detail{}}
	if de := domain.As(err); de != nil {
		env.Code, env.Reason, env.Retryable = de.Code, de.Reason, de.Retryable
		if len(de.Details) > 0 {
			env.Details = de.Details
		}
	}
	status := statusOf(env.Code)
	if sc := trace.SpanContextFromContext(r.Context()); sc.HasTraceID() {
		env.TraceID = sc.TraceID().String()
	}
	if logger != nil {
		level := slog.LevelDebug
		if status >= http.StatusInternalServerError {
			level = slog.LevelError
		}
		logger.LogAttrs(r.Context(), level, "http request failed",
			slog.Int("status", status), slog.String("code", env.Code), slog.String("path", r.URL.Path), slog.Any("err", err))
	}
	if status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	writeJSON(w, status, env)
}

// WriteJSON writes v as a JSON response with status.
func WriteJSON(w http.ResponseWriter, status int, v any) { writeJSON(w, status, v) }

// writeJSON marshals v before anything goes out and answers it with its
// Content-Length, so a body cut in transit is a short read the caller sees
// rather than a clean end (docs/uplink-protocol.md §3.4). The body is what
// json.Encoder writes: HTML escaped, one trailing newline. A value that
// cannot be marshalled answers the internal envelope instead (500, never a
// 200 with a truncated body); the route middleware's writer is told the
// failure, logs it with the request's context and gives the envelope its
// trace id.
func writeJSON(w http.ResponseWriter, status int, v any) {
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(v); err != nil {
		env := Envelope{Code: domain.CodeInternal, Reason: "internal error", Details: []domain.Detail{}}
		if h := encodeFailureHearer(w); h != nil {
			env.TraceID = h.encodeFailed(err)
		}
		status = http.StatusInternalServerError
		buf.Reset()
		_ = json.NewEncoder(&buf).Encode(env) // an Envelope always encodes
	}
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Content-Length", strconv.Itoa(buf.Len()))
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

// encodeFailures is a writer that hears a response body that could not be
// encoded and answers the request's trace id: the route middleware's
// statusWriter, which holds the request's context.
type encodeFailures interface {
	encodeFailed(err error) (traceID string)
}

// encodeFailureHearer is the first writer down w's Unwrap chain that hears
// encoding failures, or nil.
func encodeFailureHearer(w http.ResponseWriter) encodeFailures {
	for w != nil {
		if h, ok := w.(encodeFailures); ok {
			return h
		}
		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return nil
		}
		w = u.Unwrap()
	}
	return nil
}

// DecodeJSON is the edge's shape check of a request body: it reads a body
// bounded to 1 MiB (req.invalid.too_large past it) holding exactly one JSON
// value into v. A field v does not have is refused (req.invalid, a body
// detail unknown_field naming it), never dropped: a body open by design is a
// map or a json.RawMessage in v. An empty body is accepted only when
// allowEmpty is set; every failure is a req.invalid error carrying the body
// field. Semantic checks are the use case's.
func DecodeJSON(w http.ResponseWriter, r *http.Request, v any, allowEmpty bool) error {
	return decodeJSON(w, r, v, allowEmpty)
}

// decodeJSON reads a bounded JSON body into v. An empty body is accepted
// only when allowEmpty is set; every failure is a req.invalid error carrying
// the body field.
func decodeJSON(w http.ResponseWriter, r *http.Request, v any, allowEmpty bool) error {
	return decodeJSONLimit(w, r, v, allowEmpty, maxJSONBody)
}

// decodeJSONLimit is decodeJSON with its own bound, for the few routes whose
// bodies legitimately carry more than maxJSONBody (a build's sources).
func decodeJSONLimit(w http.ResponseWriter, r *http.Request, v any, allowEmpty bool, limit int64) error {
	return decodeBody(w, r, v, allowEmpty, limit, true)
}

// decodeJSONRoundTrip is decodeJSON for a route whose body is, by contract,
// the route's own read view sent back, so it carries the view's read-only
// fields, which it drops: PUT /v1/admin/providers/{name} (a model's
// sheet_price, listed_at, updated_at, updated_by; the console puts the record
// it was shown). Every other route refuses a field it does not have.
func decodeJSONRoundTrip(w http.ResponseWriter, r *http.Request, v any, allowEmpty bool) error {
	return decodeBody(w, r, v, allowEmpty, maxJSONBody, false)
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any, allowEmpty bool, limit int64, strict bool) error {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return domain.New(codeTooLarge, "request body too large").WithDetails(domain.FieldDetail("body", "too_large", err.Error()))
		}
		return domain.New(codeBody, "could not read request body").WithCause(err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		if allowEmpty {
			return nil
		}
		return domain.Invalid("request body is required", domain.FieldDetail("body", "required", "a JSON body is required"))
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if strict {
		dec.DisallowUnknownFields()
	}
	if err := dec.Decode(v); err != nil {
		if name, ok := unknownField(err); ok {
			return domain.Invalid("request body has a field the route does not take: "+name,
				domain.FieldDetail("body", "unknown_field", "unknown field "+name))
		}
		return domain.Invalid("request body is not valid JSON", domain.FieldDetail("body", "format.json", err.Error()))
	}
	if _, err := dec.Token(); err != io.EOF {
		return domain.Invalid("request body has trailing data", domain.FieldDetail("body", "format.json", "unexpected data after JSON value"))
	}
	return nil
}

// unknownField reports the quoted name of the field a decode refused as
// unknown (encoding/json's DisallowUnknownFields error has no type of its
// own: `json: unknown field "name"`).
func unknownField(err error) (string, bool) {
	const prefix = "json: unknown field "
	msg := err.Error()
	if !strings.HasPrefix(msg, prefix) {
		return "", false
	}
	return strings.TrimPrefix(msg, prefix), true
}

// jsonObject reports whether raw is a JSON object (not null, array, or
// scalar). Empty raw is not an object.
func jsonObject(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	return len(t) > 0 && t[0] == '{'
}

// jsonPresent reports whether raw carries a value other than null.
func jsonPresent(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	return len(t) > 0 && !bytes.Equal(t, []byte("null"))
}
