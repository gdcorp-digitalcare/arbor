//go:build measure

package load_test

import (
	"context"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
)

// TestMeasureSnapshotHeadOnPostgres times the read a keyed post adds,
// SessionSnapshot(SnapshotQuery{SessionID}) alone (the session row, its
// actors and session_head in one repeatable-read transaction), on a session
// whose head has a message leg to read: 20 actors with 1,000 pending
// messages each (an actor's pending cap, domain.MaxInbox), built with the
// store's own InsertMessage; and on a small session of about 200 ledger
// rows (events). Each figure is the median of MEASURE_CALLS (default 30)
// calls. Run: go test -tags measure -run TestMeasureSnapshotHeadOnPostgres
// -v ./tests/load
func TestMeasureSnapshotHeadOnPostgres(t *testing.T) {
	calls := measureEnv(t, "MEASURE_CALLS", 30)
	ctx := context.Background()
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	at := coordtest.T0().Add(time.Hour)
	median30 := func(s domain.CoordinationStore, sid string) time.Duration {
		for range 5 {
			_, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{sid}})
			require.NoError(t, err)
		}
		var ds []time.Duration
		for range calls {
			began := time.Now()
			_, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{sid}})
			require.NoError(t, err)
			ds = append(ds, time.Since(began))
		}
		slices.Sort(ds)
		return ds[len(ds)/2]
	}

	small, err := postgres.NewCoordinationStore(ctx, ledgerDB(t, url, fmt.Sprintf("snap_small_%d", os.Getpid()), ""))
	require.NoError(t, err)
	coordtest.SeedConversations(t, small, "mine", 1, 3)
	evs := make([]domain.LedgerEvent, 200)
	for i := range evs {
		evs[i] = domain.LedgerEvent{AgentID: "mine-s0-root", Kind: "measure.row", Payload: []byte(`{"n":1}`)}
	}
	require.NoError(t, small.AppendEvents(ctx, "mine-s0", evs, at))
	smallT := median30(small, "mine-s0")

	big, err := postgres.NewCoordinationStore(ctx, ledgerDB(t, url, fmt.Sprintf("snap_big_%d", os.Getpid()), ""))
	require.NoError(t, err)
	const sid, actors = "big", 20
	var agents []domain.Agent
	for i := range actors {
		agents = append(agents, domain.Agent{ID: fmt.Sprintf("big-a%d", i), SessionID: sid, DefinitionURN: "seed:root:1", Status: domain.AgentRunning,
			State: []byte(`{}`), MaxLifetimeAt: at.Add(24 * time.Hour), CreatedAt: at})
	}
	ses := domain.Session{ID: sid, EntryAgent: agents[0].ID, Status: domain.SessionRunning, CreatedAt: at, Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}
	require.NoError(t, big.CreateSession(ctx, ses, agents, nil, nil))
	// due far ahead: pending, unclaimed
	later := at.Add(48 * time.Hour)
	for _, a := range agents {
		for j := range domain.MaxInbox {
			_, _, err := big.InsertMessage(ctx, domain.Message{ID: fmt.Sprintf("%s-m%d", a.ID, j), SessionID: sid, ToAgent: a.ID, Kind: domain.KindUserMsg,
				Payload: []byte(`{"text":"x"}`), DeliverAt: later, CreatedAt: at}, at)
			require.NoError(t, err)
		}
	}
	bigT := median30(big, sid)
	fmt.Fprintf(os.Stdout, "| session | SessionSnapshot, median of %d |\n|---|---|\n| about 200 ledger rows | %v |\n| 20 actors x 1,000 pending messages (20,000) | %v |\nratio %.1f\n", calls, smallT, bigT, float64(bigT)/float64(smallT))
}
