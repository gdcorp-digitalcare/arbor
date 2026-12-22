package domain

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Well-known error codes. Codes are hierarchical and dot-separated; the first
// segment is the category, which the edge maps to a transport status.
const (
	CodeInvalidParams   = "req.invalid.params"
	CodeInvalidSettings = "req.invalid.settings"
	CodeUnsupportedMime = "req.invalid.unsupported_mime"
	CodeUnauthenticated = "auth.unauthenticated"
	CodeForbidden       = "auth.forbidden"
	CodeStaleEpoch      = "conflict.stale_epoch"
	// CodeSchemaOutdated is a database an older Arbor made: its tables are
	// not the ones this binary creates (a column missing, extra or of
	// another type). The node refuses to start on it.
	CodeSchemaOutdated = "conflict.schema_outdated"
	// CodeInvalidArchive is an archive file (or its rows) this node does not
	// read or that breaks the format's own rules (the steps' numbers).
	CodeInvalidArchive = "req.invalid.archive"
	// CodeArchiveOutdated is a session's stored archive file written by an
	// older Arbor (another version of the format than this node reads):
	// the session is purged, never migrated.
	CodeArchiveOutdated = "conflict.archive_outdated"
	// CodeProceduresOutdated is a database whose tables are this binary's
	// but whose routines or views are older (a body the binary has since
	// changed): `arbor admin migrate` replaces them. A sibling of
	// CodeSchemaOutdated, which says delete the database, never a sub-code.
	CodeProceduresOutdated = "conflict.procedures_outdated"
	// CodeCannotListModels is a model endpoint with no models route (a 404
	// on it): a provider's models are then the ones its operator names
	// (docs/2026-10-08-design-providers.md §1).
	CodeCannotListModels = "not_found.model_list"
	CodeInternal         = "internal"
	CodeUnavailable      = "unavailable"
	// CodeLimitBudget is a budget spent at the edge (the month's or the
	// prepaid balance): never retryable. CodeLimitRate is a request ceiling
	// reached: the caller may try again later.
	CodeLimitBudget = "limit.budget"
	CodeLimitRate   = "limit.rate"
)

// Detail is one item of supporting information on an Error. Validation
// details carry Field so a client can map them back onto a form.
type Detail struct {
	Field   string `json:"field,omitempty"`
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
	// Value names what the field held when that is the point of the
	// detail (a refused header's name: {field: "header", value:
	// "x-arbor-revision"}).
	Value string `json:"value,omitempty"`
}

// FieldDetail builds a validation Detail bound to a field.
func FieldDetail(field, code, message string) Detail {
	return Detail{Field: field, Code: code, Message: message}
}

// Error is the single failure type crossing every interface. Transport-specific
// mapping (HTTP status, CLI exit code, trace id) happens at the edge.
type Error struct {
	Code      string
	Reason    string
	Details   []Detail
	Retryable bool
	Cause     error
}

func (e *Error) Error() string {
	if e.Cause != nil {
		return fmt.Sprintf("%s: %s: %v", e.Code, e.Reason, e.Cause)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Reason)
}

func (e *Error) Unwrap() error { return e.Cause }

// WithDetails returns a copy carrying additional details.
func (e *Error) WithDetails(d ...Detail) *Error {
	c := *e
	c.Details = append(append([]Detail(nil), e.Details...), d...)
	return &c
}

// WithRetryable returns a copy with the retryable hint set.
func (e *Error) WithRetryable(r bool) *Error {
	c := *e
	c.Retryable = r
	return &c
}

// WithCause returns a copy wrapping cause.
func (e *Error) WithCause(cause error) *Error {
	c := *e
	c.Cause = cause
	return &c
}

// New builds an Error with an explicit code.
func New(code, reason string) *Error { return &Error{Code: code, Reason: reason} }

// Invalid reports a request the caller can fix (category "req").
func Invalid(reason string, details ...Detail) *Error {
	return &Error{Code: CodeInvalidParams, Reason: reason, Details: details}
}

// NotFound reports a missing entity; the code is "not_found.<entity>".
func NotFound(entity, id string) *Error {
	return &Error{Code: "not_found." + entity, Reason: fmt.Sprintf("%s %q not found", entity, id)}
}

// Conflict reports a state conflict. Conflicts are retryable by default since
// the caller usually needs to re-read and try again.
func Conflict(code, reason string) *Error {
	return &Error{Code: code, Reason: reason, Retryable: true}
}

// Unauthenticated reports missing or invalid credentials.
func Unauthenticated(reason string) *Error { return &Error{Code: CodeUnauthenticated, Reason: reason} }

// Forbidden reports a valid identity lacking permission.
func Forbidden(reason string) *Error { return &Error{Code: CodeForbidden, Reason: reason} }

// Internal reports a failure the caller cannot fix.
func Internal(reason string, cause error) *Error {
	return &Error{Code: CodeInternal, Reason: reason, Cause: cause}
}

// Unavailable reports a dependency outage; retryable by default.
func Unavailable(reason string, cause error) *Error {
	return &Error{Code: CodeUnavailable, Reason: reason, Cause: cause, Retryable: true}
}

// LimitBudget reports a budget spent (category "limit"); trying again
// cannot help until the budget is raised or renewed.
func LimitBudget(reason string) *Error {
	return &Error{Code: CodeLimitBudget, Reason: reason}
}

// LimitRate reports a request ceiling reached (category "limit"); retryable
// once the caller has waited.
func LimitRate(reason string) *Error {
	return &Error{Code: CodeLimitRate, Reason: reason, Retryable: true}
}

// The envelope, carried by method: the four parts of an error every
// interface shows (the code, the reason, the retryable hint, the details),
// in built-in types only. *Error has these methods, and As reads any error
// in a chain that has them, so a library the node embeds with an error
// type of its own (the workspace engine's) crosses into Arbor and back
// without either package importing the other and without a conversion at
// every call. Each package declares the interface itself; the names are
// long so that nothing has them by accident.

// EnvelopeCode is the error's code.
func (e *Error) EnvelopeCode() string { return e.Code }

// EnvelopeReason is the error's reason.
func (e *Error) EnvelopeReason() string { return e.Reason }

// EnvelopeRetryable is the error's retryable hint.
func (e *Error) EnvelopeRetryable() bool { return e.Retryable }

// EnvelopeDetails are the error's details, each as its field, code,
// message and value.
func (e *Error) EnvelopeDetails() [][4]string {
	if len(e.Details) == 0 {
		return nil
	}
	out := make([][4]string, len(e.Details))
	for i, d := range e.Details {
		out[i] = [4]string{d.Field, d.Code, d.Message, d.Value}
	}
	return out
}

// envelope is an error that carries the envelope by method.
type envelope interface {
	error
	EnvelopeCode() string
	EnvelopeReason() string
	EnvelopeRetryable() bool
	EnvelopeDetails() [][4]string
}

// As extracts the *Error from an error chain, or nil: the outermost error
// in it that carries the envelope. One that is another package's is read
// into an *Error with its code, reason, retryable hint and details, and
// its cause still wrapped; one with no code is that package's defect and
// is read as internal, so it is never an error with a code no edge maps.
//
// The result is a reading: for another package's error it is a fresh
// *Error, not a pointer into the chain, so a caller must not change it in
// place (the With… methods copy).
func As(err error) *Error {
	var env envelope
	if !errors.As(err, &env) {
		return nil
	}
	if de, ok := env.(*Error); ok {
		return de
	}
	de := &Error{Code: env.EnvelopeCode(), Reason: env.EnvelopeReason(), Retryable: env.EnvelopeRetryable(), Cause: errors.Unwrap(env)}
	if de.Code == "" {
		de.Code = CodeInternal
	}
	for _, d := range env.EnvelopeDetails() {
		de.Details = append(de.Details, Detail{Field: d[0], Code: d[1], Message: d[2], Value: d[3]})
	}
	return de
}

// CodeOf returns the error's code, "internal" for non-domain errors, and ""
// for nil.
func CodeOf(err error) string {
	if err == nil {
		return ""
	}
	if de := As(err); de != nil {
		return de.Code
	}
	return CodeInternal
}

// HasCode reports whether the error's code equals prefix or begins with
// prefix followed by a dot. Matching is segment-aware, never substring.
func HasCode(err error, prefix string) bool {
	code := CodeOf(err)
	return code == prefix || strings.HasPrefix(code, prefix+".")
}

// Category returns the first segment of the error's code.
func Category(err error) string {
	code, _, _ := strings.Cut(CodeOf(err), ".")
	return code
}

// IsRetryable reports the retryable hint; non-domain errors are not retryable.
func IsRetryable(err error) bool {
	if de := As(err); de != nil {
		return de.Retryable
	}
	return false
}

// SchemaOutdated is the refusal of a database older than its binary:
// database names which one (a SQLite file's path, a Postgres database's
// name; never a credential), and diffs say what differs, one detail each
// (see SchemaDiff). Not retryable: the database is deleted or replaced.
func SchemaOutdated(database string, diffs []Detail) *Error {
	return Conflict(CodeSchemaOutdated,
		"this database was created by an older Arbor; delete it or point the node at a fresh one (database: "+database+")").
		WithRetryable(false).WithDetails(diffs...)
}

// ArchiveOutdated is the refusal of a stored archive file of another
// version than this node reads (the reason says whether an older or a newer
// Arbor wrote it): found is the version its header names,
// reads the one this node reads, each a detail (field found, field reads,
// the number as its value). Not retryable: the session's file is purged.
func ArchiveOutdated(sessionID string, found, reads int) *Error {
	by := "an older"
	if found > reads {
		by = "a newer"
	}
	return Conflict(CodeArchiveOutdated,
		fmt.Sprintf("session %s's archive is version %d, written by %s Arbor; this node reads version %d: purge the session", sessionID, found, by, reads)).
		WithRetryable(false).
		WithDetails(
			Detail{Field: "found", Code: "version", Message: "the version of the stored archive", Value: strconv.Itoa(found)},
			Detail{Field: "reads", Code: "version", Message: "the version this node reads", Value: strconv.Itoa(reads)})
}

// ProceduresOutdated is the refusal of a database whose routines or views
// are older than its binary's: the tables are right and `arbor admin
// migrate` brings the rest up to date. diffs name each routine or view
// (ProcedureDiff).
func ProceduresOutdated(database string, diffs []Detail) *Error {
	return Conflict(CodeProceduresOutdated,
		"the database's procedures are older than this binary: run `arbor admin migrate` against "+database).
		WithRetryable(false).WithDetails(diffs...)
}

// ProcedureDiff is one routine or view that differs: field is "routine
// <name>" or "view <name>", code is "body".
func ProcedureDiff(field, message string) Detail {
	return Detail{Field: field, Code: "body", Message: message}
}

// SchemaDiff is one difference between a live table and the one this
// binary creates: field is "<table>.<column>" (or "<table>" for a missing
// table), code is "missing", "extra" or "type" (a type or a NOT NULL
// that differs; message says expected X, found Y).
func SchemaDiff(field, code, message string) Detail {
	return Detail{Field: field, Code: code, Message: message}
}
