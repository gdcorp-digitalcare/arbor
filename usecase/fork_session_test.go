package usecase_test

import (
	"context"
	"encoding/json"
	"github.com/loaapp/arbor/domain/coordtest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// forkFixture is a session s1 with root "root" (one finished turn) and a
// park after it, so a fork before the park must not be parked.
type forkFixture struct {
	ctx      context.Context
	coord    *memory.CoordinationStore
	clock    *memory.Clock
	ids      *memory.IDGen
	operator context.Context
	customer context.Context
	turn     int64 // the last position of root's first turn
	parked   int64 // the park event's position
}

func newForkFixture(t *testing.T) forkFixture {
	t.Helper()
	ctx := context.Background()
	f := forkFixture{ctx: ctx, coord: memory.NewCoordinationStore(), clock: memory.NewClock(T0), ids: memory.NewIDGen("f"),
		operator: domain.WithIdentity(ctx, domain.Identity{Subject: "olga", Audience: domain.AudienceEmployee, Scopes: employeeScopes}),
		customer: domain.WithIdentity(ctx, domain.Identity{Subject: "cust", Audience: domain.AudienceCustomer})}
	ses := domain.Session{
		ID:         "s1",
		Definition: domain.Definition{App: "care", Release: "1.0.0", Params: json.RawMessage(`{"inputs":{"customer_id":"c-1"}}`)},
		Status:     domain.SessionRunning,
		EntryAgent: "root",
		CreatedAt:  T0,
		Caps:       domain.BudgetConfig{}.Caps(5000),
		Grants:     []domain.Grant{{Principal: domain.Principal{Kind: domain.PrincipalSubject, Value: "cust"}, Actions: []domain.Action{domain.ActionRead, domain.ActionPost}}},
	}
	root := domain.Agent{ID: "root", SessionID: "s1", DefinitionURN: "care:front:1", Status: domain.AgentInitializing, State: json.RawMessage(`{}`),
		MaxLifetimeAt: T0.Add(time.Hour), CreatedAt: T0}
	boot := domain.Message{ID: "b1", SessionID: "s1", ToAgent: "root", Kind: domain.KindBoot, Payload: json.RawMessage(`{}`), DeliverAt: T0, CreatedAt: T0}
	require.NoError(t, f.coord.CreateSession(ctx, ses, []domain.Agent{root}, []domain.Message{boot}, nil))

	c, ok, err := f.coord.ClaimAgent(ctx, "root", "n", time.Minute, T0)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, coordtest.CommitStamped(ctx, f.coord, c.Due, domain.StepCommit{AgentID: "root", Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: json.RawMessage(`[]`), Consumed: []int64{c.Due[0].Seq}, Status: domain.AgentRunning, Done: true}}, T0))
	require.NoError(t, f.coord.ReleaseLease(ctx, "root", c.Agent.Epoch))
	l, err := f.coord.LedgerSince(ctx, "s1", 0, 0)
	require.NoError(t, err)
	f.turn = l[len(l)-1].Pos

	// a later turn parks
	_, _, err = f.coord.InsertMessage(ctx, domain.Message{ID: "m2", SessionID: "s1", ToAgent: "root", Kind: domain.KindUserMsg, Payload: json.RawMessage(`{"text":"x"}`)}, T0)
	require.NoError(t, err)
	c, ok, err = f.coord.ClaimAgent(ctx, "root", "n", time.Minute, T0)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, coordtest.CommitStamped(ctx, f.coord, c.Due, domain.StepCommit{AgentID: "root", Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: json.RawMessage(`[]`), State: json.RawMessage(`{"k":1}`), Status: domain.AgentParked, Consumed: []int64{c.Due[0].Seq}, Done: true, Send: []domain.Send{domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventPark, Payload: json.RawMessage(`{"reason":"crash","error":"boom","step":1}`)})}}}, T0))
	require.NoError(t, f.coord.ReleaseLease(ctx, "root", c.Agent.Epoch))
	l, err = f.coord.LedgerSince(ctx, "s1", f.turn, 0)
	require.NoError(t, err)
	for _, e := range l {
		if e.Kind == domain.LedgerEventPark {
			f.parked = e.Pos
		}
	}
	require.NotZero(t, f.parked)
	return f
}

func (f forkFixture) usecase(dev bool) usecase.ForkSession {
	return usecase.ForkSession{Coord: f.coord, Clock: f.clock, IDs: f.ids, Dev: dev}
}

func TestForkSessionIsDevOnly(t *testing.T) {
	f := newForkFixture(t)
	_, err := call(f.operator, f.usecase(false).Coord, "s1", "", f.usecase(false).Do, usecase.ForkSessionCmd{At: f.turn})
	require.Error(t, err)
	assert.Equal(t, domain.CodeForbidden, domain.As(err).Code)
	assert.Equal(t, "forking is a development and evaluation feature (--dev)", domain.As(err).Reason)
	l, err := f.coord.LedgerSince(f.ctx, "s1", f.parked, 0)
	require.NoError(t, err)
	assert.Empty(t, l, "nothing was written")
}

func TestForkSessionIsForOperators(t *testing.T) {
	f := newForkFixture(t)
	_, err := call(f.customer, f.usecase(true).Coord, "s1", "", f.usecase(true).Do, usecase.ForkSessionCmd{At: f.turn})
	require.Error(t, err)
	assert.Equal(t, domain.CodeForbidden, domain.As(err).Code)
}

func TestForkSessionValidates(t *testing.T) {
	f := newForkFixture(t)
	u := f.usecase(true)
	for _, cmd := range []usecase.ForkSessionCmd{
		{At: f.parked + 1000},
		{At: 0},
		{At: f.turn, Intercepts: []domain.Intercept{{Cutpoint: "tool", Mode: "replayed"}}},
		{At: f.turn, Intercepts: []domain.Intercept{{Cutpoint: "tool:spawn", Mode: "live"}}},
	} {
		_, err := call(f.operator, u.Coord, "s1", "", u.Do, cmd)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%+v: %v", cmd, err)
	}
	_, err := call(f.operator, u.Coord, "nope", "", u.Do, usecase.ForkSessionCmd{At: 1})
	assert.True(t, domain.HasCode(err, "not_found.session"), "%v", err)
}

func TestForkSessionCopiesUpToThePositionAndWritesTheForkParams(t *testing.T) {
	f := newForkFixture(t)
	f.clock.Advance(time.Hour)
	seven := int64(7)
	res, err := call(f.operator, f.usecase(true).Coord, "s1", "", f.usecase(true).Do, usecase.ForkSessionCmd{At: f.turn,
		Intercepts: []domain.Intercept{{Cutpoint: "tool:lookup", Mode: "stub", Values: []json.RawMessage{json.RawMessage(`{"ok":true}`)}}}, Seed: &seven, Scenario: "late"})
	require.NoError(t, err)

	ses := res.Session
	assert.NotEqual(t, "s1", ses.ID)
	require.NotNil(t, ses.ForkedFrom)
	assert.Equal(t, domain.ForkOrigin{Session: "s1", At: f.turn, AsOf: T0}, *ses.ForkedFrom, "as of the time of the origin's entry at the position")
	assert.JSONEq(t, `{"inputs":{"customer_id":"c-1"},"fork":{"from":"s1","at":`+posStr(f.turn)+`},"intercepts":[{"cutpoint":"tool:lookup","mode":"stub","values":[{"ok":true}]}],"seed":7,"scenario":"late"}`, string(ses.Params))
	assert.Equal(t, "olga", ses.Grants[0].Principal.Value, "the operator's grants, not the customer's")
	require.Len(t, res.Agents, 1)
	newRoot := res.Agents["root"]
	require.NotEmpty(t, newRoot)
	assert.Equal(t, newRoot, ses.EntryAgent)

	a, err := f.coord.GetAgent(f.ctx, newRoot)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentRunning, a.Status, "the park came after the fork point")
	assert.JSONEq(t, `{"k":1}`, string(a.State), "the rest of the state is the origin's (state is not journaled per step)")

	// no table (the tools recorded, the model live) writes none; at the
	// park the park is kept
	res, err = call(f.operator, f.usecase(true).Coord, "s1", "", f.usecase(true).Do, usecase.ForkSessionCmd{At: f.parked})
	require.NoError(t, err)
	assert.JSONEq(t, `{"inputs":{"customer_id":"c-1"},"fork":{"from":"s1","at":`+posStr(f.parked)+`}}`, string(res.Session.Params))
	a, err = f.coord.GetAgent(f.ctx, res.Agents["root"])
	require.NoError(t, err)
	assert.Equal(t, domain.AgentParked, a.Status, "parked as of the park")
}

// readsFailAfterFork is a store every read of which fails once its
// ForkSession has written: a fork that stands must not be reported as
// failed (the retry would fork again).
type readsFailAfterFork struct {
	*memory.CoordinationStore
	forked bool
}

func (s *readsFailAfterFork) ForkSession(ctx context.Context, cmd domain.ForkCmd, now time.Time) (domain.Session, error) {
	ses, err := s.CoordinationStore.ForkSession(ctx, cmd, now)
	s.forked = err == nil
	return ses, err
}

func (s *readsFailAfterFork) down() error {
	if s.forked {
		return domain.Unavailable("store unavailable after the fork (injected)", nil)
	}
	return nil
}

func (s *readsFailAfterFork) ListAgents(ctx context.Context, sessionID string) ([]domain.Agent, error) {
	if err := s.down(); err != nil {
		return nil, err
	}
	return s.CoordinationStore.ListAgents(ctx, sessionID)
}

func (s *readsFailAfterFork) ListBindings(ctx context.Context, sessionID string) ([]domain.Binding, error) {
	if err := s.down(); err != nil {
		return nil, err
	}
	return s.CoordinationStore.ListBindings(ctx, sessionID)
}

func (s *readsFailAfterFork) LedgerSince(ctx context.Context, sessionID string, after int64, limit int) ([]domain.LedgerEntry, error) {
	if err := s.down(); err != nil {
		return nil, err
	}
	return s.CoordinationStore.LedgerSince(ctx, sessionID, after, limit)
}

func (s *readsFailAfterFork) LedgerEvents(ctx context.Context, sessionID string, kinds []string, after int64, limit int) ([]domain.LedgerEntry, error) {
	if err := s.down(); err != nil {
		return nil, err
	}
	return s.CoordinationStore.LedgerEvents(ctx, sessionID, kinds, after, limit)
}

// The fork answers from what it knew before its write: once the store's
// ForkSession has written, nothing else can fail it, so a fork that stands
// is never reported as failed (and a retry never forks again). Which
// actors it copied (the roots, and every child spawned at or before the
// position) is known from the origin, read before the write. A child
// spawned after the position is not among them.
func TestForkSessionAnswersFromItsWrite(t *testing.T) {
	f := newForkFixture(t)
	// a child spawned after the fork point
	_, err := f.coord.TerminateSubtree(f.ctx, "root", T0) // not needed by the fork; leaves the park for a close turn
	require.NoError(t, err)
	c, ok, err := f.coord.ClaimAgent(f.ctx, "root", "n", time.Minute, T0)
	require.NoError(t, err)
	require.True(t, ok)
	kid := domain.Agent{ID: "kid", DefinitionURN: "care:kid:1", MaxLifetimeAt: T0.Add(time.Hour), CreatedAt: T0}
	require.NoError(t, coordtest.CommitStamped(f.ctx, f.coord, c.Due, domain.StepCommit{AgentID: "root", Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: json.RawMessage(`[]`), Status: domain.AgentClosing,
		Send: []domain.Send{domain.SpawnSend(kid, domain.Message{ID: "kb", Kind: domain.KindBoot, Payload: json.RawMessage(`{}`)})}}}, T0))
	all, err := f.coord.LedgerSince(f.ctx, "s1", 0, 0)
	require.NoError(t, err)
	end := all[len(all)-1].Pos

	for at, want := range map[int64][]string{f.turn: {"root"}, end: {"kid", "root"}} {
		store := &readsFailAfterFork{CoordinationStore: f.coord}
		u := usecase.ForkSession{Coord: store, Clock: f.clock, IDs: f.ids, Dev: true}
		res, err := call(f.operator, u.Coord, "s1", "", u.Do, usecase.ForkSessionCmd{At: at})
		require.NoError(t, err, "fork at %d", at)
		require.True(t, store.forked)
		var got []string
		for old, n := range res.Agents {
			got = append(got, old)
			a, err := f.coord.GetAgent(f.ctx, n)
			require.NoError(t, err, "%s's copy %s exists", old, n)
			assert.Equal(t, res.Session.ID, a.SessionID)
		}
		assert.ElementsMatch(t, want, got, "fork at %d", at)
		listed, err := f.coord.ListAgents(f.ctx, res.Session.ID)
		require.NoError(t, err)
		assert.Len(t, listed, len(want), "the answer names every actor the fork has")
	}
}

func posStr(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// The modules hear of the fork once it stands, with how it renamed the
// actors it copied: a module whose state names actors (the memory module's
// notes among an actor) copies it to the fork's ids.
func TestForkSessionTellsTheModulesTheActorsNewIDs(t *testing.T) {
	f := newForkFixture(t)
	told := &toldLifecycle{}
	u := f.usecase(true)
	u.Lifecycle = told
	res, err := call(f.operator, u.Coord, "s1", "", u.Do, usecase.ForkSessionCmd{At: f.turn})
	require.NoError(t, err)
	assert.Equal(t, []string{"s1>" + res.Session.ID}, told.forked)
	assert.Equal(t, res.Agents, told.actors)
	assert.Equal(t, map[string]string{"root": res.Session.EntryAgent}, told.actors)
}

// A fork is born in the state its actors put it in (domain.PlanFork): one
// of a finished session at its end is closed in the same write, and the
// answer says so (the session as the fork wrote it, not "running"). The
// lifecycle is told once, of the fork: the host makes every call the
// fork's session owes, its close's with its fork's (scnForkWithModules). A
// fork where the actor was still alive answers running.
func TestForkSessionAnswersTheForksRealStatus(t *testing.T) {
	f := newForkFixture(t)
	_, err := f.coord.KillSubtree(f.ctx, "root", T0)
	require.NoError(t, err)
	ses, err := f.coord.GetSession(f.ctx, "s1")
	require.NoError(t, err)
	require.Equal(t, domain.SessionClosed, ses.Status)
	all, err := f.coord.LedgerSince(f.ctx, "s1", 0, 0)
	require.NoError(t, err)
	end := all[len(all)-1].Pos

	told := &toldLifecycle{}
	u := f.usecase(true)
	u.Lifecycle = told
	res, err := call(f.operator, u.Coord, "s1", "", u.Do, usecase.ForkSessionCmd{At: end})
	require.NoError(t, err)
	assert.Equal(t, domain.SessionClosed, res.Session.Status, "born closed: every actor it copies was")
	require.NotNil(t, res.Session.ClosedAt)
	assert.Equal(t, []string{"s1>" + res.Session.ID}, told.forked)
	assert.Empty(t, told.closed, "one telling, of the fork")

	res, err = call(f.operator, u.Coord, "s1", "", u.Do, usecase.ForkSessionCmd{At: f.turn})
	require.NoError(t, err)
	assert.Equal(t, domain.SessionRunning, res.Session.Status, "the root was alive at the fork point")
	assert.Nil(t, res.Session.ClosedAt)
}
