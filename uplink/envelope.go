package uplink

import "strings"

// Envelope is the node's error envelope (httpapi/errors.go WriteError),
// the shape the edge answers its own refusals in (§6.4), so a client of the
// app meets one error shape whether the node or the edge answered.
type Envelope struct {
	Code      string `json:"code"`
	Reason    string `json:"reason"`
	Details   []any  `json:"details"`
	Retryable bool   `json:"retryable"`
	TraceID   string `json:"traceId"`
}

// The codes of the edge's own answers (§6.4).
const (
	// CodeNotFoundRoute is a path outside the rules, or one the node reset
	// not_exposed (404).
	CodeNotFoundRoute = "not_found.route"
	// CodeUnavailable is no socket for the app, a stream lost before head,
	// or one the edge could not retry (503 or 502).
	CodeUnavailable = "unavailable.uplink"
	// CodeTooLarge is a body past request_body (413).
	CodeTooLarge = "req.invalid.too_large"
	// CodeBadPath is a path the edge refuses before it matches the rules
	// (400: an encoded /, an empty segment, a dot segment it can see).
	CodeBadPath = "req.invalid.path"
	// CodeBadHeader is a header value the edge cannot carry (400: not
	// UTF-8).
	CodeBadHeader = "req.invalid.header"
)

// TraceID is the trace id of a W3C traceparent header
// (00-<32 hex>-<16 hex>-<2 hex>), or "".
func TraceID(traceparent string) string {
	parts := strings.Split(strings.TrimSpace(traceparent), "-")
	if len(parts) != 4 || len(parts[1]) != 32 {
		return ""
	}
	for i := 0; i < len(parts[1]); i++ {
		if !hex(parts[1][i]) {
			return ""
		}
	}
	return strings.ToLower(parts[1])
}
