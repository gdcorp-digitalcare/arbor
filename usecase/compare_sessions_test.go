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

// compareSession is a session with roots front and back, the store under
// it, and how it takes a turn.
type compareSession struct {
	t     *testing.T
	coord *memory.CoordinationStore
	id    string
	n     int
	// mark is the intercept mode the next turn's reply is marked with
	// (ItemMeta.Intercepted); notes are what the step notes beside it.
	mark  string
	notes []domain.Note
}

func newCompareSession(t *testing.T, coord *memory.CoordinationStore, id string) *compareSession {
	t.Helper()
	ctx := context.Background()
	ses := domain.Session{ID: id, Definition: domain.Definition{App: "care", Release: "1.0.0", Revision: 1, Manifest: json.RawMessage(`{"app":"care","roots":["front","back"], "session": {"exposed": ["front", "back"]},"agents":{"front":{"modules":{}},"back":{"modules":{}}}}`)}, Status: domain.SessionRunning, EntryAgent: id + "-front", CreatedAt: T0}
	var roots []domain.Agent
	var boots []domain.Message
	for _, name := range []string{"front", "back"} {
		roots = append(roots, domain.Agent{ID: id + "-" + name, SessionID: id, DefinitionURN: "care:" + name + ":1", Status: domain.AgentRunning,
			State: json.RawMessage(`{}`), MaxLifetimeAt: T0.Add(time.Hour), CreatedAt: T0})
	}
	require.NoError(t, coord.CreateSession(ctx, ses, roots, boots, nil))
	return &compareSession{t: t, coord: coord, id: id}
}

// turn posts text to the named root and commits one final step: it
// consumes the post, records items (a reply), sends reply outside and sets
// state.
func (s *compareSession) turn(root, text, recorded, reply, state string) {
	s.t.Helper()
	ctx := context.Background()
	agent := s.id + "-" + root
	s.n++
	_, _, err := s.coord.InsertMessage(ctx, domain.Message{ID: s.id + "-m" + string(rune('0'+s.n)), SessionID: s.id, ToAgent: agent, Kind: domain.KindUserMsg,
		Payload: json.RawMessage(`{"text":"` + text + `"}`), DeliverAt: T0, CreatedAt: T0}, T0)
	require.NoError(s.t, err)
	c, ok, err := s.coord.ClaimAgent(ctx, agent, "n", time.Minute, T0)
	require.NoError(s.t, err)
	require.True(s.t, ok)
	var seqs []int64
	for _, m := range c.Due {
		seqs = append(seqs, m.Seq)
	}
	mark := ""
	if s.mark != "" {
		mark = `,"intercepted":"` + s.mark + `"`
	}
	items := `[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"` + recorded + `"}],"arbor":{"cost":{"Priced":true,"Total":100},"served":{"provider":"p","model":"m"}` + mark + `}}]`
	out := domain.Step{Recorded: json.RawMessage(items), Consumed: seqs, Done: true, Meter: domain.Meter{domain.CounterCostMicros: 100, domain.CounterModelMicros: 100, domain.CounterModelCalls: 1},
		Send: []domain.Send{{To: domain.ToOutside, Type: "reply", Body: json.RawMessage(`{"text":"` + reply + `"}`)}}}
	if state != "" {
		out.State = json.RawMessage(state)
		out.Notes = []domain.Note{domain.StateNote(out.State)}
	}
	out.Notes = append(out.Notes, s.notes...)
	require.NoError(s.t, coordtest.CommitStamped(ctx, s.coord, c.Due, domain.StepCommit{AgentID: agent, Epoch: c.Agent.Epoch, Step: 1, Node: "n", Out: out}, T0))
	require.NoError(s.t, s.coord.ReleaseLease(ctx, agent, c.Agent.Epoch))
}

func (s *compareSession) end() int64 {
	s.t.Helper()
	l, err := s.coord.LedgerSince(context.Background(), s.id, 0, 0)
	require.NoError(s.t, err)
	return l[len(l)-1].Pos
}

func compareUC(coord *memory.CoordinationStore) usecase.CompareSessions {
	return usecase.CompareSessions{Coord: coord}
}

// compareAs runs the comparison as the identity in ctx (an operator's when
// it carries none), resolved against A as the edge resolves it.
func compareAs(ctx context.Context, coord *memory.CoordinationStore, q usecase.CompareQuery) (usecase.CompareResult, error) {
	if domain.IdentityFrom(ctx).IsAnonymous() {
		ctx = domain.WithIdentity(ctx, employee)
	}
	c, err := usecase.Callers{Coord: coord}.Session(ctx, q.A)
	if err != nil {
		return usecase.CompareResult{}, err
	}
	return compareUC(coord).Do(ctx, c, q)
}

// A compare reads both sides' steps, which are their ledgers': a caller
// who reads neither ledger (admin:read without sessions:read_all, here an
// outsider) is refused, and so is one who reads A's but not B's.
func TestCompareSessions_NeedsALedgerReaderOnBothSides(t *testing.T) {
	coord := memory.NewCoordinationStore()
	newCompareSession(t, coord, "a")
	newCompareSession(t, coord, "b")
	auditor := domain.Identity{Subject: "aud-1", Audience: "auditor", Scopes: []string{domain.ScopeAdminRead}}
	_, err := compareAs(as(auditor), coord, usecase.CompareQuery{A: "a", B: "b"})
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "admin:read alone: %v", err)

	a, err := coord.GetSession(context.Background(), "a")
	require.NoError(t, err)
	reader := domain.SessionCaller(auditor, a)
	reader.Kind = domain.CallerService // reads A's ledger as A's alone (a role's ledger.read grant there)
	_, err = compareUC(coord).Do(as(auditor), reader, usecase.CompareQuery{A: "a", B: "b"})
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "B is judged against B: %v", err)

	_, err = compareAs(as(employee), coord, usecase.CompareQuery{A: "a", B: "b"})
	assert.NoError(t, err, "an operator compares")
}

// Two sessions that did the same are the same, row for row; steps align by
// definition and order, whatever the interleaving; spend is each side's.
func TestCompareSessions_AlignsStepsByDefinitionAndOrder(t *testing.T) {
	coord := memory.NewCoordinationStore()
	a, b := newCompareSession(t, coord, "a"), newCompareSession(t, coord, "b")
	a.turn("front", "hi", "hello", "hello", `{"k":1}`)
	a.turn("back", "note", "noted", "noted", "")
	a.turn("front", "and?", "and so", "and so", `{"k":2}`)
	b.turn("back", "note", "noted", "noted", "")
	b.turn("front", "hi", "hello", "hello", `{"k":1}`)
	b.turn("front", "and?", "and so", "and so", `{"k":2}`)

	res, err := compareAs(context.Background(), coord, usecase.CompareQuery{A: "a", B: "b"})
	require.NoError(t, err)
	require.Len(t, res.Rows, 3)
	assert.Equal(t, -1, res.FirstDifference, "the same steps, in another interleaving: %+v", res.Rows)
	assert.Equal(t, []string{"front", "back", "front"}, []string{res.Rows[0].Definition, res.Rows[1].Definition, res.Rows[2].Definition}, "in A's order")
	assert.Equal(t, 1, res.Rows[2].Index)
	assert.Equal(t, "hello", res.Rows[0].A.Summary)
	assert.Equal(t, int64(300), res.A.Spend.TotalMicros)
	assert.Equal(t, int64(300), res.B.Spend.TotalMicros)
	assert.Equal(t, 3, res.A.Steps)
	assert.Nil(t, res.Branch)

	// a step one side does not have is a missing row
	b.turn("front", "more", "more", "more", "")
	res, err = compareAs(context.Background(), coord, usecase.CompareQuery{A: "a", B: "b"})
	require.NoError(t, err)
	require.Len(t, res.Rows, 4)
	assert.Equal(t, 3, res.FirstDifference)
	assert.Equal(t, []string{usecase.CompareSlotMissing}, res.Rows[3].Differs)
	assert.Nil(t, res.Rows[3].A)
}

// What an intercept answered is marked, never a difference: a step's
// marks (its record's and its notes') are listed beside its slots, and a
// side counts them.
func TestCompareSessions_SaysWhatWasIntercepted(t *testing.T) {
	coord := memory.NewCoordinationStore()
	a, b := newCompareSession(t, coord, "a"), newCompareSession(t, coord, "b")
	a.turn("front", "hi", "hello", "hello", `{"k":1}`)
	b.mark = domain.InterceptStub
	b.notes = []domain.Note{{Type: domain.LoopNoteType(domain.LedgerEventIntercepted), Body: json.RawMessage(`{"cutpoint":"http:api.example.com","mode":"fault","n":1}`)},
		{Type: domain.LoopNoteType(domain.LedgerEventIntercepted), Body: json.RawMessage(`{"cutpoint":"http:api.example.com","mode":"live","n":2}`)}}
	b.turn("front", "hi", "hello", "hello", `{"k":1}`)
	res, err := compareAs(context.Background(), coord, usecase.CompareQuery{A: "a", B: "b"})
	require.NoError(t, err)
	assert.Equal(t, -1, res.FirstDifference, "a mark is no difference: %+v", res.Rows)
	assert.Equal(t, 0, res.A.Intercepted)
	assert.Equal(t, 2, res.B.Intercepted, "the stubbed reply and the faulted call; a call a fault let through is real")
	assert.Equal(t, []string{"model stub", "http:api.example.com fault"}, res.Rows[0].B.Intercepted)
	assert.Empty(t, res.Rows[0].A.Intercepted)
}

// The first difference is judged on each of the four slots a step commits.
func TestCompareSessions_FirstDifferenceOnEachSlot(t *testing.T) {
	for _, tc := range []struct {
		slot                         string
		text, recorded, reply, state string
	}{
		{usecase.CompareSlotConsumed, "hello?", "and so", "and so", `{"k":2}`},
		{usecase.CompareSlotCalls, "and?", "and then", "and so", `{"k":2}`},
		{usecase.CompareSlotSent, "and?", "and so", "and then", `{"k":2}`},
		{usecase.CompareSlotState, "and?", "and so", "and so", `{"k":3}`},
	} {
		t.Run(tc.slot, func(t *testing.T) {
			coord := memory.NewCoordinationStore()
			a, b := newCompareSession(t, coord, "a"), newCompareSession(t, coord, "b")
			a.turn("front", "hi", "hello", "hello", `{"k":1}`)
			b.turn("front", "hi", "hello", "hello", `{"k":1}`)
			a.turn("front", "and?", "and so", "and so", `{"k":2}`)
			b.turn("front", tc.text, tc.recorded, tc.reply, tc.state)
			res, err := compareAs(context.Background(), coord, usecase.CompareQuery{A: "a", B: "b"})
			require.NoError(t, err)
			require.Equal(t, 1, res.FirstDifference)
			assert.Equal(t, []string{tc.slot}, res.Rows[1].Differs)
			assert.Empty(t, res.Rows[0].Differs)
		})
	}
}

// A fork compared with its origin starts at the fork point: the origin's
// steps after it against the fork's own; the fork's replay branch comes
// with it.
func TestCompareSessions_AForkFromItsForkPoint(t *testing.T) {
	ctx := context.Background()
	coord := memory.NewCoordinationStore()
	a := newCompareSession(t, coord, "a")
	a.turn("front", "hi", "hello", "hello", `{"k":1}`)
	at := a.end()
	a.turn("front", "and?", "and so", "and so", `{"k":2}`)
	_, err := coord.ForkSession(ctx, domain.ForkCmd{From: "a", At: at, NewID: "f", AgentIDs: map[string]string{"a-front": "f-front", "a-back": "f-back"},
		By: "ops", Params: json.RawMessage(`{"fork":{"from":"a","at":` + itoaUC(at) + `,"model":"recorded"}}`)}, T0)
	require.NoError(t, err)
	f := &compareSession{t: t, coord: coord, id: "f"}
	f.n = 10
	f.turn("front", "and?", "and then", "and then", `{"k":2}`)
	branch, err := json.Marshal(domain.ReplayBranch{Agent: "f-front", Definition: "front", Epoch: 2, Call: 1, Diff: []string{domain.ReplayPartInstructions}, Item: -1})
	require.NoError(t, err)
	require.NoError(t, coord.AppendEvents(ctx, "f", []domain.LedgerEvent{{AgentID: "f-front", Kind: domain.LedgerEventReplayBranched, Payload: branch}}, T0))

	res, err := compareAs(ctx, coord, usecase.CompareQuery{A: "a", B: "f"})
	require.NoError(t, err)
	assert.Equal(t, at, res.From, "the fork point")
	require.Len(t, res.Rows, 1, "the steps after the fork point: %+v", res.Rows)
	assert.Equal(t, []string{usecase.CompareSlotCalls, usecase.CompareSlotSent}, res.Rows[0].Differs)
	assert.Equal(t, 0, res.FirstDifference)
	require.NotNil(t, res.Branch)
	assert.Equal(t, []string{domain.ReplayPartInstructions}, res.Branch.Diff)
	assert.Equal(t, int64(100), res.B.Spend.TotalMicros, "the fork's own spend, not the copies'")
	require.NotNil(t, res.B.ForkedFrom)

	// from the start: the copied step compares equal to its original
	zero := int64(0)
	res, err = compareAs(ctx, coord, usecase.CompareQuery{A: "a", B: "f", From: &zero})
	require.NoError(t, err)
	require.Len(t, res.Rows, 2)
	assert.Empty(t, res.Rows[0].Differs)
	assert.Equal(t, 1, res.FirstDifference)

	_, err = compareAs(ctx, coord, usecase.CompareQuery{A: "a", B: "a"})
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
	_, err = compareAs(ctx, coord, usecase.CompareQuery{A: "a", B: "nope"})
	assert.True(t, domain.HasCode(err, "not_found.session"), "%v", err)
}

func itoaUC(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// Two sessions neither of which is the other's fork, each read from a
// point of its own (FromB: two replays of one prefix, imported at their own
// positions): A's steps past From against B's past FromB.
func TestCompareSessions_EachSideFromItsOwnPoint(t *testing.T) {
	ctx := context.Background()
	coord := memory.NewCoordinationStore()
	a, b := newCompareSession(t, coord, "a"), newCompareSession(t, coord, "b")
	a.turn("front", "hi", "hello", "hello", `{"k":1}`)
	fromA := a.end()
	b.turn("front", "hi", "hello", "hello", `{"k":1}`)
	b.turn("front", "hi", "hello", "hello", `{"k":1}`)
	fromB := b.end()
	a.turn("front", "and?", "and so", "and so", `{"k":2}`)
	b.turn("front", "and?", "and then", "and then", `{"k":2}`)

	res, err := compareAs(ctx, coord, usecase.CompareQuery{A: "a", B: "b", From: &fromA, FromB: &fromB})
	require.NoError(t, err)
	require.Len(t, res.Rows, 1, "one step past each side's point: %+v", res.Rows)
	assert.Equal(t, "and so", res.Rows[0].A.Summary)
	assert.Equal(t, "and then", res.Rows[0].B.Summary)
	assert.Equal(t, fromA, res.From)

	neg := int64(-1)
	_, err = compareAs(ctx, coord, usecase.CompareQuery{A: "a", B: "b", From: &fromA, FromB: &neg})
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
}
