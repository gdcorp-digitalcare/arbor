package telemetry

import "context"

// RedisPoolCounts is one Redis connection pool's counters as its client
// keeps them: Total and Idle connections now, Waits (calls that waited for a
// connection) and Timeouts (calls that gave up) since the client was made.
type RedisPoolCounts struct {
	Pool                         string // RedisPoolCommands | RedisPoolReaders
	Total, Idle, Waits, Timeouts int64
}

// MeasureRedisPools sets the read Sample takes of the Redis pools every tick
// (replacing any set before; nil reads none): the connections and idle
// gauges recorded as read (MetricRedisPoolConnections, MetricRedisPoolIdle)
// and the waits and timeouts counters by what they grew since the last (a
// total that shrank is taken whole), one series per pool (KeyRedisPool).
// read must be cheap and must never block.
func (m *Metrics) MeasureRedisPools(read func() []RedisPoolCounts) {
	if m == nil {
		return
	}
	m.shared.mu.Lock()
	m.shared.redisRead, m.shared.redisLast = read, map[string]RedisPoolCounts{}
	m.shared.mu.Unlock()
}

func (m *Metrics) sampleRedisPools(ctx context.Context) {
	s := m.shared
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.redisRead == nil {
		return
	}
	for _, now := range s.redisRead() {
		last := s.redisLast[now.Pool]
		s.redisLast[now.Pool] = now
		opt := m.attrs(Dims{}, KeyRedisPool.String(now.Pool))
		s.redisConns.Record(ctx, now.Total, opt)
		s.redisIdle.Record(ctx, now.Idle, opt)
		s.redisWaits.Add(ctx, growth(now.Waits, last.Waits), opt)
		s.redisTimeouts.Add(ctx, growth(now.Timeouts, last.Timeouts), opt)
	}
}
