package usecase_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	catmem "github.com/loaapp/arbor/catalog/store/memory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// fakeActivity answers the day's reads from fixed sessions.
type fakeActivity struct {
	sessions []domain.Session
	snaps    map[string]domain.SessionSnapshot
	asked    []domain.SnapshotQuery
	ledgers  int // ledger reads (sessionsCoord's LedgerSince)
}

func (f *fakeActivity) FindSessions(_ context.Context, q domain.SessionFilter) ([]domain.Session, error) {
	var out []domain.Session
	for _, s := range f.sessions {
		if (q.App == "" || s.App == q.App) && (q.Status == "" || s.Status == q.Status) {
			out = append(out, s)
		}
	}
	return out, nil
}

func (f *fakeActivity) SessionSnapshot(_ context.Context, q domain.SnapshotQuery) ([]domain.SessionSnapshot, error) {
	f.asked = append(f.asked, q)
	var out []domain.SessionSnapshot
	for _, id := range q.SessionIDs {
		if snap, ok := f.snaps[id]; ok {
			out = append(out, snap)
		}
	}
	if len(out) == 0 {
		return nil, domain.NotFound("session", q.SessionIDs[0])
	}
	return out, nil
}

// activityFixture: two apps; care has a running session with a held call
// and steps today and yesterday, and a session closed yesterday; desk a
// parked session whose retries are spent.
func activityFixture(now time.Time) *fakeActivity {
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	step := func(at time.Time, cost int64, final bool) domain.TurnStep {
		return domain.TurnStep{CommittedAt: at, Final: final, Meter: domain.Meter{domain.CounterCostMicros: cost}}
	}
	held := domain.ProjectAgent(domain.WithHeld(nil, &domain.HoldState{Calls: []domain.HeldCall{{CallID: "c1", Tool: "refund", Reason: domain.HoldApproval, RequestedAt: day.Add(time.Hour)}}}))
	care1 := domain.Session{ID: "s1", Definition: domain.Definition{App: "care"}, Status: domain.SessionRunning, CreatedAt: day.Add(30 * time.Minute),
		Meter: domain.Meter{domain.CounterCostMicros: 500}, Participants: []domain.Participant{{ID: "p1", JoinedAt: day}}}
	closedAt := day.Add(-2 * time.Hour)
	care2 := domain.Session{ID: "s2", Definition: domain.Definition{App: "care"}, Status: domain.SessionClosed, CreatedAt: day.Add(-5 * time.Hour), ClosedAt: &closedAt}
	desk := domain.Session{ID: "s3", Definition: domain.Definition{App: "desk"}, Status: domain.SessionRunning, CreatedAt: day.Add(-48 * time.Hour)}
	old := domain.Session{ID: "s4", Definition: domain.Definition{App: "care"}, Status: domain.SessionClosed, CreatedAt: day.Add(-96 * time.Hour), ClosedAt: &closedAt}
	old.ClosedAt = func() *time.Time { t := day.Add(-72 * time.Hour); return &t }()
	return &fakeActivity{sessions: []domain.Session{care1, care2, desk, old}, snaps: map[string]domain.SessionSnapshot{
		"s1": {Session: care1, Agents: []domain.Agent{{ID: "a1", DefinitionURN: "care:front:1", Status: domain.AgentRunning, Projection: held}},
			Steps:  []domain.TurnStep{step(day.Add(time.Hour), 100, false), step(day.Add(time.Hour+time.Minute), 200, true), step(now.Add(-30*time.Second), 50, true)},
			Events: []domain.LedgerEntry{{Entry: domain.EntryEvent, Kind: domain.LedgerEventTurnCrashed, At: day.Add(2 * time.Hour)}}},
		"s2": {Session: care2, Steps: []domain.TurnStep{step(day.Add(-23*time.Hour), 300, true)}},
		"s3": {Session: desk, Agents: []domain.Agent{{ID: "a3", DefinitionURN: "desk:front:1", Status: domain.AgentParked}},
			Events: []domain.LedgerEntry{{Entry: domain.EntryEvent, Kind: domain.LedgerEventPark, FromAgent: "a3", At: day.Add(-time.Hour),
				Payload: json.RawMessage(`{"reason":"model_unavailable","error":"429","step":1,"retry_attempt":6,"retry_exhausted":true}`)}}},
	}}
}

func TestEnvHome_TheHubsNumbers(t *testing.T) {
	now := time.Date(2026, 11, 9, 3, 10, 0, 0, time.UTC)
	act := activityFixture(now)
	cat := catmem.New()
	ctx := context.Background()
	views := usecase.EnvViews{
		Apps: func(context.Context) ([]usecase.AppSummary, error) {
			return []usecase.AppSummary{{App: "care", LatestRevision: 2, LatestVersion: "1.0.0"}, {App: "desk"}}, nil
		},
		Nodes: func(context.Context) ([]usecase.NodeStatus, error) {
			return []usecase.NodeStatus{
				{NodeReflection: domain.NodeReflection{ID: "n1", Seen: now, StartedAt: now.Add(-time.Hour), Version: domain.NodeVersion{Version: "0.4.0"}, Sessions: 2,
					Stores: []domain.NodeStore{{Kind: domain.StoreCoordination, Backend: "sqlite", Reachable: true, Since: now.Add(-time.Hour), CheckedAt: now}}}},
				{NodeReflection: domain.NodeReflection{ID: "n2", Seen: now.Add(-time.Hour), StartedAt: now.Add(-2 * time.Hour), Version: domain.NodeVersion{Version: "0.3.0"}}, Stale: true},
			}, nil
		},
		Coord: act, Catalog: cat, Clock: fixedClock{now},
	}
	home, err := views.Home(ctx, usecase.DayQuery{})
	require.NoError(t, err)
	assert.Equal(t, "0.4.0", home.Head.Version)
	assert.Equal(t, "degraded", home.Head.Health, "a node gone stale")
	assert.Equal(t, now.Add(-time.Hour), *home.Head.StartedAt)
	require.Len(t, home.Head.Stores, 1)
	assert.Equal(t, usecase.EnvSessions{Live: 2, OpenedToday: 1}, home.Sessions)
	assert.Equal(t, usecase.DaySpend{SpentMicros: 350, PriorMicros: 300, Hourly: []int64{0, 300, 0, 50}}, home.Spend)
	assert.Equal(t, usecase.DayTurns{Turns: 2, Failed: 1}, home.Turns)
	assert.Equal(t, usecase.DaySteps{Today: 3, PerSecond: 1.0 / 60}, home.Steps)
	require.Len(t, home.NeedsMe, 2)
	assert.Equal(t, "held", home.NeedsMe[0].Kind, "newest first")
	assert.Equal(t, "s1", home.NeedsMe[0].Session)
	assert.Equal(t, "failed", home.NeedsMe[1].Kind, "the park of yesterday")
	assert.Equal(t, "desk", home.NeedsMe[1].App)
	assert.Equal(t, 2, home.NeedsMeTotal)
	assert.Equal(t, []usecase.EnvApp{
		{Name: "care", State: "serving", Live: 1, NeedsMe: 1, NeedsMeSessions: 1, SpentMicros: 350, Ingress: "latest", Revision: 2, Release: "1.0.0"},
		{Name: "desk", State: "unpublished", Live: 1, NeedsMe: 1, NeedsMeSessions: 1, Ingress: "latest"},
	}, home.Apps)
	assert.Equal(t, []string{"up", "stale"}, []string{home.Nodes[0].State, home.Nodes[1].State})
	assert.False(t, home.New)
	for _, q := range act.asked {
		assert.NotContains(t, q.SessionIDs, "s4", "a session done before yesterday is not read")
	}
	_ = catalog.LabelLatest
}

// views/attention gathers what failed outside any session, oldest first:
// the outbound module's dead letters (over the window), the schedules
// failing in a row, and from the fresh nodes the circuits not closed, the
// warnings and the stores they cannot reach, one item per circuit, code
// and store with the nodes that say so; a stale node says nothing.
func TestEnvAttention_FailuresOutsideAnySession(t *testing.T) {
	now := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	var window time.Time
	views := usecase.EnvViews{
		Webhooks: func(_ context.Context, since time.Time) ([]usecase.DeadLetterGroup, error) {
			window = since
			return []usecase.DeadLetterGroup{{App: "care", Ingress: "sms", Count: 3, Sessions: 2, FirstAt: now.Add(-3 * time.Hour), LastAt: now.Add(-time.Hour), LastError: "gone", LastStatus: 410}}, nil
		},
		Schedules: func(context.Context) ([]usecase.FailingSchedule, error) {
			return []usecase.FailingSchedule{{App: "brief", Name: "digest", Streak: 4, Since: now.Add(-4 * time.Hour), LastAt: now.Add(-time.Minute), LastError: "503"}}, nil
		},
		Nodes: func(context.Context) ([]usecase.NodeStatus, error) {
			reflect := func(id string, started time.Time) domain.NodeReflection {
				return domain.NodeReflection{ID: id, Seen: now, StartedAt: started,
					Circuits: []domain.NodeCircuit{{Key: "openai/gpt", State: "open", Since: now.Add(-2 * time.Minute)}},
					Warnings: []domain.NodeWarning{{Code: domain.WarningDevSecret, Reason: "forgeable", Since: started}},
					Stores:   []domain.NodeStore{{Kind: domain.StoreEphemeral, Backend: "redis", Since: now.Add(-30 * time.Second), Errors: 2, LastError: "down"}, {Kind: domain.StoreCoordination, Backend: "postgres", Reachable: true}}}
			}
			return []usecase.NodeStatus{{NodeReflection: reflect("n1", now.Add(-5*time.Hour))}, {NodeReflection: reflect("n2", now.Add(-6*time.Hour))},
				{NodeReflection: reflect("n3", now.Add(-9*time.Hour)), Stale: true}}, nil
		},
		Clock: fixedClock{now},
	}
	got, err := views.Attention(context.Background())
	require.NoError(t, err)
	assert.Equal(t, now.Add(-usecase.AttentionWindow), window, "dead letters over the window")
	last := now.Add(-time.Hour)
	tick := now.Add(-time.Minute)
	assert.Equal(t, []usecase.AttentionItem{
		{Kind: "node", Code: domain.WarningDevSecret, Reason: "forgeable", Since: now.Add(-6 * time.Hour), Nodes: []string{"n1", "n2"}},
		{Kind: "schedule", App: "brief", Schedule: "digest", Since: now.Add(-4 * time.Hour), LastAt: &tick, Count: 4, LastError: "503"},
		{Kind: "webhook", App: "care", Ingress: "sms", Since: now.Add(-3 * time.Hour), LastAt: &last, Count: 3, Sessions: 2, LastError: "gone", LastStatus: 410},
		{Kind: "provider", Circuit: "openai/gpt", State: "open", Since: now.Add(-2 * time.Minute), Nodes: []string{"n1", "n2"}},
		{Kind: "store", Store: domain.StoreEphemeral, Backend: "redis", Since: now.Add(-30 * time.Second), Count: 4, LastError: "down", Nodes: []string{"n1", "n2"}},
	}, got.Items)
	empty, err := usecase.EnvViews{Clock: fixedClock{now}}.Attention(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []usecase.AttentionItem{}, empty.Items, "no module, no node: nothing")
}

// views/home's needs say whether the reader may answer a held call, as the
// session's view does.
func TestEnvHome_TheNeedsSayWhoMayAnswer(t *testing.T) {
	now := time.Date(2026, 11, 9, 3, 10, 0, 0, time.UTC)
	act := activityFixture(now)
	views := usecase.EnvViews{Apps: func(context.Context) ([]usecase.AppSummary, error) { return []usecase.AppSummary{{App: "care"}}, nil },
		Nodes: func(context.Context) ([]usecase.NodeStatus, error) { return nil, nil }, Coord: act, Catalog: catmem.New(), Clock: fixedClock{now}}
	home, err := views.Home(domain.WithIdentity(context.Background(), employee), usecase.DayQuery{})
	require.NoError(t, err)
	var held *usecase.SessionNeedIn
	for i := range home.NeedsMe {
		if home.NeedsMe[i].Kind == "held" {
			held = &home.NeedsMe[i]
		}
	}
	require.NotNil(t, held)
	assert.True(t, held.MayAnswer, "an operator answers an approval")
}

// A session's figures read its newest steps of the window, at most the
// views' limit: 10,000 unless the use case is given another, which is what
// the store is asked to keep (the cut itself is the store's, its contract
// suite's).
func TestEnvHome_TheStepLimitIsAskedOfTheStore(t *testing.T) {
	now := time.Date(2026, 11, 9, 3, 10, 0, 0, time.UTC)
	for name, tc := range map[string]struct{ field, want int }{"default": {0, 10_000}, "set": {5, 5}} {
		t.Run(name, func(t *testing.T) {
			act := activityFixture(now)
			views := usecase.EnvViews{
				Apps:  func(context.Context) ([]usecase.AppSummary, error) { return nil, nil },
				Nodes: func(context.Context) ([]usecase.NodeStatus, error) { return nil, nil },
				Coord: act, Catalog: catmem.New(), Clock: fixedClock{now}, ActivitySteps: tc.field,
			}
			_, err := views.Home(context.Background(), usecase.DayQuery{})
			require.NoError(t, err)
			require.NotEmpty(t, act.asked)
			for _, q := range act.asked {
				assert.True(t, q.Steps)
				assert.Equal(t, tc.want, q.StepLimit)
			}
		})
	}
}
