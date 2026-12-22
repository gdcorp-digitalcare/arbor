//go:build integration

package streams_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/plantest"
	"github.com/loaapp/arbor/store/postgres"
)

// A stream's prev, for a session whose stream bindings name no types, is
// read off the rows (outbox_event.prev_pos, agent.out_pos: written with
// each row by its commit), never searched for: the pump's read and the
// heal's read run no backward search of the actor's history, only one
// keyed lookup of one row a carried actor, at 1,200 delivered rows and at
// 12,000 (the longer under ARBOR_PLAN_SURVEY=full, scripts/plan-survey.sh),
// on a connection's first call, in the plan it keeps and in the generic
// plan, with no statistics and after ANALYZE. For a session with a typed
// stream binding (which binding a row is on depends on its kind) the
// search still runs and is bounded as it was: the actor's rows by
// outbox_pos_idx, never the outbox's key, no row removed by a filter
// (at 1,200 delivered rows only: see below).
func TestThePrevOfAnUntypedStreamIsReadOffTheRowNotSearchedFor(t *testing.T) {
	for _, history := range prevHistories(t) {
		for _, typed := range []bool{false, true} {
			name := fmt.Sprintf("%d delivered rows, untyped", history)
			if typed {
				name = fmt.Sprintf("%d delivered rows, a typed binding", history)
			}
			if typed && history > 1200 {
				// not run: at 12,000 delivered rows a typed binding's two reads,
				// planned three ways under the plan capture, took 35 to 38 s on an
				// M5 and over the capture's 60 s on a runner (pull request 272's
				// first run), against 4 s at 1,200: the typed read grows with the
				// session's delivered history. That is the search as it was before
				// prev was written with the row, and a row of docs/tasks.md; this
				// test's subject is the untyped read, held at both sizes
				// (the typed read: 0.116 ms a row walked, 1.4 s at 12,000 rows, linear, and nothing
				// ships a typed stream binding: docs/2026-11-15-report-typed-stream-read.md)
				continue
			}
			t.Run(name, func(t *testing.T) {
				pool, s := prevSeed(t, history, typed)
				checkPrevPlans(t, pool, s, typed)
			})
		}
	}
}

func prevHistories(t *testing.T) []int {
	if os.Getenv("ARBOR_PLAN_SURVEY") == "full" {
		return []int{1200, 12000}
	}
	return []int{1200}
}

// prevSeed is 20 other sessions of 20 delivered replies and "mine": an
// exposed root with history delivered replies and 30 rows not yet
// delivered; with typed, a binding that names a type, made after them.
func prevSeed(t *testing.T, history int, typed bool) (*pgxpool.Pool, *postgres.CoordinationStore) {
	t.Helper()
	ctx := context.Background()
	pool := newPlanPool(t)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	for i := range 20 {
		chattySession(t, s, fmt.Sprintf("other-%d", i), 20, 0)
	}
	chattySession(t, s, "mine", history, 30)
	if typed {
		at := coordtest.T0()
		inst := domain.Agent{ID: "mine-inst", SessionID: "mine", DefinitionURN: "seed:inst:1", Name: domain.InstanceName("inst", "k"), InstanceKey: "k",
			Modules: map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}, Status: domain.AgentInitializing, State: []byte(`{}`),
			MaxLifetimeAt: at.Add(24 * time.Hour), CreatedAt: at}
		_, _, err := s.EnsureRootInstance(ctx, domain.RootInstance{Agent: inst, Definition: "inst",
			Boot: domain.Message{ID: "mine-inst-boot", SessionID: "mine", ToAgent: inst.ID, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at},
			Bindings: []domain.Binding{{ID: "a-typed", Session: "mine", Source: domain.BindingSource{Kind: domain.BindActor, Actor: "mine-root"}, Types: []string{"line"},
				Target: domain.BindingTarget{Stream: "mine-root"}, Made: domain.MadeByDefinition}}}, at)
		require.NoError(t, err)
	}
	return pool, s
}

func checkPrevPlans(t *testing.T, pool *pgxpool.Pool, s *postgres.CoordinationStore, typed bool) {
	t.Helper()
	ctx := context.Background()
	all, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: "mine", Stream: "mine-root", Delivered: true})
	require.NoError(t, err)
	require.Greater(t, len(all), 100)
	cursor := all[len(all)/2].Pos
	calls := []struct {
		name, call string
		args       []any
	}{
		{"the pump's read", `SELECT * FROM stream_backlog('mine', '', 0, false, NULL, 500)`, nil},
		{"the heal's read", `SELECT * FROM stream_backlog($1, $2, $3, true, NULL, $4)`, []any{"mine", "mine-root", cursor, 100}},
	}
	plantest.WithAndWithoutStatistics(t, pool, func(t *testing.T, way string) {
		for _, c := range calls {
			plans := plantest.ProcedurePlans(t, pool, c.call, c.args...)
			for _, p := range []struct {
				which string
				plans []string
			}{{"the first call", plans.First}, {"the kept plan", plans.Kept}, {"the generic plan", plans.Generic}} {
				name := way + ", " + c.name + ", " + p.which
				var search, lookup []string
				for _, st := range p.plans {
					switch {
					case strings.Contains(st, prevSearchMarker):
						search = append(search, st)
					case strings.Contains(st, prevLookupMarker):
						lookup = append(lookup, st)
					}
				}
				if typed {
					assert.NotEmpty(t, search, "%s: a typed binding's prev is still searched for", name)
					assert.Empty(t, lookup, "%s: no lookup of a prev off the row for a typed binding", name)
					for _, st := range search {
						for _, node := range plantest.OutboxNodes(st) {
							assert.NotContains(t, node, "outbox_event_pkey", "%s: the outbox's key walked: %s", name, node)
							assert.NotContains(t, node, "Seq Scan", "%s: the outbox scanned: %s", name, node)
							assert.NotRegexp(t, `Rows Removed by Filter: [1-9]`, node, "%s: another actor's rows read and dropped: %s", name, node)
						}
					}
					continue
				}
				assert.Empty(t, search, "%s: no backward search of the actor's history for an untyped binding", name)
				assert.NotEmpty(t, lookup, "%s: the prev is read off the row (one keyed lookup a carried actor)", name)
				for _, st := range lookup {
					rows := 0
					for _, node := range plantest.OutboxNodes(st) {
						assert.Contains(t, node, "outbox_pos_idx", "%s: the lookup seeks the actor's rows by position: %s", name, node)
						assert.NotContains(t, node, "outbox_event_pkey", "%s: the outbox's key walked: %s", name, node)
						assert.NotContains(t, node, "Seq Scan", "%s: the outbox scanned: %s", name, node)
						if m := planRowsRe.FindStringSubmatch(node); m != nil {
							var n, loops int
							fmt.Sscan(m[1], &n)
							fmt.Sscan(m[2], &loops)
							rows += n * loops
						}
					}
					assert.LessOrEqual(t, rows, 1, "%s: one row read for the one actor: %s", name, st)
				}
			}
		}
	})
}
