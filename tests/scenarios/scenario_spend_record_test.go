package scenarios_test

import (
	"context"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/catalog/catalogtest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model/price"
	"github.com/loaapp/arbor/usecase"
)

// A close whose spend record failed is recorded by the next sweep, once.
func TestSpendRecordedBySweepAfterAFailure(t *testing.T) {
	n := arbortest.New(t, arbortest.WithArborOptions(arbor.WithPricer(price.Func(func(context.Context, price.Request) (domain.Cost, error) {
		return domain.Priced(500, "stats", ""), nil
	}))))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(statsApp)}})
	ops := n.Identity("ops", domain.AudienceEmployee)
	res, err := n.App.CreateSession.Do(ops.Context(n.Ctx), usecase.CreateSessionCmd{App: app})
	require.NoError(t, err)
	sid := res.Session.ID
	agent := n.Say(sid, "table", "hello", ops)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, agent)) > 0 })

	cat, ok := n.App.Stores.Catalog.(catalogtest.Faulty)
	require.True(t, ok, "the memory catalog")
	// The close's own record fails, once. The node makes that call after
	// the close commits, on its own goroutine, so the test waits for the
	// failure before it sweeps: a sweep that ran first would take the
	// failure itself and record nothing.
	failed := make(chan struct{})
	var once sync.Once
	cat.FailWhen(func(op string) (err error) {
		if op == "RecordSpend" {
			once.Do(func() {
				err = domain.Unavailable("the catalog is unavailable", nil)
				close(failed)
			})
		}
		return err
	})
	arbortest.CloseAndWait(t, n, sid, ops)
	select {
	case <-failed:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for the close's spend record to fail")
	}
	rows, err := cat.ReadSpend(n.Ctx, app, time.Time{})
	require.NoError(t, err)
	require.Empty(t, rows, "the record failed; nothing is recorded yet")

	n.App.Node.Sweep()
	rows, err = cat.ReadSpend(n.Ctx, app, time.Time{})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, 1, rows[0].Sessions)
	assert.Positive(t, rows[0].TotalMicros)
	n.App.Node.Sweep()
	again, err := cat.ReadSpend(n.Ctx, app, time.Time{})
	require.NoError(t, err)
	assert.Equal(t, rows, again, "a second sweep records nothing twice")
}

// A purge records the session's spend before its rows go (the record
// outlives the purge, and no later sweep can find a purged session to
// record): while the record fails the purge is refused with nothing
// removed, and the purge that follows records it, once.
func TestAPurgeRecordsTheSpendBeforeTheRowsGo(t *testing.T) {
	n := arbortest.New(t, arbortest.WithArborOptions(arbor.WithPricer(price.Func(func(context.Context, price.Request) (domain.Cost, error) {
		return domain.Priced(500, "stats", ""), nil
	}))))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(statsApp)}})
	ops := n.Identity("ops", domain.AudienceEmployee)
	res, err := n.App.CreateSession.Do(ops.Context(n.Ctx), usecase.CreateSessionCmd{App: app})
	require.NoError(t, err)
	sid := res.Session.ID
	agent := n.Say(sid, "table", "hello", ops)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, agent)) > 0 })

	cat, ok := n.App.Stores.Catalog.(catalogtest.Faulty)
	require.True(t, ok, "the memory catalog")
	var mu sync.Mutex
	down := true
	failed := make(chan struct{}, 1)
	cat.FailWhen(func(op string) error {
		mu.Lock()
		defer mu.Unlock()
		if op != "RecordSpend" || !down {
			return nil
		}
		select {
		case failed <- struct{}{}:
		default:
		}
		return domain.Unavailable("the catalog is unavailable", nil)
	})
	arbortest.CloseAndWait(t, n, sid, ops)
	select {
	case <-failed:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for the close's spend record to fail")
	}

	_, err = arbortest.PurgeAs(ops.Context(n.Ctx), n.App, sid)
	require.Error(t, err, "the spend cannot be recorded: the purge is refused")
	assert.True(t, domain.IsRetryable(err), "and may be tried again: %v", err)
	_, err = n.App.Stores.Coord.GetSession(n.Ctx, sid)
	require.NoError(t, err, "nothing of the session was removed")

	mu.Lock()
	down = false
	mu.Unlock()
	purged, err := arbortest.PurgeAs(ops.Context(n.Ctx), n.App, sid)
	require.NoError(t, err)
	assert.True(t, purged.Purged)
	rows, err := cat.ReadSpend(n.Ctx, app, time.Time{})
	require.NoError(t, err)
	require.Len(t, rows, 1, "the purged session's spend is recorded")
	assert.Equal(t, 1, rows[0].Sessions)
	assert.Positive(t, rows[0].TotalMicros)
}
