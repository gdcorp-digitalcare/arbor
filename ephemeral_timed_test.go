package arbor

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/ephemeraltest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/telemetry"
)

// recorder counts observations by operation; a duration's value is never
// asserted (a test node's are the wall's).
type recorder struct {
	mu  sync.Mutex
	ops map[string]int
}

func (r *recorder) EphemeralCall(_ context.Context, op string, took time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ops == nil {
		r.ops = map[string]int{}
	}
	r.ops[op]++
	if took < 0 {
		r.ops["negative"]++
	}
}

func (r *recorder) counts() map[string]int {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]int{}
	for k, v := range r.ops {
		out[k] = v
	}
	return out
}

// timedReaders hands the suite the memory store's tell of when every
// blocking reader waits, through the wrapper.
type timedReaders struct {
	*timedEphemeral
	mem *memory.EphemeralStore
}

func (p timedReaders) ReadersWaiting(keys []domain.Key) <-chan struct{} {
	done := make(chan struct{})
	waits := make([]<-chan struct{}, len(keys))
	for i, k := range keys {
		waits[i] = p.Waiting(k)
	}
	go func() {
		for _, w := range waits {
			<-w
		}
		close(done)
	}()
	return done
}

// The ephemeral contract suite runs through the wrapper over the memory
// store: timing changes no answer.
func TestTimedEphemeral_Contract(t *testing.T) {
	ephemeraltest.Run(t, func(t *testing.T) domain.EphemeralStore {
		mem := memory.NewEphemeralStore()
		return timedReaders{timedEphemeral: newTimedEphemeral(mem, &recorder{}, nil), mem: mem}
	})
}

func TestTimedEphemeral_Faults(t *testing.T) {
	ephemeraltest.RunFaults(t, func(t *testing.T) (domain.EphemeralStore, func(bool)) {
		mem := memory.NewEphemeralStore()
		return newTimedEphemeral(mem, &recorder{}, nil), mem.Unavailable
	})
}

// Each of the interface's eleven methods records exactly one observation
// under its own operation, and none under another.
func TestTimedEphemeral_EachOperationRecordsOneUnderItsOwnName(t *testing.T) {
	ctx := context.Background()
	now := ephemeraltest.T0()
	key := domain.KVKey("s1", "a1")
	stream := domain.OutboxStreamKey("s1", "a1")
	calls := map[string]func(s domain.EphemeralStore){
		"append_stream": func(s domain.EphemeralStore) {
			_, err := s.AppendStream(ctx, stream, nil, map[string]string{"k": "v"}, domain.AppendOpts{}, now)
			require.NoError(t, err)
		},
		"read_streams": func(s domain.EphemeralStore) {
			_, err := s.ReadStreams(ctx, []domain.StreamRead{{Key: stream}}, 10, false, now)
			require.NoError(t, err)
		},
		"stream_info":   func(s domain.EphemeralStore) { _, err := s.StreamInfo(ctx, stream, now); require.NoError(t, err) },
		"stream_expiry": func(s domain.EphemeralStore) { _, err := s.StreamExpiry(ctx, stream, now); require.NoError(t, err) },
		"hash_set":      func(s domain.EphemeralStore) { require.NoError(t, s.HashSet(ctx, key, "f", "v", 0, now)) },
		"hash_get":      func(s domain.EphemeralStore) { _, _, err := s.HashGet(ctx, key, "f", now); require.NoError(t, err) },
		"hash_get_all":  func(s domain.EphemeralStore) { _, err := s.HashGetAll(ctx, key, now); require.NoError(t, err) },
		"hash_del":      func(s domain.EphemeralStore) { require.NoError(t, s.HashDel(ctx, key, "f", now)) },
		"set":           func(s domain.EphemeralStore) { require.NoError(t, s.Set(ctx, key, []byte("x"), 0, now)) },
		"get":           func(s domain.EphemeralStore) { _, _, err := s.Get(ctx, key, now); require.NoError(t, err) },
		"del":           func(s domain.EphemeralStore) { require.NoError(t, s.Del(ctx, key)) },
	}
	ops := telemetry.EphemeralOps()
	require.Len(t, ops, 11, "one per method of domain.EphemeralStore")
	require.Len(t, calls, len(ops))
	for _, op := range ops {
		call, ok := calls[op]
		require.True(t, ok, "a call for %s", op)
		t.Run(op, func(t *testing.T) {
			rec := &recorder{}
			call(newTimedEphemeral(memory.NewEphemeralStore(), rec, nil))
			assert.Equal(t, map[string]int{op: 1}, rec.counts())
		})
	}
}

// A failed call is recorded as well.
func TestTimedEphemeral_AFailedCallIsRecorded(t *testing.T) {
	mem := memory.NewEphemeralStore()
	rec := &recorder{}
	s := newTimedEphemeral(mem, rec, nil)
	mem.FailNext("HashSet", nil)
	err := s.HashSet(context.Background(), domain.KVKey("s1", "a1"), "f", "v", 0, ephemeraltest.T0())
	require.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	assert.Equal(t, map[string]int{"hash_set": 1}, rec.counts())
}

// A blocking read is the caller's wait and records nothing; the same read
// without blocking is read_streams.
func TestTimedEphemeral_ABlockingReadIsNotRecorded(t *testing.T) {
	ctx := context.Background()
	mem := memory.NewEphemeralStore()
	rec := &recorder{}
	s := newTimedEphemeral(mem, rec, nil)
	stream := domain.OutboxStreamKey("s1", "a1")
	now := ephemeraltest.T0()
	_, err := mem.AppendStream(ctx, stream, nil, map[string]string{"k": "v"}, domain.AppendOpts{}, now)
	require.NoError(t, err)

	got, err := s.ReadStreams(ctx, []domain.StreamRead{{Key: stream}}, 10, true, now)
	require.NoError(t, err)
	require.NotEmpty(t, got, "an entry is there: the blocking read returns at once")
	assert.Empty(t, rec.counts(), "a blocking read records nothing")

	_, err = s.ReadStreams(ctx, []domain.StreamRead{{Key: stream}}, 10, false, now)
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"read_streams": 1}, rec.counts())
}

// A nil recorder (the node's instruments absent) times nothing and breaks
// nothing.
func TestTimedEphemeral_ANilMetricsIsSafe(t *testing.T) {
	var m *telemetry.Metrics
	s := newTimedEphemeral(memory.NewEphemeralStore(), m, nil)
	require.NoError(t, s.Set(context.Background(), domain.KVKey("s1", "a1"), []byte("x"), 0, ephemeraltest.T0()))
}
