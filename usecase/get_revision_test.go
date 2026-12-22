package usecase_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// The revision view's one read (docs/2026-10-05-design-rollout.md §5): each part of it.

// revisionViewEnv publishes care with prompts (r1: no settings), puts
// settings overriding "tone" and revises (r2), labels r1 "stable".
func revisionViewEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.publishManifest(t, promptManifest(""))
	e.putPrompt(t, "dm_intro", "DM v1")
	e.putPrompt(t, "dm_intro", "DM v2")
	e.putPrompt(t, "tone", "Be warm.")
	e.putPrompt(t, "tone", "Be terse.")
	require.NoError(t, e.cat.TagPrompt(context.Background(), catalog.PromptTag{App: "care", ID: "tone", Tag: "stable", Version: 1}))
	s := careSettings()
	s.Prompts = map[string]domain.PromptValue{"tone": domain.PromptPointer("store:tone@v2")}
	s.Vars["FRONT_PROMPT"] = "SECRET-ISH"
	e.putCare(t, s)
	e.revise(t, "care")
	_, err := usecase.PutLabel{Coord: e.cat, Clock: e.clock}.Do(as(service), usecase.PutLabelCmd{App: "care", Label: "stable", Revision: 1})
	require.NoError(t, err)
	return e
}

func (e *env) revisionView(t *testing.T, n int) usecase.RevisionView {
	t.Helper()
	v, err := usecase.GetRevision{Coord: e.coord, Catalog: e.cat}.Do(as(employee), "care", n)
	require.NoError(t, err)
	return v
}

func TestGetRevision_RevisionAndRelease(t *testing.T) {
	e := revisionViewEnv(t)
	v := e.revisionView(t, 2)
	assert.Equal(t, 2, v.Revision.Number)
	assert.Equal(t, "0.1.0-dev.1", v.Revision.ReleaseVersion)
	assert.True(t, v.Revision.HasSettings())
	assert.Equal(t, domain.PromptPointer("store:tone@v2"), v.Revision.Settings.Prompts["tone"])
	assert.Equal(t, "0.1.0-dev.1", v.Release.Version)
	assert.NotEmpty(t, v.Release.Digest)

	m := v.Manifest
	assert.Equal(t, []domain.ExposedRoot{{Root: "one"}}, m.Exposed)
	assert.Equal(t, []string{"user"}, m.Roles)
	assert.Equal(t, []string{"one", "two"}, m.Roots)
	require.Len(t, m.Agents, 3)
	assert.Equal(t, "helper", m.Agents[0].Name, "agents by name")
	assert.Equal(t, "agent", m.Agents[0].Kind)
	assert.Equal(t, "prompt:store:tone@stable", m.Agents[1].Instructions, "the reference, not its text")
	assert.NotNil(t, m.Imports)
	assert.NotEmpty(t, m.Prompts)
}

func TestGetRevision_PromptsAsPinned(t *testing.T) {
	e := revisionViewEnv(t)
	got := map[string]usecase.RevisionPrompt{}
	for _, p := range e.revisionView(t, 2).Prompts {
		got[p.Source+":"+p.ID] = p
	}
	assert.Equal(t, usecase.RevisionPrompt{ID: "dm_intro", Source: "store", Version: 2}, got["store:dm_intro"], "latest today")
	assert.Equal(t, usecase.RevisionPrompt{ID: "dm_intro", Source: "file"}, got["file:dm_intro"], "a file prompt has no store version")
	assert.Equal(t, usecase.RevisionPrompt{ID: "tone", Source: "store", Ref: "stable", Override: "store:tone@v2", Version: 2}, got["store:tone"], "the settings override wins")

	// r1 has no settings: the declared tag.
	for _, p := range e.revisionView(t, 1).Prompts {
		if p.ID == "tone" {
			assert.Equal(t, usecase.RevisionPrompt{ID: "tone", Source: "store", Ref: "stable", Version: 1}, p)
		}
	}
}

func TestGetRevision_PromptTheStoreLacksIsNotAnError(t *testing.T) {
	e := newEnv(t)
	e.publishManifest(t, promptManifest(""))
	for _, p := range e.revisionView(t, 1).Prompts {
		assert.Zero(t, p.Version, p.ID)
	}
}

func TestGetRevision_LabelsAndPrevious(t *testing.T) {
	e := revisionViewEnv(t)
	v1, v2 := e.revisionView(t, 1), e.revisionView(t, 2)
	assert.Equal(t, []string{"stable"}, v1.Labels)
	assert.Equal(t, []string{"latest"}, v2.Labels)
	assert.Zero(t, v1.Previous)
	assert.Equal(t, 1, v2.Previous)
}

func TestGetRevision_SessionCounts(t *testing.T) {
	e := revisionViewEnv(t)
	var first usecase.CreateSessionResult
	for i := range 3 {
		res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"customer_id": "c-1"}`)})
		require.NoError(t, err)
		require.Equal(t, 2, res.Session.Revision)
		if i == 0 {
			first = e.everyRoot(t, res)
		}
	}
	for _, root := range first.Roots {
		_, err := e.coord.KillSubtree(context.Background(), root, e.clock.Now())
		require.NoError(t, err)
	}

	assert.Equal(t, usecase.SessionCounts{Total: 3, Running: 2, Closed: 1}, e.revisionView(t, 2).Sessions)
	assert.Equal(t, usecase.SessionCounts{}, e.revisionView(t, 1).Sessions)
}

func TestGetRevision_Refusals(t *testing.T) {
	e := revisionViewEnv(t)
	u := usecase.GetRevision{Coord: e.coord, Catalog: e.cat}
	_, err := u.Do(as(employee), "care", 9)
	assert.True(t, domain.HasCode(err, "not_found.revision"))
	_, err = u.Do(as(employee), "care", 0)
	assert.True(t, domain.HasCode(err, "req.invalid"))
	_, err = u.Do(as(employee), "", 1)
	assert.True(t, domain.HasCode(err, "req.invalid"))
}
