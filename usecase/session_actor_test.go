package usecase_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// view/topology/actors/{name} is one actor whole: the tree's row, its
// urn, turns, what waits on a human in it, its own spend after each of
// its steps, its inbox (what no step consumed) and outbox, its bindings,
// claim, lifetime, state and ledger, found by display name or id.
func TestSessionActorView_OneActorWhole(t *testing.T) {
	f := newViewFixture()
	f.get.Agents[0].TurnCount, f.get.Agents[0].FailedTurns, f.get.Agents[0].StateRelease = 4, 1, "1.2.0"
	f.get.Agents[0].State = []byte(`{"n":2}`)
	ops := domain.SessionCaller(employee, f.session)
	v, err := f.views().Actor(context.Background(), ops, "front")
	require.NoError(t, err)

	assert.Equal(t, "front-1", v.Actor.ID)
	assert.Equal(t, "desk:front:1", v.URN)
	assert.Equal(t, usecase.ActorTurns{Count: 4, Failed: 1}, v.Turns)
	assert.Equal(t, []int64{500, 700}, v.Series, "its own spend after each of its steps, ending at what it spent")
	require.NotNil(t, v.Inbox)
	assert.Equal(t, 1, v.Inbox.Waiting, "the customer's message no step of the tail consumed")
	require.Len(t, v.Inbox.Messages, 1)
	assert.Equal(t, "user_msg", v.Inbox.Messages[0].Kind)
	assert.Equal(t, map[string]int{"peer_msg": 1}, v.Outbox.ByKind)
	assert.Equal(t, []string{"scout-1"}, v.Bindings.Children)
	assert.Equal(t, []usecase.TopologyEdge{{Kind: "peer", From: "front-1", To: "archivist-1", Via: "@root:archivist"}}, v.Bindings.Peers)
	assert.Nil(t, v.Bindings.Parent, "a root has none")
	assert.Equal(t, &usecase.ActorClaim{Holder: "n1", Epoch: 4, ExpiresAt: f.get.Agents[0].LeaseExpiresAt, Live: true}, v.Claim)
	assert.Equal(t, &usecase.ActorStateDoc{Document: []byte(`{"n":2}`), Release: "1.2.0", Step: 12}, v.State)
	require.NotNil(t, v.Ledger)
	assert.Equal(t, 2, v.Ledger.Steps)
	assert.EqualValues(t, 300, v.Ledger.CostMicros)
	require.Len(t, v.Ledger.Recent, 2)
	assert.EqualValues(t, 12, v.Ledger.Recent[1].SessionStep)
	require.NotNil(t, v.Spend)
	assert.Equal(t, 1, v.Actor.Inbox.Waiting, "the tree's row carries the inbox's count")

	scout, err := f.views().Actor(context.Background(), ops, "scout-1")
	require.NoError(t, err)
	require.Len(t, scout.Needs, 1)
	assert.Equal(t, "held", scout.Needs[0].Kind)
	assert.Equal(t, "front-1", scout.Bindings.Parent.ID)
	assert.Equal(t, 1, scout.Ledger.Held, "its held call's mark")

	_, err = f.views().Actor(context.Background(), ops, "nobody")
	assert.True(t, domain.HasCode(err, "not_found"))

	// a participant reads the actor without the journal's parts
	ana := domain.SessionCaller(domain.Identity{Subject: "ana", Audience: domain.AudienceCustomer}, f.session)
	pv, err := f.views().Actor(context.Background(), ana, "front")
	require.NoError(t, err)
	assert.Nil(t, pv.Ledger)
	assert.Nil(t, pv.State)
	assert.Nil(t, pv.Inbox)
	assert.Nil(t, pv.Claim)
}

// The actor's page names the other actors it names: every actor of the
// session by id (names), and for a ledger reader the actors it sent to and
// heard from in the tail, each with its name and how many messages.
func TestSessionActorView_NamesTheOtherActors(t *testing.T) {
	f := newViewFixture()
	f.tail = append(f.tail, domain.LedgerEntry{Pos: 47, Entry: "message", Kind: "report", FromAgent: "scout-1", ToAgent: "front-1", At: f.now})
	ops := domain.SessionCaller(employee, f.session)
	v, err := f.views().Actor(context.Background(), ops, "front")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"front-1": "front", "archivist-1": "archivist", "scout-1": "scout"}, v.Names)
	require.NotNil(t, v.Correspondents)
	assert.Equal(t, []usecase.ActorCorrespondent{{ID: "archivist-1", Name: "archivist", Messages: 1}}, v.Correspondents.SentTo)
	assert.Equal(t, []usecase.ActorCorrespondent{{ID: "scout-1", Name: "scout", Messages: 1}}, v.Correspondents.HeardFrom)

	ana := domain.SessionCaller(domain.Identity{Subject: "ana", Audience: domain.AudienceCustomer}, f.session)
	pv, err := f.views().Actor(context.Background(), ana, "front")
	require.NoError(t, err)
	assert.Len(t, pv.Names, 3, "the names are the tree's")
	assert.Nil(t, pv.Correspondents, "the tail's traffic is a ledger reader's")
}
