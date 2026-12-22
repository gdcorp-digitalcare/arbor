package usecase_test

import (
	"context"
	"github.com/loaapp/arbor/domain/coordtest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// A root with a child: the root's inclusive spend is its own plus the
// child's (its subtree sums, rolled up by the child's commit); the child's
// inclusive is its own; the pool is the session's.
func TestReadCostsOwnAndInclusiveByPath(t *testing.T) {
	ctx := context.Background()
	coord := memory.NewCoordinationStore()
	at := time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC)
	ses := domain.Session{
		ID:         "s1",
		Definition: domain.Definition{App: "care", Release: "1.0.0", Params: []byte(`{}`)},
		Status:     domain.SessionRunning,
		CreatedAt:  at,
		Grants:     []domain.Grant{{Principal: domain.Principal{Kind: domain.PrincipalSubject, Value: "alice"}, Actions: []domain.Action{domain.ActionRead}}},
	}
	root := domain.Agent{ID: "root", SessionID: "s1", DefinitionURN: "care:front:1", Status: domain.AgentRunning, State: []byte(`{}`), MaxLifetimeAt: at.Add(time.Hour), CreatedAt: at}
	other := domain.Agent{ID: "other", SessionID: "s1", DefinitionURN: "care:observer:1", Status: domain.AgentRunning, State: []byte(`{}`), MaxLifetimeAt: at.Add(time.Hour), CreatedAt: at}
	require.NoError(t, coord.CreateSession(ctx, ses, []domain.Agent{root, other}, nil, nil))
	priced := func(m int64) domain.Cost { return domain.Cost{Priced: true, Total: m, Source: domain.CostFromSheet} }

	c, _, err := coord.ClaimAgent(ctx, "root", "n", time.Minute, at)
	require.NoError(t, err)
	child := domain.Agent{ID: "child", SessionID: "s1", ParentID: "root", DefinitionURN: "care:researcher:1", Status: domain.AgentInitializing, State: []byte(`{}`), MaxLifetimeAt: at.Add(time.Hour), CreatedAt: at}
	rootCost := domain.ModelMeter(domain.Usage{Input: 1}, priced(1000))
	require.NoError(t, coordtest.CommitStamped(ctx, coord, c.Due, domain.StepCommit{AgentID: "root", Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: []byte(`[]`), Done: true, Meter: rootCost, Send: []domain.Send{domain.SpawnSend(child, domain.Message{ID: "b", SessionID: "s1", ToAgent: "child", Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at})}}}, at))
	cc, _, err := coord.ClaimAgent(ctx, "child", "n", time.Minute, at)
	require.NoError(t, err)
	childCost := domain.ModelMeter(domain.Usage{Input: 1}, priced(300)).Plus(domain.ToolMeter(priced(20)))
	require.NoError(t, coordtest.CommitStamped(ctx, coord, nil, domain.StepCommit{AgentID: "child", Epoch: cc.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: []byte(`[]`), Status: domain.AgentRunning, Done: true, Meter: childCost}}, at))

	uc := usecase.ReadCosts{Coord: coord}
	_, err = call0(domain.WithIdentity(ctx, domain.Identity{Subject: "bob", Audience: domain.AudienceCustomer}), coord, "s1", uc.Do)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeForbidden))

	_, err = call0(domain.WithIdentity(ctx, domain.Identity{Subject: "alice", Audience: domain.AudienceCustomer}), coord, "s1", uc.Do)
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "costs by actor are the journal's: a read grant is not enough: %v", err)

	res, err := call0(domain.WithIdentity(ctx, domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee, Scopes: employeeScopes}), coord, "s1", uc.Do)
	require.NoError(t, err)
	assert.EqualValues(t, 1320, res.SpentMicros, "the pool")
	byID := map[string]usecase.AgentCost{}
	for _, a := range res.Agents {
		byID[a.AgentID] = a
	}
	require.Len(t, byID, 3)
	assert.Equal(t, usecase.Spend{LLMMicros: 1000, Calls: 1}, byID["root"].Own)
	assert.Equal(t, usecase.Spend{LLMMicros: 1300, ToolMicros: 20, Calls: 3}, byID["root"].Inclusive, "root plus its child")
	assert.Equal(t, usecase.Spend{LLMMicros: 300, ToolMicros: 20, Calls: 2}, byID["child"].Own)
	assert.Equal(t, byID["child"].Own, byID["child"].Inclusive)
	assert.Equal(t, "root", byID["child"].ParentID)
	assert.Equal(t, usecase.Spend{}, byID["other"].Own, "an agent that never called is listed at zero")
	assert.EqualValues(t, 1320, byID["root"].Inclusive.TotalMicros()+byID["other"].Inclusive.TotalMicros(), "the roots' inclusive spend is the forest's")
	// the actor as the operator's unit: its definition's name and its own
	// part of the session's spend, so the cost pane ranks by definition
	assert.Equal(t, "front", byID["root"].Definition)
	assert.Equal(t, "researcher", byID["child"].Definition)
	assert.InDelta(t, 1000.0/1320.0, byID["root"].Share, 1e-9)
	assert.InDelta(t, 320.0/1320.0, byID["child"].Share, 1e-9)
	assert.Zero(t, byID["other"].Share)
}

// Costs by actor are a ledger reader's (docs/2026-10-04-design-access.md §4 "Decided"
// 1): a participant is refused them, an operator reads every instance's.
func TestReadCostsAreALedgerReadersRead(t *testing.T) {
	r := newRPG(t)
	mine := r.open(t, customer, "whisper").Agent
	theirs := r.open(t, stranger, "whisper").Agent
	uc := usecase.ReadCosts{Coord: r.coord}

	_, err := call0(as(customer), uc.Coord, r.sid, uc.Do)
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)

	op, err := call0(as(employee), uc.Coord, r.sid, uc.Do)
	require.NoError(t, err)
	opIDs := costAgentIDs(op.Agents)
	assert.Contains(t, opIDs, mine.ID)
	assert.Contains(t, opIDs, theirs.ID, "an operator (sessions:read_all) reads any instance")
}

func costAgentIDs(agents []usecase.AgentCost) []string {
	out := make([]string, 0, len(agents))
	for _, a := range agents {
		out = append(out, a.AgentID)
	}
	return out
}

// The costs read names what an exhausted session does (on_exhausted, its
// default finish) and every cap of the session and its actors as lines
// (domain.CapLinesOf): the console reads the lines, never the thresholds.
func TestReadCostsNamesOnExhaustedAndTheCapLines(t *testing.T) {
	ctx := context.Background()
	coord := memory.NewCoordinationStore()
	at := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	budget := domain.BudgetConfig{SessionMicros: 10_000, OnExhausted: domain.OnExhaustedRefuse}
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "care", Release: "1.0.0", Params: []byte(`{"budget":{"session_micros":10000,"on_exhausted":"refuse"}}`)},
		Status: domain.SessionRunning, CreatedAt: at, Caps: budget.Caps(budget.Pool())}
	root := domain.Agent{ID: "root", SessionID: "s1", DefinitionURN: "care:front:1", Status: domain.AgentRunning, State: []byte(`{}`), MaxLifetimeAt: at.Add(time.Hour), CreatedAt: at,
		Caps: []domain.Cap{domain.AllowanceCap(4000)}}
	require.NoError(t, coord.CreateSession(ctx, ses, []domain.Agent{root}, nil, nil))
	ops := domain.WithIdentity(ctx, domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee, Scopes: employeeScopes})
	res, err := call0(ops, coord, "s1", usecase.ReadCosts{Coord: coord}.Do)
	require.NoError(t, err)
	assert.Equal(t, domain.OnExhaustedRefuse, res.OnExhausted)
	require.Len(t, res.CapLines, 2)
	assert.Equal(t, domain.CapLineMoney, res.CapLines[0].Kind)
	assert.EqualValues(t, 10_000, res.CapLines[0].Limit)
	assert.EqualValues(t, 8000, res.CapLines[0].Soft)
	assert.EqualValues(t, 9500, res.CapLines[0].WrapUp)
	assert.Equal(t, domain.CapLine{Kind: domain.CapLineSubtree, Counter: domain.CounterCostMicros, Scope: "root", Limit: 4000, Thresholds: root.Caps[0].Thresholds}, res.CapLines[1])

	require.NoError(t, coord.CreateSession(ctx, domain.Session{ID: "s2", Definition: domain.Definition{App: "care", Release: "1.0.0", Params: []byte(`{}`)}, Status: domain.SessionRunning, CreatedAt: at},
		[]domain.Agent{{ID: "r2", SessionID: "s2", DefinitionURN: "care:front:1", Status: domain.AgentRunning, State: []byte(`{}`), MaxLifetimeAt: at.Add(time.Hour), CreatedAt: at}}, nil, nil))
	res, err = call0(ops, coord, "s2", usecase.ReadCosts{Coord: coord}.Do)
	require.NoError(t, err)
	assert.Equal(t, domain.OnExhaustedFinish, res.OnExhausted, "none pinned: the default, named")
	assert.Equal(t, []domain.CapLine{}, res.CapLines)
}
