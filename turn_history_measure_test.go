//go:build measure

package arbor_test

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/postgres"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// timedReads times every ActorLedger read, and apart the history walk's own
// (back from the head at the first page's limit).
type timedReads struct {
	domain.CoordinationStore
	mu      sync.Mutex
	history time.Duration
	reads   int
}

func (s *timedReads) ActorLedger(ctx context.Context, sessionID, agentID string, from int64, limit int, backward bool) ([]domain.ActorEntry, error) {
	t0 := time.Now()
	es, err := s.CoordinationStore.ActorLedger(ctx, sessionID, agentID, from, limit, backward)
	if backward && from <= 0 && limit == domain.LedgerFirstPage {
		s.mu.Lock()
		s.history += time.Since(t0)
		s.reads++
		s.mu.Unlock()
	}
	return es, err
}

func (s *timedReads) take() (time.Duration, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, n := s.history, s.reads
	s.history, s.reads = 0, 0
	return d, n
}

// K-60's history item: what a turn's history read costs beside the turn, on
// each store, at 60 turns of history (past a whole page of the root's
// ledger). A message's turns are their arbor.turn spans' durations summed
// (the claim to the release, the harness's waits not in them).
//
//	go test -tags measure -run '^TestMeasureATurnsHistoryRead$' -count=1 -v -timeout 30m .
func TestMeasureATurnsHistoryRead(t *testing.T) {
	ctx := context.Background()
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	stores := []struct {
		name string
		open func(t *testing.T) domain.CoordinationStore
	}{
		{"memory", func(*testing.T) domain.CoordinationStore { return memory.NewCoordinationStore() }},
		{"sqlite", func(t *testing.T) domain.CoordinationStore {
			s := arbortest.OpenSQLite(t, filepath.Join(t.TempDir(), "history.db"))
			t.Cleanup(func() { _ = s.Close() })
			return s
		}},
		{"postgres", func(t *testing.T) domain.CoordinationStore {
			s, err := postgres.NewCoordinationStore(ctx, integtest.NewPool(t, url))
			require.NoError(t, err)
			return s
		}},
	}
	const warm, measured = 60, 300
	for _, st := range stores {
		t.Run(st.name, func(t *testing.T) {
			coord := &timedReads{CoordinationStore: st.open(t)}
			n := arbortest.New(t, arbortest.WithResponder(func(model.Request) scripted.Reply { return scripted.Text("ok") }),
				arbortest.WithArborOptions(arbor.WithStores(coord, memory.NewEphemeralStore(), memory.NewArtifactStore(), nil),
					// the prior hook's store read is the tests', not the turn's
					arbor.WithPriorCheck(nil)))
			app := n.PublishDir("examples/seed/03-labels")
			n.PutSettingsFile("examples/seed/03-labels/settings.yaml")
			cust := n.Identity("cust-1", domain.AudienceCustomer)
			ses := n.OpenAs(cust, app, nil)
			say := func() {
				front := n.Say(ses.Session.ID, "front", "hello", cust)
				n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) > 0 })
				n.WaitQuiet(ses.Session.ID)
			}
			for range warm {
				say()
			}
			// the turns' own time: the arbor.turn spans' durations the message
			// woke (the harness's waits are not in them)
			seen := map[string]bool{}
			turnTime := func() (time.Duration, int) {
				require.NoError(t, n.App.Telemetry.ForceFlush(ctx))
				var d time.Duration
				k := 0
				for _, sp := range n.App.Telemetry.Store().Spans(telemetry.Query{NamePrefix: "arbor.turn"}) {
					if sp.Name != "arbor.turn" || seen[sp.SpanID] {
						continue
					}
					seen[sp.SpanID] = true
					d += sp.End.Sub(sp.Start)
					k++
				}
				return d, k
			}
			turnTime()
			var reads, turns []time.Duration
			count, nturns := 0, 0
			for range measured {
				coord.take()
				say()
				td, tk := turnTime()
				turns = append(turns, td)
				nturns += tk
				d, k := coord.take()
				reads = append(reads, d)
				count += k
			}
			slices.Sort(reads)
			slices.Sort(turns)
			med := func(ds []time.Duration) time.Duration { return ds[len(ds)/2] }
			p95 := func(ds []time.Duration) time.Duration { return ds[len(ds)*95/100] }
			fmt.Printf("MEASURE history read | %s | turns a message %.2f | reads a message %.2f | read p50 %v p95 %v | turns' time a message p50 %v p95 %v | share p50 %.1f%%\n",
				st.name, float64(nturns)/measured, float64(count)/measured, med(reads), p95(reads), med(turns), p95(turns),
				100*float64(med(reads))/float64(med(turns)))
		})
	}
}
