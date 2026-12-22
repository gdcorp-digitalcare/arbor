package usecase_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// A post under a key (domain.IdempotencyKeyHeader): the message's id is
// derived from the caller of record, the target and the key, so a post
// made again after its reply was lost lands nothing new, answers the
// first one's message and seq, and says it is a repeat.

func postKeyed(t *testing.T, e *env, who domain.Identity, sid, asP, agent, key, body string) (usecase.PostMessageResult, error) {
	t.Helper()
	return call(as(who), e.post.Coord, sid, asP, e.post.Do, usecase.PostMessageCmd{AgentID: agent, Payload: json.RawMessage(body), Key: key})
}

func TestPostMessage_AKeyedPostRepeatedLandsOnce(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	sid, one := created.Session.ID, created.Roots["one"]
	e.bootAgent(t, one)
	before := len(e.dueFor(t, one))

	first, err := postKeyed(t, e, customer, sid, "", one, "k-1", `{"text":"hi"}`)
	require.NoError(t, err)
	assert.False(t, first.Repeated, "the first post is stored now")
	assert.Contains(t, first.MessageID, usecase.KeyedMessagePrefix)

	again, err := postKeyed(t, e, customer, sid, "", one, "k-1", `{"text":"hi"}`)
	require.NoError(t, err)
	assert.True(t, again.Repeated, "the repeat is told so")
	assert.Equal(t, first.MessageID, again.MessageID)
	assert.Equal(t, first.Seq, again.Seq)
	assert.Len(t, e.dueFor(t, one), before+1, "one message stored")

	other, err := postKeyed(t, e, customer, sid, "", one, "k-2", `{"text":"hi"}`)
	require.NoError(t, err)
	assert.False(t, other.Repeated)
	assert.NotEqual(t, first.MessageID, other.MessageID, "another key is another message")
	assert.Len(t, e.dueFor(t, one), before+2)
}

func TestPostMessage_AKeyReusedWithAnotherBodyIsRefused(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	sid, one := created.Session.ID, created.Roots["one"]
	e.bootAgent(t, one)
	_, err := postKeyed(t, e, customer, sid, "", one, "k-1", `{"text":"hi"}`)
	require.NoError(t, err)
	before := len(e.dueFor(t, one))

	_, err = postKeyed(t, e, customer, sid, "", one, "k-1", `{"text":"bye"}`)
	require.Error(t, err)
	assert.Equal(t, domain.CodeIdempotencyKey, domain.CodeOf(err))
	assert.False(t, domain.IsRetryable(err))
	require.Len(t, domain.As(err).Details, 1)
	assert.Equal(t, "Idempotency-Key", domain.As(err).Details[0].Field)
	assert.Empty(t, domain.As(err).Details[0].Value, "the caller knows its key: details travel")
	assert.Len(t, e.dueFor(t, one), before, "nothing stored")

	// a client_event with the same body text is another kind: refused too
	_, err = call(as(customer), e.post.Coord, sid, "", e.post.Do, usecase.PostMessageCmd{AgentID: one, Kind: domain.KindClientEvent, Payload: json.RawMessage(`{"text":"hi"}`), Key: "k-1"})
	assert.Equal(t, domain.CodeIdempotencyKey, domain.CodeOf(err))
}

func TestPostMessage_AKeyIsTheCallersOwn(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	sid, one := created.Session.ID, created.Roots["one"]
	e.bootAgent(t, one)

	// the customer, the service alone, and the service acting for the
	// customer: one key and one target, three callers of record
	mine, err := postKeyed(t, e, customer, sid, "", one, "same", `{"text":"hi"}`)
	require.NoError(t, err)
	svc, err := postKeyed(t, e, service, sid, "", one, "same", `{"text":"hi"}`)
	require.NoError(t, err)
	forMe, err := postKeyed(t, e, service, sid, "p1", one, "same", `{"text":"hi"}`)
	require.NoError(t, err)
	for _, r := range []usecase.PostMessageResult{mine, svc, forMe} {
		assert.False(t, r.Repeated)
	}
	ids := map[string]bool{mine.MessageID: true, svc.MessageID: true, forMe.MessageID: true}
	assert.Len(t, ids, 3, "no caller's key returns or collides with another's")
	assert.NotEqual(t, mine.Seq, svc.Seq)
	assert.NotEqual(t, svc.Seq, forMe.Seq)

	// each one's own repeat is its own
	again, err := postKeyed(t, e, service, sid, "p1", one, "same", `{"text":"hi"}`)
	require.NoError(t, err)
	assert.True(t, again.Repeated)
	assert.Equal(t, forMe.MessageID, again.MessageID)
}

func TestPostMessage_NoKeyNoPromise(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	sid, one := created.Session.ID, created.Roots["one"]
	e.bootAgent(t, one)
	before := len(e.dueFor(t, one))
	a, err := postKeyed(t, e, customer, sid, "", one, "", `{"text":"hi"}`)
	require.NoError(t, err)
	b, err := postKeyed(t, e, customer, sid, "", one, "", `{"text":"hi"}`)
	require.NoError(t, err)
	assert.NotEqual(t, a.MessageID, b.MessageID)
	assert.False(t, a.Repeated || b.Repeated)
	assert.Len(t, e.dueFor(t, one), before+2, "two posts without a key are two messages")
}

// A repeat after the session closed is answered as the first post was, a
// new key refused: post_message_key_repeat_test.go (K-63 row 2).

// holdFirstInsert is the memory store whose first insert of a user message
// is held, before it reaches the store, until the second has been stored:
// a client's retry that overtakes the attempt still in flight, driven by
// the calls' order and not by time. The insert that came second in the
// store is the one that stored; the held one finds the id held.
type holdFirstInsert struct {
	*memory.CoordinationStore
	mu        sync.Mutex
	arrivals  int
	secondEnd chan struct{} // closed once the second insert has returned
}

func (s *holdFirstInsert) InsertMessage(ctx context.Context, m domain.Message, now time.Time) (int64, bool, error) {
	if m.Kind != domain.KindUserMsg {
		return s.CoordinationStore.InsertMessage(ctx, m, now)
	}
	s.mu.Lock()
	s.arrivals++
	n := s.arrivals
	s.mu.Unlock()
	if n == 1 {
		<-s.secondEnd
		return s.CoordinationStore.InsertMessage(ctx, m, now)
	}
	defer close(s.secondEnd)
	return s.CoordinationStore.InsertMessage(ctx, m, now)
}

// postersTogether runs one post per body at once, started by a barrier, and
// returns each one's answer in the order of bodies.
func postersTogether(t *testing.T, e *env, sid, agent, key string, bodies []string) ([]usecase.PostMessageResult, []error) {
	t.Helper()
	res := make([]usecase.PostMessageResult, len(bodies))
	errs := make([]error, len(bodies))
	start := make(chan struct{})
	var ready, done sync.WaitGroup
	ready.Add(len(bodies))
	done.Add(len(bodies))
	for i := range bodies {
		go func() {
			defer done.Done()
			ready.Done()
			<-start
			res[i], errs[i] = postKeyed(t, e, customer, sid, "", agent, key, bodies[i])
		}()
	}
	ready.Wait()
	close(start)
	done.Wait()
	return res, errs
}

// The race of a retry and a first attempt in flight is the ordinary case:
// of concurrent posts of one key, the store's insert says which one
// stored. Exactly one is the first (unmarked), the rest are its repeats,
// and one message is stored.
func TestPostMessage_ConcurrentKeyedPostsOfOneKeyStoreOnce(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	sid, one := created.Session.ID, created.Roots["one"]
	e.bootAgent(t, one)
	before := len(e.dueFor(t, one))

	body := `{"text":"hi"}`
	res, errs := postersTogether(t, e, sid, one, "k-race", []string{body, body, body, body, body, body, body, body})
	firsts := 0
	for i := range res {
		require.NoError(t, errs[i])
		if !res[i].Repeated {
			firsts++
		}
		assert.Equal(t, res[0].MessageID, res[i].MessageID)
		assert.Equal(t, res[0].Seq, res[i].Seq)
	}
	assert.Equal(t, 1, firsts, "exactly one post is the first")
	assert.Len(t, e.dueFor(t, one), before+1, "one message stored")
}

// Two bodies under one key, the second reaching the store while the first
// is held: whichever body stored, the other is refused, never answered as
// the first (the head read the use case once made let it through).
func TestPostMessage_ConcurrentKeyedPostsOfTwoBodiesRefuseTheLoser(t *testing.T) {
	e := newEnv(t)
	store := &holdFirstInsert{CoordinationStore: e.coord, secondEnd: make(chan struct{})}
	e.post.Coord = store
	created := e.createCare(t, customer)
	sid, one := created.Session.ID, created.Roots["one"]
	e.bootAgent(t, one)
	before := len(e.dueFor(t, one))

	res, errs := postersTogether(t, e, sid, one, "k-two", []string{`{"text":"a"}`, `{"text":"b"}`})
	var won, refused int
	for i := range errs {
		switch {
		case errs[i] == nil:
			won++
			assert.False(t, res[i].Repeated, "the body that stored is the first")
		default:
			refused++
			assert.Equal(t, domain.CodeIdempotencyKey, domain.CodeOf(errs[i]), "%v", errs[i])
		}
	}
	assert.Equal(t, 1, won)
	assert.Equal(t, 1, refused)
	assert.Len(t, e.dueFor(t, one), before+1, "one message stored")
}
