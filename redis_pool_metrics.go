package arbor

import (
	arborredis "github.com/loaapp/arbor/store/redis"
	"github.com/loaapp/arbor/telemetry"
)

// redisPooler is an ephemeral store on Redis, which counts its two
// connection pools (store/redis EphemeralStore.PoolStats).
type redisPooler interface{ PoolStats() []arborredis.PoolStat }

// redisPoolCounts is the read the node's metrics take of the Redis pools on
// every reflect tick (telemetry.Metrics.MeasureRedisPools): go-redis's own
// counters, which are atomic reads, so it never blocks. The telemetry
// package keeps no import of the store: the root maps one to the other.
func redisPoolCounts(p redisPooler) func() []telemetry.RedisPoolCounts {
	return func() []telemetry.RedisPoolCounts {
		var out []telemetry.RedisPoolCounts
		for _, s := range p.PoolStats() {
			out = append(out, telemetry.RedisPoolCounts{
				Pool:     string(s.Pool),
				Total:    int64(s.Stats.TotalConns),
				Idle:     int64(s.Stats.IdleConns),
				Waits:    int64(s.Stats.WaitCount),
				Timeouts: int64(s.Stats.Timeouts),
			})
		}
		return out
	}
}
