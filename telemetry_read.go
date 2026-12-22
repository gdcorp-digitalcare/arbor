package arbor

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/loaapp/arbor/domain"
	arborredis "github.com/loaapp/arbor/store/redis"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/telemetry/fleet"
)

// The trace stores a node reads (Config.TraceStore).
const (
	TraceStoreMemory = "memory"
	TraceStoreRedis  = "redis"
)

// traceRead picks the node's trace read (docs/2026-11-10-design-telemetry-read.md §4):
// this node's in-memory store, or the fleet's on the ephemeral store, which
// the node then also writes every span and record into (batched, beside
// the in-memory store and the OTLP exporter). Empty is redis where the
// ephemeral store is Redis, memory otherwise; redis on another ephemeral
// store runs the fleet's code on it (the tests', a single process's). The
// reader is nil when the choice is memory and the node keeps no in-memory
// telemetry. eph is the store as opened, which the choice reads (its type);
// use is the one the fleet's store calls through (the timed one). own is the
// instance of the fleet's trace store alone (Config.TraceRedis; nil: the
// ephemeral store's, which the store then shares with the kernel's own
// writes, and a boot warning says so).
func traceRead(ctx context.Context, cfg Config, eph, own, use domain.EphemeralStore, tel *telemetry.Telemetry, clock domain.Clock) (telemetry.TraceReader, string, error) {
	if st := tel.Store(); st != nil {
		// the node's own memory measures its erased marks by the node's clock
		st.SetClock(clock.Now)
	}
	mode := cfg.TraceStore
	if mode == "" {
		mode = TraceStoreMemory
		if _, ok := eph.(*arborredis.EphemeralStore); ok || own != nil {
			mode = TraceStoreRedis
		}
	}
	switch mode {
	case TraceStoreMemory:
		if st := tel.Store(); st != nil {
			return st, mode, nil
		}
		return nil, mode, nil
	case TraceStoreRedis:
		on := use
		if own != nil {
			on = own
		} else {
			tel.Logger().WarnContext(ctx, "the fleet's trace store shares the kernel's ephemeral instance: a burst of traces can take the memory the kernel's own writes need; give traces an instance of their own (--trace-redis, ARBOR_TRACE_REDIS) with maxmemory and maxmemory-policy allkeys-lru",
				slog.String("warning", "trace_store_shared"))
		}
		traces := fleet.NewTraces(on, clock, cfg.TraceRetention).KeepContent(cfg.TraceStoreContent)
		// the filter stands in front of the fleet's store alone: the node's
		// memory and the OTLP exporter see every span
		var out telemetry.TraceWriter = traces
		if !cfg.TraceStoreDetail {
			out = telemetry.NewTraceFilter(traces)
		}
		tel.ExportTraces(out, clock.Now)
		return traces, mode, nil
	}
	return nil, "", domain.Invalid("unknown trace store", domain.FieldDetail("trace_store", "enum", mode+" (memory | redis)"))
}

// traceErasers are the trace stores a purge erases a session from
// (usecase.PurgeSession.Traces): the node's trace read when it is a store
// it writes (the fleet's), and the node's own in-memory store beside it,
// which every node writes. Each is erased; the failures are joined.
type traceErasers []telemetry.TraceWriter

func (e traceErasers) EraseSession(ctx context.Context, sessionID string, agentIDs []string) error {
	var errs []error
	for _, w := range e {
		errs = append(errs, w.EraseSession(ctx, sessionID, agentIDs))
	}
	return errors.Join(errs...)
}

// traceErase is what the node's purge erases from; nil when it keeps no
// trace store at all.
func traceErase(read telemetry.TraceReader, tel *telemetry.Telemetry) traceErasers {
	var out traceErasers
	st := tel.Store()
	if st != nil {
		out = append(out, st)
	}
	if w, ok := read.(telemetry.TraceWriter); ok {
		if own, isOwn := w.(*telemetry.Store); !isOwn || own != st {
			out = append(out, w)
		}
	}
	return out
}

// seriesRead picks the node's metrics component (docs/2026-11-10-design-telemetry-read.md
// §3): the fleet's where the ephemeral store is Redis (the node then
// shares every sample's snapshot, Metrics.OnSample), this node's in-memory
// metric store otherwise; nil when the node keeps no in-memory metrics.
func seriesRead(cfg Config, eph, use domain.EphemeralStore, tel *telemetry.Telemetry, clock domain.Clock, onErr func(context.Context, error)) telemetry.SeriesReader {
	m := tel.Instruments()
	if _, ok := eph.(*arborredis.EphemeralStore); ok {
		s := fleet.NewSeries(use, clock, cfg.NodeID)
		m.OnSample(func(ctx context.Context, at time.Time, latest []telemetry.MetricSeries) {
			if err := s.RecordSeries(ctx, at, latest); err != nil {
				onErr(ctx, err)
			}
		})
		return s
	}
	if r := m.SeriesReader(cfg.NodeID); r != nil {
		return r
	}
	return nil
}
