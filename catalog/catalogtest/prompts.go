package catalogtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// Prompts (model.md §6 "Prompts") are versioned rows per (app, id): a put
// assigns the next version, identical text to the latest reuses it, a
// listing is ordered by id with latest and tags, versions list newest first,
// and apps never see each other's prompts.
func testPrompts(t *testing.T, s catalog.Store) {
	ctx := context.Background()

	got, err := s.ListPrompts(ctx, "care")
	require.NoError(t, err)
	assert.NotNil(t, got)
	assert.Empty(t, got, "no prompts yet")
	_, err = s.ListPromptVersions(ctx, "care", "dm_intro")
	assert.True(t, domain.HasCode(err, domain.CodePromptNotFound), "%v", err)
	_, err = s.GetPrompt(ctx, "care", "dm_intro", 1)
	assert.True(t, domain.HasCode(err, domain.CodePromptNotFound), "%v", err)
	_, err = s.ResolvePrompt(ctx, "care", "dm_intro", "")
	assert.True(t, domain.HasCode(err, domain.CodePromptNotFound), "%v", err)

	p1, reused, err := s.PutPrompt(ctx, catalog.Prompt{App: "care", ID: "dm_intro", Text: "You are the DM.", By: "operator:alice", CreatedAt: T0})
	require.NoError(t, err)
	assert.False(t, reused)
	assert.Equal(t, catalog.Prompt{App: "care", ID: "dm_intro", Version: 1, Text: "You are the DM.", By: "operator:alice", CreatedAt: T0}, p1)

	p2, reused, err := s.PutPrompt(ctx, catalog.Prompt{App: "care", ID: "dm_intro", Text: "You are the dungeon master.", By: "operator:bob", CreatedAt: T0.Add(time.Minute)})
	require.NoError(t, err)
	assert.False(t, reused)
	assert.Equal(t, 2, p2.Version)

	again, reused, err := s.PutPrompt(ctx, catalog.Prompt{App: "care", ID: "dm_intro", Text: "You are the dungeon master.", By: "operator:carol", CreatedAt: T0.Add(time.Hour)})
	require.NoError(t, err)
	assert.True(t, reused, "identical text to the latest stores nothing")
	assert.Equal(t, p2, again, "the existing version, as it was written")

	p3, reused, err := s.PutPrompt(ctx, catalog.Prompt{App: "care", ID: "dm_intro", Text: "You are the DM.", By: "operator:alice", CreatedAt: T0.Add(2 * time.Hour)})
	require.NoError(t, err)
	assert.False(t, reused, "only the latest is compared: an older version's text is a new version")
	assert.Equal(t, 3, p3.Version)

	_, _, err = s.PutPrompt(ctx, catalog.Prompt{App: "care", ID: "closing", Text: "Say goodbye.", By: "operator:alice", CreatedAt: T0.Add(time.Second)})
	require.NoError(t, err)
	other, _, err := s.PutPrompt(ctx, catalog.Prompt{App: "other", ID: "dm_intro", Text: "elsewhere", By: "b", CreatedAt: T0})
	require.NoError(t, err)
	assert.Equal(t, 1, other.Version, "versions count per (app, id)")

	got, err = s.ListPrompts(ctx, "care")
	require.NoError(t, err)
	assert.Equal(t, []catalog.PromptSummary{
		{ID: "closing", Latest: 1, Tags: map[string]int{"latest": 1}, UpdatedAt: T0.Add(time.Second)},
		{ID: "dm_intro", Latest: 3, Tags: map[string]int{"latest": 3}, UpdatedAt: T0.Add(2 * time.Hour)},
	}, got)

	versions, err := s.ListPromptVersions(ctx, "care", "dm_intro")
	require.NoError(t, err)
	require.Len(t, versions, 3)
	assert.Equal(t, []int{3, 2, 1}, []int{versions[0].Version, versions[1].Version, versions[2].Version}, "newest first")
	assert.Equal(t, p1, versions[2], "text, writer and time included")

	v, err := s.GetPrompt(ctx, "care", "dm_intro", 2)
	require.NoError(t, err)
	assert.Equal(t, p2, v)
	_, err = s.GetPrompt(ctx, "care", "dm_intro", 9)
	assert.True(t, domain.HasCode(err, domain.CodePromptNotFound), "%v", err)

	for _, ref := range []string{"", "latest"} {
		v, err = s.ResolvePrompt(ctx, "care", "dm_intro", ref)
		require.NoError(t, err)
		assert.Equal(t, p3, v, "ref %q is the newest", ref)
	}
	v, err = s.ResolvePrompt(ctx, "care", "dm_intro", "v1")
	require.NoError(t, err)
	assert.Equal(t, p1, v)
	_, err = s.ResolvePrompt(ctx, "care", "dm_intro", "v9")
	assert.True(t, domain.HasCode(err, domain.CodePromptNotFound), "%v", err)
	v, err = s.ResolvePrompt(ctx, "other", "dm_intro", "")
	require.NoError(t, err)
	assert.Equal(t, "elsewhere", v.Text, "another app's prompt is its own")
}

// Tags point at existing versions and move; latest is the store's and
// cannot be written or removed by hand; a missing tag on an existing prompt
// is not_found.prompt_tag.
func testPromptTags(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	for i, text := range []string{"one", "two", "three"} {
		_, _, err := s.PutPrompt(ctx, catalog.Prompt{App: "care", ID: "dm_intro", Text: text, By: "a", CreatedAt: T0.Add(time.Duration(i) * time.Minute)})
		require.NoError(t, err)
	}

	err := s.TagPrompt(ctx, catalog.PromptTag{App: "care", ID: "dm_intro", Tag: "stable", Version: 9})
	assert.True(t, domain.HasCode(err, domain.CodePromptNotFound), "the version must exist: %v", err)
	err = s.TagPrompt(ctx, catalog.PromptTag{App: "care", ID: "nope", Tag: "stable", Version: 1})
	assert.True(t, domain.HasCode(err, domain.CodePromptNotFound), "the prompt must exist: %v", err)
	err = s.TagPrompt(ctx, catalog.PromptTag{App: "care", ID: "dm_intro", Tag: "latest", Version: 1})
	assert.True(t, domain.HasCode(err, domain.CodeDuplicate), "latest is the store's: %v", err)

	_, err = s.ResolvePrompt(ctx, "care", "dm_intro", "stable")
	assert.True(t, domain.HasCode(err, catalog.CodePromptTagNotFound), "%v", err)
	_, err = s.ResolvePrompt(ctx, "care", "nope", "stable")
	assert.True(t, domain.HasCode(err, domain.CodePromptNotFound), "no prompt at all: %v", err)

	require.NoError(t, s.TagPrompt(ctx, catalog.PromptTag{App: "care", ID: "dm_intro", Tag: "stable", Version: 1}))
	require.NoError(t, s.TagPrompt(ctx, catalog.PromptTag{App: "care", ID: "dm_intro", Tag: "canary", Version: 3}))
	v, err := s.ResolvePrompt(ctx, "care", "dm_intro", "stable")
	require.NoError(t, err)
	assert.Equal(t, "one", v.Text)
	require.NoError(t, s.TagPrompt(ctx, catalog.PromptTag{App: "care", ID: "dm_intro", Tag: "stable", Version: 2}), "a tag moves")
	v, err = s.ResolvePrompt(ctx, "care", "dm_intro", "stable")
	require.NoError(t, err)
	assert.Equal(t, 2, v.Version)

	_, _, err = s.PutPrompt(ctx, catalog.Prompt{App: "care", ID: "dm_intro", Text: "four", By: "a", CreatedAt: T0.Add(time.Hour)})
	require.NoError(t, err)
	got, err := s.ListPrompts(ctx, "care")
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, map[string]int{"latest": 4, "stable": 2, "canary": 3}, got[0].Tags, "latest moved with the put; tags did not")
	assert.Equal(t, 4, got[0].Latest)

	_, err = s.UntagPrompt(ctx, "care", "dm_intro", "latest")
	assert.True(t, domain.HasCode(err, domain.CodeDuplicate), "%v", err)
	removed, err := s.UntagPrompt(ctx, "care", "dm_intro", "canary")
	require.NoError(t, err)
	assert.True(t, removed)
	removed, err = s.UntagPrompt(ctx, "care", "dm_intro", "canary")
	require.NoError(t, err)
	assert.False(t, removed, "nothing left to remove")
	_, err = s.ResolvePrompt(ctx, "care", "dm_intro", "canary")
	assert.True(t, domain.HasCode(err, catalog.CodePromptTagNotFound), "%v", err)

	got, err = s.ListPrompts(ctx, "care")
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"latest": 4, "stable": 2}, got[0].Tags)
}
