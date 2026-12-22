//go:build measure

package load_test

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/postgres"
)

// The session views' `last` from an actor's own ledger head: what a seek per
// actor costs on a 40-actor view beside the tail read the views already make
// (usecase.SessionViewTail rows). One actor steps once and goes quiet; the
// rest step every round, so the quiet one falls out of the tail.
//
//	go test -tags measure -run '^TestMeasureActorLast$' -count=1 -v -timeout 60m ./tests/load/
func TestMeasureActorLast(t *testing.T) {
	const actors, tail = 40, 500
	ctx := context.Background()
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	fmt.Printf("MEASURE actor last | store | rows | tail read | 40 seeks | 1 seek | missing from tail |\n")
	for _, total := range []int{15000, 100000} {
		rounds := max(1, total/(actors*4))
		stores := []struct {
			name string
			open func() domain.CoordinationStore
		}{
			{"memory", func() domain.CoordinationStore { return memory.NewCoordinationStore() }},
			{"sqlite", func() domain.CoordinationStore {
				s := arbortest.OpenSQLite(t, filepath.Join(t.TempDir(), fmt.Sprintf("last-%d.db", total)))
				t.Cleanup(func() { _ = s.Close() })
				return s
			}},
			{"postgres", func() domain.CoordinationStore {
				s, err := postgres.NewCoordinationStore(ctx, integtest.NewPool(t, url))
				require.NoError(t, err)
				return s
			}},
		}
		for _, st := range stores {
			s := st.open()
			sid := fmt.Sprintf("last-%s-%d", st.name, total)
			ids := seedQuiet(t, s, sid, actors, rounds)
			all, err := s.LedgerSince(ctx, sid, 0, 0)
			require.NoError(t, err)
			head := all[len(all)-1].Pos
			page, err := s.LedgerSince(ctx, sid, max(head-tail, 0), tail)
			require.NoError(t, err)
			inTail := map[string]bool{}
			for _, e := range page {
				if e.Entry == domain.EntryStep && e.Step != nil {
					inTail[e.Step.AgentID] = true
				}
			}
			var missing []string
			for _, id := range ids {
				if !inTail[id] {
					missing = append(missing, id)
				}
			}
			seek := func(id string) {
				es, err := s.ActorLedger(ctx, sid, id, 0, 8, true)
				require.NoError(t, err)
				for _, e := range es {
					if e.Kind == domain.ActorRecorded {
						return
					}
				}
				t.Fatalf("%s: no recorded entry in its last 8", id)
			}
			med := func(f func()) time.Duration {
				var ds []time.Duration
				for range 7 {
					t0 := time.Now()
					f()
					ds = append(ds, time.Since(t0))
				}
				slices.Sort(ds)
				return ds[3]
			}
			read := med(func() {
				_, err := s.LedgerSince(ctx, sid, max(head-tail, 0), tail)
				require.NoError(t, err)
			})
			every := med(func() {
				for _, id := range ids {
					seek(id)
				}
			})
			one := med(func() { seek(ids[0]) })
			fmt.Printf("MEASURE actor last | %s | %d | %s | %s | %s | %d |\n", st.name, len(all), read, every, one, len(missing))
		}
	}
}

// seedQuiet opens a session of actors that each step once, then has every
// actor but the first step each further round.
func seedQuiet(tb testing.TB, s domain.CoordinationStore, sid string, actors, rounds int) []string {
	tb.Helper()
	ctx := context.Background()
	at := coordtest.T0()
	const node, ttl = "last-node", 24 * time.Hour
	var ags []domain.Agent
	var boots []domain.Message
	var ids []string
	for i := range actors {
		id := fmt.Sprintf("%s-a%04d", sid, i)
		ids = append(ids, id)
		ags = append(ags, domain.Agent{ID: id, SessionID: sid, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`), MaxLifetimeAt: at.Add(ttl), CreatedAt: at})
		boots = append(boots, domain.Message{ID: id + "-boot", SessionID: sid, ToAgent: id, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at})
	}
	ses := domain.Session{ID: sid, EntryAgent: ags[0].ID, Status: domain.SessionRunning, CreatedAt: at,
		Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}
	require.NoError(tb, s.CreateSession(ctx, ses, ags, boots, nil))
	for round := 0; round < rounds; round++ {
		for i, a := range ags {
			if round > 0 && i == 0 {
				continue
			}
			if round > 0 {
				_, _, err := s.InsertMessage(ctx, domain.Message{ID: fmt.Sprintf("%s-m%d", a.ID, round), SessionID: sid, ToAgent: a.ID, Kind: domain.KindUserMsg,
					Payload: []byte(`{"text":"again"}`), DeliverAt: at, CreatedAt: at}, at)
				require.NoError(tb, err)
			}
			c, ok, err := s.ClaimAgent(ctx, a.ID, node, ttl, at)
			require.NoError(tb, err)
			require.True(tb, ok, "claim %d", i)
			st := domain.Step{Recorded: []byte(`[{"type":"message","role":"assistant","content":"hi"}]`), State: []byte(`{}`), Done: true,
				Send: []domain.Send{{To: domain.ToOutside, Type: "reply", Body: []byte(`{"text":"a reply"}`)}}}
			for _, m := range c.Due {
				st.Consumed = append(st.Consumed, m.Seq)
			}
			if c.Agent.Status == domain.AgentInitializing {
				st.Status = domain.AgentRunning
			}
			require.NoError(tb, s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: 1, Node: node, Out: st}, at))
		}
	}
	return ids
}
