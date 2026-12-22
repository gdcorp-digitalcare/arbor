//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/plantest"
)

// create_session's read of a partition's erasing mark (_partition_not_erasing)
// is a probe of partition_erasing's primary key, one entry, never a scan of
// the marks, with no statistics (a fresh connection, then the plan the
// connection keeps) and analyzed, on a table of 500 marks.
func TestThePartitionErasingMarkIsReadByItsKey(t *testing.T) {
	ctx := context.Background()
	base := newPlanPool(t)
	h := newHeld(t, base)
	for i := 0; i < 500; i++ {
		require.NoError(t, h.s.MarkPartitionErasing(ctx, fmt.Sprintf("app%d", i%7), fmt.Sprintf("p%03d", i), plantest.SeedTime().Add(-1)))
	}
	n := 0
	open := func(h *held) error {
		n++
		id := fmt.Sprintf("erasing-%d", n)
		at := plantest.SeedTime()
		root := domain.Agent{ID: id + "-root", SessionID: id, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`), MaxLifetimeAt: at.Add(30 * 24 * time.Hour), CreatedAt: at}
		return h.s.CreateSession(ctx, domain.Session{ID: id, EntryAgent: root.ID, Status: domain.SessionRunning, CreatedAt: at,
			Definition: domain.Definition{App: "app3", Release: "1.0.0", Build: "b1", Partition: "p003"}}, []domain.Agent{root},
			[]domain.Message{{ID: id + "-boot", SessionID: id, ToAgent: root.ID, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at}}, nil)
	}
	check := func(state string, h *held) {
		plans, err := h.explain(t, func() error { return open(h) })
		require.NoError(t, err)
		var read []string
		for _, p := range plans {
			if p.fn == "_partition_not_erasing" && strings.Contains(p.plan, "partition_erasing") {
				read = append(read, p.plan)
			}
		}
		require.NotEmpty(t, read, "%s: the mark's read explained", state)
		for _, p := range read {
			t.Logf("%s:\n%s", state, p)
			assert.Contains(t, p, "Index Scan using partition_erasing_pkey on partition_erasing", state)
			assert.NotContains(t, p, "Seq Scan", state)
		}
	}
	check("no statistics, first call", h)
	for i := 0; i < 6; i++ {
		require.NoError(t, open(h))
	}
	check("no statistics, the plan kept", h)
	_, err := base.Exec(ctx, `ANALYZE partition_erasing`)
	require.NoError(t, err)
	check("analyzed, the plan kept", h)
	check("analyzed, a fresh connection", newHeld(t, base))
}
