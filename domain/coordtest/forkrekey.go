package coordtest

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// testForkOfAForkRekeysOnce: a fork re-keys the actor ids inside what it
// copies as domain.RekeyIDs does, one pass over the text, every store alike,
// whatever the new ids are: a new id that holds an old one as a token (the
// fork's <id>~f1 holds <id>) is written once, never re-keyed again by a
// shorter key (Postgres's _fork_rekey applied its keys one after another).
// The fork of the fork reads its origin's copied rows through the composed
// map (domain.ComposeForkIDs), where that is the case.
func testForkOfAForkRekeysOnce(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	body := raw(`{"agent_id":"` + one.ID + `","peer":"` + f.two.ID + `"}`)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[{"agent_id":"` + one.ID + `"}]`), Done: true,
			Send: []domain.Send{{To: domain.ToOutside, Type: domain.OutboxCallWaiting, Body: body}}}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))

	// every new id holds its old one as a token
	at := lastPos(t, s, s1ID)
	f1 := beside(s1ID, id("fork"))
	ids1 := map[string]string{one.ID: one.ID + "~f1", f.two.ID: f.two.ID + "~f1"}
	_, err = s.ForkSession(ctx, domain.ForkCmd{From: s1ID, At: at, NewID: f1, AgentIDs: ids1, BindingIDs: map[string]string{}, By: "op-1"}, T0().Add(time.Minute))
	require.NoError(t, err)
	// the first fork's own row names its actor by the fork's id: in the fork
	// of the fork that text holds the longer key, which re-keys to a value
	// holding the shorter one
	fone := ids1[one.ID]
	c, ok, err = s.ClaimAgent(ctx, fone, nodeA, ttl, T0().Add(time.Minute))
	require.NoError(t, err)
	require.True(t, ok)
	own := raw(`{"agent_id":"` + fone + `","peer":"` + ids1[f.two.ID] + `"}`)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: fone, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[{"agent_id":"` + fone + `"}]`), Done: true,
			Send: []domain.Send{{To: domain.ToOutside, Type: domain.OutboxCallSettled, Body: own}}}}, T0().Add(time.Minute)))
	require.NoError(t, s.ReleaseLease(ctx, fone, c.Agent.Epoch))
	f2 := beside(f1, id("fork"))
	ids2 := map[string]string{ids1[one.ID]: ids1[one.ID] + "~f2", ids1[f.two.ID]: ids1[f.two.ID] + "~f2"}
	_, err = s.ForkSession(ctx, domain.ForkCmd{From: f1, At: lastPos(t, s, f1), NewID: f2, AgentIDs: ids2, BindingIDs: map[string]string{}, By: "op-1"}, T0().Add(2*time.Minute))
	require.NoError(t, err)

	for _, c := range []struct {
		session, one, two string
	}{
		{f1, ids1[one.ID], ids1[f.two.ID]},
		{f2, ids2[ids1[one.ID]], ids2[ids1[f.two.ID]]},
	} {
		led, err := s.LedgerSince(ctx, c.session, 0, 0)
		require.NoError(t, err)
		var payloads, entries []string
		for _, e := range led {
			switch {
			case e.Entry == "outbox" && (e.Kind == domain.OutboxCallWaiting || e.Kind == domain.OutboxCallSettled):
				payloads = append(payloads, string(e.Payload))
			case e.Entry == domain.EntryStep && e.Step != nil && strings.Contains(string(e.Step.Entries), "agent_id"):
				entries = append(entries, string(e.Step.Entries))
			}
		}
		const want = 2 // the origin's row and the first fork's own (copied into the second)
		require.Len(t, payloads, want, "%s copies the outbox rows", c.session)
		for _, p := range payloads {
			assert.JSONEq(t, `{"agent_id":"`+c.one+`","peer":"`+c.two+`"}`, p, "%s: each id re-keyed once", c.session)
		}
		require.Len(t, entries, want, "%s copies the steps", c.session)
		for _, e := range entries {
			assert.JSONEq(t, `[{"agent_id":"`+c.one+`"}]`, e, "%s: the step's entries re-keyed once", c.session)
		}
	}
}

// testForkWithOverlappingIDsRekeysAsRekeyIDs: a fork whose actor ids overlap
// in a text (one id's later part begins another, running past its end)
// re-keys its copied rows as domain.RekeyIDs does, left to right, on every
// store: Postgres records the overlap at the fork's write and re-keys that
// fork's rows by its one pass (session.fork_rekey_one_pass); a raw control
// character in a copied row (which a sequential pass's marks would meet) is
// re-keyed the same.
func testForkWithOverlappingIDsRekeysAsRekeyIDs(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	a, b, c, d := id("a"), id("b"), id("c"), id("d")
	short, long := a+"~"+b, b+"~"+c+"~"+d
	ses := domain.Session{ID: s1ID, Definition: domain.Definition{App: "care", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: T0()}
	agents := []domain.Agent{
		{ID: short, SessionID: s1ID, DefinitionURN: "care:short:1", Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: T0().Add(time.Hour), CreatedAt: T0()},
		{ID: long, SessionID: s1ID, DefinitionURN: "care:long:1", Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: T0().Add(time.Hour), CreatedAt: T0()},
	}
	require.NoError(t, s.CreateSession(ctx, ses, agents, nil, nil))
	text := short + "~" + c + "~" + d // the short id first, the long one starting inside it
	cl, ok, err := s.ClaimAgent(ctx, short, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: short, Epoch: cl.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[{"t":"` + text + `"},{"t":"` + "\x01 " + long + `"}]`),
			Send: []domain.Send{{To: domain.ToOutside, Type: domain.OutboxCallWaiting, Body: raw(`{"t":"` + text + `"}`)}}}}, T0()))
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: short, Epoch: cl.Agent.Epoch, Step: 2, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Done: true}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, short, cl.Agent.Epoch))

	f1 := beside(s1ID, id("fork"))
	ids := map[string]string{short: id("ns"), long: id("nl")}
	_, err = s.ForkSession(ctx, domain.ForkCmd{From: s1ID, At: lastPos(t, s, s1ID), NewID: f1, AgentIDs: ids, BindingIDs: map[string]string{}, By: "op-1"}, T0().Add(time.Minute))
	require.NoError(t, err)
	led, err := s.LedgerSince(ctx, f1, 0, 0)
	require.NoError(t, err)
	var payload, entries string
	for _, e := range led {
		switch {
		case e.Entry == "outbox" && e.Kind == domain.OutboxCallWaiting:
			payload = string(e.Payload)
		case e.Entry == domain.EntryStep && e.Step != nil && strings.Contains(string(e.Step.Entries), `"t"`):
			entries = string(e.Step.Entries)
		}
	}
	require.NotEmpty(t, payload)
	require.NotEmpty(t, entries)
	assert.JSONEq(t, domain.RekeyIDs(`{"t":"`+text+`"}`, ids), payload, "re-keyed left to right, as RekeyIDs")
	assert.Equal(t, domain.RekeyIDs(`[{"t":"`+text+`"},{"t":"`+"\x01 "+long+`"}]`, ids), entries, "and the row holding a raw control character")
}
