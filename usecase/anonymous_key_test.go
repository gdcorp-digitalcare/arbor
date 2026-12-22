package usecase_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// On an anonymous open a key is a bearer secret: the session token its
// repeat is handed is the first caller's own, so the key must be long
// enough to be unguessable (a floor of 32 characters) and answers only for
// ten minutes (usecase.AnonymousKeyWindow).

// anon stands in the partition pat by its token's claim (identity.partition).
var anon = domain.Identity{Subject: "anonymous", Audience: domain.AudienceAnonymous, Partition: "pat"}

const goodKey = "0123456789abcdef0123456789abcdef"

func anonPost(key string) usecase.PostToPartitionCmd {
	cmd := keyedPartitionPost(key, "hi")
	return cmd
}

func anonOpen(e *env, key string) (usecase.CreateSessionResult, error) {
	return e.create.Do(as(anon), usecase.CreateSessionCmd{App: "rpg", Key: key})
}

func TestCreateSession_AnAnonymousKeyHasAFloor(t *testing.T) {
	e := newCampaignEnv(t, "identity.partition")
	_, err := anonOpen(e, strings.Repeat("k", 31))
	require.Error(t, err)
	assert.Equal(t, domain.CodeInvalidParams, domain.CodeOf(err))
	assert.Equal(t, "Idempotency-Key", domain.As(err).Details[0].Field)
	assert.Empty(t, sessionsOfApp(t, e), "nothing opened")
	_, err = anonOpen(e, strings.Repeat("k", 32))
	require.NoError(t, err)

	// an identified caller: no floor beyond the header's own rule
	pat := domain.Identity{Subject: "pat", Audience: "player", Scopes: customer.Scopes, Partition: "pat"}
	_, err = e.create.Do(as(pat), usecase.CreateSessionCmd{App: "rpg", Key: "short"})
	require.NoError(t, err)

	// the open an anonymous caller's keyed partition post makes
	_, err = e.partitionPost().Do(as(anon), anonPost("short"))
	assert.Equal(t, domain.CodeInvalidParams, domain.CodeOf(err), "%v", err)
}

func TestCreateSession_AnAnonymousKeyAnswersOnlyForTenMinutes(t *testing.T) {
	e := newCampaignEnv(t, "identity.partition")
	first, err := anonOpen(e, goodKey)
	require.NoError(t, err)

	e.clock.Advance(usecase.AnonymousKeyWindow)
	again, err := anonOpen(e, goodKey)
	require.NoError(t, err, "inside the window (at its end) the repeat is answered")
	assert.True(t, again.Existing)
	assert.Equal(t, first.Session.ID, again.Session.ID)
	assert.NotEmpty(t, again.Token)

	e.clock.Advance(time.Second)
	n := len(sessionsOfApp(t, e))
	res, err := anonOpen(e, goodKey)
	require.Error(t, err)
	assert.Equal(t, domain.CodeIdempotencyKey, domain.CodeOf(err))
	assert.False(t, domain.IsRetryable(err))
	assert.Equal(t, "expired", domain.As(err).Details[0].Code)
	assert.Empty(t, res.Token, "the first session is not handed over")
	assert.Len(t, sessionsOfApp(t, e), n, "and no second one is opened")
}

func TestCreateSession_AnIdentifiedKeyHasNoWindow(t *testing.T) {
	e := newCampaignEnv(t, "identity.partition")
	pat := domain.Identity{Subject: "pat", Audience: "player", Scopes: customer.Scopes, Partition: "pat"}
	open := func() (usecase.CreateSessionResult, error) {
		return e.create.Do(as(pat), usecase.CreateSessionCmd{App: "rpg", Key: "short"})
	}
	first, err := open()
	require.NoError(t, err)
	e.clock.Advance(24 * time.Hour)
	again, err := open()
	require.NoError(t, err)
	assert.True(t, again.Existing)
	assert.Equal(t, first.Session.ID, again.Session.ID)
}

func TestPostToPartition_AnAnonymousKeyAnswersOnlyForTenMinutes(t *testing.T) {
	e := newCampaignEnv(t, "identity.partition")
	post := e.partitionPost()
	// the post itself is refused to an anonymous caller (no post grant: its
	// session token is what holds it), but its open stands under the key
	_, _ = post.Do(as(anon), anonPost(goodKey))
	require.Len(t, sessionsOfApp(t, e), 1)
	e.clock.Advance(usecase.AnonymousKeyWindow + time.Second)
	n := len(sessionsOfApp(t, e))
	_, err := post.Do(as(anon), anonPost(goodKey))
	require.Error(t, err)
	assert.Equal(t, domain.CodeIdempotencyKey, domain.CodeOf(err))
	assert.Equal(t, "expired", domain.As(err).Details[0].Code)
	assert.Len(t, sessionsOfApp(t, e), n)
}
