package telemetry_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/telemetry"
)

// The Redis pools' counters, read once per sample: connections and idle as
// gauges, the waits and the timeouts counted by their growth, one series a
// pool (redis.pool).
func TestTheRedisPoolsAreMeasuredEverySample(t *testing.T) {
	ctx := context.Background()
	tel := newInMemory(t, telemetry.Config{})
	m := tel.Instruments().WithNode("n1")
	now := []telemetry.RedisPoolCounts{
		{Pool: telemetry.RedisPoolCommands, Total: 4, Idle: 3, Waits: 0, Timeouts: 0},
		{Pool: telemetry.RedisPoolReaders, Total: 120, Idle: 5, Waits: 7, Timeouts: 1},
	}
	reads := 0
	m.MeasureRedisPools(func() []telemetry.RedisPoolCounts { reads++; return now })
	require.NoError(t, m.Sample(ctx, t0))
	assert.Equal(t, 1, reads, "read once per sample")

	pool := func(p string) map[string]string { return map[string]string{"node.id": "n1", "redis.pool": p} }
	ws := m.Window(t0.Add(-1))
	assert.Equal(t, 4.0, stat(t, ws, telemetry.MetricRedisPoolConnections, pool("commands")).Value)
	assert.Equal(t, 3.0, stat(t, ws, telemetry.MetricRedisPoolIdle, pool("commands")).Value)
	assert.Equal(t, 120.0, stat(t, ws, telemetry.MetricRedisPoolConnections, pool("readers")).Value)
	assert.Equal(t, 5.0, stat(t, ws, telemetry.MetricRedisPoolIdle, pool("readers")).Value)
	assert.Equal(t, 7.0, stat(t, ws, telemetry.MetricRedisPoolWaits, pool("readers")).Value)
	assert.Equal(t, 1.0, stat(t, ws, telemetry.MetricRedisPoolTimeouts, pool("readers")).Value)
	assert.Equal(t, 0.0, stat(t, ws, telemetry.MetricRedisPoolWaits, pool("commands")).Value, "the commands' pool never waited")

	now = []telemetry.RedisPoolCounts{
		{Pool: telemetry.RedisPoolCommands, Total: 4, Idle: 4},
		{Pool: telemetry.RedisPoolReaders, Total: 130, Idle: 0, Waits: 10, Timeouts: 1},
	}
	require.NoError(t, m.Sample(ctx, t0.Add(time.Minute)))
	ws = m.Window(t0.Add(-1))
	assert.Equal(t, 130.0, stat(t, ws, telemetry.MetricRedisPoolConnections, pool("readers")).Value, "a gauge: as read")
	assert.Equal(t, 10.0, stat(t, ws, telemetry.MetricRedisPoolWaits, pool("readers")).Value, "7, then 3 more")
	assert.Equal(t, 1.0, stat(t, ws, telemetry.MetricRedisPoolTimeouts, pool("readers")).Value, "no growth, nothing added")
}
