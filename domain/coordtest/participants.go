package coordtest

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
)

// Participants scenarios (model.md §4 "Participants"): the rules are
// domain.PlanJoin, PlanLeave and PlanIdentify; every store applies them
// atomically with the ledger event.

var participantKinds = []string{domain.LedgerEventParticipantJoined, domain.LedgerEventParticipantLeft, domain.LedgerEventParticipantIdentified}

// createWithCreator creates a forest whose creator is p1, anonymous.
func createWithCreator(t *testing.T, s domain.Sessions, sessionID string) forest {
	t.Helper()
	f := newForest(sessionID)
	f.session.Participants = []domain.Participant{{ID: "p1", Role: "customer", Subject: domain.SessionTokenSubject(sessionID),
		Audience: domain.AudienceAnonymous, JoinedAt: T0()}}
	require.NoError(t, s.CreateSession(context.Background(), f.session, []domain.Agent{f.one, f.two},
		[]domain.Message{boot(f, f.one), boot(f, f.two)}, nil))
	return f
}

func participantEvents(t *testing.T, s domain.Ledger, sessionID string) []domain.ParticipantEventPayload {
	t.Helper()
	rows, err := s.LedgerEvents(context.Background(), sessionID, participantKinds, 0, 100)
	require.NoError(t, err)
	out := make([]domain.ParticipantEventPayload, 0, len(rows))
	for _, r := range rows {
		var p domain.ParticipantEventPayload
		require.NoError(t, json.Unmarshal(r.Payload, &p))
		p.Type = r.Kind // the kind, for the assertions
		out = append(out, p)
	}
	return out
}

func staff(subject string, at time.Time) domain.Participant {
	return domain.Participant{Role: "staff", Subject: subject, Audience: domain.AudienceEmployee, Name: "S " + subject, JoinedAt: at}
}

func ids(ps []domain.Participant) []string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		out = append(out, p.ID)
	}
	return out
}

func testParticipantsJoin(t *testing.T, s ParticipantsStore) {
	ctx := context.Background()
	f := createWithCreator(t, s, id("ses"))

	ses, err := s.GetSession(ctx, f.session.ID)
	require.NoError(t, err)
	require.Len(t, ses.Participants, 1)
	assert.Equal(t, "p1", ses.Participants[0].ID)
	assert.Equal(t, "customer", ses.Participants[0].Role)
	assert.True(t, ses.Participants[0].JoinedAt.Equal(T0()))

	p2, err := s.JoinParticipant(ctx, f.session.ID, staff("s-1", T0().Add(time.Minute)), 3)
	require.NoError(t, err)
	assert.Equal(t, "p2", p2.ID)
	assert.Equal(t, "S s-1", p2.Name)

	left, err := s.LeaveParticipant(ctx, f.session.ID, "p2", T0().Add(2*time.Minute))
	require.NoError(t, err)
	require.NotNil(t, left.LeftAt)
	assert.True(t, left.LeftAt.Equal(T0().Add(2*time.Minute)))
	again, err := s.LeaveParticipant(ctx, f.session.ID, "p2", T0().Add(3*time.Minute))
	require.NoError(t, err, "leaving twice is idempotent")
	assert.True(t, again.LeftAt.Equal(T0().Add(2*time.Minute)), "the first leave stands")

	p3, err := s.JoinParticipant(ctx, f.session.ID, staff("s-1", T0().Add(4*time.Minute)), 3)
	require.NoError(t, err, "a subject that left may join again")
	assert.Equal(t, "p3", p3.ID, "an id is never reused")

	_, err = s.LeaveParticipant(ctx, f.session.ID, "p9", T0())
	assert.True(t, domain.HasCode(err, "not_found.participant"), "got %v", err)
	_, err = s.JoinParticipant(ctx, "nope", staff("s-2", T0()), 3)
	assert.True(t, domain.HasCode(err, "not_found.session"), "got %v", err)

	ses, err = s.GetSession(ctx, f.session.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{"p1", "p2", "p3"}, ids(ses.Participants))
	assert.Equal(t, []string{"p1", "p3"}, ids(domain.ParticipantsOf(ses)))
	got, ok := domain.PresentParticipant(ses, "s-1")
	require.True(t, ok)
	assert.Equal(t, "p3", got.ID)

	events := participantEvents(t, s, f.session.ID)
	require.Len(t, events, 4, "joined p1 (at creation), joined p2, left p2, joined p3; the second leave writes nothing")
	assert.Equal(t, domain.ParticipantEventPayload{Type: domain.LedgerEventParticipantJoined, Participant: "p1", Role: "customer",
		Subject: domain.SessionTokenSubject(f.session.ID), Audience: domain.AudienceAnonymous}, events[0])
	assert.Equal(t, domain.ParticipantEventPayload{Type: domain.LedgerEventParticipantJoined, Participant: "p2", Role: "staff",
		Subject: "s-1", Audience: domain.AudienceEmployee, Name: "S s-1"}, events[1])
	assert.Equal(t, domain.LedgerEventParticipantLeft, events[2].Type)
	assert.Equal(t, "p2", events[2].Participant)
	assert.Equal(t, domain.LedgerEventParticipantJoined, events[3].Type)
	assert.Equal(t, "p3", events[3].Participant)
}

func testParticipantsCardinality(t *testing.T, s ParticipantsStore) {
	ctx := context.Background()
	f := createWithCreator(t, s, id("ses"))
	_, err := s.JoinParticipant(ctx, f.session.ID, staff("s-1", T0()), 2)
	require.NoError(t, err)
	_, err = s.JoinParticipant(ctx, f.session.ID, staff("s-2", T0()), 2)
	require.NoError(t, err)
	_, err = s.JoinParticipant(ctx, f.session.ID, staff("s-3", T0()), 2)
	require.True(t, domain.HasCode(err, domain.CodeParticipantsFull), "got %v", err)
	assert.False(t, domain.As(err).Retryable)

	_, err = s.LeaveParticipant(ctx, f.session.ID, "p2", T0().Add(time.Minute))
	require.NoError(t, err)
	p, err := s.JoinParticipant(ctx, f.session.ID, staff("s-3", T0().Add(2*time.Minute)), 2)
	require.NoError(t, err, "cardinality counts present participants only")
	assert.Equal(t, "p4", p.ID, "the refused join consumed no id")

	unlimited, err := s.JoinParticipant(ctx, f.session.ID, staff("s-4", T0()), 0)
	require.NoError(t, err, "max 0 is no limit")
	assert.Equal(t, "p5", unlimited.ID)
}

func testParticipantsPresentSubject(t *testing.T, s ParticipantsStore) {
	ctx := context.Background()
	f := createWithCreator(t, s, id("ses"))
	_, err := s.JoinParticipant(ctx, f.session.ID, staff("s-1", T0()), 3)
	require.NoError(t, err)
	_, err = s.JoinParticipant(ctx, f.session.ID, staff("s-1", T0()), 3)
	require.True(t, domain.HasCode(err, domain.CodeParticipantPresent), "got %v", err)
	other := staff(domain.SessionTokenSubject(f.session.ID), T0())
	_, err = s.JoinParticipant(ctx, f.session.ID, other, 3)
	require.True(t, domain.HasCode(err, domain.CodeParticipantPresent), "the creator's subject is present in another role; got %v", err)

	_, err = s.TerminateSession(ctx, f.session.ID, T0().Add(time.Minute))
	require.NoError(t, err)
	ses, err := s.GetSession(ctx, f.session.ID)
	require.NoError(t, err)
	require.NotEqual(t, domain.SessionRunning, ses.Status)
	_, err = s.JoinParticipant(ctx, f.session.ID, staff("s-9", T0()), 3)
	assert.True(t, domain.HasCode(err, domain.CodeSessionClosing), "no one joins a session that is not running; got %v", err)
}

func testParticipantsIdentify(t *testing.T, s ParticipantsStore) {
	ctx := context.Background()
	f := createWithCreator(t, s, id("ses"))
	at := T0().Add(time.Minute)

	p, err := s.IdentifyParticipant(ctx, f.session.ID, "p1", "alice", domain.AudienceCustomer, nil, at)
	require.NoError(t, err)
	assert.Equal(t, domain.Participant{ID: "p1", Role: "customer", Subject: "alice", Audience: domain.AudienceCustomer, JoinedAt: p.JoinedAt}, p)
	assert.True(t, p.JoinedAt.Equal(T0()))

	same, err := s.IdentifyParticipant(ctx, f.session.ID, "p1", "alice", domain.AudienceCustomer, nil, at.Add(time.Minute))
	require.NoError(t, err, "identify is idempotent on the same subject")
	assert.Equal(t, "alice", same.Subject)

	_, err = s.IdentifyParticipant(ctx, f.session.ID, "p1", "bob", domain.AudienceCustomer, nil, at)
	assert.True(t, domain.HasCode(err, domain.CodeSessionPrincipal), "an identified participant keeps its subject; got %v", err)
	_, err = s.IdentifyParticipant(ctx, f.session.ID, "p7", "bob", domain.AudienceCustomer, nil, at)
	assert.True(t, domain.HasCode(err, "not_found.participant"), "got %v", err)

	// another anonymous participant may not take a subject already present
	anon, err := s.JoinParticipant(ctx, f.session.ID, domain.Participant{Role: "guest", Subject: "session:other", Audience: domain.AudienceAnonymous, JoinedAt: at}, 0)
	require.NoError(t, err)
	_, err = s.IdentifyParticipant(ctx, f.session.ID, anon.ID, "alice", domain.AudienceCustomer, nil, at)
	assert.True(t, domain.HasCode(err, domain.CodeParticipantPresent), "got %v", err)

	_, err = s.LeaveParticipant(ctx, f.session.ID, anon.ID, at)
	require.NoError(t, err)
	_, err = s.IdentifyParticipant(ctx, f.session.ID, anon.ID, "carol", domain.AudienceCustomer, nil, at)
	assert.True(t, domain.HasCode(err, "not_found.participant"), "a participant who left cannot be identified; got %v", err)

	ses, err := s.GetSession(ctx, f.session.ID)
	require.NoError(t, err)
	got, ok := domain.PresentParticipant(ses, "alice")
	require.True(t, ok)
	assert.Equal(t, "p1", got.ID)
	_, ok = domain.PresentParticipant(ses, domain.SessionTokenSubject(f.session.ID))
	assert.False(t, ok, "the session token subject is no longer a participant's")

	var identified []domain.ParticipantEventPayload
	for _, e := range participantEvents(t, s, f.session.ID) {
		if e.Type == domain.LedgerEventParticipantIdentified {
			identified = append(identified, e)
		}
	}
	require.Len(t, identified, 1, "one event; the repeat writes none")
	assert.Equal(t, domain.ParticipantEventPayload{Type: domain.LedgerEventParticipantIdentified, Participant: "p1", Role: "customer",
		Subject: "alice", Audience: domain.AudienceCustomer}, identified[0])
}

// A participant's scopes (model.md §4.1 "The identity a turn runs as"): a
// join records the joining identity's scopes (normalized: sorted, no
// repeats); identify with the same subject and another set refreshes them in
// one write and no event, the same set again writes nothing; another
// participant's row is untouched; identifying an anonymous participant takes
// the new identity's scopes with its subject. The creator's scopes ride the
// session row CreateSession writes. None of it reaches a ledger event.
func testParticipantsScopes(t *testing.T, s ParticipantsStore) {
	ctx := context.Background()
	f := newForest(id("ses"))
	f.session.Participants = []domain.Participant{{ID: "p1", Role: "customer", Subject: "cara", Audience: domain.AudienceEmployee,
		Scopes: []string{"sessions:write"}, JoinedAt: T0()}}
	require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, []domain.Message{boot(f, f.one), boot(f, f.two)}, nil))
	row := func(pid string) domain.Participant {
		t.Helper()
		ses, err := s.GetSession(ctx, f.session.ID)
		require.NoError(t, err)
		p, ok := domain.FindParticipant(ses, pid)
		require.True(t, ok, pid)
		return p
	}
	assert.Equal(t, []string{"sessions:write"}, row("p1").Scopes, "the creator's scopes ride the session row")

	g := staff("s-1", T0())
	g.Scopes = []string{"settings:write", "admin:read", "admin:read"}
	p2, err := s.JoinParticipant(ctx, f.session.ID, g, 0)
	require.NoError(t, err)
	assert.Equal(t, []string{"admin:read", "settings:write"}, p2.Scopes, "a join records the scopes, sorted and without repeats")
	assert.Equal(t, []string{"admin:read", "settings:write"}, row("p2").Scopes)
	before := len(participantEvents(t, s, f.session.ID))

	got, err := s.IdentifyParticipant(ctx, f.session.ID, "p2", "s-1", domain.AudienceCustomer, []string{"settings:write", "admin:write", "admin:read"}, T0().Add(time.Minute))
	require.NoError(t, err)
	assert.Equal(t, []string{"admin:read", "admin:write", "settings:write"}, got.Scopes, "the same subject with more scopes refreshes them")
	assert.Equal(t, domain.AudienceEmployee, got.Audience, "a refresh keeps the audience")
	assert.Equal(t, got, row("p2"))
	assert.Equal(t, []string{"sessions:write"}, row("p1").Scopes, "another participant's row is untouched")
	again, err := s.IdentifyParticipant(ctx, f.session.ID, "p2", "s-1", domain.AudienceEmployee, []string{"admin:write", "settings:write", "admin:read"}, T0().Add(2*time.Minute))
	require.NoError(t, err, "the same set again is a no-op")
	assert.Equal(t, got, again)
	fewer, err := s.IdentifyParticipant(ctx, f.session.ID, "p2", "s-1", domain.AudienceEmployee, nil, T0().Add(3*time.Minute))
	require.NoError(t, err)
	assert.Nil(t, fewer.Scopes, "a set may shrink to none")
	assert.Nil(t, row("p2").Scopes)
	assert.Len(t, participantEvents(t, s, f.session.ID), before, "a refresh writes no event")

	anon, err := s.JoinParticipant(ctx, f.session.ID, domain.Participant{Role: "guest", Subject: "session:x", Audience: domain.AudienceAnonymous, JoinedAt: T0()}, 0)
	require.NoError(t, err)
	assert.Nil(t, anon.Scopes)
	who, err := s.IdentifyParticipant(ctx, f.session.ID, anon.ID, "dee", domain.AudienceCustomer, []string{"sessions:write"}, T0().Add(4*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, []string{"sessions:write"}, who.Scopes, "identifying takes the new identity's scopes")
	assert.Equal(t, who, row(anon.ID))
	rows, err := s.LedgerEvents(ctx, f.session.ID, participantKinds, 0, 100)
	require.NoError(t, err)
	for _, r := range rows {
		assert.NotContains(t, string(r.Payload), "scopes", "no ledger event carries scopes")
	}
}

func testParticipantsConcurrentJoins(t *testing.T, s ParticipantsStore) {
	ctx := context.Background()
	f := createWithCreator(t, s, id("ses"))
	const n = 8
	var wg sync.WaitGroup
	errs := make([]error, n)
	joiners := make([]domain.Participant, n)
	for i := range joiners {
		joiners[i] = staff(id("s"), T0()) // made before the goroutines start
	}
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = s.JoinParticipant(ctx, f.session.ID, joiners[i], 1)
		}(i)
	}
	wg.Wait()
	won := 0
	for _, err := range errs {
		if err == nil {
			won++
			continue
		}
		assert.True(t, domain.HasCode(err, domain.CodeParticipantsFull), "got %v", err)
	}
	assert.Equal(t, 1, won, "joins at max resolve to one")
	ses, err := s.GetSession(ctx, f.session.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{"p1", "p2"}, ids(ses.Participants))
	assert.Len(t, participantEvents(t, s, f.session.ID), 2)
}

// FindSessions by participant (SessionFilter.Participant): the sessions
// where a subject is a present participant, newest first, from an index on
// subject. A closed session's participants stay present; one who left is
// not; an identified participant is found under the new subject, never the
// old; the other filters combine with it (an app's partition, newest one:
// a caller's standing there, model.md §9 "The partition door").
func testFindSessionsByParticipant(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	player := func(subject string) domain.Participant {
		return domain.Participant{Role: "player", Subject: subject, Audience: "player", JoinedAt: T0()}
	}
	mk := func(sessionID, app, partition string, at time.Time, ps ...domain.Participant) {
		t.Helper()
		f := newForest(sessionID)
		f.session.App, f.session.Partition, f.session.CreatedAt = app, partition, at
		f = replaced(f)
		for i := range ps {
			ps[i].ID = fmt.Sprintf("p%d", i+1)
		}
		f.session.Participants = ps
		require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, []domain.Message{boot(f, f.one), boot(f, f.two)}, nil))
	}
	// each placed by its app, as the default placer places them
	ev1, ev2, ev3, ev4, ev5 := sid("rpg", "ev-1"), sid("rpg", "ev-2"), sid("rpg", "ev-3"), sid("care", "ev-4"), sid("rpg", "ev-5")
	mk(ev1, "rpg", "vale", T0(), player("ana"), player("bo"))
	mk(ev2, "rpg", "vale", T0().Add(time.Hour), player("bo"))
	mk(ev3, "rpg", "moor", T0().Add(2*time.Hour), player("ana"))
	mk(ev4, "care", "vale", T0().Add(3*time.Hour), player("ana"))
	mk(ev5, "rpg", "vale", T0().Add(4*time.Hour), domain.Participant{Role: "player", Subject: "session:" + ev5, Audience: domain.AudienceAnonymous, JoinedAt: T0()})

	found := func(f domain.SessionFilter) []string {
		t.Helper()
		got, err := s.FindSessions(ctx, f)
		require.NoError(t, err)
		out := []string{}
		for _, x := range got {
			out = append(out, x.ID)
		}
		return out
	}
	assert.Equal(t, []string{ev4, ev3, ev1}, found(domain.SessionFilter{Participant: "ana"}), "newest first, across apps")
	assert.Equal(t, []string{ev1}, found(domain.SessionFilter{App: "rpg", Partition: "vale", Participant: "ana"}))
	assert.Equal(t, []string{ev2}, found(domain.SessionFilter{App: "rpg", Partition: "vale", Participant: "bo", Limit: 1}), "the newest in the partition")
	assert.Empty(t, found(domain.SessionFilter{Participant: "cy"}))
	assert.Empty(t, found(domain.SessionFilter{Participant: "an"}), "the subject whole, never a prefix")

	// joining adds the session; leaving takes it away again
	_, err := s.JoinParticipant(ctx, ev2, player("ana"), 0)
	require.NoError(t, err)
	assert.Equal(t, []string{ev2, ev1}, found(domain.SessionFilter{App: "rpg", Partition: "vale", Participant: "ana"}))
	_, err = s.LeaveParticipant(ctx, ev2, "p2", T0().Add(5*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, []string{ev1}, found(domain.SessionFilter{App: "rpg", Partition: "vale", Participant: "ana"}), "a participant who left holds nothing")
	// a closed session's participants stay present
	_, err = s.TerminateSession(ctx, ev1, T0().Add(6*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, []string{ev1}, found(domain.SessionFilter{App: "rpg", Partition: "vale", Participant: "ana"}))
	assert.Empty(t, found(domain.SessionFilter{App: "rpg", Partition: "vale", Participant: "ana", Status: domain.SessionRunning}), "the other filters still apply")
	// an anonymous participant identified is found under the new subject
	_, err = s.IdentifyParticipant(ctx, ev5, "p1", "cy", domain.AudienceCustomer, nil, T0().Add(5*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, []string{ev5}, found(domain.SessionFilter{Participant: "cy"}))
	assert.Empty(t, found(domain.SessionFilter{Participant: "session:" + ev5}))
}
