package model

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/loaapp/arbor/domain"
)

// Class is what kind of failure a provider reported. The gateway decides
// from it alone: what to retry, what counts toward a circuit breaker, what
// falls back to the next candidate (model.md §17.3, §17.4).
type Class string

const (
	ClassTransient     Class = "transient"      // 5xx, 408, connection errors, a broken stream: retry, count, fall back
	ClassRateLimited   Class = "rate_limited"   // 429: honor RetryAfter; throttled, not failed, when it is set
	ClassBudget        Class = "budget"         // 402, a provider code that says so (limit.budget, insufficient_quota), or a body whose words say the allowance or credits are spent: skip the candidate, hold the endpoint, never retry
	ClassAuth          Class = "auth"           // 401, 403: the endpoint's credentials are wrong; fall back, do not retry
	ClassInvalid       Class = "invalid"        // 400, 404, 422: the request is wrong; the caller's problem
	ClassContextLength Class = "context_length" // the conversation does not fit the model
	ClassContentFilter Class = "content_filter" // the provider refused the request
	ClassMalformed     Class = "malformed"      // a 2xx reply that cannot be read (bad JSON, unparsable tool arguments)
)

// Error is a provider failure.
type Error struct {
	Provider   string // chat | responses | anthropic
	Class      Class
	Status     int           // HTTP status; 0 for transport and decoding failures
	RetryAfter time.Duration // from Retry-After (seconds), when the provider sent one
	RetryAt    time.Time     // from Retry-After as an HTTP date; the gateway makes it a wait with its clock
	Message    string        // the raw reply body (bounded by MaxErrorBody), or the failure in Arbor's words
	// What the provider said of itself, read from a JSON body of the shapes
	// providers use ({"error": {"code"|"type", "message", "details"}}, an
	// "error" or "errors" list, an "error" string; readBody): its own code
	// (a number is kept as its digits), its own message, the details it
	// gave ({field, value}) and its request id. Empty when the body is not
	// JSON or says none of it.
	Code      string
	Reason    string
	Details   []domain.Detail
	RequestID string
	// ResetsAt is the resets_at detail, when the provider named one: when a
	// spent budget renews (for the person; nothing waits on it).
	ResetsAt time.Time
	Cause    error
}

func (e *Error) Error() string {
	var b strings.Builder
	b.WriteString(e.Provider)
	b.WriteString(": ")
	b.WriteString(string(e.Class))
	if e.Status != 0 {
		fmt.Fprintf(&b, " (HTTP %d)", e.Status)
	}
	if e.Message != "" {
		b.WriteString(": ")
		b.WriteString(e.Message)
	}
	if e.Cause != nil {
		b.WriteString(": ")
		b.WriteString(e.Cause.Error())
	}
	return b.String()
}

func (e *Error) Unwrap() error { return e.Cause }

// Retryable reports whether the same request to the same endpoint may
// succeed later. A spent budget is not: it comes back only when someone
// raises it or it renews, so nothing retries it.
func (e *Error) Retryable() bool {
	return e.Class == ClassTransient || e.Class == ClassRateLimited
}

// Unavailable says the endpoint is holding calls off rather than failing
// them: rate limited (ok) or its budget spent (budget too), with the wait
// it asked for (0 when it named none, or named an instant: RetryAt). The
// runtime reads it to end a turn with a retry wake instead of crashing it
// when a spent budget is not the whole story (docs/model.md §2.9).
func (e *Error) Unavailable() (wait time.Duration, budget, ok bool) {
	switch e.Class {
	case ClassRateLimited:
		return e.RetryAfter, false, true
	case ClassBudget:
		return e.RetryAfter, true, true
	}
	return 0, false, false
}

// ModelLimit implements domain.ModelLimiter: a spent budget is
// domain.CodeLimitBudget, a rate limit that named its wait (Retry-After)
// domain.CodeLimitRate, with what the provider said of it; anything else
// is no limit.
func (e *Error) ModelLimit() (domain.ModelLimit, bool) {
	l := domain.ModelLimit{ProviderCode: e.Code, Message: e.Reason, Details: e.Details, ResetsAt: e.ResetsAt, RetryAfter: e.RetryAfter, RetryAt: e.RetryAt}
	switch {
	case e.Class == ClassBudget:
		l.Code = domain.CodeLimitBudget
		if l.Message == "" && e.Status != 0 {
			l.Message = fmt.Sprintf("the endpoint answered HTTP %d", e.Status)
		}
	case e.Class == ClassRateLimited && (e.RetryAfter > 0 || !e.RetryAt.IsZero()):
		l.Code = domain.CodeLimitRate
	default:
		return domain.ModelLimit{}, false
	}
	return l, true
}

// ModelFailure implements domain.ModelFailureKind: the class and the
// provider's own code.
func (e *Error) ModelFailure() (class, providerCode string) { return string(e.Class), e.Code }

// ClassOf returns the class of err, or "" when err is not a provider error
// (a cancelled or expired context, for one).
func ClassOf(err error) Class {
	var e *Error
	if errors.As(err, &e) {
		return e.Class
	}
	return ""
}

// MaxErrorBody bounds how much of an error reply is kept in an Error.
const MaxErrorBody = 2048

// FromStatus classifies a non-2xx reply. body is the (bounded) reply body.
// The provider's own code decides first when it is one Arbor knows
// (ClassOfCode): a 429 whose code is limit.rate is rate limited whatever
// its message says. Otherwise the status decides, and the provider's
// message (the whole body when none was read) is searched for the phrases
// providers use for a spent allowance, a context overflow and a content
// refusal, which they word differently.
func FromStatus(provider string, status int, header http.Header, body string) *Error {
	e := &Error{Provider: provider, Status: status, Message: strings.TrimSpace(body), RetryAfter: retryAfter(header), RetryAt: retryAt(header)}
	read := readBody(body)
	e.Code, e.Reason, e.Details, e.RequestID, e.ResetsAt = read.code, read.message, read.details, read.requestID, read.resetsAt
	said := strings.ToLower(read.message)
	if said == "" {
		said = strings.ToLower(body)
	}
	low := strings.ToLower(body)
	if class, ok := ClassOfCode(e.Code); ok {
		e.Class = class
		return e
	}
	switch {
	case status == http.StatusPaymentRequired, quotaSpent(said), !read.parsed && status != http.StatusTooManyRequests && quotaWords(said):
		e.Class = ClassBudget
	case status == http.StatusTooManyRequests:
		e.Class = ClassRateLimited
	case status == http.StatusRequestTimeout, status >= 500:
		e.Class = ClassTransient
	case status == http.StatusUnauthorized, status == http.StatusForbidden:
		e.Class = ClassAuth
	case containsAny(low, "context_length_exceeded", "context length", "maximum context", "prompt is too long", "too many tokens", "exceeds the context window"):
		e.Class = ClassContextLength
	case containsAny(low, "content_filter", "content_policy", "content management policy", "safety system"):
		e.Class = ClassContentFilter
	default:
		e.Class = ClassInvalid
	}
	return e
}

// ClassOfCode is the class a provider's own error code stands for, when it
// is one whose meaning is unambiguous: Arbor's limit.budget and limit.rate
// (an endpoint that meters tenants answers them), OpenAI's
// insufficient_quota and billing_hard_limit_reached (the account's
// allowance spent), rate_limit_exceeded and Anthropic's rate_limit_error.
// Any other code leaves the class to the status and the words.
func ClassOfCode(code string) (Class, bool) {
	switch code {
	case domain.CodeLimitBudget, "insufficient_quota", "billing_hard_limit_reached":
		return ClassBudget, true
	case domain.CodeLimitRate, "rate_limit_exceeded", "rate_limit_error":
		return ClassRateLimited, true
	}
	return "", false
}

// bodyRead is what readBody found.
type bodyRead struct {
	parsed    bool // the body is a JSON object with an error in it
	code      string
	message   string
	details   []domain.Detail
	requestID string
	resetsAt  time.Time
}

// readBody reads the provider's own error from a reply body: the shapes
// are {"error": {"code"|"type", "message", "details"}} (OpenAI's and the
// servers that copy it, Anthropic's under {"type": "error"}, an endpoint
// that meters tenants), {"error": [{...}]} (the AI Gateway's),
// {"errors": [{...}]} (Cloudflare's API) and {"error": "text"}. A code
// that is a number is kept as its digits; "code" is preferred to "type".
func readBody(body string) bodyRead {
	var doc struct {
		Error     json.RawMessage `json:"error"`
		Errors    json.RawMessage `json:"errors"`
		RequestID string          `json:"requestId"`
		RequestId string          `json:"request_id"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(body)), &doc) != nil {
		return bodyRead{}
	}
	out := bodyRead{requestID: firstOf(doc.RequestID, doc.RequestId)}
	raw := bytes.TrimSpace(doc.Error)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		raw = bytes.TrimSpace(doc.Errors)
	}
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return out
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		out.parsed, out.message = true, strings.TrimSpace(text)
		return out
	}
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) == nil {
		if len(list) == 0 {
			return out
		}
		raw = list[0]
	}
	var obj struct {
		Code      json.RawMessage `json:"code"`
		Type      string          `json:"type"`
		Message   string          `json:"message"`
		RequestID string          `json:"requestId"`
		Details   []struct {
			Field   string          `json:"field"`
			Value   json.RawMessage `json:"value"`
			Message string          `json:"message"`
		} `json:"details"`
	}
	if json.Unmarshal(raw, &obj) != nil {
		return out
	}
	out.parsed = true
	out.code = firstOf(scalar(obj.Code), strings.TrimSpace(obj.Type))
	out.message = strings.TrimSpace(obj.Message)
	out.requestID = firstOf(out.requestID, obj.RequestID)
	for _, d := range obj.Details {
		if d.Field == "" {
			continue
		}
		v := scalar(d.Value)
		out.details = append(out.details, domain.Detail{Field: d.Field, Value: v, Message: d.Message})
		if d.Field == "resets_at" {
			if at, err := time.Parse(time.RFC3339, v); err == nil {
				out.resetsAt = at
			}
		}
	}
	return out
}

// scalar is a JSON string's text or a number's digits; "" for anything
// else.
func scalar(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	var n json.Number
	if json.Unmarshal(raw, &n) == nil {
		return n.String()
	}
	return ""
}

func firstOf(vs ...string) string {
	for _, v := range vs {
		if v != "" {
			return v
		}
	}
	return ""
}

// FromTransport classifies a failure to reach the provider or to read its
// reply. A cancelled or expired context is returned as it is: that is the
// caller's decision, not the provider's failure.
func FromTransport(ctx context.Context, provider string, err error) error {
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return &Error{Provider: provider, Class: ClassTransient, Message: "transport", Cause: err}
}

// Malformed is a reply that arrived but cannot be read.
func Malformed(provider, message string, cause error) *Error {
	return &Error{Provider: provider, Class: ClassMalformed, Message: message, Cause: cause}
}

// Invalid is a request the provider cannot express, found before sending.
func Invalid(provider, message string) *Error {
	return &Error{Provider: provider, Class: ClassInvalid, Message: message}
}

// quotaSpent says a provider's message (or, when none was read, its body)
// reports an allowance or credits used up rather than a rate: Workers AI's
// "used up your daily free allocation", the AI Gateway's "Insufficient
// wholesale credits", OpenAI's insufficient_quota, Anthropic's "credit
// balance is too low". It never overrides a code ClassOfCode knows.
func quotaSpent(low string) bool {
	return containsAny(low, "used up your daily", "daily free allocation", "insufficient wholesale credits",
		"insufficient_quota", "exceeded your current quota", "credit balance is too low", "insufficient credits",
		"out of credits")
}

// quotaWords are the phrases that also name a per-minute ceiling ("Quota
// exceeded for quota metric ... per minute"): read as a spent allowance only
// from a body that is not a provider's error object and whose status is not
// a 429.
func quotaWords(low string) bool {
	return containsAny(low, "quota exceeded", "quota_exceeded")
}

// retryAt is Retry-After in its HTTP-date form, or zero.
func retryAt(h http.Header) time.Time {
	if h == nil {
		return time.Time{}
	}
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" {
		return time.Time{}
	}
	if _, err := strconv.ParseFloat(v, 64); err == nil {
		return time.Time{}
	}
	at, err := http.ParseTime(v)
	if err != nil {
		return time.Time{}
	}
	return at
}

func retryAfter(h http.Header) time.Duration {
	if h == nil {
		return 0
	}
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" {
		// OpenAI and Anthropic also send millisecond precision.
		if ms := strings.TrimSpace(h.Get("Retry-After-Ms")); ms != "" {
			if n, err := strconv.ParseFloat(ms, 64); err == nil && n > 0 {
				return wholeMicros(time.Duration(n * float64(time.Millisecond)))
			}
		}
		return 0
	}
	if n, err := strconv.ParseFloat(v, 64); err == nil && n > 0 {
		return wholeMicros(time.Duration(n * float64(time.Second)))
	}
	return 0 // an HTTP date needs a clock: retryAt keeps it for the gateway
}

// wholeMicros is d rounded up to the microsecond: a wake made from a wait
// (the clock's now, whole microseconds, plus d) carries no sub-microsecond
// part, the kernel's time contract, and is never sooner than asked.
func wholeMicros(d time.Duration) time.Duration {
	if r := d % time.Microsecond; r != 0 {
		d += time.Microsecond - r
	}
	return d
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// MaxSentence bounds SentenceOf, in runes.
const MaxSentence = 300

// SentenceOf is what the provider said of a failure, as one line safe to
// record: its own message (Error.Reason), or for a body that holds no
// "error" the message or description at the top (Cloudflare's AiError, whose
// text nests the provider's own JSON, is unwrapped to the innermost
// message), or an Arbor-worded failure's own message. Control characters
// become spaces and the line is cut at MaxSentence runes with an
// ellipsis: it is third-party text going into the ledger and the console.
// "" for an error that is not a provider's or says nothing.
func SentenceOf(err error) string {
	var e *Error
	if !errors.As(err, &e) {
		return ""
	}
	s := e.Reason
	switch {
	case s != "":
	case e.Status == 0:
		s = e.Message
	default:
		var doc struct {
			Description string `json:"description"`
			Message     string `json:"message"`
		}
		if json.Unmarshal([]byte(strings.TrimSpace(e.Message)), &doc) == nil {
			s = firstOf(unnest(doc.Description), unnest(doc.Message))
		}
	}
	return clean(s)
}

// unnest is the message inside a provider's JSON that another system wrapped
// in its own text ("AiError: AiError: {"error": {"message": ...}} (id)"):
// the text itself when it holds none.
func unnest(s string) string {
	s = strings.TrimSpace(s)
	for range 3 {
		start := strings.Index(s, "{")
		end := strings.LastIndex(s, "}")
		if start < 0 || end <= start {
			break
		}
		inner := readBody(s[start : end+1])
		if inner.message == "" {
			break
		}
		s = inner.message
	}
	return s
}

// clean replaces control characters with spaces, trims, and cuts the text
// to MaxSentence runes with an ellipsis.
func clean(s string) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s))
	if r := []rune(s); len(r) > MaxSentence {
		s = string(r[:MaxSentence-1]) + "…"
	}
	return s
}
