package usecase_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A post to a partition that opens a session takes the open's own steps
// cap, over the settings', as any open does (K-77, model.md §2.7); a post
// that reaches the running session leaves the caps it was opened with.

func stepsEnv(t *testing.T, mode string) *env {
	t.Helper()
	e := newEnv(t)
	e.publishManifest(t, campaignManifestWith(mode, "identity.subject"))
	s := campaignSettings()
	s.Steps = &domain.StepsConfig{Cap: 100, Grace: 5}
	_, err := e.putSettings.Do(as(service), envDoc(s))
	require.NoError(t, err)
	e.revise(t, "rpg")
	return e
}

func TestPostToPartition_AnOpenTakesTheOpensStepsCap(t *testing.T) {
	e := stepsEnv(t, "one")
	pat := domain.Identity{Subject: "pat", Audience: "player", Scopes: customer.Scopes}
	post := e.partitionPost()

	cmd := keyedPartitionPost("", "hello")
	first, err := post.Do(as(pat), cmd)
	require.NoError(t, err)
	assert.Equal(t, domain.StepsConfig{Cap: 100, Grace: 5}, domain.StepsOf(first.Session), "the settings' cap when the post names none")
	// a second partition, opened with its own cap over the settings'
	cmd = keyedPartitionPost("", "hello")
	cmd.Partition, cmd.Steps = "sam", domain.StepsConfig{Cap: 40}
	sam := domain.Identity{Subject: "sam", Audience: "player", Scopes: customer.Scopes}
	opened, err := post.Do(as(sam), cmd)
	require.NoError(t, err)
	require.True(t, opened.Opened)
	assert.Equal(t, domain.StepsConfig{Cap: 40, Grace: 5}, domain.StepsOf(opened.Session), "the open's cap over the settings'")

	// a post that reaches the running session ignores its steps
	cmd.Steps = domain.StepsConfig{Cap: 7}
	again, err := post.Do(as(sam), cmd)
	require.NoError(t, err)
	assert.False(t, again.Opened)
	assert.Equal(t, opened.Session.ID, again.Session.ID)
	got, err := e.coord.GetSession(t.Context(), opened.Session.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.StepsConfig{Cap: 40, Grace: 5}, domain.StepsOf(got), "the caps set at the open stay")
}

func TestPostToPartition_ANegativeStepsCapIsRefused(t *testing.T) {
	e := stepsEnv(t, "one")
	pat := domain.Identity{Subject: "pat", Audience: "player", Scopes: customer.Scopes}
	cmd := keyedPartitionPost("", "hello")
	cmd.Steps = domain.StepsConfig{Cap: -1}
	_, err := e.partitionPost().Do(as(pat), cmd)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	assert.Empty(t, sessionsOfApp(t, e), "nothing opened")
}
