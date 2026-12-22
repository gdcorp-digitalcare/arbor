package usecase_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// Principals at creation (docs/2026-11-10-design-connections.md §1): an opener root
// acts for the participant whose arrival created it, every other root for
// the app.

const principalManifest = `{
  "app": "rpg",
  "session": {"roles": {"dm": {"max": 1, "principal": true}, "player": {"max": 4}}, "exposed": ["table", "seat", "board"]},
  "roots": ["table", "seat", "board"],
  "agents": {
    "table": {"modules": {}, "participants": ["player", "dm"], "principal": "opener"},
    "seat": {"modules": {}, "participants": ["player"], "instance": "participant", "principal": "opener"},
    "board": {"modules": {}, "participants": ["player", "dm"]}
  }
}`

func newPrincipalEnv(t *testing.T) *rpgEnv {
	t.Helper()
	e := newEnv(t)
	e.publishManifest(t, principalManifest)
	settings := rpgSettings()
	settings.Roles["dm"] = append(settings.Roles["dm"], domain.AdmitAudience(domain.AudienceService))
	_, err := e.putSettings.Do(as(service), envDoc(settings))
	require.NoError(t, err)
	e.revise(t, "rpg")
	return &rpgEnv{env: e,
		roots: usecase.Roots{Coord: e.coord, Clock: e.clock, IDs: e.ids},
		join:  usecase.JoinParticipant{Coord: e.coord, Clock: e.clock, IDs: e.ids},
	}
}

func TestAnOpenerRootActsForTheSessionsCreator(t *testing.T) {
	r := newPrincipalEnv(t)
	res, err := r.create.Do(as(employee), usecase.CreateSessionCmd{App: "rpg"})
	require.NoError(t, err)
	table, err := r.coord.GetAgent(context.Background(), res.Roots["table"])
	require.NoError(t, err)
	assert.Equal(t, domain.ParticipantPrincipal("p1"), table.Principal, "the creator, p1")
	board, err := r.coord.GetAgent(context.Background(), res.Roots["board"])
	require.NoError(t, err)
	assert.Equal(t, domain.AppPrincipal(), board.Principal, "the default is the app")
}

func TestAnOpenerRootAServiceOpensActsForTheApp(t *testing.T) {
	r := newPrincipalEnv(t)
	res, err := r.create.Do(as(service), usecase.CreateSessionCmd{App: "rpg"})
	require.NoError(t, err)
	table, err := r.coord.GetAgent(context.Background(), res.Roots["table"])
	require.NoError(t, err)
	assert.Equal(t, domain.AppPrincipal(), table.Principal, "a service's open is no participant's arrival")
}

func TestAParticipantModeOpenerActsForItsParticipant(t *testing.T) {
	r := newPrincipalEnv(t)
	var err error
	r.res, err = r.create.Do(as(employee), usecase.CreateSessionCmd{App: "rpg"})
	require.NoError(t, err)
	r.sid = r.res.Session.ID
	for _, who := range []domain.Identity{customer, stranger} {
		_, err := call(as(who), r.join.Coord, r.sid, "", r.join.Do, usecase.JoinParticipantCmd{Role: "player"})
		require.NoError(t, err)
	}
	mine := r.open(t, customer, "seat")
	assert.Equal(t, domain.ParticipantPrincipal("p2"), mine.Agent.Principal)
	theirs := r.open(t, stranger, "seat")
	assert.Equal(t, domain.ParticipantPrincipal("p3"), theirs.Agent.Principal)
	row, err := r.coord.GetAgent(context.Background(), theirs.Agent.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.ParticipantPrincipal("p3"), row.Principal, "on the row")
}
