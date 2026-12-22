package usecase_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func TestTerminateSession_HappyPath(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)

	res, err := call0(as(customer), e.terminate.Coord, created.Session.ID, e.terminate.Do)
	require.NoError(t, err)
	assert.Equal(t, 2, res.Terminated, "both roots told to terminate")

	s, err := e.coord.GetSession(context.Background(), created.Session.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionClosing, s.Status)
	for _, id := range created.Roots {
		a, err := e.coord.GetAgent(context.Background(), id)
		require.NoError(t, err)
		assert.Equal(t, domain.AgentClosing, a.Status)
	}
}

func TestTerminateSession_Idempotent(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	_, err := call0(as(customer), e.terminate.Coord, created.Session.ID, e.terminate.Do)
	require.NoError(t, err)

	res, err := call0(as(customer), e.terminate.Coord, created.Session.ID, e.terminate.Do)
	require.NoError(t, err)
	assert.Equal(t, 0, res.Terminated, "already closing: nothing more to do")

	// Fully closed sessions are just as quiet.
	for _, id := range created.Roots {
		_, err := e.coord.KillSubtree(context.Background(), id, e.clock.Now())
		require.NoError(t, err)
	}
	s, err := e.coord.GetSession(context.Background(), created.Session.ID)
	require.NoError(t, err)
	require.Equal(t, domain.SessionClosed, s.Status)
	res, err = call0(as(customer), e.terminate.Coord, created.Session.ID, e.terminate.Do)
	require.NoError(t, err)
	assert.Equal(t, 0, res.Terminated)
}

func TestTerminateSession_Forbidden(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)

	_, err := call0(as(stranger), e.terminate.Coord, created.Session.ID, e.terminate.Do)
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err))
	_, err = call0(context.Background(), e.terminate.Coord, created.Session.ID, e.terminate.Do)
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err))

	s, err := e.coord.GetSession(context.Background(), created.Session.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionRunning, s.Status, "nothing changed")

	_, err = call0(as(customer), e.terminate.Coord, created.Session.ID, e.terminate.Do)
	assert.NoError(t, err, "the creator holds terminate")
}

func TestTerminateSession_NotFound(t *testing.T) {
	e := newEnv(t)
	_, err := call0(as(customer), e.terminate.Coord, "nope", e.terminate.Do)
	assert.Equal(t, "not_found.session", domain.CodeOf(err))
}

// The operator's terminate (POST /v1/admin/sessions/{id}/terminate, the
// Atlassian live test's gap): an operator ends a session it was granted
// nothing on, acting as itself; the participant's terminate still refuses
// it (an operator posts, tails or ends only where the session grants it).
func TestTerminateSession_ByOperator(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	ops := domain.Identity{Subject: "ops-1", Audience: domain.AudienceEmployee, Scopes: append(append([]string(nil), employeeScopes...), domain.ScopeAdminWrite)}

	_, err := call0(as(ops), e.terminate.Coord, created.Session.ID, e.terminate.Do)
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err), "the participant's route: no grant")

	res, err := call0(as(ops), e.terminate.Coord, created.Session.ID, e.terminate.ByOperator)
	require.NoError(t, err)
	assert.Equal(t, 2, res.Terminated)
	s, err := e.coord.GetSession(context.Background(), created.Session.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionClosing, s.Status)

	res, err = call0(as(ops), e.terminate.Coord, created.Session.ID, e.terminate.ByOperator)
	require.NoError(t, err)
	assert.Equal(t, 0, res.Terminated, "idempotent")
	_, err = call0(as(ops), e.terminate.Coord, "nope", e.terminate.ByOperator)
	assert.Equal(t, "not_found.session", domain.CodeOf(err))
}
