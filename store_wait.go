package arbor

import (
	"sort"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/sqlite"
	"github.com/loaapp/arbor/telemetry"
)

// The SQLite store's queue, made visible (docs/read-write.md §8): the store
// measures its calls by the node's clock (sqlite.WithClock) and keeps its
// own account (Contention, LongWaitsAfter); the root carries it onto the
// node's reflection (runtime.Deps.StoreWait), into store_wait events
// (runtime.Deps.StoreLongWaits) and into the metrics
// (telemetry.Metrics.MeasureStoreCalls). The store imports no runtime and
// no telemetry; these are the adapters.

// timedSQLite is the SQLite store the root measures: the store as opened
// (before any decorator), when it is SQLite and was given a clock; nil
// otherwise.
func timedSQLite(opened Stores) *sqlite.Store {
	s, ok := opened.Coord.(*sqlite.Store)
	if !ok || !s.Contention().Timed {
		return nil
	}
	return s
}

// storeWaitOf reads the store's queue for the reflection.
func storeWaitOf(s *sqlite.Store) func() *domain.NodeStoreWait {
	return func() *domain.NodeStoreWait { return storeWaitFrom(s.Contention()) }
}

func millis(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

// storeWaitFrom is the reflection's account of one read of the store: the
// holder, the waiters, the methods that waited longest in all (for the
// mutex and the connection; then by calls, then by name), at most
// domain.MaxStoreWaitMethods, and the pool's waits.
func storeWaitFrom(c sqlite.Contention) *domain.NodeStoreWait {
	out := &domain.NodeStoreWait{Waiters: c.Waiters, PoolWaits: c.Pool.WaitCount, PoolWaitMS: millis(c.Pool.WaitDuration)}
	if c.Holder != nil {
		out.Holder = &domain.NodeStoreHolder{Method: c.Holder.Method, Since: c.Holder.Since, HeldMS: millis(c.Holder.Held)}
	}
	methods := append([]sqlite.MethodCalls(nil), c.Methods...)
	sort.SliceStable(methods, func(i, j int) bool {
		wi, wj := methods[i].MutexWait+methods[i].ConnWait, methods[j].MutexWait+methods[j].ConnWait
		if wi != wj {
			return wi > wj
		}
		if methods[i].Calls != methods[j].Calls {
			return methods[i].Calls > methods[j].Calls
		}
		return methods[i].Method < methods[j].Method
	})
	if len(methods) > domain.MaxStoreWaitMethods {
		methods = methods[:domain.MaxStoreWaitMethods]
	}
	for _, m := range methods {
		out.Methods = append(out.Methods, domain.NodeStoreMethod{
			Method: m.Method, Calls: m.Calls,
			MutexWaitMS: millis(m.MutexWait), ConnWaitMS: millis(m.ConnWait), WorkMS: millis(m.Work),
			MaxMutexWaitMS: millis(m.MaxMutexWait), MaxConnWaitMS: millis(m.MaxConnWait), MaxWorkMS: millis(m.MaxWork),
		})
	}
	return out
}

// storeLongWaits hands the node the store's long waits since its last
// call. The node passes its threshold (the live tunable) every time: the
// store keeps the calls that reach it from then on (SetLongWait), and one
// kept under an older, lower threshold is left out.
func storeLongWaits(s *sqlite.Store) func(floor time.Duration) []domain.StoreLongWait {
	var mu sync.Mutex
	var last uint64
	return func(floor time.Duration) []domain.StoreLongWait {
		s.SetLongWait(floor)
		mu.Lock()
		defer mu.Unlock()
		var out []domain.StoreLongWait
		for _, w := range s.LongWaitsAfter(last) {
			last = w.Seq
			if w.Waited < floor {
				continue
			}
			out = append(out, domain.StoreLongWait{Method: w.Method, At: w.At, Waited: w.Waited, Holder: w.Holder, Held: w.Held})
		}
		return out
	}
}

// storeCallTotals is the store's totals per method, for the metrics.
func storeCallTotals(s *sqlite.Store) func() []telemetry.StoreCalls {
	return func() []telemetry.StoreCalls {
		c := s.Contention()
		out := make([]telemetry.StoreCalls, 0, len(c.Methods))
		for _, m := range c.Methods {
			out = append(out, telemetry.StoreCalls{Method: m.Method, Calls: m.Calls, MutexWait: m.MutexWait, ConnWait: m.ConnWait, Work: m.Work})
		}
		return out
	}
}
