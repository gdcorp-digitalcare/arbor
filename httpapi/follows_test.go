package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
)

// followerSubject is a subject no registry line may carry.
const followerSubject = "follower-subject-7f3"

// followsEnv is ledgerEnv with a registry of follows, and a server whose
// handler says when a request has returned.
func followsEnv(t *testing.T) (*env, *httpapi.Follows, *httptest.Server, chan string, string) {
	t.Helper()
	e, _ := ledgerEnv(t)
	follows := httpapi.NewFollows()
	e.deps.Follows = follows
	returned := make(chan string, 8)
	h := e.handler()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r)
		returned <- r.URL.Path
	}))
	t.Cleanup(srv.Close)
	// a service reaches every actor: it tails without a grant
	return e, follows, srv, returned, e.token(t, followerSubject, domain.AudienceService, domain.ScopeSessionsRead, domain.ScopeAdminRead, domain.ScopeSessionsReadAll)
}

// Every follow the edge serves is in the registry while it is open (its
// kind, session, actor, cursor, poll, open time and reads) and leaves it
// when its client goes; nothing it sends changes.
func TestTheFollowsOpenAreRegisteredAndLeaveWhenTheClientGoes(t *testing.T) {
	for _, tc := range []struct {
		kind, path, actor, cursor string
		poll                      float64
		first                     string
	}{
		{domain.FollowOutbox, "/v1/apps/demo/sessions/s1/outbox?follow=true&poll=50ms&agent=s1-a1", "s1-a1", "", 50, "event: entry"},
		{domain.FollowLedger, "/v1/apps/demo/sessions/s1/ledger?follow=true&poll=50ms", "", "", 50, "event: session"},
		{domain.FollowTail, "/v1/apps/demo/sessions/s1/agents/s1-a1/events", "s1-a1", "9-0", 0, "event: reply\nid: 9-0"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			e, follows, srv, returned, tok := followsEnv(t)
			c := openSSE(t, srv, tc.path, tok)
			require.Equal(t, http.StatusOK, c.resp.StatusCode)
			if tc.kind == domain.FollowTail {
				// a tail sends nothing before an entry: one is appended once
				// its read waits, so its frame says the read was made
				armed(t, e, domain.OutboxStreamKey("s1", "s1-a1"))
				_, err := e.eph.AppendStream(ctx, domain.OutboxStreamKey("s1", "s1-a1"), &domain.StreamID{Major: 9},
					domain.OutboxFields(domain.OutboxEvent{Kind: "reply", Payload: []byte(`{}`)}), domain.AppendOpts{}, e.clock.Now())
				require.NoError(t, err)
			}
			assert.Contains(t, c.next(t), tc.first, "the follow's first frame, as before")
			open := follows.Of("s1")
			require.Len(t, open, 1)
			f := open[0]
			assert.Equal(t, tc.kind, f.Kind)
			assert.Equal(t, "s1", f.Session)
			assert.Equal(t, tc.actor, f.Actor)
			assert.Equal(t, tc.poll, f.PollMS)
			assert.True(t, f.OpenedAt.Equal(e.clock.Now()), "opened by the server's clock")
			assert.GreaterOrEqual(t, f.Reads, int64(1))
			if tc.cursor != "" {
				assert.Equal(t, tc.cursor, f.Cursor)
			} else {
				assert.NotEmpty(t, f.Cursor)
			}
			counts := follows.Counts()
			assert.Equal(t, 1, counts.Outbox+counts.Ledger+counts.Tail)
			assert.Empty(t, follows.Of("s2"))

			require.NoError(t, c.resp.Body.Close())
			select {
			case <-returned:
			case <-time.After(10 * time.Second):
				t.Fatal("the follow did not return after its client went")
			}
			assert.Empty(t, follows.Of("s1"), "the follow left the registry")
			assert.Equal(t, &domain.NodeFollowers{}, follows.Counts())
		})
	}
}

// The registry's cursor follows what was sent: a ledger follow's position
// (its one cursor), a tail's last stream id.
func TestTheRegistryKeepsTheCursorAsLastSent(t *testing.T) {
	e, follows, srv, _, tok := followsEnv(t)
	ledger := openSSE(t, srv, "/v1/apps/demo/sessions/s1/ledger?follow=true&poll=50ms", tok)
	for !strings.Contains(ledger.next(t), `"entry":"step"`) {
	}
	tail := openSSE(t, srv, "/v1/apps/demo/sessions/s1/agents/s1-a1/events", tok)
	_, err := e.eph.AppendStream(ctx, domain.OutboxStreamKey("s1", "s1-a1"), &domain.StreamID{Major: 4},
		domain.OutboxFields(domain.OutboxEvent{Kind: "reply", Payload: []byte(`{}`)}), domain.AppendOpts{}, e.clock.Now())
	require.NoError(t, err)
	assert.Equal(t, "event: reply\nid: 4-0\ndata: {}", tail.next(t))

	// the cursor is recorded before the frames carrying it are flushed, so
	// a client that has read a frame finds it in the registry
	byKind := map[string]domain.Follow{}
	for _, f := range follows.Of("s1") {
		byKind[f.Kind] = f
	}
	assert.Equal(t, "4-0", byKind[domain.FollowTail].Cursor)
	l := byKind[domain.FollowLedger]
	assert.Equal(t, "4", l.Cursor, "the position its next read asks after")
	assert.Equal(t, &domain.NodeFollowers{Ledger: 1, Tail: 1}, follows.Counts())
}

// Counts and cursors only: nothing in the registry, nor in the count the
// reflection carries, names who follows.
func TestTheRegistryHoldsNoIdentity(t *testing.T) {
	_, follows, srv, _, tok := followsEnv(t)
	for _, p := range []string{
		"/v1/apps/demo/sessions/s1/outbox?follow=true",
		"/v1/apps/demo/sessions/s1/ledger?follow=true",
		"/v1/apps/demo/sessions/s1/agents/s1-a1/events",
	} {
		openSSE(t, srv, p, tok)
	}
	require.Len(t, follows.Of("s1"), 3)
	raw, err := json.Marshal(struct {
		All    []domain.Follow
		Counts *domain.NodeFollowers
	}{follows.Of("s1"), follows.Counts()})
	require.NoError(t, err)
	for _, who := range []string{followerSubject, string(domain.AudienceService), "participant", "subject", "audience"} {
		assert.NotContains(t, string(raw), who)
	}
}
