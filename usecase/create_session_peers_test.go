package usecase_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// peersManifest is manifestV2JSON with a third root and the edges the SDK
// writes for `peers: [{ between: [one, two] }, { from: three, to: one }]`.
func peersManifest() string {
	m := strings.Replace(manifestV2JSON, `"roots": ["one", "two"],`, `"roots": ["one", "two", "three"],
  "peers": [{"from": "one", "to": "two"}, {"from": "two", "to": "one"}, {"from": "three", "to": "one"}],`, 1)
	return strings.Replace(m, `"agents": {`, `"agents": {
    "three": {"modules": {}},`, 1)
}

// Each edge is an address grant on the sender's row, made when the open
// creates the singleton roots (model.md §2.1): both ways for `between`, one
// way for `{from, to}`.
func TestCreateSession_PeerEdgesGrantTheSendersRows(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.publishManifest(t, peersManifest())
	e.putCare(t, careSettings())
	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"customer_id": "c-1"}`)})
	require.NoError(t, err)
	res = e.everyRoot(t, res)

	rows := map[string]domain.Agent{}
	for name, id := range res.Roots {
		a, err := e.coord.GetAgent(ctx, id)
		require.NoError(t, err)
		rows[name] = a
	}
	one, two, three := rows["one"], rows["two"], rows["three"]
	assert.Equal(t, []domain.Address{domain.RootAddress("two")}, one.Granted)
	assert.Equal(t, []domain.Address{domain.RootAddress("one")}, two.Granted)
	assert.Equal(t, []domain.Address{domain.RootAddress("one")}, three.Granted)
	assert.True(t, domain.Holds(three, one), "three may send to one")
	assert.False(t, domain.Holds(one, three), "one may not send to three")
}

// An instance is made with its definition's edges (model.md §2.1): the row
// Roots.instance makes holds the definition address of each root its
// definition's edges name, as a singleton's row does from the open, and an
// edge to the instanced root reaches the new row from the singleton.
func TestOpenRoot_AnInstanceHoldsItsDefinitionsPeerEdges(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	m := strings.Replace(rpgManifest, `"roots": [`, `"peers": [{"from": "whisper", "to": "table"}, {"from": "table", "to": "whisper"}, {"from": "whisper", "to": "scribe"}],
  "roots": [`, 1)
	e.publishManifest(t, m)
	_, err := e.putSettings.Do(as(service), envDoc(rpgSettings()))
	require.NoError(t, err)
	e.revise(t, "rpg")
	roots := usecase.Roots{Coord: e.coord, Clock: e.clock, IDs: e.ids}
	join := usecase.JoinParticipant{Coord: e.coord, Clock: e.clock, IDs: e.ids}
	res, err := e.create.Do(as(employee), usecase.CreateSessionCmd{App: "rpg"})
	require.NoError(t, err)
	sid := res.Session.ID
	_, err = call(as(customer), join.Coord, sid, "", join.Do, usecase.JoinParticipantCmd{Role: "player"})
	require.NoError(t, err)

	got, err := callOpen(as(customer), roots.Coord, sid, "", "whisper", domain.ActionPost, roots.OpenRoot)
	require.NoError(t, err)
	require.True(t, got.Created)
	inst, err := e.coord.GetAgent(ctx, got.Agent.ID)
	require.NoError(t, err)
	assert.Equal(t, []domain.Address{domain.RootAddress("table"), domain.RootAddress("scribe")}, inst.Granted, "the instance's row, as made")

	table, err := e.coord.GetAgent(ctx, res.Roots["table"])
	require.NoError(t, err)
	assert.Equal(t, []domain.Address{domain.RootAddress("whisper")}, table.Granted, "the singleton's, from the open")
	assert.True(t, domain.Holds(inst, table), "the instance to the singleton")
	assert.True(t, domain.Holds(table, inst), "the singleton to the instance")
}
