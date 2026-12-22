//go:build measure

package sqlite_test

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/sqlite"
)

// measureOpens opens n sessions in 30 partitions of one app, each with one
// root and its boot, timing the CreateSession alone; the median in
// microseconds. It uses only CreateSession, so the same file measures a
// tree before and after the erasing mark (the change of 2026-11-21).
func measureOpens(ctx context.Context, t *testing.T, s domain.Sessions, n int) (median, p90 time.Duration) {
	t.Helper()
	at := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	var ds []time.Duration
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("p0.meas%06d", i)
		root := domain.Agent{ID: id + "-root", SessionID: id, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`),
			MaxLifetimeAt: at.Add(24 * time.Hour), CreatedAt: at}
		ses := domain.Session{ID: id, EntryAgent: root.ID, Status: domain.SessionRunning, CreatedAt: at,
			Definition: domain.Definition{App: "meas", Release: "1.0.0", Build: "b1", Partition: fmt.Sprintf("part-%02d", i%30), PartitionMode: domain.PartitionMany}}
		boot := domain.Message{ID: id + "-boot", SessionID: id, ToAgent: root.ID, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at}
		start := time.Now()
		err := s.CreateSession(ctx, ses, []domain.Agent{root}, []domain.Message{boot}, nil)
		ds = append(ds, time.Since(start))
		require.NoError(t, err)
	}
	sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
	return ds[len(ds)/2], ds[len(ds)*9/10]
}

// go test -tags measure -run '^TestMeasureOpen$' -count=1 -v ./store/sqlite/
func TestMeasureOpen(t *testing.T) {
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	m, p := measureOpens(context.Background(), t, s, 3000)
	t.Logf("MEASURE open sqlite median=%s p90=%s", m, p)
}
