package usecase_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// One function decides a refusal (docs/model.md §4.1, Caller.Refuse): an
// anonymous caller at a session whose pinned settings admit no anonymous
// callers is unauthenticated (401: signing in is what would change the
// answer), whichever session use case refuses it, never forbidden; a
// signed-in caller with no grant is forbidden.
func TestASessionUseCaseRefusesAsTheCallerSays(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	sid := created.Session.ID
	callers := usecase.Callers{Coord: e.coord}
	anon := as(domain.Anonymous())
	c, err := callers.Session(anon, sid)
	require.NoError(t, err)
	c.AnonymousOK = false // as at a session pinned under settings that admit no anonymous callers
	s, err := callers.Session(as(stranger), sid)
	require.NoError(t, err)

	one := created.Roots["one"]
	for _, who := range []struct {
		name string
		c    domain.Caller
		code string
	}{{"anonymous", c, domain.CodeUnauthenticated}, {"a stranger", s, domain.CodeForbidden}} {
		_, err = e.post.Do(anon, who.c, usecase.PostMessageCmd{AgentID: one, Payload: json.RawMessage(`{"text":"hi"}`)})
		assert.Equal(t, who.code, domain.CodeOf(err), "%s posting: %v", who.name, err)
		_, err = e.get.Do(anon, who.c)
		assert.Equal(t, who.code, domain.CodeOf(err), "%s reading the session: %v", who.name, err)
		_, err = e.terminate.Do(anon, who.c)
		assert.Equal(t, who.code, domain.CodeOf(err), "%s terminating: %v", who.name, err)
		_, err = usecase.ReadLogs{}.Do(anon, who.c, domain.LogQuery{})
		assert.Equal(t, who.code, domain.CodeOf(err), "%s reading the logs: %v", who.name, err)
	}
}
