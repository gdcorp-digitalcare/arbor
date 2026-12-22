//go:build measure

package load_test

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"slices"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// The cost of one calls listing (GET …/calls, usecase.ListCalls) for a
// session whose one agent holds 1, 10 and 100 client calls, waiting and
// then all answered and not yet taken, on SQLite and on Postgres: the
// median of MEASURE_RUNS (default 50) listings' wall time, and the rows
// each listing read from the store, by read (counted by a wrapper over
// the kernel's store). It asserts nothing about time. Not part of any
// suite (build tag measure):
//
//	go test -tags measure -run '^TestMeasureTheCallsListing$' -count=1 -v ./tests/load/

const listCallsApp = `import { agent, bundle, clientTool } from '@arbor/sdk';

const desk = agent('desk', { instructions: 'You book.' })
  .wake('chat')
  .tool(clientTool({ name: 'pick_slot', description: 'Ask for a slot.', params: { type: 'object' } }));

export default bundle({ app: 'listcalls', roots: [desk], session: { exposed: [desk] } });
`

// countingCoord counts what ListCalls reads: the actors listed, the
// actor-ledger entries, the inbox's due messages, the session-ledger rows.
type countingCoord struct {
	domain.CoordinationStore
	agents, actorLedger, due, ledger atomic.Int64
	calls                            atomic.Int64
}

func (c *countingCoord) ListAgents(ctx context.Context, sessionID string) ([]domain.Agent, error) {
	c.calls.Add(1)
	out, err := c.CoordinationStore.ListAgents(ctx, sessionID)
	c.agents.Add(int64(len(out)))
	return out, err
}

func (c *countingCoord) ActorLedger(ctx context.Context, sessionID, agentID string, from int64, limit int, backward bool) ([]domain.ActorEntry, error) {
	c.calls.Add(1)
	out, err := c.CoordinationStore.ActorLedger(ctx, sessionID, agentID, from, limit, backward)
	c.actorLedger.Add(int64(len(out)))
	return out, err
}

func (c *countingCoord) PeekDue(ctx context.Context, agentID string, now time.Time) ([]domain.Message, error) {
	c.calls.Add(1)
	out, err := c.CoordinationStore.PeekDue(ctx, agentID, now)
	c.due.Add(int64(len(out)))
	return out, err
}

func (c *countingCoord) LedgerSince(ctx context.Context, sessionID string, afterPos int64, limit int) ([]domain.LedgerEntry, error) {
	c.calls.Add(1)
	out, err := c.CoordinationStore.LedgerSince(ctx, sessionID, afterPos, limit)
	c.ledger.Add(int64(len(out)))
	return out, err
}

func (c *countingCoord) reset() {
	c.agents.Store(0)
	c.actorLedger.Store(0)
	c.due.Store(0)
	c.ledger.Store(0)
	c.calls.Store(0)
}

func TestMeasureTheCallsListing(t *testing.T) {
	runs := measureEnv(t, "MEASURE_RUNS", 50)
	t.Logf("GOMAXPROCS %d, NumCPU %d, %d listings a cell", runtime.GOMAXPROCS(0), runtime.NumCPU(), runs)
	pgURL, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	type store struct {
		name string
		open func(t *testing.T) []arbortest.Option
	}
	stores := []store{
		{"sqlite", func(t *testing.T) []arbortest.Option { return []arbortest.Option{arbortest.WithSQLite()} }},
		{"postgres", func(t *testing.T) []arbortest.Option {
			coord := integtest.NewCoordinationStore(t, pgURL)
			eph, _ := integtest.NewEphemeralStore(t, arbortest.Start)
			return []arbortest.Option{arbortest.WithStart(arbortest.Start), arbortest.WithArborOptions(arbor.WithStores(coord, eph, memory.NewArtifactStore(), nil))}
		}},
	}
	for _, st := range stores {
		for _, n := range []int{1, 10, 100} {
			t.Run(fmt.Sprintf("%s/%d", st.name, n), func(t *testing.T) { measureListing(t, st.open(t), n, runs) })
		}
	}
}

func measureListing(t *testing.T, opts []arbortest.Option, calls, runs int) {
	respond := func(req model.Request) scripted.Reply {
		if scripted.CalledSinceUser(req, "pick_slot") {
			return scripted.Text("booked")
		}
		var cs []scripted.Call
		for i := 0; i < calls; i++ {
			cs = append(cs, scripted.Call{Name: "pick_slot", Args: map[string]any{"n": i}})
		}
		return scripted.Calls(cs...)
	}
	node := arbortest.New(t, append(opts, arbortest.WithResponder(respond))...)
	app := node.Publish(fstest.MapFS{"app.ts": {Data: []byte(listCallsApp)}})
	node.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf([]domain.Audience{domain.AudienceService, domain.AudienceEmployee})}})
	svc := arbortest.ServiceCaller
	sid := node.Open(app, nil).Session.ID
	desk := node.Say(sid, "desk", "book", svc)
	var held domain.HoldState
	node.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		h, ok := domain.HeldOf(arbortest.AgentOf(t, r, desk).State)
		held = h
		return ok && len(h.Calls) == calls && arbortest.Quiet(r)
	})
	cc := &countingCoord{CoordinationStore: node.App.Stores.Coord}
	list := usecase.ListCalls{Coord: cc, Clock: node.App.Clock, Dev: true}
	ctx := svc.Context(context.Background())
	measure := func(phase, want string) {
		var times []time.Duration
		cc.reset()
		for i := 0; i < runs; i++ {
			start := time.Now()
			got, err := arbortest.Call0(ctx, node.App.Stores.Coord, sid, list.Do)
			times = append(times, time.Since(start))
			require.NoError(t, err)
			require.Len(t, got, calls)
			require.Equal(t, want, got[0].State)
		}
		slices.Sort(times)
		r := int64(runs)
		t.Logf("%s %-20s calls=%3d median=%-10s p90=%-10s per listing: store reads %d, agents %d, actor-ledger entries %d, due messages %d, ledger rows %d",
			t.Name(), phase, calls, times[len(times)/2], times[len(times)*9/10], cc.calls.Load()/r, cc.agents.Load()/r, cc.actorLedger.Load()/r, cc.due.Load()/r, cc.ledger.Load()/r)
	}
	measure("waiting", usecase.CallWaiting)

	// every call answered, nothing taken yet: the node stops first
	node.Stop()
	for _, c := range held.Calls {
		payload, err := json.Marshal(map[string]any{"subtype": domain.ClientEventCallAnswer, "call_id": c.CallID, "result": map[string]string{"slot": "tuesday"}})
		require.NoError(t, err)
		_, err = arbortest.CallAs(ctx, node.App.PostMessage.Coord, sid, "", node.App.PostMessage.Do,
			usecase.PostMessageCmd{AgentID: desk, Kind: domain.KindClientEvent, Payload: payload})
		require.NoError(t, err)
	}
	measure("answered", usecase.CallAnswered)

	// and 100 other messages pending beside them (user messages that
	// arrived while nothing ran): the inbox the listing reads grows
	for i := 0; i < 100; i++ {
		payload, err := json.Marshal(map[string]string{"text": fmt.Sprintf("still there? %d", i)})
		require.NoError(t, err)
		_, err = arbortest.CallAs(ctx, node.App.PostMessage.Coord, sid, "", node.App.PostMessage.Do,
			usecase.PostMessageCmd{AgentID: desk, Payload: payload})
		require.NoError(t, err)
	}
	measure("answered+100 pending", usecase.CallAnswered)
}
