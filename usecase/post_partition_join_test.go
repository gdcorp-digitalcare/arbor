package usecase_test

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// K-42.1, the partition address joins a caller the root's gate admits: a
// caller with no seat in the partition's running session whom the root's
// open rule admits is joined in that role on the way in, then posts. Every
// refusal stays today's.

// cobuildManifest is a shared project: its partition is the token's
// project claim, the root admits an owner (one), members (two) and guests
// (by invitation only).
func cobuildManifest(mode string) string {
	return `{"app": "cob", "roots": ["table"],
  "session": {"partition": {"by": "project", "from": "identity.partition", "mode": "` + mode + `"},
    "roles": {"owner": {"max": 1, "principal": true}, "member": {"max": 2}, "guest": {"max": 5, "join": "invite"}},
    "exposed": ["table"]},
  "inputs": {"project": "string"},
  "agents": {"table": {"modules": {}, "participants": ["owner", "member", "guest"]}}}`
}

func cobuildSettings() domain.AppSettings {
	return domain.AppSettings{App: "cob", Roles: map[string][]domain.Admit{
		"owner":  {domain.AdmitAudience("lead")},
		"member": {domain.AdmitAudience("player"), domain.AdmitAudience(domain.AudienceAnonymous), domain.AdmitAudience(domain.AudienceService)},
		"guest":  {domain.AdmitAudience("visitor")},
	}}
}

func newCobuildEnv(t *testing.T, mode string) *env {
	t.Helper()
	e := newEnv(t)
	e.publishManifest(t, cobuildManifest(mode))
	_, err := e.putSettings.Do(as(service), envDoc(cobuildSettings()))
	require.NoError(t, err)
	e.revise(t, "cob")
	return e
}

func cobuildID(subject, audience string) domain.Identity {
	return domain.Identity{Subject: subject, Audience: domain.Audience(audience), Partition: "alpha"}
}

func cobuildPost(e *env, post usecase.PostToPartition, id domain.Identity, text string) (usecase.PostToPartitionResult, error) {
	return post.Do(as(id), usecase.PostToPartitionCmd{App: "cob", Root: "table", Partition: "alpha", Payload: json.RawMessage(`{"text": "` + text + `"}`)})
}

func presentIn(t *testing.T, e *env, sid string) map[string]string {
	t.Helper()
	s, err := e.coord.GetSession(context.Background(), sid)
	require.NoError(t, err)
	out := map[string]string{}
	for _, p := range s.Participants {
		if p.Present() {
			out[p.Subject] = p.Role
		}
	}
	return out
}

func joinedEvents(t *testing.T, e *env, sid string) int {
	t.Helper()
	ledger, err := e.coord.LedgerSince(context.Background(), sid, 0, 0)
	require.NoError(t, err)
	n := 0
	for _, l := range ledger {
		if l.Entry == domain.EntryEvent && l.Kind == domain.LedgerEventParticipantJoined {
			n++
		}
	}
	return n
}

func TestPostToPartition_JoinsAnAdmittedCallerWithNoSeat(t *testing.T) {
	e := newCobuildEnv(t, "one")
	post := e.partitionPost()
	lee, pat := cobuildID("lee", "lead"), cobuildID("pat", "player")

	first, err := cobuildPost(e, post, lee, "hello")
	require.NoError(t, err)
	require.True(t, first.Opened)
	assert.Nil(t, first.Joined, "the opener is seated by the open")
	before := joinedEvents(t, e, first.Session.ID)

	second, err := cobuildPost(e, post, pat, "hi")
	require.NoError(t, err)
	assert.False(t, second.Opened)
	assert.Equal(t, first.Session.ID, second.Session.ID)
	require.NotNil(t, second.Joined)
	assert.Equal(t, "member", second.Joined.Role, "the role the open rule gives")
	assert.Equal(t, "pat", second.Joined.Subject)
	assert.Equal(t, domain.Audience("player"), second.Joined.Audience)
	assert.Equal(t, e.clock.Now(), second.Joined.JoinedAt)
	assert.Equal(t, map[string]string{"lee": "owner", "pat": "member"}, presentIn(t, e, first.Session.ID))
	assert.Equal(t, before+1, joinedEvents(t, e, first.Session.ID), "the store wrote participant_joined")
	assert.Equal(t, []string{"hello", "hi"}, userMessages(t, e, first.Session.ID))

	// already seated: no second join
	third, err := cobuildPost(e, post, pat, "again")
	require.NoError(t, err)
	assert.Nil(t, third.Joined)
	assert.Equal(t, before+1, joinedEvents(t, e, first.Session.ID))
	assert.Equal(t, []string{"hello", "hi", "again"}, userMessages(t, e, first.Session.ID))
}

// Every refusal is the refusal a caller with no seat had before: the
// post's own, with no new code, and nobody is seated.
func TestPostToPartition_JoinRefusalsAreToday(t *testing.T) {
	e := newCobuildEnv(t, "one")
	post := e.partitionPost()
	plain := post
	plain.Join = usecase.JoinParticipant{} // today's use case
	first, err := cobuildPost(e, post, cobuildID("lee", "lead"), "hello")
	require.NoError(t, err)
	sid := first.Session.ID

	anon := domain.Anonymous()
	anon.Partition = "alpha"
	cases := map[string]domain.Identity{
		"not admitted to any role": cobuildID("sam", "stranger"),
		"an invite-only role":      cobuildID("vic", "visitor"),
		"an anonymous caller":      anon,
		"a role at its max":        cobuildID("lou", "lead"), // owner holds one seat
	}
	for name, id := range cases {
		want, werr := cobuildPost(e, plain, id, "x")
		require.Error(t, werr, name)
		got, gerr := cobuildPost(e, post, id, "x")
		require.Error(t, gerr, name)
		assert.Equal(t, domain.CodeOf(werr), domain.CodeOf(gerr), name)
		assert.Equal(t, werr.Error(), gerr.Error(), name)
		assert.Nil(t, got.Joined, name)
		assert.Empty(t, want.Session.ID, name)
	}
	assert.Equal(t, map[string]string{"lee": "owner"}, presentIn(t, e, sid), "nobody was seated")
	assert.Equal(t, []string{"hello"}, userMessages(t, e, sid))
}

// A service reaches every root and is not seated.
func TestPostToPartition_AServiceIsNotSeated(t *testing.T) {
	e := newCobuildEnv(t, "one")
	post := e.partitionPost()
	first, err := cobuildPost(e, post, cobuildID("lee", "lead"), "hello")
	require.NoError(t, err)
	svc := service
	svc.Partition = "alpha"
	res, err := cobuildPost(e, post, svc, "ping")
	require.NoError(t, err)
	assert.Nil(t, res.Joined)
	assert.Equal(t, map[string]string{"lee": "owner"}, presentIn(t, e, first.Session.ID))
}

// Two callers arriving at once each get a seat; past the role's max the
// kernel refuses the rest with today's refusal.
func TestPostToPartition_ConcurrentNewCallers(t *testing.T) {
	e := newCobuildEnv(t, "one")
	post := e.partitionPost()
	first, err := cobuildPost(e, post, cobuildID("lee", "lead"), "hello")
	require.NoError(t, err)

	const n = 5 // member holds two
	res := make([]usecase.PostToPartitionResult, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res[i], errs[i] = cobuildPost(e, post, cobuildID(fmt.Sprintf("p%d", i), "player"), "m")
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(30 * time.Second): // hang guard
		t.Fatal("posts did not finish")
	}
	seated, refused := 0, 0
	for i := range n {
		if errs[i] == nil {
			require.NotNil(t, res[i].Joined)
			seated++
			continue
		}
		assert.Equal(t, domain.CodeForbidden, domain.CodeOf(errs[i]), "%v", errs[i])
		refused++
	}
	assert.Equal(t, 2, seated, "the role holds two")
	assert.Equal(t, 3, refused)
	assert.Len(t, presentIn(t, e, first.Session.ID), 3)
	assert.Len(t, userMessages(t, e, first.Session.ID), 3, "the opener's and the two seated")
}

func TestPostToPartition_TwoNewCallersAtOnceAreBothSeated(t *testing.T) {
	e := newCobuildEnv(t, "one")
	post := e.partitionPost()
	first, err := cobuildPost(e, post, cobuildID("lee", "lead"), "hello")
	require.NoError(t, err)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, who := range []string{"pat", "sam"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = cobuildPost(e, post, cobuildID(who, "player"), "m")
		}()
	}
	wg.Wait()
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
	assert.Equal(t, map[string]string{"lee": "owner", "pat": "member", "sam": "member"}, presentIn(t, e, first.Session.ID))
}

// The same subject twice at once is seated once: the second join's
// participant_present is a seat, and its post goes through.
func TestPostToPartition_TheSameSubjectTwiceAtOnce(t *testing.T) {
	e := newCobuildEnv(t, "one")
	post := e.partitionPost()
	first, err := cobuildPost(e, post, cobuildID("lee", "lead"), "hello")
	require.NoError(t, err)
	before := joinedEvents(t, e, first.Session.ID)

	const n = 6
	res := make([]usecase.PostToPartitionResult, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res[i], errs[i] = cobuildPost(e, post, cobuildID("pat", "player"), "m")
		}()
	}
	wg.Wait()
	joined := 0
	for i := range n {
		require.NoError(t, errs[i])
		if res[i].Joined != nil {
			joined++
		}
	}
	assert.Equal(t, 1, joined, "one post seated them")
	assert.Equal(t, before+1, joinedEvents(t, e, first.Session.ID))
	assert.Len(t, userMessages(t, e, first.Session.ID), 1+n, "every post landed")
}

// closingOnJoin terminates the session the moment a join reaches the
// store, once: the session closes between the read and the join.
type closingOnJoin struct {
	domain.Participants
	closeIt func(sessionID string)
	once    sync.Once
}

func (c *closingOnJoin) JoinParticipant(ctx context.Context, sessionID string, p domain.Participant, max int) (domain.Participant, error) {
	c.once.Do(func() { c.closeIt(sessionID) })
	return c.Participants.JoinParticipant(ctx, sessionID, p, max)
}

func TestPostToPartition_ASessionClosingDuringTheJoinLandsInTheNext(t *testing.T) {
	e := newCobuildEnv(t, "one")
	post := e.partitionPost()
	lee, pat := cobuildID("lee", "lead"), cobuildID("pat", "player")
	first, err := cobuildPost(e, post, lee, "hello")
	require.NoError(t, err)

	post.Join.Coord = &closingOnJoin{Participants: e.coord, closeIt: func(sid string) {
		_, terr := call0(as(lee), e.terminate.Coord, sid, e.terminate.Do)
		require.NoError(t, terr)
	}}
	res, err := cobuildPost(e, post, pat, "hi")
	require.NoError(t, err)
	assert.True(t, res.Opened, "the post opened the partition's next session")
	assert.NotEqual(t, first.Session.ID, res.Session.ID)
	assert.Nil(t, res.Joined)
	assert.Equal(t, []string{"hi"}, userMessages(t, e, res.Session.ID))
}

func TestPostToPartition_ASessionClosingDuringTheJoinUnderOnceIsClosed(t *testing.T) {
	e := newCobuildEnv(t, "once")
	post := e.partitionPost()
	lee, pat := cobuildID("lee", "lead"), cobuildID("pat", "player")
	first, err := cobuildPost(e, post, lee, "hello")
	require.NoError(t, err)
	post.Join.Coord = &closingOnJoin{Participants: e.coord, closeIt: func(sid string) {
		_, terr := call0(as(lee), e.terminate.Coord, sid, e.terminate.Do)
		require.NoError(t, terr)
	}}
	_, err = cobuildPost(e, post, pat, "hi")
	require.True(t, domain.HasCode(err, domain.CodePartitionClosed), "%v", err)
	assert.Equal(t, first.Session.ID, domain.PartitionSessionOf(err))
}
