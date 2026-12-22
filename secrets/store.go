package secrets

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
)

// The secret plane (docs/configuration-model.md §7, "One secret store, not
// several"): the environment's records, by scope, beside the catalog and
// the directory in the node's database. One value comes from outside, the
// root key; everything else is a record here, its value sealed by the
// node's domain.Cipher under its scope and never stored in clear (an
// unencrypted node's identity cipher excepted, which the node warns of).

// Kind is what a record holds: a secret a reference names, a scope's
// key, wrapped by its parent's (the envelope cipher's hierarchy), or a
// record the node keeps for itself at the environment scope (the fleet's
// keys), which no reference reaches: the chain reads KindSecret alone.
type Kind string

// The record kinds.
const (
	KindSecret Kind = "secret"
	KindKey    Kind = "key"
	KindNode   Kind = "node"
)

// Record is one row of secret_record: a value sealed under its scope.
// Envelope is the current value's seal at Version; Previous the value a
// rotation replaced, readable until its Until (the grace window).
type Record struct {
	Scope    domain.ScopeKey
	Kind     Kind
	Name     string
	Envelope domain.Envelope
	Version  int
	Previous *Prior
	// CreatedAt and CreatedBy are the first write's; RotatedAt and
	// RotatedBy the newest write's after it (a put over the record or a
	// rotation), zero before one.
	CreatedAt time.Time
	CreatedBy string
	RotatedAt time.Time
	RotatedBy string
}

// Prior is a rotated record's previous value, until the grace ends.
type Prior struct {
	Envelope domain.Envelope
	Version  int
	Until    time.Time
}

// ID is the record's id, bound into its seal as associated data: a sealed
// value copied onto another record does not open.
func (r Record) ID() string { return RecordID(r.Scope, r.Kind, r.Name) }

// RecordID is a record's id: its scope, kind and name.
func RecordID(scope domain.ScopeKey, kind Kind, name string) string {
	return string(scope) + "#" + string(kind) + "#" + name
}

// Meta is the record without its value: what every read outside the plane
// answers.
func (r Record) Meta() domain.SecretRecord {
	m := domain.SecretRecord{Scope: r.Scope, Name: r.Name, Version: r.Version, CreatedAt: r.CreatedAt.UTC(), CreatedBy: r.CreatedBy, RotatedBy: r.RotatedBy}
	if !r.RotatedAt.IsZero() {
		t := r.RotatedAt.UTC()
		m.RotatedAt = &t
	}
	if r.Previous != nil {
		until := r.Previous.Until.UTC()
		m.PreviousVersion, m.PreviousUntil = r.Previous.Version, &until
	}
	return m
}

// Filter selects records: those of one kind at Scope, or (Under) at Scope
// and every scope below it.
type Filter struct {
	Scope domain.ScopeKey
	Under bool
	Kind  Kind
}

// Change is a record written or deleted, as a Watcher tells it.
type Change struct {
	Scope domain.ScopeKey
	Kind  Kind
	Name  string
}

// CodeVersion refuses a write whose expected version is not the stored
// one: another writer was first; read again and retry.
const CodeVersion = "conflict.secret_version"

// Store is the secret plane's storage: memory, SQLite and Postgres on the
// node's handle, held to one contract suite (secrets/storetest).
type Store interface {
	// Get is one record; not_found.secret when there is none.
	Get(ctx context.Context, scope domain.ScopeKey, kind Kind, name string) (Record, error)
	// List is the records the filter selects, by scope, then name; never nil.
	List(ctx context.Context, f Filter) ([]Record, error)
	// Write stores r when the stored version is prev (0: no record), so
	// two writers never both win; CodeVersion otherwise. r.Version must
	// be above prev.
	Write(ctx context.Context, r Record, prev int) error
	// Delete removes one record and says whether there was one.
	Delete(ctx context.Context, scope domain.ScopeKey, kind Kind, name string) (bool, error)
	// DeleteUnder removes every record, of every kind, at scope and below
	// it, and says how many went.
	DeleteUnder(ctx context.Context, scope domain.ScopeKey) (int, error)
}

// Watcher is a Store that tells of every write and delete, on every node
// (Postgres's notify; the in-memory store's in process): a node's cache
// drops what changed at once rather than at its TTL.
type Watcher interface {
	Watch(ctx context.Context) (<-chan Change, error)
}

// NotFound is a record that is not there.
func NotFound(scope domain.ScopeKey, kind Kind, name string) error {
	what := "secret"
	switch kind {
	case KindKey:
		what = "key"
	case KindNode:
		what = "node record"
	}
	return &domain.Error{Code: domain.CodeSecretNotFound, Reason: what + " " + name + " not found at " + string(scope)}
}

// StaleVersion is CodeVersion's error.
func StaleVersion(scope domain.ScopeKey, kind Kind, name string, prev int) error {
	return domain.Conflict(CodeVersion, "record "+name+" at "+string(scope)+" is not at version "+strconv.Itoa(prev)+": another write was first")
}

// CheckWrite is a write's shape, the same for every store.
func CheckWrite(r Record, prev int) error {
	if err := r.Scope.Check("scope"); err != nil {
		return err
	}
	if r.Kind != KindSecret && r.Kind != KindKey && r.Kind != KindNode {
		return domain.Invalid("unknown record kind", domain.FieldDetail("kind", "enum", "secret, key or node"))
	}
	if (r.Kind == KindSecret || r.Kind == KindNode) && !domain.ValidSecretName(r.Name) {
		return domain.Invalid("not a secret name", domain.FieldDetail("name", "format", domain.SecretNamePattern))
	}
	if r.Kind == KindKey && strings.TrimSpace(r.Name) == "" {
		return domain.Invalid("a key record has a name", domain.FieldDetail("name", "required", "the key's version"))
	}
	if prev < 0 || r.Version <= prev {
		return domain.Invalid("a write moves the version up", domain.FieldDetail("version", "range", "above the expected version"))
	}
	return nil
}

// CompareRecords is List's order: the environment's records first, then
// by app, by scope, by name.
func CompareRecords(a, b Record) int {
	if c := strings.Compare(a.Scope.App(), b.Scope.App()); c != 0 {
		return c
	}
	if c := strings.Compare(string(a.Scope), string(b.Scope)); c != 0 {
		return c
	}
	return strings.Compare(a.Name, b.Name)
}
