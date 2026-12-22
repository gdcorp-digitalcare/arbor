// Package ephemeraltest is the contract test suite for domain.EphemeralStore.
package ephemeraltest

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Factory builds a fresh, empty store for one test.
type Factory func(t *testing.T) domain.EphemeralStore

var t0 = time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC)

// T0 is the suite's clock origin.
func T0() time.Time { return t0 }

// Run executes the suite against stores built by f.
func Run(t *testing.T, f Factory) {
	t.Helper()
	for name, fn := range map[string]func(*testing.T, domain.EphemeralStore){
		"AutoIDsAndCursors":                testAutoIDs,
		"ExplicitIDsAreMonotonic":          testExplicitIDs,
		"MaxLenTrimsAndStreamInfo":         testMaxLen,
		"MultiStreamReadAndTail":           testMultiRead,
		"BlockingReadWakesOnAppend":        testBlocking,
		"BlockingReadStopsOnContext":       testBlockingCancel,
		"BlockingReadAcrossKeys":           testBlockingAcrossKeys,
		"BlockedReadersLeaveCommandsAlone": testBlockedReadersLeaveCommandsAlone,
		"StreamTTL":                        testStreamTTL,
		"ExpiredKeysAreForgottenUnread":    testExpiredUnread,
		"StreamExpiry":                     testStreamExpiry,
		"Hash":                             testHash,
		"KV":                               testKV,
		"DelRemovesAKeyOfAnyKind":          testDelAnyKind,
		"SessionsAreIsolated":              testIsolation,
	} {
		t.Run(name, func(t *testing.T) { fn(t, f(t)) })
	}
}

var ctx = context.Background()

func fields(kv ...string) map[string]string {
	m := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return m
}

func read1(t *testing.T, s domain.EphemeralStore, key domain.Key, after domain.StreamID, now time.Time) []domain.Entry {
	t.Helper()
	b, err := s.ReadStreams(ctx, []domain.StreamRead{{Key: key, After: after}}, 100, false, now)
	require.NoError(t, err)
	if len(b) == 0 {
		return nil
	}
	return b[0].Entries
}

func testAutoIDs(t *testing.T, s domain.EphemeralStore) {
	key := domain.DeltaStreamKey("s1", "a1")
	id1, err := s.AppendStream(ctx, key, nil, fields("text", "hel"), domain.AppendOpts{}, t0)
	require.NoError(t, err)
	id2, err := s.AppendStream(ctx, key, nil, fields("text", "lo"), domain.AppendOpts{}, t0)
	require.NoError(t, err)
	id3, err := s.AppendStream(ctx, key, nil, fields("text", "!"), domain.AppendOpts{}, t0.Add(time.Millisecond))
	require.NoError(t, err)
	assert.True(t, id1.Less(id2), "%s < %s", id1, id2)
	assert.True(t, id2.Less(id3))
	assert.Equal(t, t0.UnixMilli(), id1.Major, "auto ids are time-based")

	all := read1(t, s, key, domain.StreamID{}, t0)
	require.Len(t, all, 3)
	assert.Equal(t, "hel", all[0].Fields["text"])
	assert.Equal(t, id1, all[0].ID)

	after := read1(t, s, key, id1, t0)
	require.Len(t, after, 2, "cursor is exclusive")
	assert.Equal(t, id2, after[0].ID)

	assert.Empty(t, read1(t, s, key, id3, t0), "nothing after the last id")

	b, err := s.ReadStreams(ctx, []domain.StreamRead{{Key: key}}, 2, false, t0)
	require.NoError(t, err)
	assert.Len(t, b[0].Entries, 2, "limit applies per key")

	assert.Empty(t, read1(t, s, domain.DeltaStreamKey("s1", "nope"), domain.StreamID{}, t0), "missing stream reads as empty")
}

func testExplicitIDs(t *testing.T, s domain.EphemeralStore) {
	key := domain.OutboxStreamKey("s1", "a1")
	id := func(e, i int64) *domain.StreamID { return &domain.StreamID{Major: e, Minor: i} }

	got, err := s.AppendStream(ctx, key, id(7, 0), fields("kind", "reply"), domain.AppendOpts{}, t0)
	require.NoError(t, err)
	assert.Equal(t, domain.StreamID{Major: 7, Minor: 0}, got)
	_, err = s.AppendStream(ctx, key, id(7, 1), fields("kind", "status"), domain.AppendOpts{}, t0)
	require.NoError(t, err)

	_, err = s.AppendStream(ctx, key, id(7, 1), fields("kind", "dup"), domain.AppendOpts{}, t0)
	assert.True(t, domain.HasCode(err, domain.CodeStreamID), "equal id rejected: %v", err)
	assert.False(t, domain.IsRetryable(err))
	_, err = s.AppendStream(ctx, key, id(6, 9), fields("kind", "old"), domain.AppendOpts{}, t0)
	assert.True(t, domain.HasCode(err, domain.CodeStreamID), "lower id rejected: %v", err)

	all := read1(t, s, key, domain.StreamID{}, t0)
	require.Len(t, all, 2, "rejected appends wrote nothing")
	assert.Equal(t, "status", all[1].Fields["kind"])

	_, err = s.AppendStream(ctx, key, id(8, 0), fields("kind", "reply"), domain.AppendOpts{}, t0)
	require.NoError(t, err, "next epoch continues")
	_, err = s.AppendStream(ctx, key, nil, fields("kind", "auto"), domain.AppendOpts{}, t0.Add(time.Hour))
	require.NoError(t, err, "auto id after explicit ids is fine when time is ahead")
}

func testMaxLen(t *testing.T, s domain.EphemeralStore) {
	key := domain.DeltaStreamKey("s1", "a1")
	info, err := s.StreamInfo(ctx, key, t0)
	require.NoError(t, err)
	assert.Equal(t, 0, info.Length, "missing stream has zero length")

	var ids []domain.StreamID
	for i := 0; i < 5; i++ {
		id, err := s.AppendStream(ctx, key, nil, fields("i", string(rune('a'+i))), domain.AppendOpts{MaxLen: 3}, t0.Add(time.Duration(i)*time.Millisecond))
		require.NoError(t, err)
		ids = append(ids, id)
	}
	all := read1(t, s, key, domain.StreamID{}, t0)
	require.Len(t, all, 3, "trimmed to MaxLen")
	assert.Equal(t, "c", all[0].Fields["i"], "oldest entries dropped")

	info, err = s.StreamInfo(ctx, key, t0)
	require.NoError(t, err)
	assert.Equal(t, domain.StreamInfo{Length: 3, First: ids[2], Last: ids[4]}, info)

	assert.Len(t, read1(t, s, key, ids[0], t0), 3, "a cursor older than the window returns the whole window; the caller compares against StreamInfo.First to detect the gap")
}

func testMultiRead(t *testing.T, s domain.EphemeralStore) {
	outbox := domain.OutboxStreamKey("s1", "a1")
	deltas := domain.DeltaStreamKey("s1", "a1")
	_, err := s.AppendStream(ctx, outbox, &domain.StreamID{Major: 1, Minor: 0}, fields("kind", "reply"), domain.AppendOpts{}, t0)
	require.NoError(t, err)
	_, err = s.AppendStream(ctx, deltas, nil, fields("text", "old"), domain.AppendOpts{}, t0)
	require.NoError(t, err)

	b, err := s.ReadStreams(ctx, []domain.StreamRead{{Key: outbox}, {Key: deltas, Tail: true}}, 10, false, t0)
	require.NoError(t, err)
	require.Len(t, b, 1, "tail cursor on deltas yields nothing yet; empty batches are omitted")
	assert.Equal(t, outbox, b[0].Key)
	assert.Len(t, b[0].Entries, 1)

	_, err = s.AppendStream(ctx, deltas, nil, fields("text", "new"), domain.AppendOpts{}, t0.Add(time.Millisecond))
	require.NoError(t, err)
	b, err = s.ReadStreams(ctx, []domain.StreamRead{{Key: outbox, After: domain.StreamID{Major: 1}}, {Key: deltas, Tail: true}}, 10, false, t0.Add(time.Millisecond))
	require.NoError(t, err)
	assert.Empty(t, b, "outbox cursor is caught up; tail resolves at call time so 'new' is already old")

	b, err = s.ReadStreams(ctx, []domain.StreamRead{{Key: outbox, After: domain.StreamID{Major: 1}}, {Key: deltas}}, 10, false, t0.Add(time.Millisecond))
	require.NoError(t, err)
	require.Len(t, b, 1)
	assert.Equal(t, deltas, b[0].Key)
	assert.Len(t, b[0].Entries, 2)
}

// waiter is what a store under the suite may offer so a blocking read is
// known to wait before the append that must wake it (the memory store's
// Waiting). A store that does not is handed the append at once: the read
// returns it in either order, so the scenario holds, with its blocking path
// left to the order the two run in.
type waiter interface {
	Waiting(key domain.Key) <-chan struct{}
}

// Counter is what a store under the suite offers so a case can see whether
// it still holds a key without reading it: the number of keys it holds,
// whatever kind, those past their TTL that it has not yet dropped included
// (the memory store's KeyCount, the Redis stores' through their harness:
// the server's own keys). A store without one fails the case that needs it.
type Counter interface {
	KeyCount() (int, error)
}

// ExpiredKeysAreForgottenUnread: a key past its TTL is gone without anyone
// reading it, once the store is called again with a later now (K-85). The
// memory store keeps the promise by its own sweep; a Redis server by its own
// expiry (the harness carries the suite's now to it).
func testExpiredUnread(t *testing.T, s domain.EphemeralStore) {
	c, ok := s.(Counter)
	require.True(t, ok, "%T has no KeyCount: the case cannot see what the store holds", s)
	count := func() int {
		n, err := c.KeyCount()
		require.NoError(t, err)
		return n
	}
	stream := domain.OutboxStreamKey("s1", "a1")
	hash := domain.Key{Session: "s1", Name: "hash:board"}
	val := domain.ContextKey("s1", "a1")
	keep := domain.KVKey("s1", "a1")
	_, err := s.AppendStream(ctx, stream, nil, fields("t", "1"), domain.AppendOpts{TTL: time.Minute}, t0)
	require.NoError(t, err)
	require.NoError(t, s.HashSet(ctx, hash, "f", "v", time.Minute, t0))
	require.NoError(t, s.Set(ctx, val, []byte("x"), time.Minute, t0))
	require.NoError(t, s.Set(ctx, keep, []byte("y"), 0, t0))
	require.Equal(t, 4, count(), "all four are held")

	// nobody reads the three; unrelated calls come with a later now
	later := t0.Add(2 * time.Minute)
	other := domain.DeltaStreamKey("s2", "a2")
	for i := range 3 {
		_, err := s.AppendStream(ctx, other, nil, fields("t", fmt.Sprint(i)), domain.AppendOpts{TTL: time.Hour}, later)
		require.NoError(t, err)
	}
	assert.Equal(t, 2, count(), "the three keys past their TTL are gone unread; the key with none and the other stream remain")
	b, ok, err := s.Get(ctx, keep, later)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "y", string(b))
}

// guard bounds a wait on the store: a hang guard, never a pause.
const guard = 10 * time.Second

// blocked returns once a blocking read waits on key, when s can say so.
func blocked(t *testing.T, s domain.EphemeralStore, key domain.Key) {
	t.Helper()
	w, ok := s.(waiter)
	if !ok {
		return
	}
	select {
	case <-w.Waiting(key):
	case <-time.After(guard):
		t.Fatalf("no blocking read waited on %s", key)
	}
}

type readResult struct {
	b   []domain.StreamBatch
	err error
}

// readBlocking starts a blocking read; its result arrives on the channel.
func readBlocking(ctx context.Context, s domain.EphemeralStore, reads []domain.StreamRead, limit int) <-chan readResult {
	out := make(chan readResult, 1)
	go func() {
		b, err := s.ReadStreams(ctx, reads, limit, true, t0)
		out <- readResult{b, err}
	}()
	return out
}

// awaitRead is the blocking read's result: it woke, or the guard fails the
// test (a read that wakes only at its deadline never returns here).
func awaitRead(t *testing.T, ch <-chan readResult, what string) readResult {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(guard):
		t.Fatalf("%s: the blocking read never returned", what)
		return readResult{}
	}
}

// A blocking read wakes on an append made while it waits, not on a
// deadline: its context has none.
func testBlocking(t *testing.T, s domain.EphemeralStore) {
	key := domain.OutboxStreamKey("s1", "a1")
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	got := readBlocking(rctx, s, []domain.StreamRead{{Key: key}}, 10)
	blocked(t, s, key)
	_, err := s.AppendStream(ctx, key, &domain.StreamID{Major: 3, Minor: 0}, fields("kind", "reply"), domain.AppendOpts{}, t0)
	require.NoError(t, err)
	r := awaitRead(t, got, "woke on append")
	require.NoError(t, r.err)
	require.Len(t, r.b, 1)
	assert.Equal(t, "reply", r.b[0].Entries[0].Fields["kind"])
}

// testBlockingAcrossKeys is the SSE pattern: one blocking read over two keys,
// repeated, with appends alternating between the keys. Each read must wake
// on whichever key changed, and a wake on one key must not poison a later
// append on the other.
func testBlockingAcrossKeys(t *testing.T, s domain.EphemeralStore) {
	outbox := domain.OutboxStreamKey("s1", "a1")
	deltas := domain.DeltaStreamKey("s1", "a1")
	reads := []domain.StreamRead{{Key: outbox}, {Key: deltas, Tail: true}}

	// wakeOn starts the read, appends to key once it waits, and checks
	// that the read woke with that one entry
	wakeOn := func(key domain.Key, id *domain.StreamID, f map[string]string, now time.Time, field, want string) {
		t.Helper()
		rctx, cancel := context.WithCancel(ctx)
		defer cancel()
		got := readBlocking(rctx, s, reads, 100)
		blocked(t, s, key)
		_, err := s.AppendStream(ctx, key, id, f, domain.AppendOpts{}, now)
		require.NoError(t, err)
		r := awaitRead(t, got, fmt.Sprintf("woke on %v", key))
		require.NoError(t, r.err)
		require.Len(t, r.b, 1)
		assert.Equal(t, key, r.b[0].Key)
		require.Len(t, r.b[0].Entries, 1)
		assert.Equal(t, want, r.b[0].Entries[0].Fields[field])
	}

	wakeOn(deltas, nil, fields("text", "a"), t0, "text", "a")
	wakeOn(outbox, &domain.StreamID{Major: 1, Minor: 0}, fields("kind", "reply"), t0, "kind", "reply")

	// Once more on the key that held the stale waiter.
	reads[0].After = domain.StreamID{Major: 1, Minor: 0}
	wakeOn(deltas, nil, fields("text", "b"), t0.Add(time.Millisecond), "text", "b")
}

// A blocking read whose context ends returns nothing, and no error.
func testBlockingCancel(t *testing.T, s domain.EphemeralStore) {
	key := domain.OutboxStreamKey("s1", "a1")
	rctx, cancel := context.WithCancel(ctx)
	got := readBlocking(rctx, s, []domain.StreamRead{{Key: key}}, 10)
	blocked(t, s, key)
	cancel()
	r := awaitRead(t, got, "stopped on its context")
	require.NoError(t, r.err, "a done context is not an error")
	assert.Empty(t, r.b)
}

func testStreamTTL(t *testing.T, s domain.EphemeralStore) {
	key := domain.DeltaStreamKey("s1", "a1")
	_, err := s.AppendStream(ctx, key, nil, fields("t", "1"), domain.AppendOpts{TTL: time.Minute}, t0)
	require.NoError(t, err)
	assert.Len(t, read1(t, s, key, domain.StreamID{}, t0.Add(59*time.Second)), 1)
	_, err = s.AppendStream(ctx, key, nil, fields("t", "2"), domain.AppendOpts{TTL: time.Minute}, t0.Add(59*time.Second))
	require.NoError(t, err)
	assert.Len(t, read1(t, s, key, domain.StreamID{}, t0.Add(90*time.Second)), 2, "append refreshes TTL")
	assert.Empty(t, read1(t, s, key, domain.StreamID{}, t0.Add(3*time.Minute)), "expired")
	info, err := s.StreamInfo(ctx, key, t0.Add(3*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, 0, info.Length)
}

// StreamExpiry is when a stream expires (its last append's TTL, counted
// from the now it is handed), zero for a stream with no TTL and for none.
func testStreamExpiry(t *testing.T, s domain.EphemeralStore) {
	at := func(pos int64) *domain.StreamID { id := domain.StreamEntryID(pos); return &id }
	key := domain.OutboxStreamKey("s1", "a1")
	exp, err := s.StreamExpiry(ctx, key, t0)
	require.NoError(t, err)
	assert.True(t, exp.IsZero(), "no stream: no expiry")

	_, err = s.AppendStream(ctx, key, at(1), fields("t", "1"), domain.AppendOpts{TTL: time.Minute}, t0)
	require.NoError(t, err)
	exp, err = s.StreamExpiry(ctx, key, t0.Add(30*time.Second))
	require.NoError(t, err)
	assert.WithinDuration(t, t0.Add(time.Minute), exp, time.Second, "the append's TTL, counted from its now")
	_, err = s.AppendStream(ctx, key, at(2), fields("t", "2"), domain.AppendOpts{TTL: time.Minute}, t0.Add(30*time.Second))
	require.NoError(t, err)
	exp, err = s.StreamExpiry(ctx, key, t0.Add(30*time.Second))
	require.NoError(t, err)
	assert.WithinDuration(t, t0.Add(90*time.Second), exp, time.Second, "an append refreshes it")

	forever := domain.OutboxStreamKey("s1", "a2")
	_, err = s.AppendStream(ctx, forever, at(1), fields("t", "1"), domain.AppendOpts{}, t0)
	require.NoError(t, err)
	exp, err = s.StreamExpiry(ctx, forever, t0)
	require.NoError(t, err)
	assert.True(t, exp.IsZero(), "no TTL: no expiry")
}

func testHash(t *testing.T, s domain.EphemeralStore) {
	key := domain.Key{Session: "s1", Name: "hash:board"}
	_, ok, err := s.HashGet(ctx, key, "strategy", t0)
	require.NoError(t, err)
	assert.False(t, ok)

	require.NoError(t, s.HashSet(ctx, key, "strategy", "be nice", time.Hour, t0))
	require.NoError(t, s.HashSet(ctx, key, "mood", "tense", time.Hour, t0))
	v, ok, err := s.HashGet(ctx, key, "strategy", t0)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "be nice", v)
	all, err := s.HashGetAll(ctx, key, t0)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"strategy": "be nice", "mood": "tense"}, all)

	require.NoError(t, s.HashDel(ctx, key, "mood", t0))
	all, err = s.HashGetAll(ctx, key, t0)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"strategy": "be nice"}, all)

	_, ok, err = s.HashGet(ctx, key, "strategy", t0.Add(2*time.Hour))
	require.NoError(t, err)
	assert.False(t, ok, "whole hash expires")
	all, err = s.HashGetAll(ctx, key, t0.Add(2*time.Hour))
	require.NoError(t, err)
	assert.Empty(t, all)
}

func testKV(t *testing.T, s domain.EphemeralStore) {
	key := domain.ContextKey("s1", "a1")
	_, ok, err := s.Get(ctx, key, t0)
	require.NoError(t, err)
	assert.False(t, ok)

	require.NoError(t, s.Set(ctx, key, []byte(`{"window":[]}`), 5*time.Second, t0))
	v, ok, err := s.Get(ctx, key, t0.Add(4*time.Second))
	require.NoError(t, err)
	assert.True(t, ok)
	assert.JSONEq(t, `{"window":[]}`, string(v))
	_, ok, err = s.Get(ctx, key, t0.Add(5*time.Second))
	require.NoError(t, err)
	assert.False(t, ok, "expires at exactly now+ttl")

	require.NoError(t, s.Set(ctx, key, []byte("x"), 0, t0))
	_, ok, err = s.Get(ctx, key, t0.Add(1000*time.Hour))
	require.NoError(t, err)
	assert.True(t, ok, "ttl 0 means no expiry")
	require.NoError(t, s.Del(ctx, key))
	_, ok, err = s.Get(ctx, key, t0)
	require.NoError(t, err)
	assert.False(t, ok)
}

// Del removes a key whatever it holds, as Redis DEL does: a flushed
// hash is gone, not just a flushed value.
func testDelAnyKind(t *testing.T, s domain.EphemeralStore) {
	board := domain.Key{Session: "s1", Name: "hash:board"}
	require.NoError(t, s.HashSet(ctx, board, "tone", "calm", 0, t0))
	require.NoError(t, s.Del(ctx, board))
	all, err := s.HashGetAll(ctx, board, t0)
	require.NoError(t, err)
	assert.Empty(t, all, "a hash")
	deltas := domain.DeltaStreamKey("s1", "a1")
	_, err = s.AppendStream(ctx, deltas, nil, fields("t", "x"), domain.AppendOpts{}, t0)
	require.NoError(t, err)
	require.NoError(t, s.Del(ctx, deltas))
	assert.Empty(t, read1(t, s, deltas, domain.StreamID{}, t0), "a stream")
	require.NoError(t, s.Del(ctx, domain.KVKey("s1", "nope")), "a missing key is no error")
}

func testIsolation(t *testing.T, s domain.EphemeralStore) {
	k1 := domain.Key{Session: "s1", Name: "hash:board"}
	k2 := domain.Key{Session: "s2", Name: "hash:board"}
	require.NoError(t, s.HashSet(ctx, k1, "a", "1", 0, t0))
	_, ok, err := s.HashGet(ctx, k2, "a", t0)
	require.NoError(t, err)
	assert.False(t, ok, "same name in another session is a different key")

	_, err = s.AppendStream(ctx, domain.OutboxStreamKey("s1", "a1"), &domain.StreamID{Major: 5}, fields("k", "v"), domain.AppendOpts{}, t0)
	require.NoError(t, err)
	_, err = s.AppendStream(ctx, domain.OutboxStreamKey("s2", "a1"), &domain.StreamID{Major: 1}, fields("k", "v"), domain.AppendOpts{}, t0)
	require.NoError(t, err, "explicit id ordering is per stream")
}

// BlockedReaders is how many blocking reads the case below parks at once.
// A store with a pool of connections must serve its commands while this
// many readers wait, so a real store's harness sets its commands' pool
// below it (store/redis's tests: two) and its readers' pool at or above it.
const BlockedReaders = 8

// readersWaiter is what a store (or its harness) may offer so the case
// knows every reader is parked before it goes on: the returned channel is
// closed once a blocking read waits on each of keys. A store that offers
// none is handed the commands at once: each reader returns its entry in
// either order, so the case's claims hold, with the parked state left to
// the order things run in (the Redis-on-miniredis harness, whose
// server cannot say how many clients are blocked, is such a store).
type readersWaiter interface {
	ReadersWaiting(keys []domain.Key) <-chan struct{}
}

// Blocking reads never keep a command from being served: with
// BlockedReaders readers parked on streams that have nothing new, an append
// to another stream, a value write and its read, and a hash write all
// succeed, and each reader then receives the entry appended to its own
// stream and no other. Nothing is slept on and no duration is asserted: a
// command that never got a connection fails the case by the store's own
// error or by the guard.
func testBlockedReadersLeaveCommandsAlone(t *testing.T, s domain.EphemeralStore) {
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	keys := make([]domain.Key, BlockedReaders)
	got := make([]<-chan readResult, BlockedReaders)
	for i := range keys {
		keys[i] = domain.OutboxStreamKey("s-readers", fmt.Sprintf("a%d", i))
		got[i] = readBlocking(rctx, s, []domain.StreamRead{{Key: keys[i]}}, 10)
	}
	if w, ok := s.(readersWaiter); ok {
		select {
		case <-w.ReadersWaiting(keys):
		case <-time.After(guard):
			t.Fatalf("not every one of the %d blocking reads waited", BlockedReaders)
		}
	}

	other := domain.OutboxStreamKey("s-readers", "other")
	_, err := s.AppendStream(ctx, other, nil, fields("kind", "elsewhere"), domain.AppendOpts{}, t0)
	require.NoError(t, err, "an append to another stream while the readers wait")
	kv := domain.KVKey("s-readers", "kv")
	require.NoError(t, s.Set(ctx, kv, []byte("v"), 0, t0))
	v, ok, err := s.Get(ctx, kv, t0)
	require.NoError(t, err, "a get while the readers wait")
	require.True(t, ok)
	assert.Equal(t, "v", string(v))
	hash := domain.Key{Session: "s-readers", Name: "hash:board"}
	require.NoError(t, s.HashSet(ctx, hash, "k", "v", 0, t0))
	hv, ok, err := s.HashGet(ctx, hash, "k", t0)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "v", hv)
	for i, ch := range got {
		select {
		case r := <-ch:
			t.Fatalf("reader %d returned before its stream had an entry: %+v", i, r)
		default:
		}
	}

	for i, k := range keys {
		_, err := s.AppendStream(ctx, k, nil, fields("kind", fmt.Sprintf("for-%d", i)), domain.AppendOpts{}, t0)
		require.NoError(t, err)
	}
	for i, ch := range got {
		r := awaitRead(t, ch, fmt.Sprintf("reader %d", i))
		require.NoError(t, r.err, "reader %d", i)
		require.Len(t, r.b, 1, "reader %d", i)
		assert.Equal(t, keys[i], r.b[0].Key)
		require.Len(t, r.b[0].Entries, 1)
		assert.Equal(t, fmt.Sprintf("for-%d", i), r.b[0].Entries[0].Fields["kind"], "each reader gets the entry of ITS stream")
	}
}
