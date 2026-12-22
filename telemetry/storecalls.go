package telemetry

import (
	"context"
	"time"
)

// StoreCalls is one coordination store method's calls as its store counts
// them since it opened: how many, and the sums of their waits for the
// store's lock (MutexWait) and its connection (ConnWait) and of their work.
type StoreCalls struct {
	Method                    string
	Calls                     int64
	MutexWait, ConnWait, Work time.Duration
}

// MeasureStoreCalls sets the read Sample takes of a store's totals every
// tick (replacing any set before; nil reads none): each sample adds what
// every method's totals grew by since the last one (MetricStoreCalls,
// MetricStoreCallTime, MetricStoreCallWait), as the process's CPU counter
// adds the growth of its reading. A total that shrank (another store's) is
// taken whole. read must be cheap and must never block.
func (m *Metrics) MeasureStoreCalls(read func() []StoreCalls) {
	if m == nil {
		return
	}
	m.shared.mu.Lock()
	m.shared.storeRead, m.shared.storeLast = read, map[string]StoreCalls{}
	m.shared.mu.Unlock()
}

func (m *Metrics) sampleStoreCalls(ctx context.Context) {
	s := m.shared
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.storeRead == nil {
		return
	}
	for _, now := range s.storeRead() {
		last := s.storeLast[now.Method]
		if now.Calls < last.Calls {
			last = StoreCalls{}
		}
		s.storeLast[now.Method] = now
		if now.Calls == last.Calls {
			continue
		}
		method := KeyStoreMethod.String(now.Method)
		s.storeCalls.Add(ctx, now.Calls-last.Calls, m.attrs(Dims{}, method))
		s.storeWork.Add(ctx, grew(now.Work, last.Work), m.attrs(Dims{}, method))
		s.storeWait.Add(ctx, grew(now.MutexWait, last.MutexWait), m.attrs(Dims{}, method, KeyStorePhase.String(StorePhaseMutex)))
		s.storeWait.Add(ctx, grew(now.ConnWait, last.ConnWait), m.attrs(Dims{}, method, KeyStorePhase.String(StorePhaseConnection)))
	}
}

// grew is how many seconds a total grew by; never negative.
func grew(now, last time.Duration) float64 {
	if now < last {
		return 0
	}
	return (now - last).Seconds()
}
