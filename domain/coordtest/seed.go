package coordtest

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// SeedConversations writes sessions sessions of two actors each (a root and
// a peer granted to each other) through turns turns, every turn a step of
// each that consumes what it was sent, records an entry, sends the other a
// message, records a platform event, and the root a reply outside: every
// kind of row an actor's own ledger points at (processed, step, message,
// event, outbox), five per turn of the root's. Session ids are prefix-s<i>, the root prefix-s<i>-root, the
// peer prefix-s<i>-peer. It is for a test or a benchmark that reads one
// actor's ledger beside many others' (the load test's finding: that read
// scanned the whole database).
func SeedConversations(tb testing.TB, s domain.CoordinationStore, prefix string, sessions, turns int) {
	tb.Helper()
	ctx := context.Background()
	at := T0()
	const node, ttl = "seed-node", 24 * time.Hour
	entry := func(id string, turn int) []byte {
		return []byte(fmt.Sprintf(`[{"type":"message","role":"assistant","content":"%s says %d"}]`, id, turn))
	}
	for i := range sessions {
		sid := fmt.Sprintf("%s-s%d", prefix, i)
		root, peer := sid+"-root", sid+"-peer"
		agents := []domain.Agent{
			{ID: root, SessionID: sid, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`),
				Granted: []domain.Address{domain.Address(peer)}, MaxLifetimeAt: at.Add(ttl), CreatedAt: at},
			{ID: peer, SessionID: sid, DefinitionURN: "seed:peer:1", Status: domain.AgentInitializing, State: []byte(`{}`),
				Granted: []domain.Address{domain.Address(root)}, MaxLifetimeAt: at.Add(ttl), CreatedAt: at},
		}
		boots := []domain.Message{
			{ID: root + "-boot", SessionID: sid, ToAgent: root, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at},
			{ID: peer + "-boot", SessionID: sid, ToAgent: peer, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at},
		}
		ses := domain.Session{ID: sid, EntryAgent: root, Status: domain.SessionRunning, CreatedAt: at,
			Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}
		require.NoError(tb, s.CreateSession(ctx, ses, agents, boots, nil))
		for turn := 1; turn <= turns; turn++ {
			for _, a := range []struct{ id, other string }{{root, peer}, {peer, root}} {
				c, ok, err := s.ClaimAgent(ctx, a.id, node, ttl, at)
				require.NoError(tb, err)
				require.True(tb, ok, "claim %s turn %d", a.id, turn)
				st := domain.Step{
					Recorded: entry(a.id, turn),
					Send: []domain.Send{
						{To: domain.Address(a.other), Type: string(domain.KindPeerMsg), Body: []byte(`{"text":"a note"}`)},
						domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventGuardrailWarn, Payload: []byte(`{}`)}),
					},
					State: []byte(fmt.Sprintf(`{"turn":%d}`, turn)),
					Done:  true,
				}
				if a.id == root {
					st.Send = append(st.Send, domain.Send{To: domain.ToOutside, Type: "reply", Body: []byte(`{"text":"a reply"}`)})
				}
				for _, m := range c.Due {
					st.Consumed = append(st.Consumed, m.Seq)
				}
				if c.Agent.Status == domain.AgentInitializing {
					st.Status = domain.AgentRunning
				}
				require.NoError(tb, CommitStamped(ctx, s, c.Due, domain.StepCommit{AgentID: a.id, Epoch: c.Agent.Epoch, Step: 1, Node: node, Out: st}, at))
			}
		}
	}
}
