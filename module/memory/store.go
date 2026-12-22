package memory

import (
	"context"
	"encoding/json"
	"sort"
	"time"
)

// Note is one note: where it lives (App, and Partition for a partition
// note or Session for a session note; neither for an app note), among whom
// (Among, and Owner: the actor, the definition, the spawn group or the
// group it belongs to; "" among all), its key, and what it says. By is who
// wrote it last (an actor's id, "operator:<subject>", "participant:<subject>"),
// CallID the call that did, Version how many writes it has had.
type Note struct {
	App         string    `json:"app"`
	Partition   string    `json:"partition,omitempty"`
	Session     string    `json:"session,omitempty"`
	Among       Among     `json:"among"`
	Owner       string    `json:"owner,omitempty"`
	Key         string    `json:"key"`
	Description string    `json:"description,omitempty"`
	Text        string    `json:"text"`
	By          string    `json:"by,omitempty"`
	CallID      string    `json:"call_id,omitempty"`
	Version     int64     `json:"version"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// Across is how far the note reaches, from where it lives.
func (n Note) Across() Across {
	switch {
	case n.Session != "":
		return AcrossSession
	case n.Partition != "":
		return AcrossPartition
	}
	return AcrossApp
}

// Scope is the note's two axes.
func (n Note) Scope() Scope { return Scope{n.Across(), n.Among} }

// Ref is the note's identity.
func (n Note) Ref() Ref {
	return Ref{App: n.App, Partition: n.Partition, Session: n.Session, Among: n.Among, Owner: n.Owner, Key: n.Key}
}

// Ref names one note: its place, among, owner and key. A session note has
// Session and no Partition; a partition note Partition and no Session; an
// app note neither.
type Ref struct {
	App, Partition, Session string
	Among                   Among
	Owner                   string
	Key                     string
}

// Filter selects notes of one app: the session notes of Sessions, the
// partition notes of Partitions (of every partition with AllPartitions),
// the app's own notes when AppWide; Key, when set, only that key.
type Filter struct {
	App           string
	Sessions      []string
	Partitions    []string
	AllPartitions bool
	AppWide       bool
	Key           string
}

// Admits reports whether n matches the filter.
func (f Filter) Admits(n Note) bool {
	if n.App != f.App || (f.Key != "" && n.Key != f.Key) {
		return false
	}
	switch n.Across() {
	case AcrossSession:
		return contains(f.Sessions, n.Session)
	case AcrossPartition:
		return f.AllPartitions || contains(f.Partitions, n.Partition)
	}
	return f.AppWide
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

// Call is who makes a write and with which id: a write is idempotent on
// (App, Session, By, ID). An empty ID is never deduplicated.
type Call struct {
	App     string
	Session string // the session the call is made from; "" outside one
	By      string
	ID      string
	At      time.Time
	// Digest is a hash of the request the call makes (Module.Write and
	// Module.Delete compute it); the store keeps it beside the call's
	// result and hands it back on Result.Digest. A store never compares it.
	Digest string
}

// Write is one create-or-replace.
type Write struct {
	Ref         Ref
	Description string
	Text        string
	Call        Call
}

// Result is what a write or a delete did, as its call recorded it: a
// repeat of the call returns the first one's result.
type Result struct {
	Key     string `json:"key"`
	Scope   string `json:"scope"`
	Version int64  `json:"version,omitempty"`
	Written bool   `json:"written,omitempty"`
	// Unchanged says the write's text and description were the note's
	// already: nothing was stored and Version is the current one.
	Unchanged bool `json:"unchanged,omitempty"`
	Deleted   bool `json:"deleted,omitempty"`
	// Digest is the digest the call was recorded with (Call.Digest of the
	// first call under its key): on a repeat, the first request's, so the
	// caller can tell another request under the key. Never on the wire.
	Digest string `json:"-"`
}

// Store is the memory module's storage: the notes of every app, and the
// calls already applied. It is the module's own (its own tables, beside the
// node's kernel tables when it shares a database), never part of the
// kernel's store. Every implementation passes storetest.Run.
//
// Put creates or replaces a note: its version is one more than the note it
// replaces (1 for a new one), stamped with the call's writer, id and time.
// A write whose text and description are the note's current ones stores
// nothing (no version, no new stamp) and returns Unchanged with the current
// version (found live: a weak model rewrote the same note turn after turn).
// Delete removes a note. Both are
// idempotent on the call: a call already applied changes nothing and
// returns its first result, whatever the arguments. A done context is
// refused as unavailable.
type Store interface {
	Put(ctx context.Context, w Write) (Result, error)
	Delete(ctx context.Context, ref Ref, call Call) (Result, error)
	Get(ctx context.Context, ref Ref) (Note, bool, error)
	// List is the notes the filter admits, ordered by Less.
	List(ctx context.Context, f Filter) ([]Note, error)
	// DeleteSession removes every session note of a session, their
	// history, and the calls made from it.
	DeleteSession(ctx context.Context, app, session string) error
	// DeletePartition removes every note kept across a partition (every
	// group's); a partition's erase calls it (usecase.ErasePartition).
	// Partition "" is none, and removes nothing.
	DeletePartition(ctx context.Context, app, partition string) error
	// CopySession copies every session note of from to to as it stood at
	// asOf, read from the session notes' history: each note's last revision
	// at or before asOf (a note rewritten after it reads its earlier text,
	// version, writer and time; one deleted after it is copied; one written
	// after it, or whose last revision then is its delete, is not), every
	// revision when asOf is zero (the notes as they stand); each owner
	// renamed through owners when it names one (a fork renames the actors it
	// copies; nil keeps every owner). The revisions up to asOf are copied to
	// to's history with it (a deleted note's too), so a copy of the copy as
	// of an earlier time reads the same. A note to already has, or whose
	// history to already has (a repeated copy, or one written since), is
	// left alone.
	CopySession(ctx context.Context, app, from, to string, owners map[string]string, asOf time.Time) error
	// SessionsAfter is the (app, session) pairs that hold a session note, in
	// app then session order, at most limit of those after the pair after
	// (the zero SessionKey starts): the consistency checker's sweep, read
	// from the index on (app, session). A partition's note and the app's name
	// no session.
	SessionsAfter(ctx context.Context, after SessionKey, limit int) ([]SessionKey, error)
	// SessionRows is what the session holds of an app: its notes, their
	// history, the calls made from it and when the newest note was written
	// (what DeleteSession removes). The zero SessionRows is nothing.
	SessionRows(ctx context.Context, app, session string) (SessionRows, error)
}

// SessionKey is an app's session: the checker's sweep reads in this order.
// Rows, on what a sweep returns, is how many session notes the session
// holds: the index entries the sweep read for it (a cursor's Rows is not read).
type SessionKey struct {
	App, Session string
	Rows         int
}

// SessionRows is what the memory module holds of one session.
type SessionRows struct {
	Notes     int
	Revisions int
	Calls     int
	// Newest is when the newest note was written (zero for none).
	Newest time.Time
}

// Revision is one entry of a session note's history: the note as one
// write left it, or its delete (Deleted, the Note carrying only its ref,
// the deleter and the time). Every write that stores a session note and
// every delete that removes one appends a revision, in the same
// transaction; an unchanged write appends none. Partition and app notes
// keep none: a fork shares them, and the history is read only by
// CopySession. The history is trimmed with its session (DeleteSession).
type Revision struct {
	Note    Note
	Deleted bool
}

// Tombstone is the revision of ref's delete by call.
func Tombstone(ref Ref, call Call) Revision {
	return Revision{Deleted: true, Note: Note{App: ref.App, Partition: ref.Partition, Session: ref.Session, Among: ref.Among, Owner: ref.Owner, Key: ref.Key,
		By: call.By, CallID: call.ID, UpdatedAt: call.At.UTC().Truncate(time.Microsecond)}}
}

// UpTo is the revisions (in order) written at or before asOf: all of them
// when asOf is zero.
func UpTo(revs []Revision, asOf time.Time) []Revision {
	if asOf.IsZero() {
		return revs
	}
	asOf = asOf.Truncate(time.Microsecond)
	var out []Revision
	for _, r := range revs {
		if !r.Note.UpdatedAt.After(asOf) {
			out = append(out, r)
		}
	}
	return out
}

// Less orders notes widest scope first, then partition, session, owner and
// key.
func Less(a, b Note) bool {
	if a.Scope() != b.Scope() {
		return Wider(a.Scope(), b.Scope())
	}
	if a.Partition != b.Partition {
		return a.Partition < b.Partition
	}
	if a.Session != b.Session {
		return a.Session < b.Session
	}
	if a.Owner != b.Owner {
		return a.Owner < b.Owner
	}
	return a.Key < b.Key
}

// Sort orders notes by Less.
func Sort(ns []Note) { sort.SliceStable(ns, func(i, j int) bool { return Less(ns[i], ns[j]) }) }

// ResultJSON is a result as a store keeps it.
func ResultJSON(r Result) string {
	b, _ := json.Marshal(r)
	return string(b)
}

// ParseResult reads a result a store kept.
func ParseResult(s string) Result {
	var r Result
	_ = json.Unmarshal([]byte(s), &r)
	return r
}

// ScopeOfRef is the ref's scope.
func ScopeOfRef(r Ref) Scope {
	return Note{Partition: r.Partition, Session: r.Session, Among: r.Among}.Scope()
}

// Written is the result of a Put that wrote (or found the same text) at
// version v.
func Written(r Ref, v int64) Result {
	return Result{Key: r.Key, Scope: ScopeOfRef(r).String(), Version: v, Written: true}
}

// Unchanged is the result of a Put that found the note as it would write
// it, at version v.
func Unchanged(r Ref, v int64) Result {
	return Result{Key: r.Key, Scope: ScopeOfRef(r).String(), Version: v, Unchanged: true}
}

// Deleted is the result of a Delete.
func Deleted(r Ref, deleted bool) Result {
	return Result{Key: r.Key, Scope: ScopeOfRef(r).String(), Deleted: deleted}
}
