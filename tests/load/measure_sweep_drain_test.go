//go:build measure

package load_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/behavior/echo"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/runtime"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/postgres"
)

// The recovery of a stream backlog end to end through a node's own Sweep
// (docs/read-write.md §4.6, K-33): MEASURE_DRAIN_ROWS (default 50,000)
// undelivered rows over 50 sessions older than the repump age, a node on
// the store that Sweeps until none is left, counting its passes and
// summing the time of its Sweep calls (the work; the wall time of a
// recovery paced by the tick is passes times the interval, arithmetic,
// never measured here). The node's clock is real time from a base an hour
// after the rows, so its budget is measured as in production; its timers
// are fake, so no loop but the Sweep the test calls runs. Run it on the
// code to be measured (before: origin/main's runtime; after: this branch's):
//
//	go test -tags measure -run '^TestMeasureSweepDrain$' -count=1 -v -timeout 60m ./tests/load/
//
// SQLite has the in-memory stream store; Postgres has miniredis through
// the Redis store (ARBOR_VALKEY_SERVER names a real server when the
// integtest harness has one; this branch's has not, so miniredis).
func TestMeasureSweepDrain(t *testing.T) {
	rows := measureEnv(t, "MEASURE_DRAIN_ROWS", 50000)
	const sessions = 50
	t.Run("sqlite", func(t *testing.T) {
		coord := arbortest.OpenSQLite(t, "")
		drainCell(t, "sqlite", "in-memory stream store", coord, memory.NewEphemeralStore(), rows, sessions)
	})
	t.Run("postgres", func(t *testing.T) {
		url, stop, err := integtest.StartPostgres()
		require.NoError(t, err)
		t.Cleanup(stop)
		pool := integtest.NewPool(t, url)
		coord, err := postgres.NewCoordinationStore(context.Background(), pool)
		require.NoError(t, err)
		eph, _ := integtest.NewEphemeralStore(t, coordtest.T0())
		kind := "miniredis (in process; not a real server's cost)"
		if os.Getenv("ARBOR_VALKEY_SERVER") != "" {
			kind = "ARBOR_VALKEY_SERVER is set but this branch's integtest has no Valkey harness: miniredis"
		}
		drainCell(t, "postgres", kind, coord, eph, rows, sessions)
	})
}

// offsetClock is real time, shifted to start at base.
type offsetClock struct {
	base  time.Time
	began time.Time
}

func (c offsetClock) Now() time.Time { return c.base.Add(time.Since(c.began)) }

func drainCell(t *testing.T, store, stream string, coord domain.CoordinationStore, eph domain.EphemeralStore, rows, sessions int) {
	t.Helper()
	ctx := context.Background()
	at := coordtest.T0()
	var roots []string
	for i := range sessions {
		id := fmt.Sprintf("d-%d", i)
		root := domain.Agent{ID: id + "-root", SessionID: id, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`),
			Modules: map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}, MaxLifetimeAt: at.Add(24 * time.Hour), CreatedAt: at}
		require.NoError(t, coord.CreateSession(ctx, domain.Session{ID: id, EntryAgent: root.ID, Status: domain.SessionRunning, CreatedAt: at,
			Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, []domain.Agent{root},
			[]domain.Message{{ID: id + "-boot", SessionID: id, ToAgent: root.ID, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at}}, nil))
		roots = append(roots, root.ID)
	}
	n := 0
	for c := 0; c*50 < rows; c++ {
		var sends []domain.Send
		for range min(50, rows-c*50) {
			n++
			sends = append(sends, domain.Send{To: domain.ToOutside, Type: "reply", Body: []byte(fmt.Sprintf(`{"text":"reply %07d %s"}`, n, strings.Repeat("x", 40)))})
		}
		agent := roots[c%len(roots)]
		cl, ok, err := coord.ClaimAgent(ctx, agent, "seed", time.Hour, at)
		require.NoError(t, err)
		require.True(t, ok)
		st := domain.Step{Recorded: []byte(`[]`), Send: sends, Done: true}
		for _, m := range cl.Due {
			st.Consumed = append(st.Consumed, m.Seq)
		}
		if cl.Agent.Status == domain.AgentInitializing {
			st.Status = domain.AgentRunning
		}
		require.NoError(t, coord.CommitStep(ctx, domain.StepCommit{AgentID: agent, Epoch: cl.Agent.Epoch, Step: 1, Node: "seed", Out: st}, at))
		require.NoError(t, coord.ReleaseLease(ctx, agent, cl.Agent.Epoch))
	}
	left := func() int {
		b, err := coord.StreamBacklog(ctx, domain.StreamQuery{Limit: 1})
		require.NoError(t, err)
		return len(b)
	}
	require.Equal(t, 1, left(), "the backlog is seeded")

	clock := offsetClock{base: at.Add(time.Hour), began: time.Now()}
	cfg := runtime.DefaultConfig("measure-node")
	node := runtime.New(cfg, runtime.Deps{Coord: coord, Streams: eph, Behavior: echo.Behavior{}, Clock: clock, Timers: runtime.NewFakeTimers(clock)})
	rctx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- node.Run(rctx) }()
	<-node.Ready()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(time.Minute): // a hang guard, never a wait
			t.Error("node did not stop")
		}
	})

	passes, work := 0, time.Duration(0)
	var each []time.Duration
	for left() > 0 {
		require.Less(t, passes, 2000, "a hang guard on the number of passes")
		began := time.Now()
		node.Sweep()
		d := time.Since(began)
		work += d
		each = append(each, d)
		passes++
	}
	out, _ := exec.Command("uptime").Output()
	t.Logf("MEASURE sweep drain: store=%s stream=%s rows=%d sessions=%d interval=%s passes=%d work=%s longest pass=%s | %s",
		store, stream, rows, sessions, cfg.PollInterval*10, passes, work.Round(time.Millisecond), maxOf(each).Round(time.Millisecond), strings.TrimSpace(string(out)))
}

func maxOf(ds []time.Duration) time.Duration {
	var m time.Duration
	for _, d := range ds {
		m = max(m, d)
	}
	return m
}
