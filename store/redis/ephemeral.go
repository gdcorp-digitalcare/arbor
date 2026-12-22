package redis

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/storeerr"
	"github.com/loaapp/arbor/storeerr/rediserr"
)

// EphemeralStore implements domain.EphemeralStore on any Redis-compatible
// server, including MemoryDB in cluster mode: every key of a session carries
// the {session} hash tag so multi-key reads stay in one slot.
//
// TTLs are set relative to the server clock (PEXPIRE), so the now passed in
// is used only for auto stream ids. The contract suite drives a miniredis
// clock from that now to verify expiry semantics.
type EphemeralStore struct {
	rdb     goredis.UniversalClient
	readers goredis.UniversalClient
	prefix  string
}

// NewEphemeralStore wraps a client. prefix defaults to "arbor".
func NewEphemeralStore(rdb goredis.UniversalClient, prefix string) *EphemeralStore {
	if prefix == "" {
		prefix = "arbor"
	}
	return &EphemeralStore{rdb: rdb, readers: rdb, prefix: prefix}
}

// NewEphemeralStoreWithReaders is NewEphemeralStore with a second client,
// of a pool of its own, for the blocking reads. A blocking XREAD holds its
// connection for the whole of its slice; an open tail of the node reads in
// slices without end, so tails that outnumber a shared pool would leave no
// connection for a command (a turn's delta append, the pump's deliver, a
// breaker's get). With a pool of their own they wait for each other, never
// a command: ReadStreams with block true takes its connection from readers,
// every other call (a read with no block included: it returns at once) from
// commands. NewEphemeralStore is the one-client form, both being rdb.
func NewEphemeralStoreWithReaders(commands, readers goredis.UniversalClient, prefix string) *EphemeralStore {
	s := NewEphemeralStore(commands, prefix)
	s.readers = readers
	return s
}

// PoolName names one of the store's two connection pools.
type PoolName string

const (
	// PoolCommands is the pool every command but a blocking read uses.
	PoolCommands PoolName = "commands"
	// PoolReaders is the pool blocking reads use.
	PoolReaders PoolName = "readers"
)

// PoolStat is one pool's counters as go-redis keeps them (a cluster client's
// summed over its nodes).
type PoolStat struct {
	Pool PoolName
	// Size is the pool's configured size (a cluster client's: one a server
	// node), 0 for a client whose options are not known.
	Size  int
	Stats goredis.PoolStats
}

func poolSizeOf(c goredis.UniversalClient) int {
	switch c := c.(type) {
	case *goredis.Client:
		return c.Options().PoolSize
	case *goredis.ClusterClient:
		return c.Options().PoolSize
	}
	return 0
}

// PoolStats is the store's pools' counters now, the commands' first; a store
// built over one client has the commands' pool alone. Cheap and non-blocking
// (the clients' own atomic counters): the node reads it on its reflect tick.
func (s *EphemeralStore) PoolStats() []PoolStat {
	out := []PoolStat{{Pool: PoolCommands, Size: poolSizeOf(s.rdb), Stats: *s.rdb.PoolStats()}}
	if s.readers != s.rdb {
		out = append(out, PoolStat{Pool: PoolReaders, Size: poolSizeOf(s.readers), Stats: *s.readers.PoolStats()})
	}
	return out
}

var _ domain.EphemeralStore = (*EphemeralStore)(nil)

// blockSlice bounds each XREAD BLOCK so ctx cancellation is honored promptly.
const blockSlice = 250 * time.Millisecond

// blockGrace is how long past its BLOCK a slice's reply may take before the
// store gives the call up. go-redis reads the reply of a blocking command
// with a deadline of the command's block plus ten seconds (cmdTimeout), and
// a cancelled context does not interrupt the read, so a server that holds a
// reply (CLIENT PAUSE, a connection cut with its socket left open) would
// hold the call for 10.25 s. A slice runs under a context of its own with
// the deadline slice + grace, which a client built with ContextTimeoutEnabled
// (the node's is) turns into the read's deadline: the call ends at that
// deadline, as unavailable, and the client discards the connection (a read
// that timed out is a bad connection: it is closed and leaves the pool,
// which dials a new one for the next call). Two seconds is eight slices: a
// healthy server answers a blocked read at its block plus the round trip.
const blockGrace = 2 * time.Second

// BlockedReadBound is the longest a blocking read waits on a reply the
// server holds before it returns unavailable, with a client built with
// ContextTimeoutEnabled: one slice and its grace. A caller's cancel ends a
// read parked on a healthy server within one slice (blockSlice); on a server
// that holds the reply it ends at this bound.
const BlockedReadBound = blockSlice + blockGrace

// PhysicalKey is the Redis key for a domain key: "<prefix>:{<session>}:<name>".
func (s *EphemeralStore) PhysicalKey(k domain.Key) string {
	return fmt.Sprintf("%s:{%s}:%s", s.prefix, k.Session, k.Name)
}

// CodeStore is the code for a server's own refusal of a call, which the
// same call meets again until the call or the configuration changes
// (CROSSSLOT, WRONGTYPE, a script's error, NOAUTH, NOPERM, a redirect a
// single-node client cannot follow, ...): the caller cannot fix it by
// trying again. It is the
// code the Postgres store gives the driver's answer (internal.store).
const CodeStore = "internal.store"

// wrap says what a call made under ctx failed with, by the class
// storeerr's classifier gives it (rediserr.Classify), as every store does:
// a server that could not be reached, a call that could not be carried (a
// closed client, a done context, a timed-out or cut connection) and a
// server that said "not now" (LOADING, BUSY, CLUSTERDOWN, TRYAGAIN, ...)
// are unavailable and retryable (READONLY and OOM among them: a failover and
// a full server both pass with nobody changing the call or the
// configuration); the server's own answer to this call is internal.store,
// not retryable; either way the reply's word is in the details (the reply's
// text stays under the cause); anything else is a bug, internal.
func (s *EphemeralStore) wrap(ctx context.Context, op string, err error) error {
	if err == nil {
		return nil
	}
	if domain.As(err) != nil {
		return err
	}
	class, reply := rediserr.Classify(ctx, err)
	if class == storeerr.Unavailable && reply != nil && reply.Redirect() && !s.clustered() {
		// a cluster node sent a client that is not a cluster client elsewhere:
		// it will be sent again, and the map never heals
		class = storeerr.Driver
	}
	switch class {
	case storeerr.Unavailable:
		u := domain.Unavailable("redis "+op, err)
		if reply != nil {
			// the server answered, with a "not now" (LOADING, BUSY, a READONLY
			// during a failover, an OOM at maxmemory, ...): the word tells an
			// operator a full server or a replica from an outage
			u.Details = []domain.Detail{domain.FieldDetail("reply", strings.ToLower(reply.Word), "the server said not now")}
		}
		return u
	case storeerr.Driver:
		// the reply's word alone goes in the details, which reach a client in
		// the error's envelope; the server's sentence can name a key or a
		// user, and stays under the cause, for the log
		return &domain.Error{Code: CodeStore, Reason: "redis " + op + ": the server replied " + reply.Word,
			Details: []domain.Detail{domain.FieldDetail("reply", strings.ToLower(reply.Word), "the server refused the call")}, Cause: err}
	}
	return domain.Internal("redis "+op, err)
}

// clustered says the store's commands go through a cluster client, which
// follows a MOVED or ASK itself or reloads its map on one.
func (s *EphemeralStore) clustered() bool {
	_, ok := s.rdb.(*goredis.ClusterClient)
	return ok
}

// ---- streams --------------------------------------------------------------

func (s *EphemeralStore) AppendStream(ctx context.Context, key domain.Key, id *domain.StreamID, fields map[string]string, opts domain.AppendOpts, now time.Time) (domain.StreamID, error) {
	pk := s.PhysicalKey(key)
	args := &goredis.XAddArgs{Stream: pk, Values: toValues(fields)}
	if opts.MaxLen > 0 {
		args.MaxLen = int64(opts.MaxLen)
	}
	if id != nil {
		args.ID = id.String()
	} else {
		args.ID = fmt.Sprintf("%d-*", now.UnixMilli())
	}
	res, err := s.rdb.XAdd(ctx, args).Result()
	if err != nil && id == nil && isIDTooSmall(err) {
		// Synthetic or skewed now behind the stream's last id: continue from
		// the last id instead, as Redis does for "*".
		last, lerr := s.lastID(ctx, pk)
		if lerr != nil {
			return domain.StreamID{}, lerr
		}
		args.ID = domain.StreamID{Major: last.Major, Minor: last.Minor + 1}.String()
		res, err = s.rdb.XAdd(ctx, args).Result()
	}
	if err != nil {
		if isIDTooSmall(err) {
			return domain.StreamID{}, domain.Conflict(domain.CodeStreamID,
				fmt.Sprintf("stream id %s is not greater than the stream's last id", args.ID)).WithRetryable(false)
		}
		return domain.StreamID{}, s.wrap(ctx, "xadd", err)
	}
	if opts.TTL > 0 {
		if err := s.rdb.PExpire(ctx, pk, opts.TTL).Err(); err != nil {
			return domain.StreamID{}, s.wrap(ctx, "pexpire", err)
		}
	}
	return domain.ParseStreamID(res)
}

func isIDTooSmall(err error) bool {
	return err != nil && strings.Contains(err.Error(), "equal or smaller")
}

func (s *EphemeralStore) lastID(ctx context.Context, pk string) (domain.StreamID, error) {
	msgs, err := s.rdb.XRevRangeN(ctx, pk, "+", "-", 1).Result()
	if err != nil {
		return domain.StreamID{}, s.wrap(ctx, "xrevrange", err)
	}
	if len(msgs) == 0 {
		// Trimmed empty stream: XINFO carries the last generated id.
		info, err := s.rdb.XInfoStream(ctx, pk).Result()
		if err != nil {
			if strings.Contains(err.Error(), "no such key") {
				return domain.StreamID{}, nil
			}
			return domain.StreamID{}, s.wrap(ctx, "xinfo", err)
		}
		return domain.ParseStreamID(info.LastGeneratedID)
	}
	return domain.ParseStreamID(msgs[0].ID)
}

func (s *EphemeralStore) ReadStreams(ctx context.Context, reads []domain.StreamRead, limit int, block bool, _ time.Time) ([]domain.StreamBatch, error) {
	if len(reads) == 0 {
		return nil, nil
	}
	keys := make([]string, 0, len(reads))
	ids := make([]string, 0, len(reads))
	for _, r := range reads {
		pk := s.PhysicalKey(r.Key)
		cursor := r.After
		if r.Tail {
			last, err := s.lastID(ctx, pk)
			if err != nil {
				return nil, err
			}
			cursor = last
		}
		keys = append(keys, pk)
		ids = append(ids, cursor.String())
	}
	// Blocking reads use bounded BLOCK slices and re-check ctx between them:
	// go-redis does not interrupt a socket read on ctx cancellation unless
	// ContextTimeoutEnabled is set, and MemoryDB proxies prefer short blocks.
	var res []goredis.XStream
	// A blocking read holds a connection for each slice: it takes it from the
	// readers' pool. One with no block returns at once and stays on the
	// commands' pool, which it holds for no longer than any command.
	from := s.rdb
	if block {
		from = s.readers
	}
	for {
		args := &goredis.XReadArgs{Streams: append(append([]string(nil), keys...), ids...), Count: int64(limit)}
		call, cancel := ctx, context.CancelFunc(func() {})
		if block {
			args.Block = blockSlice
			call, cancel = context.WithTimeout(ctx, BlockedReadBound)
		} else {
			args.Block = -1 // no BLOCK clause
		}
		var err error
		res, err = from.XRead(call, args).Result()
		cancel()
		if err == nil {
			break
		}
		if ctx.Err() != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
			return nil, nil // the caller left, and the client said so
		}
		if !errors.Is(err, goredis.Nil) {
			// a slice the bound ended is the server not answering: unavailable
			return nil, s.wrap(ctx, "xread", err)
		}
		if !block {
			return nil, nil
		}
		select {
		case <-ctx.Done():
			return nil, nil
		default:
		}
	}
	var out []domain.StreamBatch
	for _, st := range res {
		if len(st.Messages) == 0 {
			continue
		}
		var key domain.Key
		for i, k := range keys {
			if k == st.Stream {
				key = reads[i].Key
			}
		}
		b := domain.StreamBatch{Key: key}
		for _, m := range st.Messages {
			id, err := domain.ParseStreamID(m.ID)
			if err != nil {
				return nil, err
			}
			b.Entries = append(b.Entries, domain.Entry{ID: id, Fields: toFields(m.Values)})
		}
		out = append(out, b)
	}
	return out, nil
}

func (s *EphemeralStore) StreamInfo(ctx context.Context, key domain.Key, _ time.Time) (domain.StreamInfo, error) {
	pk := s.PhysicalKey(key)
	n, err := s.rdb.XLen(ctx, pk).Result()
	if err != nil {
		return domain.StreamInfo{}, s.wrap(ctx, "xlen", err)
	}
	if n == 0 {
		return domain.StreamInfo{}, nil
	}
	first, err := s.rdb.XRangeN(ctx, pk, "-", "+", 1).Result()
	if err != nil {
		return domain.StreamInfo{}, s.wrap(ctx, "xrange", err)
	}
	last, err := s.rdb.XRevRangeN(ctx, pk, "+", "-", 1).Result()
	if err != nil {
		return domain.StreamInfo{}, s.wrap(ctx, "xrevrange", err)
	}
	if len(first) == 0 || len(last) == 0 {
		return domain.StreamInfo{}, nil
	}
	f, err := domain.ParseStreamID(first[0].ID)
	if err != nil {
		return domain.StreamInfo{}, err
	}
	l, err := domain.ParseStreamID(last[0].ID)
	if err != nil {
		return domain.StreamInfo{}, err
	}
	return domain.StreamInfo{Length: int(n), First: f, Last: l}, nil
}

// StreamExpiry is now plus the key's remaining TTL (PTTL answers -1 for a
// key with no TTL and -2 for none: zero either way).
func (s *EphemeralStore) StreamExpiry(ctx context.Context, key domain.Key, now time.Time) (time.Time, error) {
	ttl, err := s.rdb.PTTL(ctx, s.PhysicalKey(key)).Result()
	if err != nil {
		return time.Time{}, s.wrap(ctx, "pttl", err)
	}
	if ttl <= 0 {
		return time.Time{}, nil
	}
	return now.Add(ttl), nil
}

// ---- hashes ---------------------------------------------------------------

// hashSetScript writes one field and, when the ttl is positive, the key's
// expiry, as one command: the fields and the expiry land together or not at
// all, and the call has one reply. The key is passed in KEYS (a cluster
// routes by it), never built here.
//
// It is not a MULTI/EXEC pipeline: when a server answers MULTI with an error
// (LOADING after a restart or a failover), go-redis 9.22.0
// (txPipelineReadQueued) returns without reading the replies still coming
// and keeps the connection, so the next command on it reads another
// command's reply. A script is one command with one reply.
var hashSetScript = goredis.NewScript(`
redis.call('HSET', KEYS[1], ARGV[1], ARGV[2])
local ttl = tonumber(ARGV[3])
if ttl > 0 then
  redis.call('PEXPIRE', KEYS[1], ttl)
end
return 1
`)

func (s *EphemeralStore) HashSet(ctx context.Context, key domain.Key, field, value string, ttl time.Duration, _ time.Time) error {
	var ms int64
	if ttl > 0 {
		ms = max(ttl.Milliseconds(), 1) // a sub-millisecond ttl is one, never none
	}
	// Run sends EVALSHA and falls back to EVAL when the server has no such
	// script (NOSCRIPT: a restart, a failover, a replica that never had it).
	return s.wrap(ctx, "hset", hashSetScript.Run(ctx, s.rdb, []string{s.PhysicalKey(key)}, field, value, ms).Err())
}

func (s *EphemeralStore) HashGet(ctx context.Context, key domain.Key, field string, _ time.Time) (string, bool, error) {
	v, err := s.rdb.HGet(ctx, s.PhysicalKey(key), field).Result()
	if errors.Is(err, goredis.Nil) {
		return "", false, nil
	}
	if err != nil {
		return "", false, s.wrap(ctx, "hget", err)
	}
	return v, true, nil
}

func (s *EphemeralStore) HashGetAll(ctx context.Context, key domain.Key, _ time.Time) (map[string]string, error) {
	m, err := s.rdb.HGetAll(ctx, s.PhysicalKey(key)).Result()
	if err != nil {
		return nil, s.wrap(ctx, "hgetall", err)
	}
	if m == nil {
		m = map[string]string{}
	}
	return m, nil
}

func (s *EphemeralStore) HashDel(ctx context.Context, key domain.Key, field string, _ time.Time) error {
	return s.wrap(ctx, "hdel", s.rdb.HDel(ctx, s.PhysicalKey(key), field).Err())
}

// ---- values ---------------------------------------------------------------

func (s *EphemeralStore) Set(ctx context.Context, key domain.Key, value []byte, ttl time.Duration, _ time.Time) error {
	return s.wrap(ctx, "set", s.rdb.Set(ctx, s.PhysicalKey(key), value, ttl).Err())
}

func (s *EphemeralStore) Get(ctx context.Context, key domain.Key, _ time.Time) ([]byte, bool, error) {
	b, err := s.rdb.Get(ctx, s.PhysicalKey(key)).Bytes()
	if errors.Is(err, goredis.Nil) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, s.wrap(ctx, "get", err)
	}
	return b, true, nil
}

func (s *EphemeralStore) Del(ctx context.Context, key domain.Key) error {
	return s.wrap(ctx, "del", s.rdb.Del(ctx, s.PhysicalKey(key)).Err())
}

func toValues(fields map[string]string) map[string]any {
	out := make(map[string]any, len(fields))
	for k, v := range fields {
		out[k] = v
	}
	return out
}

func toFields(values map[string]any) map[string]string {
	out := make(map[string]string, len(values))
	for k, v := range values {
		out[k] = fmt.Sprint(v)
	}
	return out
}
