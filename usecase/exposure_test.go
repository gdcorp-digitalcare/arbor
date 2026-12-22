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

// Exposure is the only surface (docs/2026-11-06-design-exposure.md D3): care exposes
// root one; two is internal. Nothing that comes from outside posts to an
// internal actor or tails it, whatever it holds: not the creator, not an
// application's backend (a service arriving through the API). Arbor's own
// machinery acting in process (an Internal service identity: the evals
// host, a schedule's firing) does, and on a development node an operator
// does too.
func TestAPostToAnInternalActorIsRefusedTheOutside(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	sid, one, two := created.Session.ID, created.Roots["one"], created.Roots["two"]
	post := func(id domain.Identity, u usecase.PostMessage, agent string) error {
		_, err := call(as(id), e.coord, sid, "", u.Do, usecase.PostMessageCmd{AgentID: agent, Payload: json.RawMessage(`{"text": "hi"}`)})
		return err
	}
	for _, id := range []domain.Identity{customer, service} {
		err := post(id, e.post, two)
		require.True(t, domain.HasCode(err, domain.CodeForbidden), "%s posts to the internal root: %v", id.Subject, err)
		assert.NoError(t, post(id, e.post, one), "%s posts to the exposed root", id.Subject)
	}
	assert.NoError(t, post(domain.ServiceIdentity("quality"), e.post, two), "Arbor's own machinery reaches an internal root")

	assert.True(t, domain.HasCode(post(employee, e.post, two), domain.CodeForbidden), "an operator off a development node does not")
	dev := e.post
	dev.Dev = true
	assert.NoError(t, post(employee, dev, two), "an operator on a development node posts anywhere")
	assert.NoError(t, post(employee, dev, one))
}

// A participant never tails an internal actor nor sees it in the session
// read; an operator and a service read everything.
func TestAnInternalActorIsHiddenFromTheOutsidesReads(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	sid, one, two := created.Session.ID, created.Roots["one"], created.Roots["two"]
	tail := usecase.Tail{Coord: e.coord}
	byID := func(id domain.Identity, agent string) error {
		c, err := usecase.Callers{Coord: e.coord}.Session(as(id), sid)
		require.NoError(t, err)
		_, err = tail.ByID(context.Background(), c, agent)
		return err
	}
	assert.True(t, domain.HasCode(byID(customer, two), domain.CodeForbidden), "the creator tails no internal actor")
	assert.NoError(t, byID(customer, one))
	assert.NoError(t, byID(service, two), "a service reads everything")

	res, err := call0(as(customer), e.get.Coord, sid, e.get.Do)
	require.NoError(t, err)
	require.Len(t, res.Agents, 1, "the internal root is not in a participant's read")
	assert.Equal(t, one, res.Agents[0].ID)
	res, err = call0(as(employee), e.get.Coord, sid, e.get.Do)
	require.NoError(t, err)
	assert.Len(t, res.Agents, 2, "an operator reads everything")
}

// An app that declares no roles has the implicit one, which every root's
// gate admits: its participant (the creator) posts to and tails each
// exposed root, not only the one it opened at, and still no internal one.
func TestTheImplicitRoleReachesEveryExposedRoot(t *testing.T) {
	e := newEnv(t)
	e.publishManifest(t, strings.Replace(manifestV2JSON, `"session": {"exposed": ["one"]},`, `"session": {"exposed": ["one", "two"]},`, 1))
	e.putCare(t, careSettings())
	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"customer_id": "c-1"}`)})
	require.NoError(t, err)
	s, err := e.coord.GetSession(context.Background(), res.Session.ID)
	require.NoError(t, err)
	c := holds(s, customer)
	for _, root := range []string{"one", "two"} {
		assert.True(t, c.Reaches(domain.ActionPost, domain.AgentByID(res.Roots[root])), "posts to %s", root)
		assert.True(t, c.Reaches(domain.ActionTail, domain.AgentByID(res.Roots[root])), "tails %s", root)
	}
}
