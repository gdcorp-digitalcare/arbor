package domain

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Error codes owned by the ephemeral layer.
const (
	// CodeStreamID: an explicit stream id was not greater than the last one.
	// Not retryable: the pump treats it as "already appended".
	CodeStreamID = "conflict.stream_id"
)

// Key names an ephemeral value inside one session. Implementations decide the
// physical key; the Redis implementation hash-tags on Session so every key of
// a session lands in the same MemoryDB slot.
type Key struct {
	Session string
	Name    string
}

// Well-known key builders.
func OutboxStreamKey(sessionID, agentID string) Key { return Key{sessionID, "outbox:" + agentID} }
func DeltaStreamKey(sessionID, agentID string) Key  { return Key{sessionID, "deltas:" + agentID} }
func EventStreamKey(sessionID string) Key           { return Key{sessionID, "events"} }
func ContextKey(sessionID, agentID string) Key      { return Key{sessionID, "context:" + agentID} }
func KVKey(sessionID, agentID string) Key           { return Key{sessionID, "kv:" + agentID} }

// SessionKeys is every well-known key a session's agents may have in the
// ephemeral store (a root's stream is its outbox stream): what
// deleting the session removes.
func SessionKeys(sessionID string, agentIDs []string) []Key {
	out := []Key{EventStreamKey(sessionID)}
	for _, a := range agentIDs {
		out = append(out, OutboxStreamKey(sessionID, a), DeltaStreamKey(sessionID, a), ContextKey(sessionID, a), KVKey(sessionID, a))
	}
	return out
}

// Fleet-wide keys: not a session's, shared by every node (model.md §17).
// HealthKey is where the fleet-shared breaker publishes an endpoint's
// advisory open. The price sheet and the tunables are configuration and
// live in the catalog (catalog.Config), not here.
func HealthKey(circuit string) Key { return Key{"fleet", "health:" + circuit} }

// FleetKey is the one hash every node writes its reflection into (see
// NodeReflection): field = node id, value = the reflection as JSON.
func FleetKey() Key { return Key{"fleet", "nodes"} }

// StreamID orders stream entries. Explicit ids are {epoch}-{idx}; auto ids
// are {unix_ms}-{n}. Zero means "from the beginning".
type StreamID struct {
	Major int64
	Minor int64
}

func (id StreamID) IsZero() bool { return id.Major == 0 && id.Minor == 0 }

func (id StreamID) Less(o StreamID) bool {
	if id.Major != o.Major {
		return id.Major < o.Major
	}
	return id.Minor < o.Minor
}

func (id StreamID) String() string { return fmt.Sprintf("%d-%d", id.Major, id.Minor) }

// ParseStreamID parses "{major}-{minor}".
func ParseStreamID(s string) (StreamID, error) {
	a, b, ok := strings.Cut(s, "-")
	if !ok {
		return StreamID{}, Invalid("stream id must be major-minor", FieldDetail("cursor", "format.stream_id", s))
	}
	maj, err1 := strconv.ParseInt(a, 10, 64)
	min, err2 := strconv.ParseInt(b, 10, 64)
	if err1 != nil || err2 != nil {
		return StreamID{}, Invalid("stream id must be numeric", FieldDetail("cursor", "format.stream_id", s))
	}
	return StreamID{maj, min}, nil
}

// Entry is one stream element.
type Entry struct {
	ID     StreamID
	Fields map[string]string
}

// AppendOpts bound a stream. MaxLen 0 means unbounded; TTL 0 means no expiry.
// Both are applied on every append.
type AppendOpts struct {
	MaxLen int
	TTL    time.Duration
}

// StreamRead is one cursor in a multi-stream read. After is exclusive. Tail
// means "only entries appended after this call starts", ignoring After.
type StreamRead struct {
	Key   Key
	After StreamID
	Tail  bool
}

// StreamBatch is the entries read from one key, in id order.
type StreamBatch struct {
	Key     Key
	Entries []Entry
}

// StreamInfo describes a stream's window, for cursor-fell-off detection.
type StreamInfo struct {
	Length int
	First  StreamID
	Last   StreamID
}

// EphemeralStore is the ephemeral edge: streams, hashes, and TTL'd values.
// Nothing in it is authoritative: what it holds is rebuilt from the
// durable stores (the roots' streams from the outbox, caches from what
// they cache) or is advisory (the breaker's health, the fleet's
// reflections), and a flushed store costs latency, never truth.
// Configuration an operator puts (the price sheet, the tunables) is the
// catalog's (catalog.Config). The one exception is a bundle's key-value
// scratch (KVKey, ctx.kv), documented to its authors as ephemeral: a
// bundle that needs a value to survive keeps it in its state. Every method
// takes now for TTL arithmetic.
type EphemeralStore interface {
	// AppendStream appends fields. A nil id means auto-generate; an explicit
	// id must be strictly greater than the stream's last id or the append is
	// rejected with CodeStreamID and nothing changes.
	AppendStream(ctx context.Context, key Key, id *StreamID, fields map[string]string, opts AppendOpts, now time.Time) (StreamID, error)
	// ReadStreams returns entries after each cursor, at most limit per key.
	// With block=true and nothing available it waits until an append lands on
	// any of the keys or ctx is done; a done ctx returns an empty result and
	// a nil error.
	ReadStreams(ctx context.Context, reads []StreamRead, limit int, block bool, now time.Time) ([]StreamBatch, error)
	StreamInfo(ctx context.Context, key Key, now time.Time) (StreamInfo, error)
	// StreamExpiry is when the stream at key expires (its last append's
	// TTL, counted from now); zero for a stream with no TTL and for none.
	// A read of its own, apart from StreamInfo, for the operator's read of
	// a session's streams: nothing on a tail's path calls it.
	StreamExpiry(ctx context.Context, key Key, now time.Time) (time.Time, error)

	HashSet(ctx context.Context, key Key, field, value string, ttl time.Duration, now time.Time) error
	HashGet(ctx context.Context, key Key, field string, now time.Time) (string, bool, error)
	HashGetAll(ctx context.Context, key Key, now time.Time) (map[string]string, error)
	HashDel(ctx context.Context, key Key, field string, now time.Time) error

	Set(ctx context.Context, key Key, value []byte, ttl time.Duration, now time.Time) error
	Get(ctx context.Context, key Key, now time.Time) ([]byte, bool, error)
	Del(ctx context.Context, key Key) error
}
