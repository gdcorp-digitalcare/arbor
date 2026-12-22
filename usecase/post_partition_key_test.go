package usecase_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// A post to a partition under a key: the open it makes derives its
// external id from the key, so the retry of a post that applied reaches
// the session it opened (one key, one session, one message), in every
// partition mode.

func keyedPartitionPost(key, text string) usecase.PostToPartitionCmd {
	return usecase.PostToPartitionCmd{App: "rpg", Root: "table", Partition: "pat", Payload: json.RawMessage(`{"text": "` + text + `"}`), Key: key}
}

func sessionsOfApp(t *testing.T, e *env) []domain.Session {
	t.Helper()
	found, err := e.coord.FindSessions(t.Context(), domain.SessionFilter{App: "rpg"})
	require.NoError(t, err)
	return found
}

func TestPostToPartition_AKeyedPostRepeatedInEveryMode(t *testing.T) {
	pat := domain.Identity{Subject: "pat", Audience: "player", Scopes: customer.Scopes}
	for _, mode := range []string{"many", "one", "once"} {
		t.Run(mode, func(t *testing.T) {
			e := newModeEnv(t, mode, "identity.subject")
			post := e.partitionPost()
			first, err := post.Do(as(pat), keyedPartitionPost("k-1", "hello"))
			require.NoError(t, err)
			assert.True(t, first.Opened)
			assert.False(t, first.Posted.Repeated)
			assert.True(t, strings.HasPrefix(first.Session.ExternalID, usecase.KeyedExternalPrefix), first.Session.ExternalID)

			again, err := post.Do(as(pat), keyedPartitionPost("k-1", "hello"))
			require.NoError(t, err)
			assert.True(t, again.Posted.Repeated)
			assert.Equal(t, first.Session.ID, again.Session.ID, "one key, one session")
			assert.Equal(t, first.Posted.MessageID, again.Posted.MessageID)
			assert.Equal(t, first.Posted.Seq, again.Posted.Seq)
			assert.Equal(t, first.AgentID, again.AgentID)
			assert.Len(t, sessionsOfApp(t, e), 1)
			assert.Equal(t, []string{"hello"}, userMessages(t, e, first.Session.ID), "one message")

			// the same key with another body is refused, nothing stored
			_, err = post.Do(as(pat), keyedPartitionPost("k-1", "goodbye"))
			assert.Equal(t, domain.CodeIdempotencyKey, domain.CodeOf(err), "%v", err)
			assert.Equal(t, []string{"hello"}, userMessages(t, e, first.Session.ID))
			assert.Len(t, sessionsOfApp(t, e), 1)
		})
	}
}

func TestPostToPartition_NoKeyInModeManyStillOpensEveryTime(t *testing.T) {
	e := newCampaignEnv(t, "identity.subject")
	pat := domain.Identity{Subject: "pat", Audience: "player", Scopes: customer.Scopes}
	a, err := e.partitionPost().Do(as(pat), keyedPartitionPost("", "one"))
	require.NoError(t, err)
	b, err := e.partitionPost().Do(as(pat), keyedPartitionPost("", "one"))
	require.NoError(t, err)
	assert.NotEqual(t, a.Session.ID, b.Session.ID)
	assert.Empty(t, a.Session.ExternalID)
	assert.False(t, a.Posted.Repeated || b.Posted.Repeated)
}

func TestPostToPartition_AKeyIsTheCallersOwn(t *testing.T) {
	e := newCampaignEnv(t, "identity.subject")
	pat := domain.Identity{Subject: "pat", Audience: "player", Scopes: customer.Scopes}
	sam := domain.Identity{Subject: "sam", Audience: "player", Scopes: customer.Scopes}
	post := e.partitionPost()
	a, err := post.Do(as(pat), keyedPartitionPost("same", "hi"))
	require.NoError(t, err)
	cmd := keyedPartitionPost("same", "hi")
	cmd.Partition = "sam"
	b, err := post.Do(as(sam), cmd)
	require.NoError(t, err)
	assert.NotEqual(t, a.Session.ID, b.Session.ID)
	assert.NotEqual(t, a.Session.ExternalID, b.Session.ExternalID)
	assert.False(t, b.Posted.Repeated)
	assert.Len(t, sessionsOfApp(t, e), 2)
}

func TestCreateSession_AKeyedOpenRepeatedReturnsTheFirstSession(t *testing.T) {
	e := newCampaignEnv(t, "identity.subject")
	pat := domain.Identity{Subject: "pat", Audience: "player", Scopes: customer.Scopes}
	open := func(cmd usecase.CreateSessionCmd) (usecase.CreateSessionResult, error) {
		cmd.App, cmd.Params = "rpg", json.RawMessage(`{"campaign": "emberfall"}`)
		return e.create.Do(as(pat), cmd)
	}
	first, err := open(usecase.CreateSessionCmd{Key: "k-1"})
	require.NoError(t, err)
	assert.False(t, first.Existing)
	assert.True(t, strings.HasPrefix(first.Session.ExternalID, usecase.KeyedExternalPrefix))
	again, err := open(usecase.CreateSessionCmd{Key: "k-1"})
	require.NoError(t, err)
	assert.True(t, again.Existing)
	assert.Equal(t, first.Session.ID, again.Session.ID)
	other, err := open(usecase.CreateSessionCmd{Key: "k-2"})
	require.NoError(t, err)
	assert.NotEqual(t, first.Session.ID, other.Session.ID)
	assert.Len(t, sessionsOfApp(t, e), 2)

	// the caller's own external id is theirs, the key does not change it
	own, err := open(usecase.CreateSessionCmd{Key: "k-1", ExternalID: "mine"})
	require.NoError(t, err)
	assert.Equal(t, "mine", own.Session.ExternalID)
	assert.NotEqual(t, first.Session.ID, own.Session.ID)
}

func TestCreateSession_AnExternalIDWithTheReservedPrefixIsRefused(t *testing.T) {
	e := newCampaignEnv(t, "identity.subject")
	pat := domain.Identity{Subject: "pat", Audience: "player", Scopes: customer.Scopes}
	_, err := e.create.Do(as(pat), usecase.CreateSessionCmd{App: "rpg", ExternalID: "key:abc", Params: json.RawMessage(`{"campaign": "emberfall"}`)})
	require.Error(t, err)
	assert.Equal(t, domain.CodeInvalidParams, domain.CodeOf(err))
	require.NotEmpty(t, domain.As(err).Details)
	assert.Equal(t, "external_id", domain.As(err).Details[0].Field)
	assert.Empty(t, sessionsOfApp(t, e))
}
