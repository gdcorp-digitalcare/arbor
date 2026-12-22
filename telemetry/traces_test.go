package telemetry_test

import (
	"errors"
	"testing"

	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/telemetry/telemetrytest"
)

// The in-memory store is the single node's trace read.
func TestStore_TraceContract(t *testing.T) {
	telemetrytest.RunTraces(t, memoryStoreTraces)
	telemetrytest.RunTraceFilter(t, memoryStoreTraces)
	telemetrytest.RunBound(t, memoryStoreTraces, telemetrytest.Bound{Traces: telemetry.MemorySessionSpans / 2, SpansPerTrace: 2, Logs: telemetry.MemorySessionLogs})
}

func memoryStoreTraces(t *testing.T) telemetrytest.TraceStore {
	{
		clock := memory.NewClock(telemetrytest.T0())
		s := telemetry.NewStore(0).SetClock(clock.Now)
		down := errors.New("the store is down (injected)")
		return telemetrytest.TraceStore{Reader: s, Writer: s,
			Down: func(d bool) {
				if d {
					s.Down(down)
				} else {
					s.Down(nil)
				}
			},
			FailNext:     func() { s.FailNext(errors.New("one read fails (injected)")) },
			FailNextMark: func() { s.FailNext(errors.New("the mark's write fails (injected)")) }, // the mark is the erase's first act
			Advance:      clock.Advance}
	}
}
