package httpmod

import (
	"errors"

	"github.com/loaapp/arbor/domain"
)

// httpError is a call's failure as the script sees it: an HttpError, a
// GoError carrying code, reason and retryable (docs/2026-10-10-design-http.md §1
// "Errors"), which isHttpError recognizes. Unwrapped it is the
// domain.Error, so the runtime reads the code when nothing catches it.
type httpError struct {
	e *domain.Error
	// props are further properties the script reads (a connection's hold:
	// the connection and its authorize URL)
	props map[string]any
}

func (h httpError) Error() string { return h.e.Error() }
func (h httpError) Unwrap() error { return h.e }

// ScriptProps implements script.ScriptError.
func (h httpError) ScriptProps() map[string]any {
	out := map[string]any{"name": "HttpError", "code": h.e.Code, "reason": h.e.Reason, "retryable": h.e.Retryable, httpErrorMark: true}
	for k, v := range h.props {
		out[k] = v
	}
	return out
}

// httpErrorMark is the property isHttpError looks for.
const httpErrorMark = "__arborHttpError"

func wrap(e *domain.Error) error { return httpError{e: e} }

func invalid(field, msg string) error {
	return wrap(domain.New(domain.CodeHTTPInvalid, msg).WithDetails(domain.FieldDetail(field, "invalid", msg)))
}

func noEndpoint(name string) error {
	return wrap(domain.New(domain.CodeHTTPEndpoint, "no endpoint "+quote(name)+" is declared by the bundle and pinned by the session; declare it in bundle({ http })"))
}

func hostRefused(msg string) error { return wrap(domain.New(domain.CodeHTTPHost, msg)) }

func credentialUnavailable(msg string, cause error) error {
	return wrap(domain.New(domain.CodeHTTPCredential, msg).WithRetryable(true).WithCause(cause))
}

func timedOut(msg string) error {
	return wrap(domain.New(domain.CodeHTTPTimeout, msg).WithRetryable(true))
}

func connectFailed(msg string, cause error) error {
	return wrap(domain.New(domain.CodeHTTPConnect, msg).WithRetryable(true).WithCause(cause))
}

func tooLarge(msg string) error { return wrap(domain.New(domain.CodeHTTPTooLarge, msg)) }

// connectionNeeded is a call held for its connection's authorization
// (domain.CodeConnectionNeeded): the connection and the authorize URL are
// the error's to read, never the reason's (a reason may be recorded).
func connectionNeeded(h *domain.ConnectionHold) error {
	return httpError{e: domain.New(domain.CodeConnectionNeeded, h.Error()).WithRetryable(false),
		props: map[string]any{"connection": h.Connection, "url": h.URL}}
}

// asHTTPError is err as an httpError: one of ours, a domain error given
// its codes (a cap's refusal), or an internal failure.
func asHTTPError(err error) error {
	var h httpError
	if errors.As(err, &h) {
		return h
	}
	if de := domain.As(err); de != nil {
		return httpError{e: de}
	}
	return httpError{e: domain.Internal("arbor:http", err)}
}

// recordedError is a failure as a record keeps it (the transport's: a
// timeout, a refused connection, a body too large), so a resumed turn
// throws the same.
func recordedError(err error) *domain.ExchangeError {
	de := domain.As(err)
	if de == nil {
		return &domain.ExchangeError{Code: domain.CodeInternal, Reason: err.Error()}
	}
	return &domain.ExchangeError{Code: de.Code, Reason: de.Reason, Retryable: de.Retryable}
}

// fromRecord is a recorded failure thrown again.
func fromRecord(x *domain.ExchangeError) error {
	return wrap(domain.New(x.Code, x.Reason).WithRetryable(x.Retryable))
}

// recorded says a failure is the transport's (it happened after the
// request was on its way, or could have been), and so is recorded.
func recorded(err error) bool {
	return domain.HasCode(err, domain.CodeHTTPTimeout) || domain.HasCode(err, domain.CodeHTTPConnect) || domain.HasCode(err, domain.CodeHTTPTooLarge)
}
