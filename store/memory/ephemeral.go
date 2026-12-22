package memory

import (
	"container/heap"
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
)

// EphemeralStore is the in-memory domain.EphemeralStore. TTLs are evaluated
// against the now each call passes, so tests drive expiry with a synthetic
// clock. A key past its TTL is dropped when it is read or deleted, and also
// by the bounded sweep every call with a now makes first (sweep), so a key
// nobody reads again is still forgotten, as a Redis server forgets it (K-85).
type EphemeralStore struct {
	mu      sync.Mutex
	streams map[domain.Key]*stream
	hashes  map[domain.Key]*hash
	values  map[domain.Key]*value
	waiters map[domain.Key][]chan struct{}
	// expiries is the index of the keys that have a TTL, ordered by the
	// instant each is due (sweep); seq numbers the keys' objects so an
	// entry of a key since deleted or replaced is told from a live one.
	expiries expiryHeap
	seq      uint64
	// watchers are closed when a blocking ReadStreams next waits on their
	// key (Waiting)
	watchers map[domain.Key][]chan struct{}

	// Fault injection (tests): down fails every call; faults are armed
	// one-shot failures by method name (FailNext).
	down   bool
	faults []ephemeralFault
	// refusing, when set, is the class of the server's refusal every call
	// answers (Refusing)
	refusing string
}

// Unavailable makes every call fail as a real store's does when the server
// is unreachable (domain.Unavailable, retryable) and change nothing, until
// called again with false. What was stored before is still there after: the
// failure mode of a Redis/MemoryDB outage or failover, for tests of what
// callers do without the ephemeral edge (model.md §8 "Ephemeral store
// down"). A ReadStreams already blocked keeps waiting.
func (s *EphemeralStore) Unavailable(down bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.down = down
}

// Refusing makes every call fail as a Redis server's own refusal of it does,
// the answer the store gets back when the server is up and will not do what
// was asked until the call or the configuration changes (a key of the wrong
// kind, keys of two slots, a user with no permission): internal.store, not
// retryable, the class in the error's details, and nothing changed. Unlike
// Unavailable it is not an outage: a caller that retries it retries for
// ever. class is the reply's word ("WRONGTYPE", "CROSSSLOT", "NOPERM", ...);
// "" lifts it.
func (s *EphemeralStore) Refusing(class string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refusing = class
}

// Refuse is FailNext with a server's refusal of class (see Refusing): the
// next call of op fails as one.
func (s *EphemeralStore) Refuse(op, class string) { s.FailNext(op, errEphemeralRefused(op, class)) }

// errEphemeralRefused is a server's refusal as the Redis store reports it
// (store/redis wrap: code internal.store, not retryable, the reply's word in
// the details); this store cannot import that one, so the shape is spelled
// out here and the shared suite (ephemeraltest.RunRefusals) holds both to it.
func errEphemeralRefused(op, class string) error {
	return &domain.Error{Code: "internal.store", Reason: "ephemeral store: the server replied " + class + ": " + op + " (injected)",
		Details: []domain.Detail{domain.FieldDetail("reply", strings.ToLower(class), class+" (injected)")}}
}

// Size is what the store holds right now: the number of keys (streams,
// hashes and values) and an approximate byte count (a stream's entries' ids,
// field names and values; a hash's fields and values; a value's data; each
// key's name). It reports what is held and evaluates no expiry, so a key
// past its TTL that nothing has dropped yet is counted: that is the figure
// K-85 measures.
func (s *EphemeralStore) Size() (keys int, bytes int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, st := range s.streams {
		keys++
		bytes += int64(len(k.Session) + len(k.Name))
		for _, e := range st.entries {
			bytes += int64(len(e.ID.String()))
			for f, v := range e.Fields {
				bytes += int64(len(f) + len(v))
			}
		}
	}
	for k, h := range s.hashes {
		keys++
		bytes += int64(len(k.Session) + len(k.Name))
		for f, v := range h.fields {
			bytes += int64(len(f) + len(v))
		}
	}
	for k, v := range s.values {
		keys++
		bytes += int64(len(k.Session) + len(k.Name) + len(v.data))
	}
	return keys, bytes
}

// KeyCount is Size's keys, the probe the contract suite reads
// (ephemeraltest.Counter).
func (s *EphemeralStore) KeyCount() (int, error) {
	keys, _ := s.Size()
	return keys, nil
}

// Waiting returns a channel closed once a blocking ReadStreams waits on key
// (at once if one already does), so a test makes the append that must wake
// a read after the read blocks, never after a pause (ephemeraltest).
func (s *EphemeralStore) Waiting(key domain.Key) <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	ch := make(chan struct{})
	if len(s.waiters[key]) > 0 {
		close(ch)
		return ch
	}
	if s.watchers == nil {
		s.watchers = map[domain.Key][]chan struct{}{}
	}
	s.watchers[key] = append(s.watchers[key], ch)
	return ch
}

// FailNext makes the next call of the named method (its Go name:
// "AppendStream", "ReadStreams", "StreamInfo", "HashSet", "HashGet",
// "HashGetAll", "HashDel", "Set", "Get", "Del") fail with err, changing
// nothing. A nil err is the store's unavailable error. One shot; several
// may be armed and each call spends at most one, the earliest that
// matches.
func (s *EphemeralStore) FailNext(op string, err error) { s.FailWhen(op, nil, err) }

// FailWhen is FailNext for the first call of op whose key match accepts
// (nil: any key; ReadStreams matches on any of its keys), so a test can
// fail one agent's scratch write without failing the node's reflection.
func (s *EphemeralStore) FailWhen(op string, match func(domain.Key) bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		err = errEphemeralDown(op)
	}
	s.faults = append(s.faults, ephemeralFault{op: op, match: match, err: err})
}

type ephemeralFault struct {
	op    string
	match func(domain.Key) bool
	err   error
}

func (f ephemeralFault) matches(keys []domain.Key) bool {
	if f.match == nil {
		return true
	}
	for _, k := range keys {
		if f.match(k) {
			return true
		}
	}
	return false
}

func errEphemeralDown(op string) error {
	return domain.Unavailable("ephemeral store unavailable: "+op+" (injected)", nil)
}

// fault is the injected failure for a call of op on keys, if any; caller
// holds the lock.
func (s *EphemeralStore) fault(op string, keys ...domain.Key) error {
	for i, f := range s.faults {
		if f.op != op || !f.matches(keys) {
			continue
		}
		s.faults = append(s.faults[:i:i], s.faults[i+1:]...)
		return f.err
	}
	if s.down {
		return errEphemeralDown(op)
	}
	if s.refusing != "" {
		return errEphemeralRefused(op, s.refusing)
	}
	return nil
}

// Each key's object carries the id it was made with and indexed, the
// instant of its entry in the expiry index (zero: none), beside expires, the
// instant it is due now.
type stream struct {
	entries []domain.Entry
	last    domain.StreamID // survives trimming so explicit ids stay monotonic
	expires time.Time       // zero = never
	id      uint64
	indexed time.Time
}

type hash struct {
	fields  map[string]string
	expires time.Time
	id      uint64
	indexed time.Time
}

type value struct {
	data    []byte
	expires time.Time
	id      uint64
	indexed time.Time
}

const (
	kindStream = iota
	kindHash
	kindValue
)

// expiryEntry is one line of the expiry index: the key (of the kind's map)
// due at an instant, for the object that had that id.
type expiryEntry struct {
	at   time.Time
	key  domain.Key
	kind int
	id   uint64
}

type expiryHeap []expiryEntry

func (h expiryHeap) Len() int           { return len(h) }
func (h expiryHeap) Less(i, j int) bool { return h[i].at.Before(h[j].at) }
func (h expiryHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *expiryHeap) Push(x any)        { *h = append(*h, x.(expiryEntry)) }
func (h *expiryHeap) Pop() any {
	old := *h
	e := old[len(old)-1]
	old[len(old)-1] = expiryEntry{}
	*h = old[:len(old)-1]
	return e
}

// sweepBudget is the most entries of the expiry index one call looks at.
const sweepBudget = 64

// track makes sure the index has an entry no later than expires for the
// object (id, indexed): none when it has no TTL, none when its entry is
// already due earlier (the sweep moves that entry to the later instant when
// it meets it), else a new one. Caller holds the lock.
func (s *EphemeralStore) track(key domain.Key, kind int, id uint64, expires time.Time, indexed *time.Time) {
	if expires.IsZero() || (!indexed.IsZero() && !expires.Before(*indexed)) {
		return
	}
	heap.Push(&s.expiries, expiryEntry{at: expires, key: key, kind: kind, id: id})
	*indexed = expires
}

// sweep drops the keys whose TTL has passed at now, which nobody has to read
// to find them: the node calls this store all the time, each call passing
// the clock it runs on, and each call that does spends this on the way in,
// so the store keeps its promise with no timer, no goroutine and no wall
// clock of its own. The work is bounded: a call looks at the index's due
// entries from the earliest, at most sweepBudget of them, and never walks
// the maps; a backlog is cleared by the calls that follow. An entry for a
// key since deleted or replaced is discarded, one for a key rewritten with a
// later TTL is moved to it. What Del does for a key (no signal to a reader
// waiting on it) the sweep does. Caller holds the lock.
func (s *EphemeralStore) sweep(now time.Time) {
	for range sweepBudget {
		if len(s.expiries) == 0 || s.expiries[0].at.After(now) {
			return
		}
		e := heap.Pop(&s.expiries).(expiryEntry)
		var expires time.Time
		var indexed *time.Time
		switch e.kind {
		case kindStream:
			if st := s.streams[e.key]; st != nil && st.id == e.id {
				expires, indexed = st.expires, &st.indexed
			}
		case kindHash:
			if h := s.hashes[e.key]; h != nil && h.id == e.id {
				expires, indexed = h.expires, &h.indexed
			}
		case kindValue:
			if v := s.values[e.key]; v != nil && v.id == e.id {
				expires, indexed = v.expires, &v.indexed
			}
		}
		if indexed == nil || !indexed.Equal(e.at) {
			continue // the key is gone, or a newer entry stands for it
		}
		switch {
		case expires.IsZero():
			*indexed = time.Time{} // its TTL was lifted
		case expired(expires, now):
			switch e.kind {
			case kindStream:
				delete(s.streams, e.key)
			case kindHash:
				delete(s.hashes, e.key)
			case kindValue:
				delete(s.values, e.key)
			}
		default: // rewritten with a later TTL since the entry was made
			heap.Push(&s.expiries, expiryEntry{at: expires, key: e.key, kind: e.kind, id: e.id})
			*indexed = expires
		}
	}
}

func (s *EphemeralStore) nextID() uint64 {
	s.seq++
	return s.seq
}

// NewEphemeralStore returns an empty store.
func NewEphemeralStore() *EphemeralStore {
	return &EphemeralStore{
		streams: map[domain.Key]*stream{},
		hashes:  map[domain.Key]*hash{},
		values:  map[domain.Key]*value{},
		waiters: map[domain.Key][]chan struct{}{},
	}
}

var _ domain.EphemeralStore = (*EphemeralStore)(nil)

func expired(at, now time.Time) bool { return !at.IsZero() && !at.After(now) }

func expiry(ttl time.Duration, now time.Time) time.Time {
	if ttl <= 0 {
		return time.Time{}
	}
	return now.Add(ttl)
}

// ---- streams --------------------------------------------------------------

// liveStream returns the stream, dropping it first if it has expired.
func (s *EphemeralStore) liveStream(key domain.Key, now time.Time) *stream {
	st, ok := s.streams[key]
	if !ok {
		return nil
	}
	if expired(st.expires, now) {
		delete(s.streams, key)
		return nil
	}
	return st
}

func (s *EphemeralStore) AppendStream(_ context.Context, key domain.Key, id *domain.StreamID, fields map[string]string, opts domain.AppendOpts, now time.Time) (domain.StreamID, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.fault("AppendStream", key); err != nil {
		return domain.StreamID{}, err
	}
	s.sweep(now)
	st := s.liveStream(key, now)
	if st == nil {
		st = &stream{id: s.nextID()}
		s.streams[key] = st
	}
	var next domain.StreamID
	if id != nil {
		if !st.last.Less(*id) {
			return domain.StreamID{}, domain.Conflict(domain.CodeStreamID,
				fmt.Sprintf("stream id %s is not greater than last id %s", id, st.last)).WithRetryable(false)
		}
		next = *id
	} else {
		next = domain.StreamID{Major: now.UnixMilli()}
		if !st.last.Less(next) {
			next = domain.StreamID{Major: st.last.Major, Minor: st.last.Minor + 1}
		}
	}
	f := make(map[string]string, len(fields))
	for k, v := range fields {
		f[k] = v
	}
	st.entries = append(st.entries, domain.Entry{ID: next, Fields: f})
	st.last = next
	if opts.MaxLen > 0 && len(st.entries) > opts.MaxLen {
		st.entries = append([]domain.Entry(nil), st.entries[len(st.entries)-opts.MaxLen:]...)
	}
	st.expires = expiry(opts.TTL, now)
	s.track(key, kindStream, st.id, st.expires, &st.indexed)
	// Signal, never close: one waiter may be registered under several keys
	// and be signalled by more than one append before it unregisters.
	for _, w := range s.waiters[key] {
		select {
		case w <- struct{}{}:
		default:
		}
	}
	delete(s.waiters, key)
	return next, nil
}

func (s *EphemeralStore) ReadStreams(ctx context.Context, reads []domain.StreamRead, limit int, block bool, now time.Time) ([]domain.StreamBatch, error) {
	s.mu.Lock()
	if err := s.fault("ReadStreams", readKeys(reads)...); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	s.sweep(now)
	// Resolve tail cursors once, at call time.
	cursors := make([]domain.StreamID, len(reads))
	for i, r := range reads {
		cursors[i] = r.After
		if r.Tail {
			if st := s.liveStream(r.Key, now); st != nil {
				cursors[i] = st.last
			}
		}
	}
	for {
		out := s.collect(reads, cursors, limit, now)
		if len(out) > 0 || !block {
			s.mu.Unlock()
			return out, nil
		}
		wake := make(chan struct{}, 1)
		for _, r := range reads {
			s.waiters[r.Key] = append(s.waiters[r.Key], wake)
			for _, w := range s.watchers[r.Key] {
				close(w)
			}
			delete(s.watchers, r.Key)
		}
		s.mu.Unlock()
		select {
		case <-wake:
			s.mu.Lock()
			// The append that woke us cleared its own key's waiters; drop
			// this channel from the other keys so a later append there does
			// not close it a second time.
			s.removeWaiter(reads, wake)
		case <-ctx.Done():
			s.mu.Lock()
			s.removeWaiter(reads, wake)
			s.mu.Unlock()
			return nil, nil
		}
	}
}

func (s *EphemeralStore) collect(reads []domain.StreamRead, cursors []domain.StreamID, limit int, now time.Time) []domain.StreamBatch {
	var out []domain.StreamBatch
	for i, r := range reads {
		st := s.liveStream(r.Key, now)
		if st == nil {
			continue
		}
		var es []domain.Entry
		for _, e := range st.entries {
			if cursors[i].Less(e.ID) {
				es = append(es, cloneEntry(e))
				if limit > 0 && len(es) >= limit {
					break
				}
			}
		}
		if len(es) > 0 {
			out = append(out, domain.StreamBatch{Key: r.Key, Entries: es})
		}
	}
	return out
}

func (s *EphemeralStore) removeWaiter(reads []domain.StreamRead, wake chan struct{}) {
	for _, r := range reads {
		ws := s.waiters[r.Key]
		for j, w := range ws {
			if w == wake {
				s.waiters[r.Key] = append(ws[:j], ws[j+1:]...)
				break
			}
		}
		if len(s.waiters[r.Key]) == 0 {
			delete(s.waiters, r.Key)
		}
	}
}

func (s *EphemeralStore) StreamInfo(_ context.Context, key domain.Key, now time.Time) (domain.StreamInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.fault("StreamInfo", key); err != nil {
		return domain.StreamInfo{}, err
	}
	s.sweep(now)
	st := s.liveStream(key, now)
	if st == nil || len(st.entries) == 0 {
		return domain.StreamInfo{}, nil
	}
	return domain.StreamInfo{Length: len(st.entries), First: st.entries[0].ID, Last: st.entries[len(st.entries)-1].ID}, nil
}

func (s *EphemeralStore) StreamExpiry(_ context.Context, key domain.Key, now time.Time) (time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.fault("StreamExpiry", key); err != nil {
		return time.Time{}, err
	}
	s.sweep(now)
	st := s.liveStream(key, now)
	if st == nil {
		return time.Time{}, nil
	}
	return st.expires, nil
}

// ---- hashes ---------------------------------------------------------------

func (s *EphemeralStore) liveHash(key domain.Key, now time.Time) *hash {
	h, ok := s.hashes[key]
	if !ok {
		return nil
	}
	if expired(h.expires, now) {
		delete(s.hashes, key)
		return nil
	}
	return h
}

func (s *EphemeralStore) HashSet(_ context.Context, key domain.Key, field, val string, ttl time.Duration, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.fault("HashSet", key); err != nil {
		return err
	}
	s.sweep(now)
	h := s.liveHash(key, now)
	if h == nil {
		h = &hash{fields: map[string]string{}, id: s.nextID()}
		s.hashes[key] = h
	}
	h.fields[field] = val
	h.expires = expiry(ttl, now)
	s.track(key, kindHash, h.id, h.expires, &h.indexed)
	return nil
}

func (s *EphemeralStore) HashGet(_ context.Context, key domain.Key, field string, now time.Time) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.fault("HashGet", key); err != nil {
		return "", false, err
	}
	s.sweep(now)
	h := s.liveHash(key, now)
	if h == nil {
		return "", false, nil
	}
	v, ok := h.fields[field]
	return v, ok, nil
}

func (s *EphemeralStore) HashGetAll(_ context.Context, key domain.Key, now time.Time) (map[string]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.fault("HashGetAll", key); err != nil {
		return nil, err
	}
	s.sweep(now)
	out := map[string]string{}
	if h := s.liveHash(key, now); h != nil {
		for k, v := range h.fields {
			out[k] = v
		}
	}
	return out, nil
}

func (s *EphemeralStore) HashDel(_ context.Context, key domain.Key, field string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.fault("HashDel", key); err != nil {
		return err
	}
	s.sweep(now)
	if h := s.liveHash(key, now); h != nil {
		delete(h.fields, field)
	}
	return nil
}

// ---- values ---------------------------------------------------------------

func (s *EphemeralStore) Set(_ context.Context, key domain.Key, data []byte, ttl time.Duration, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.fault("Set", key); err != nil {
		return err
	}
	s.sweep(now)
	v := s.values[key]
	if v == nil {
		v = &value{id: s.nextID()}
		s.values[key] = v
	}
	v.data, v.expires = append([]byte(nil), data...), expiry(ttl, now)
	s.track(key, kindValue, v.id, v.expires, &v.indexed)
	return nil
}

func (s *EphemeralStore) Get(_ context.Context, key domain.Key, now time.Time) ([]byte, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.fault("Get", key); err != nil {
		return nil, false, err
	}
	s.sweep(now)
	v, ok := s.values[key]
	if !ok {
		return nil, false, nil
	}
	if expired(v.expires, now) {
		delete(s.values, key)
		return nil, false, nil
	}
	return append([]byte(nil), v.data...), true, nil
}

// Del removes the key whatever it holds (a value, a hash, a stream), as
// Redis DEL does.
func (s *EphemeralStore) Del(_ context.Context, key domain.Key) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.fault("Del", key); err != nil {
		return err
	}
	delete(s.values, key)
	delete(s.hashes, key)
	delete(s.streams, key)
	return nil
}

func cloneEntry(e domain.Entry) domain.Entry {
	f := make(map[string]string, len(e.Fields))
	for k, v := range e.Fields {
		f[k] = v
	}
	return domain.Entry{ID: e.ID, Fields: f}
}

func readKeys(reads []domain.StreamRead) []domain.Key {
	out := make([]domain.Key, len(reads))
	for i, r := range reads {
		out[i] = r.Key
	}
	return out
}
