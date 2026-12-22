package arbor

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/loaapp/arbor/domain"
	arborredis "github.com/loaapp/arbor/store/redis"
	"github.com/loaapp/arbor/telemetry"
)

// ephemeralRecorder is where a timed call's duration goes: the node's
// instruments (telemetry.Metrics.EphemeralCall, nil-safe).
type ephemeralRecorder interface {
	EphemeralCall(ctx context.Context, op string, took time.Duration)
}

// timedEphemeral is the node's ephemeral store with every call timed
// (telemetry.MetricEphemeralCallTime): one observation a call, by operation,
// whether it failed or not. It reads the wall clock, as the root may: an
// injected clock would measure nothing. The store is a named field and not
// embedded, so a method added to domain.EphemeralStore fails the build until
// it is timed here.
//
// A blocking ReadStreams is passed through and not recorded: its length is
// the caller's wait for an append, not the store's latency (the readers'
// pool's waits and timeouts, arbor.redis.pool.*, are the tails' health).
//
// Each call on Redis is also a span (telemetry.SpanEphemeralCall, its
// ephemeral.op, db.system.name and the caller's facets, telemetry.WithFacets,
// so a purge erases it with the session's) when the caller's span records, so
// a turn's or a request's trace holds its ephemeral store's calls; the node's
// idle loops make none (store_trace.go is the Postgres side). A memory store's
// calls are timed and make no span: they are calls into a map in the node's
// process, and their spans (about four a turn) filled the memory trace store's
// cap and evicted a session's turns (the market-day soak of 2026-11-23).
//
// The root applies it over the store as opened and under the chaos
// decorator, so an injected fault is not timed as a store call.
type timedEphemeral struct {
	inner domain.EphemeralStore
	rec   ephemeralRecorder
	// tr makes each call a span (telemetry.SpanEphemeralCall) under a caller's
	// span that records, system the store's technology on it; nil tr none
	tr     trace.Tracer
	system string
}

func newTimedEphemeral(inner domain.EphemeralStore, rec ephemeralRecorder, tr trace.Tracer) *timedEphemeral {
	if _, ok := inner.(*arborredis.EphemeralStore); ok {
		return &timedEphemeral{inner: inner, rec: rec, tr: tr, system: telemetry.DBSystemRedis}
	}
	// a memory store's calls are timed, never spans
	return &timedEphemeral{inner: inner, rec: rec, system: telemetry.DBSystemMemory}
}

// call starts a call of op: its span when the caller's records, and done,
// which records the call's time and ends the span with err.
func (s *timedEphemeral) call(ctx context.Context, op string) (context.Context, func(err error)) {
	start := time.Now()
	parent := ctx
	var span trace.Span
	if s.tr != nil && trace.SpanFromContext(ctx).IsRecording() {
		ctx, span = s.tr.Start(ctx, telemetry.SpanEphemeralCall, trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(append(telemetry.FacetsFrom(ctx).Attributes(),
			telemetry.KeyDBSystem.String(s.system), telemetry.KeyEphemeralOp.String(op))...))
	}
	return ctx, func(err error) {
		s.rec.EphemeralCall(parent, op, time.Since(start))
		if span != nil {
			if err != nil {
				span.SetStatus(codes.Error, "the call failed")
			}
			span.End()
		}
	}
}

func (s *timedEphemeral) AppendStream(ctx context.Context, key domain.Key, id *domain.StreamID, fields map[string]string, opts domain.AppendOpts, now time.Time) (_ domain.StreamID, err error) {
	ctx, done := s.call(ctx, "append_stream")
	defer func() { done(err) }()
	return s.inner.AppendStream(ctx, key, id, fields, opts, now)
}

func (s *timedEphemeral) ReadStreams(ctx context.Context, reads []domain.StreamRead, limit int, block bool, now time.Time) (_ []domain.StreamBatch, err error) {
	if block {
		return s.inner.ReadStreams(ctx, reads, limit, block, now)
	}
	ctx, done := s.call(ctx, "read_streams")
	defer func() { done(err) }()
	return s.inner.ReadStreams(ctx, reads, limit, block, now)
}

func (s *timedEphemeral) StreamInfo(ctx context.Context, key domain.Key, now time.Time) (_ domain.StreamInfo, err error) {
	ctx, done := s.call(ctx, "stream_info")
	defer func() { done(err) }()
	return s.inner.StreamInfo(ctx, key, now)
}

func (s *timedEphemeral) StreamExpiry(ctx context.Context, key domain.Key, now time.Time) (_ time.Time, err error) {
	ctx, done := s.call(ctx, "stream_expiry")
	defer func() { done(err) }()
	return s.inner.StreamExpiry(ctx, key, now)
}

func (s *timedEphemeral) HashSet(ctx context.Context, key domain.Key, field, value string, ttl time.Duration, now time.Time) (err error) {
	ctx, done := s.call(ctx, "hash_set")
	defer func() { done(err) }()
	return s.inner.HashSet(ctx, key, field, value, ttl, now)
}

func (s *timedEphemeral) HashGet(ctx context.Context, key domain.Key, field string, now time.Time) (_ string, _ bool, err error) {
	ctx, done := s.call(ctx, "hash_get")
	defer func() { done(err) }()
	return s.inner.HashGet(ctx, key, field, now)
}

func (s *timedEphemeral) HashGetAll(ctx context.Context, key domain.Key, now time.Time) (_ map[string]string, err error) {
	ctx, done := s.call(ctx, "hash_get_all")
	defer func() { done(err) }()
	return s.inner.HashGetAll(ctx, key, now)
}

func (s *timedEphemeral) HashDel(ctx context.Context, key domain.Key, field string, now time.Time) (err error) {
	ctx, done := s.call(ctx, "hash_del")
	defer func() { done(err) }()
	return s.inner.HashDel(ctx, key, field, now)
}

func (s *timedEphemeral) Set(ctx context.Context, key domain.Key, value []byte, ttl time.Duration, now time.Time) (err error) {
	ctx, done := s.call(ctx, "set")
	defer func() { done(err) }()
	return s.inner.Set(ctx, key, value, ttl, now)
}

func (s *timedEphemeral) Get(ctx context.Context, key domain.Key, now time.Time) (_ []byte, _ bool, err error) {
	ctx, done := s.call(ctx, "get")
	defer func() { done(err) }()
	return s.inner.Get(ctx, key, now)
}

func (s *timedEphemeral) Del(ctx context.Context, key domain.Key) (err error) {
	ctx, done := s.call(ctx, "del")
	defer func() { done(err) }()
	return s.inner.Del(ctx, key)
}

// Waiting forwards the inner store's ordering hook for a blocking read
// (ephemeraltest), as the chaos decorator does; a store without one says so
// at once.
func (s *timedEphemeral) Waiting(key domain.Key) <-chan struct{} {
	if w, ok := s.inner.(interface {
		Waiting(domain.Key) <-chan struct{}
	}); ok {
		return w.Waiting(key)
	}
	ch := make(chan struct{})
	close(ch)
	return ch
}

// KeyCount forwards the inner store's probe of what it holds
// (ephemeraltest.Counter); a store without one says so.
func (s *timedEphemeral) KeyCount() (int, error) {
	if c, ok := s.inner.(interface{ KeyCount() (int, error) }); ok {
		return c.KeyCount()
	}
	return 0, fmt.Errorf("ephemeral store %T has no KeyCount", s.inner)
}

var _ domain.EphemeralStore = (*timedEphemeral)(nil)
