package runtime

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	catmem "github.com/loaapp/arbor/catalog/store/memory"
	"github.com/loaapp/arbor/domain"
)

// fakeLongWaits is a store's long waits as the root hands them to the node
// (Deps.StoreLongWaits): the ones queued since the last call, and every
// floor the node passed.
type fakeLongWaits struct {
	mu     sync.Mutex
	queued []domain.StoreLongWait
	floors []time.Duration
}

func (f *fakeLongWaits) add(ws ...domain.StoreLongWait) {
	f.mu.Lock()
	f.queued = append(f.queued, ws...)
	f.mu.Unlock()
}

func (f *fakeLongWaits) since(floor time.Duration) []domain.StoreLongWait {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.floors = append(f.floors, floor)
	out := f.queued
	f.queued = nil
	return out
}

func (f *fakeLongWaits) lastFloor() time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.floors[len(f.floors)-1]
}

// The store's queue rides on the reflection as the root reads it at each
// write; none on a node whose store has none to give.
func TestTheReflectionCarriesTheStoresWait(t *testing.T) {
	w := domain.NodeStoreWait{
		Holder: &domain.NodeStoreHolder{Method: "SessionSnapshot", Since: t0}, Waiters: 2,
		Methods:   []domain.NodeStoreMethod{{Method: "CommitStep", Calls: 3, MutexWaitMS: 12.5, MaxMutexWaitMS: 10}},
		PoolWaits: 1, PoolWaitMS: 0.25,
	}
	h := newHarnessDeps(t, func(c *Config) { c.ReflectInterval = 2 * time.Second }, func(d *Deps) {
		d.StoreWait = func() *domain.NodeStoreWait { c := w; return &c }
	})
	h.start()
	recv(t, h.reflections, "first reflection")
	assert.Equal(t, &w, h.fleet()[nodeA].StoreWait, "written into the fleet hash")
	w.Waiters = 0
	assert.Zero(t, h.node.Reflection().StoreWait.Waiters, "read at each reflection")

	none := newHarnessDeps(t, nil, nil)
	none.start()
	assert.Nil(t, none.node.Reflection().StoreWait)
}

// A store call that waited past the threshold is a store_wait event in the
// main window, with the method, how long it waited, the holder and how
// long that had held; several in a row of one method behind one holder are
// one event with their count, first and last. The node passes the store its
// threshold, the tunable's value, at every tick: 250ms by default, a
// fleet value from the tick after it is set.
func TestALongStoreWaitIsANodeEventAndLikeOnesCoalesce(t *testing.T) {
	act := &recordingActivity{}
	waits := &fakeLongWaits{}
	var fleet domain.Tunables
	h := newHarnessDeps(t, func(c *Config) { c.ReflectInterval = 2 * time.Second }, func(d *Deps) {
		fleet = catalog.Tunables(catmem.New(), d.Clock)
		d.Tunables = fleet
		d.Activity = act
		d.StoreLongWaits = waits.since
	})
	h.start()
	recv(t, h.reflections, "first reflection")
	assert.Equal(t, 250*time.Millisecond, waits.lastFloor(), "the default threshold")

	at := t0.Add(time.Second)
	waits.add(domain.StoreLongWait{Method: "CommitStep", At: at, Waited: 300 * time.Millisecond, Holder: "SessionSnapshot", Held: 100 * time.Millisecond})
	h.tick()
	h.node.FlushEvents()
	got := act.of(domain.NodeEventStoreWait)
	require.Len(t, got, 1)
	assert.Equal(t, at, got[0].At, "stamped when the call began to wait")
	assert.Equal(t, map[string]string{
		domain.NodeFieldMethod: "CommitStep", domain.NodeFieldWaited: "300ms", domain.NodeFieldHolder: "SessionSnapshot", domain.NodeFieldHeld: "100ms",
		domain.NodeFieldCount: "1", domain.NodeFieldFirst: at.Format(time.RFC3339Nano), domain.NodeFieldLast: at.Format(time.RFC3339Nano),
	}, got[0].Fields)

	// three in a row behind one holder are one event; another holder ends
	// the run
	waits.add(
		domain.StoreLongWait{Method: "ClaimDue", At: at.Add(10 * time.Millisecond), Waited: 400 * time.Millisecond, Holder: "LedgerSince", Held: 5 * time.Millisecond},
		domain.StoreLongWait{Method: "ClaimDue", At: at.Add(20 * time.Millisecond), Waited: 500 * time.Millisecond, Holder: "LedgerSince", Held: 15 * time.Millisecond},
		domain.StoreLongWait{Method: "ClaimDue", At: at.Add(30 * time.Millisecond), Waited: 600 * time.Millisecond, Holder: "LedgerSince", Held: 25 * time.Millisecond},
		domain.StoreLongWait{Method: "ClaimDue", At: at.Add(40 * time.Millisecond), Waited: 700 * time.Millisecond},
	)
	h.tick()
	h.node.FlushEvents()
	got = act.of(domain.NodeEventStoreWait)
	require.Len(t, got, 3)
	run := got[1]
	assert.Equal(t, "ClaimDue", run.Fields[domain.NodeFieldMethod])
	assert.Equal(t, "LedgerSince", run.Fields[domain.NodeFieldHolder])
	assert.Equal(t, "3", run.Fields[domain.NodeFieldCount])
	assert.Equal(t, "400ms", run.Fields[domain.NodeFieldWaited], "the run's first")
	assert.Equal(t, at.Add(10*time.Millisecond).Format(time.RFC3339Nano), run.Fields[domain.NodeFieldFirst])
	assert.Equal(t, at.Add(30*time.Millisecond).Format(time.RFC3339Nano), run.Fields[domain.NodeFieldLast])
	free := got[2]
	assert.Equal(t, "1", free.Fields[domain.NodeFieldCount])
	assert.NotContains(t, free.Fields, domain.NodeFieldHolder, "the mutex was free when it began to wait")
	assert.NotContains(t, free.Fields, domain.NodeFieldHeld)

	h.setKnob(fleet, domain.TunableStoreWait, "1s")
	h.tick()
	assert.Equal(t, time.Second, waits.lastFloor(), "the fleet's threshold from the next tick")
	assert.Equal(t, "1s", h.fleet()[nodeA].Config[domain.TunableStoreWait])
}
