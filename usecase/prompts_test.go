package usecase_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	catmem "github.com/loaapp/arbor/catalog/store/memory"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// Operators write prompts as "operator:<subject>", stamped by the clock;
// identical text reuses the latest version; tags move and are removed; the
// detail is the summary plus every version, newest first.
func TestPromptUseCases(t *testing.T) {
	coord, clock := catmem.New(), memory.NewClock(T0)
	put := usecase.PutPrompt{Prompts: coord, Clock: clock}
	get := usecase.GetPrompt{Prompts: coord}
	list := usecase.ListPrompts{Prompts: coord}
	tag := usecase.TagPrompt{Prompts: coord}
	ctx := as(employee)

	got, err := list.Do(ctx, "care")
	require.NoError(t, err)
	assert.Empty(t, got)

	res, err := put.Do(ctx, usecase.PutPromptCmd{App: "care", ID: "dm_intro", Text: "You are the DM."})
	require.NoError(t, err)
	assert.Equal(t, usecase.PutPromptResult{Prompt: catalog.Prompt{App: "care", ID: "dm_intro", Version: 1, Text: "You are the DM.", By: "operator:emp-1", CreatedAt: T0}}, res)
	clock.Advance(time.Minute)
	res, err = put.Do(as(service), usecase.PutPromptCmd{App: "care", ID: "dm_intro", Text: "You are the dungeon master."})
	require.NoError(t, err)
	assert.Equal(t, 2, res.Prompt.Version)
	assert.False(t, res.Reused)
	res, err = put.Do(ctx, usecase.PutPromptCmd{App: "care", ID: "dm_intro", Text: "You are the dungeon master."})
	require.NoError(t, err)
	assert.True(t, res.Reused)
	assert.Equal(t, 2, res.Prompt.Version)
	assert.Equal(t, "operator:svc-1", res.Prompt.By, "the existing version, as written")

	sum, err := tag.Do(ctx, usecase.TagPromptCmd{App: "care", ID: "dm_intro", Tag: "stable", Version: 1})
	require.NoError(t, err)
	assert.Equal(t, catalog.PromptSummary{ID: "dm_intro", Latest: 2, Tags: map[string]int{"latest": 2, "stable": 1}, UpdatedAt: T0.Add(time.Minute)}, sum)

	d, err := get.Do(ctx, "care", "dm_intro")
	require.NoError(t, err)
	assert.Equal(t, sum, d.PromptSummary)
	require.Len(t, d.Versions, 2)
	assert.Equal(t, 2, d.Versions[0].Version, "newest first")

	sum, err = tag.Do(ctx, usecase.TagPromptCmd{App: "care", ID: "dm_intro", Tag: "stable", Delete: true})
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"latest": 2}, sum.Tags)
	_, err = tag.Do(ctx, usecase.TagPromptCmd{App: "care", ID: "dm_intro", Tag: "stable", Delete: true})
	require.NoError(t, err, "removing a tag that is not set is not an error")

	_, err = get.Do(ctx, "care", "nope")
	assert.True(t, domain.HasCode(err, domain.CodePromptNotFound), "%v", err)
	_, err = tag.Do(ctx, usecase.TagPromptCmd{App: "care", ID: "dm_intro", Tag: "latest", Version: 1})
	assert.True(t, domain.HasCode(err, domain.CodeDuplicate), "latest is the store's: %v", err)
	_, err = tag.Do(ctx, usecase.TagPromptCmd{App: "care", ID: "dm_intro", Tag: "stable", Version: 9})
	assert.True(t, domain.HasCode(err, domain.CodePromptNotFound), "%v", err)
}

func TestPromptUseCasesValidate(t *testing.T) {
	coord, clock := catmem.New(), memory.NewClock(T0)
	put := usecase.PutPrompt{Prompts: coord, Clock: clock}
	tag := usecase.TagPrompt{Prompts: coord}

	_, err := put.Do(as(employee), usecase.PutPromptCmd{App: "care", ID: "Bad Id", Text: " "})
	require.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
	fields := map[string]string{}
	for _, d := range domain.As(err).Details {
		fields[d.Field] = d.Code
	}
	assert.Equal(t, map[string]string{"id": "format", "text": "required"}, fields)
	_, err = put.Do(as(employee), usecase.PutPromptCmd{App: "care", ID: "big", Text: strings.Repeat("x", domain.MaxPromptBytes+1)})
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
	_, err = tag.Do(as(employee), usecase.TagPromptCmd{App: "care", ID: "a", Tag: "v2", Version: 1})
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "v<N> is a version, not a tag: %v", err)
}

// Usage counts the app's running sessions by the store version of the
// prompt they pinned; other sources and other prompts are not counted.
func TestPromptUsage(t *testing.T) {
	e := newEnv(t)
	e.publishManifest(t, promptManifest(""))
	e.putCare(t, careSettings())
	e.putPrompt(t, "dm_intro", "DM v1")
	e.putPrompt(t, "tone", "Be warm.")
	require.NoError(t, e.cat.TagPrompt(context.Background(), catalog.PromptTag{App: "care", ID: "tone", Tag: "stable", Version: 1}))
	create := func() string {
		res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"customer_id": "c-1"}`)})
		require.NoError(t, err)
		return res.Session.ID
	}
	create()
	first := create()
	e.putPrompt(t, "dm_intro", "DM v2")
	create()
	usage := usecase.PromptUsage{Sessions: e.coord}

	got, err := usage.Do(as(employee), "care", "dm_intro")
	require.NoError(t, err)
	assert.Equal(t, map[int]int{1: 2, 2: 1}, got)

	_, err = call0(as(customer), e.terminate.Coord, first, e.terminate.Do)
	require.NoError(t, err)
	got, err = usage.Do(as(employee), "care", "dm_intro")
	require.NoError(t, err)
	assert.Equal(t, map[int]int{1: 1, 2: 1}, got, "only running sessions count")

	got, err = usage.Do(as(employee), "care", "nobody")
	require.NoError(t, err)
	assert.Empty(t, got)

	// a file declaration the configuration points at the store counts too:
	// the pin is the declaration's, its pointer the store's
	s := careSettings()
	s.Prompts = map[string]domain.PromptValue{"dm_intro": domain.PromptPointer("store:dm_intro@v1")}
	e.putCare(t, s)
	create()
	got, err = usage.Do(as(employee), "care", "dm_intro")
	require.NoError(t, err)
	assert.Equal(t, map[int]int{1: 2, 2: 1}, got, "the new session pinned v1 under both declarations, counted once")
}
