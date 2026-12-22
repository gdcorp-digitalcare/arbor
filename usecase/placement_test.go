package usecase_test

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// Placement (docs/2026-11-07-design-placement.md §3.2): a session is placed by the
// placer before its id is minted and the id carries it; a fork keeps its
// origin's, a successor takes its predecessor's, and an import is placed
// anew by the importing node's placer. No kernel operation joins two
// sessions of different placements.

// A new session is the placer's answer for its app and partition; the
// default places by app.
func TestCreateSession_PlacesTheSessionBeforeItsID(t *testing.T) {
	e := newEnv(t)
	res := e.createCare(t, customer)
	assert.Equal(t, "care", res.Session.Placement, "the default places by app")
	assert.Equal(t, "care", domain.PlacementOf(res.Session.ID), "the id carries it")

	e = newCampaignEnv(t, "")
	var asked [][2]string
	e.create.Placer = func(app, partition string) string {
		asked = append(asked, [2]string{app, partition})
		return "t-" + partition
	}
	got, err := e.create.Do(as(employee), usecase.CreateSessionCmd{App: "rpg", Params: json.RawMessage(`{"campaign": "ashfall"}`)})
	require.NoError(t, err)
	assert.Equal(t, [][2]string{{"rpg", "ashfall"}}, asked, "asked once, with the app and the partition only")
	assert.Equal(t, "t-ashfall", got.Session.Placement)
	stored, err := e.coord.GetSession(context.Background(), got.Session.ID)
	require.NoError(t, err)
	assert.Equal(t, "t-ashfall", stored.Placement)

	e.create.Placer = func(string, string) string { return "Not A Placement" }
	_, err = e.create.Do(as(employee), usecase.CreateSessionCmd{App: "rpg", Params: json.RawMessage(`{"campaign": "redmoor"}`)})
	assert.True(t, domain.HasCode(err, domain.CodeInternal), "a placer's bad answer is the placer's bug: %v", err)
}

// A fork keeps its origin's placement, whatever the placer would answer
// now.
func TestForkSession_KeepsTheOriginsPlacement(t *testing.T) {
	e := newCampaignEnv(t, "")
	e.create.Placer = func(string, string) string { return "first" }
	res, err := e.create.Do(as(employee), usecase.CreateSessionCmd{App: "rpg", Params: json.RawMessage(`{"campaign": "ashfall"}`)})
	require.NoError(t, err)
	fork := usecase.ForkSession{Coord: e.coord, Clock: e.clock, IDs: e.ids, Dev: true}
	out, err := call(as(employee), fork.Coord, res.Session.ID, "", fork.Do, usecase.ForkSessionCmd{At: forkPointOf(t, e, res.Session.ID)})
	require.NoError(t, err)
	assert.Equal(t, "first", out.Session.Placement)
	assert.Equal(t, "first", domain.PlacementOf(out.Session.ID))
}

// A successor takes its predecessor's placement (its link is written to
// both rows in one transaction), never the placer's answer of the moment.
func TestOpenSuccessor_TakesThePredecessorsPlacement(t *testing.T) {
	e := newModeEnv(t, "one", "")
	answers := []string{"before", "after"}
	e.create.Placer = func(string, string) string {
		a := answers[0]
		answers = answers[1:]
		return a
	}
	first, err := e.create.Do(as(employee), usecase.CreateSessionCmd{App: "rpg", Params: json.RawMessage(`{"campaign": "ashfall"}`)})
	require.NoError(t, err)
	require.Equal(t, "before", first.Session.Placement)
	e.clock.Advance(time.Minute)
	endWith(t, e, first.Session.ID, `{"status":"succeeded","end_reason":"resolved","successor":{"params":{}}}`)
	next, err := e.successors().Do(context.Background(), owedSuccessor(t, e, first.Session.ID))
	require.NoError(t, err)
	assert.Equal(t, "before", next.Placement, "the predecessor's")
	assert.Equal(t, []string{"after"}, answers, "the placer is not asked for a successor")
}

// An import is placed anew by the importing node's placer, by the app it
// is imported into; its archive keeps the origin's placement for the
// record.
func TestImportSession_IsRePlaced(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	file := fileOf(t, e, created.Session.ID, forkPointOf(t, e, created.Session.ID))
	u := e.importer(true)
	u.Placer = func(app, partition string) string { return "imported-" + app + partition }
	res, err := u.Do(as(employee), usecase.ImportSessionCmd{App: "care", File: bytes.NewReader(file), Kind: domain.SessionReplay})
	require.NoError(t, err)
	assert.Equal(t, "imported-care", res.Session.Placement, "the importing node's placer, the app's, no partition")
	assert.Equal(t, "imported-care", domain.PlacementOf(res.Session.ID))
	assert.NotEqual(t, created.Session.Placement, res.Session.Placement)
}
