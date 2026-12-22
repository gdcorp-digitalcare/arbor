package usecase_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// deskManifest has a root instanced by a key (model.md §4 "Route modes",
// instance: key): a ticket per key, taking players' posts, beside the
// table.
const deskManifest = `{
  "app": "rpg",
  "session": {"roles": {"dm": {"max": 1, "principal": true}, "player": {"max": 4}}, "exposed": ["table", "ticket"]},
  "roots": ["table", "ticket"],
  "agents": {
    "table": {"modules": {}, "participants": ["player", "dm"]},
    "ticket": {"modules": {}, "participants": ["player"], "instance": "key"}
  }
}`

func newDesk(t *testing.T) *rpgEnv {
	t.Helper()
	e := newEnv(t)
	e.publishManifest(t, deskManifest)
	_, err := e.putSettings.Do(as(service), envDoc(rpgSettings()))
	require.NoError(t, err)
	e.revise(t, "rpg")
	r := &rpgEnv{env: e, roots: usecase.Roots{Coord: e.coord, Clock: e.clock, IDs: e.ids}, join: usecase.JoinParticipant{Coord: e.coord, Clock: e.clock, IDs: e.ids}}
	r.res, err = e.create.Do(as(employee), usecase.CreateSessionCmd{App: "rpg"})
	require.NoError(t, err)
	r.sid = r.res.Session.ID
	for _, who := range []domain.Identity{customer, stranger} {
		_, err := call(as(who), r.join.Coord, r.sid, "", r.join.Do, usecase.JoinParticipantCmd{Role: "player"})
		require.NoError(t, err)
	}
	return r
}

func (r *rpgEnv) openKeyed(who domain.Identity, name, key string) (usecase.RootTarget, error) {
	c, err := sessionCaller(as(who), asStore(r.roots.Coord), r.sid, "")
	if err != nil {
		return usecase.RootTarget{}, err
	}
	return r.roots.OpenInstance(as(who), c, name, key)
}

// An instance of a key-keyed root is opened by a key the caller chooses,
// or the node mints: one row per key, the same key the same row, its post
// by id as any other, and every participant the gate admits reaches it.
// Naming the root does not open one; a root of another mode, a bad key and
// a caller the gate does not admit are refused.
func TestOpenInstanceByKey(t *testing.T) {
	r := newDesk(t)
	assert.Equal(t, map[string][]usecase.InstanceRef{"ticket": {}}, r.res.Instances)

	a, err := r.openKeyed(customer, "ticket", "t-1")
	require.NoError(t, err)
	assert.True(t, a.Created)
	assert.Equal(t, domain.InstanceKeyed, a.Mode)
	assert.Equal(t, "t-1", a.Key)
	assert.Equal(t, "ticket[t-1]", a.Agent.Name)
	assert.Equal(t, domain.KindBoot, r.dueFor(t, a.Agent.ID)[0].Kind)

	again, err := r.openKeyed(stranger, "ticket", "t-1")
	require.NoError(t, err)
	assert.False(t, again.Created)
	assert.Equal(t, a.Agent.ID, again.Agent.ID, "the same key is the same row, whoever opens it")

	minted, err := r.openKeyed(customer, "ticket", "")
	require.NoError(t, err)
	assert.True(t, minted.Created)
	assert.NotEmpty(t, minted.Key, "the node minted a key")
	assert.NotEqual(t, a.Agent.ID, minted.Agent.ID)

	post := func(who domain.Identity, id string) error {
		_, err := call(as(who), r.post.Coord, r.sid, "", r.post.Do, usecase.PostMessageCmd{AgentID: id, Payload: json.RawMessage(`{"text":"hi"}`)})
		return err
	}
	require.NoError(t, post(customer, a.Agent.ID))
	require.NoError(t, post(stranger, a.Agent.ID), "every player reaches each ticket")
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(post(employee, a.Agent.ID)), "the dm's role is not the gate's")

	_, err = r.openKeyed(employee, "ticket", "t-2")
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err), "nobody opens an instance it could not post to")
	_, err = r.openKeyed(customer, "table", "x")
	assert.True(t, domain.HasCode(err, "req.invalid"), "a singleton has no keys: %v", err)
	_, err = r.openKeyed(customer, "ticket", "a[b]")
	assert.True(t, domain.HasCode(err, domain.CodeInstanceKey), "%v", err)
	_, err = r.openKeyed(customer, "nope", "x")
	assert.True(t, domain.HasCode(err, "not_found"), "%v", err)
	_, err = callOpen(as(customer), r.roots.Coord, r.sid, "", "ticket", domain.ActionPost, r.roots.OpenRoot)
	assert.True(t, domain.HasCode(err, domain.CodeInstanceKey), "a keyed root is not opened by its name: %v", err)
}
