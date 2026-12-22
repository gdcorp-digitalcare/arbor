package coordtest

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// What a session ledger row carries of the message or outbox row it is
// (docs/console-handoff.md "Handoff follow-ups, H1"): a message row its
// due time when it is later than its arrival (LedgerEntry.DeliverAt: a
// timer, a scheduled send), an outbox row its audience as the store keeps
// it (LedgerEntry.For), the same on the session read and the snapshot.

// testAMessageRowCarriesItsDueTime: a timer to oneself reads back on its
// message row with its due time; a wake due at once, a message due at its
// arrival, its consumption and every other row carry none.
func testAMessageRowCarriesItsDueTime(t *testing.T, s LedgerStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	_, _, err := s.InsertMessage(ctx, userMsg(f, one, "hi", T0()), T0())
	require.NoError(t, err)
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	later := T0().Add(10 * time.Minute)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true, Send: []domain.Send{
			{To: domain.Address(one.ID), Type: string(domain.KindWake), Body: raw(`{"kind":"checkup"}`), At: later},
			{To: domain.Address(one.ID), Type: string(domain.KindWake), Body: raw(`{"kind":"now"}`)},
		}}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))

	check := func(name string, rows []domain.LedgerEntry) {
		t.Helper()
		var timers int
		for _, e := range rows {
			if e.Entry == "message" && strings.Contains(string(e.Payload), "checkup") {
				timers++
				if assert.NotNil(t, e.DeliverAt, "%s: the timer's row carries its due time", name) {
					assert.True(t, later.Equal(*e.DeliverAt), "%s: due at %s, got %s", name, later, *e.DeliverAt)
				}
				continue
			}
			assert.Nil(t, e.DeliverAt, "%s: %s %s at %d carries no due time", name, e.Entry, e.Kind, e.Pos)
		}
		assert.Equal(t, 1, timers, "%s: the timer's row", name)
	}
	all, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	check("LedgerSince", all)
	snap, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{s1ID}, Ledger: true})
	require.NoError(t, err)
	check("SessionSnapshot", snap.Entries)
}

// testAnOutboxRowCarriesItsAudience: an entry for one participant, one
// for a role and a published fact read back with their audience on their
// outbox rows; an entry for every participant carries the zero value.
func testAnOutboxRowCarriesItsAudience(t *testing.T, s LedgerStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	_, _, err := s.InsertMessage(ctx, userMsg(f, one, "hi", T0()), T0())
	require.NoError(t, err)
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	want := map[string]domain.EntryFor{"all": domain.ForAll, "one": domain.ForParticipant("p1"), "role": domain.ForRole("agent"), "none": domain.ForNone}
	var sends []domain.Send
	for _, k := range []string{"all", "one", "role", "none"} {
		sends = append(sends, domain.OutboxSend(domain.OutboxEvent{AgentID: one.ID, Epoch: c.Agent.Epoch, Kind: "reply", For: want[k], Payload: raw(`{"to":"` + k + `"}`)}))
	}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true, Send: sends}}, T0()))

	check := func(name string, rows []domain.LedgerEntry) {
		t.Helper()
		got := map[string]domain.EntryFor{}
		for _, e := range rows {
			if e.Entry != "outbox" || e.Kind != "reply" {
				assert.Empty(t, e.For, "%s: %s %s at %d carries no audience", name, e.Entry, e.Kind, e.Pos)
				continue
			}
			var p struct {
				To string `json:"to"`
			}
			require.NoError(t, json.Unmarshal(e.Payload, &p))
			got[p.To] = e.For
		}
		assert.Equal(t, want, got, "%s: each outbox row's audience", name)
	}
	all, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	check("LedgerSince", all)
	snap, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{s1ID}, Ledger: true})
	require.NoError(t, err)
	check("SessionSnapshot", snap.Entries)
}

var ledgerRowScenarios = map[string]func(*testing.T, LedgerStore){
	"AMessageRowCarriesItsDueTime":  testAMessageRowCarriesItsDueTime,
	"AnOutboxRowCarriesItsAudience": testAnOutboxRowCarriesItsAudience,
}
