package nodemod

import (
	"errors"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// nodeError is a call's failure as the script sees it: a NodeError, a
// GoError carrying code, reason, retryable and details
// (docs/2026-10-11-design-node.md §2), which isNodeError recognizes. Unwrapped it is
// the domain.Error, so the runtime reads the code when nothing catches it.
type nodeError struct{ e *domain.Error }

func (n nodeError) Error() string { return n.e.Error() }
func (n nodeError) Unwrap() error { return n.e }

// ScriptProps implements script.ScriptError.
func (n nodeError) ScriptProps() map[string]any {
	details := make([]map[string]any, 0, len(n.e.Details))
	for _, d := range n.e.Details {
		details = append(details, map[string]any{"field": d.Field, "code": d.Code, "message": d.Message})
	}
	return map[string]any{"name": "NodeError", "code": n.e.Code, "reason": n.e.Reason, "retryable": n.e.Retryable, "details": details, nodeErrorMark: true}
}

// nodeErrorMark is the property isNodeError looks for.
const nodeErrorMark = "__arborNodeError"

// asNodeError is err as a nodeError: one of ours, a domain error given its
// code, or an internal failure.
func asNodeError(err error) error {
	var n nodeError
	if errors.As(err, &n) {
		return n
	}
	if de := domain.As(err); de != nil {
		return nodeError{de}
	}
	return nodeError{domain.Internal("arbor:node", err)}
}

// refused is a call the session's policy does not allow: an app outside
// its apps, a structural change of the app itself, a capability write.
func refused(msg string) error {
	return nodeError{domain.New(catalog.CodeCapabilityRefused, msg)}
}

// forbidden is a call needing a scope the policy does not give: the
// edge's own refusal (auth.forbidden), as a route would answer it.
func forbidden(msg string) error { return nodeError{domain.Forbidden(msg)} }

func invalid(field, msg string) error {
	return nodeError{domain.Invalid(msg, domain.FieldDetail(field, "invalid", msg))}
}

// fromRecord is a recorded failure thrown again.
func fromRecord(x *domain.ExchangeError) error {
	return nodeError{domain.New(x.Code, x.Reason).WithRetryable(x.Retryable)}
}

// recordedError is a failure as the record keeps it.
func recordedError(err error) *domain.ExchangeError {
	de := domain.As(err)
	if de == nil {
		return &domain.ExchangeError{Code: domain.CodeInternal, Reason: err.Error()}
	}
	return &domain.ExchangeError{Code: de.Code, Reason: de.Reason, Retryable: de.Retryable}
}
