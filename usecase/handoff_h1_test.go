package usecase_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/catalog/catalogtest"
	catmem "github.com/loaapp/arbor/catalog/store/memory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// The console handoff's follow-ups (docs/console-handoff.md "Handoff
// follow-ups, H1"): what the session's views now carry of the rows the
// store reads.

// timerFixture is the journal fixture with front's last write ending in a
// timer to itself, due half an hour after it was sent and not yet
// consumed.
func timerFixture() (*journalFixture, usecase.SessionViews, time.Time) {
	f := newJournalFixture()
	due := f.rows[len(f.rows)-1].At.Add(30 * time.Minute)
	f.rows[len(f.rows)-1].ForkPoint = false
	f.rows = append(f.rows, domain.LedgerEntry{Pos: 16, Entry: "message", Kind: string(domain.KindWake), FromAgent: "front-1", ToAgent: "front-1", Seq: 16,
		At: f.rows[len(f.rows)-1].At, DeliverAt: &due, ForkPoint: true})
	views := f.views()
	views.Get = func(context.Context, domain.Caller) (usecase.GetSessionResult, error) {
		return usecase.GetSessionResult{Session: f.session, Agents: f.agents, Head: 16}, nil
	}
	views.Costs = func(context.Context, domain.Caller) (usecase.ReadCostsResult, error) {
		return usecase.ReadCostsResult{}, nil
	}
	return f, views, due
}

// A send due later says when: view/ledger's sent entry and view/chat's
// message item carry deliver_at, the actor's inbox lists it with its
// due_at; a message due at its arrival carries neither.
func TestH1_AScheduledMessageSaysWhenItIsDue(t *testing.T) {
	f, views, due := timerFixture()
	ops := domain.SessionCaller(employee, f.session)

	led, err := views.Ledger(context.Background(), ops, usecase.LedgerViewQuery{})
	require.NoError(t, err)
	last := led.Rows[len(led.Rows)-1]
	require.Len(t, last.Sent, 2)
	assert.Nil(t, last.Sent[0].DeliverAt, "the reply is the outside's at once")
	assert.Equal(t, &due, last.Sent[1].DeliverAt, "the timer's due time")
	assert.Nil(t, led.Rows[0].Sent[0].DeliverAt, "a peer send due at once")

	chat, err := views.Chat(context.Background(), ops, usecase.ChatViewQuery{})
	require.NoError(t, err)
	var timer, peer *usecase.ChatItem
	for _, c := range chat.Conversations {
		for i := range c.Items {
			switch c.Items[i].Pos {
			case 16:
				timer = &c.Items[i]
			case 6:
				peer = &c.Items[i]
			}
		}
	}
	for _, s := range chat.Streams {
		for _, list := range [][]usecase.ChatItem{s.Inbox, s.Outbox} {
			for i := range list {
				switch list[i].Pos {
				case 16:
					timer = &list[i]
				case 6:
					peer = &list[i]
				}
			}
		}
	}
	require.NotNil(t, timer, "the timer is a chat item")
	assert.Equal(t, &due, timer.DeliverAt)
	require.NotNil(t, peer)
	assert.Nil(t, peer.DeliverAt)

	actor, err := views.Actor(context.Background(), ops, "front")
	require.NoError(t, err)
	require.NotNil(t, actor.Inbox)
	var waiting *usecase.ActorInboxMessage
	for i := range actor.Inbox.Messages {
		if actor.Inbox.Messages[i].Seq == 16 {
			waiting = &actor.Inbox.Messages[i]
		} else {
			assert.Nil(t, actor.Inbox.Messages[i].DueAt, "a message due at its arrival")
		}
	}
	require.NotNil(t, waiting, "the timer waits in front's inbox")
	assert.Equal(t, &due, waiting.DueAt)
}

// An outbox entry's audience is on its chat item (for): one participant's,
// a role's, none; an entry for every participant carries none.
func TestH1_AnEntrysAudienceIsOnItsChatItem(t *testing.T) {
	f := newJournalFixture()
	f.rows[len(f.rows)-1].For = domain.ForParticipant("p1")
	ops := domain.SessionCaller(employee, f.session)
	chat, err := f.views().Chat(context.Background(), ops, usecase.ChatViewQuery{})
	require.NoError(t, err)
	found := map[int64]domain.EntryFor{}
	for _, st := range chat.Streams {
		for _, it := range st.Outbox {
			found[it.Pos] = it.For
		}
	}
	assert.Equal(t, domain.ForParticipant("p1"), found[15], "the reply is for p1 alone")
	assert.Empty(t, found[13], "the held call's signal is everyone's")
}

// view/deployments lists the app's labels with when each last moved and
// who moved it (the label's record keeps its mover).
func TestH1_DeploymentsNameWhoMovedEachLabel(t *testing.T) {
	now := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	cat := catmem.New()
	ctx := context.Background()
	rev := catalogtest.Publish(t, cat, "care", json.RawMessage(`{"app":"care","roots":["front"],"agents":{"front":{}},"session":{"exposed":["front"]}}`), []byte("a"))
	require.NoError(t, cat.PutLabel(ctx, catalog.Label{App: "care", Label: "stable", Revision: rev.Number, UpdatedAt: now.Add(-time.Hour), By: "ana"}))
	views := usecase.AppViews{Env: usecase.EnvViews{
		Apps: func(context.Context) ([]usecase.AppSummary, error) {
			return []usecase.AppSummary{{App: "care", LatestRevision: rev.Number}}, nil
		},
		Coord: activityFixture(now), Catalog: cat, Clock: fixedClock{now}}}
	v, err := views.Deployments(ctx, "care", usecase.DeploymentsQuery{})
	require.NoError(t, err)
	require.Len(t, v.Labels, 2)
	assert.Equal(t, "latest", v.Labels[0].Label)
	assert.Equal(t, usecase.DeployLabel{Label: "stable", Revision: rev.Number, MovedAt: now.Add(-time.Hour), MovedBy: "ana"}, v.Labels[1])
}

// The actor page's ledger part counts the actor's whole life where its
// row does (totals: every entry its steps wrote, its own ledger's head,
// and its steps, its meter's), beside the tail's figures.
func TestH1_TheActorsLedgerTotalsAreItsWholeLife(t *testing.T) {
	f, views, _ := timerFixture()
	f.agents[0].LedgerHead, f.agents[0].Meter = 1234, domain.Meter{domain.CounterSteps: 410}
	ops := domain.SessionCaller(employee, f.session)
	v, err := views.Actor(context.Background(), ops, "front")
	require.NoError(t, err)
	require.NotNil(t, v.Ledger)
	assert.Equal(t, usecase.ActorLedgerTotals{Entries: 1234, Steps: 410}, v.Ledger.Totals)
	assert.Equal(t, 2, v.Ledger.Steps, "the tail's steps stay the tail's")
}

// view/diagnostics names the exporter's trace link when the node has one
// (--trace-url-template, the node's config): exporter.trace_url as
// configured, and each traced turn's trace_url with its id in place.
func TestH1_DiagnosticsCarryTheExportersTraceLink(t *testing.T) {
	f, views := diagFixture()
	ops := domain.SessionCaller(employee, f.session)
	v, err := views.Diagnostics(context.Background(), ops, usecase.DiagnosticsQuery{})
	require.NoError(t, err)
	assert.Nil(t, v.Exporter, "no template: no exporter")

	views.TraceURLTemplate = "https://traces.example.com/trace/{trace_id}?env=prod"
	v, err = views.Diagnostics(context.Background(), ops, usecase.DiagnosticsQuery{})
	require.NoError(t, err)
	assert.Equal(t, &usecase.DiagExporter{TraceURL: "https://traces.example.com/trace/{trace_id}?env=prod"}, v.Exporter)
	assert.Equal(t, "https://traces.example.com/trace/t1?env=prod", v.Turns[0].TraceURL)
	for _, turn := range v.Turns {
		if turn.TraceID == "" {
			assert.Empty(t, turn.TraceURL, "a turn without a trace has no link")
		}
	}
}

// A step's outbound HTTP calls are listed on view/ledger/{step} (http):
// the calls its receive recorded as host entries and those a tool made
// (an http.exchange event of its write), each with its exchange's ref for
// GET …/http-exchanges/{ref}; view/diagnostics lists their exchanges as
// kind http.
func TestH1_AStepListsItsHTTPExchanges(t *testing.T) {
	f := newJournalFixture()
	f.rows[len(f.rows)-1].ForkPoint = true
	host := json.RawMessage(`[{"role":"host","module":"arbor:http","key":"crm","n":1,"endpoint":"crm","method":"GET","path":"/orders/7","ms":42,"exchange":"hx1","result":{"ok":true,"status":200}},{"role":"host","module":"arbor:node","key":"x","n":1}]`)
	at := f.rows[len(f.rows)-1].At.Add(time.Minute)
	f.rows = append(f.rows,
		domain.LedgerEntry{Pos: 16, Entry: domain.EntryStep, FromAgent: "front-1", At: at, Step: &domain.TurnStep{AgentID: "front-1", Epoch: 2, Step: 2, Pos: 16, Entries: host}},
		domain.LedgerEntry{Pos: 17, Entry: domain.EntryEvent, Kind: "http.exchange", FromAgent: "front-1", At: at, ForkPoint: true,
			Payload: json.RawMessage(`{"role":"host","module":"arbor:http","key":"pay","n":1,"endpoint":"pay","method":"POST","path":"/charge","ms":310,"exchange":"hx2","error":{"code":"unavailable.http_timeout","reason":"timed out","retryable":true}}`)})
	f.session.Meter[domain.CounterSteps] = 5
	views := f.views()
	views.Get = func(context.Context, domain.Caller) (usecase.GetSessionResult, error) {
		return usecase.GetSessionResult{Session: f.session, Agents: f.agents, Head: 17}, nil
	}
	ops := domain.SessionCaller(employee, f.session)
	v, err := views.Step(context.Background(), ops, 5)
	require.NoError(t, err)
	assert.Equal(t, []usecase.StepHTTPCall{
		{Ref: "hx1", Endpoint: "crm", Method: "GET", Path: "/orders/7", LatencyMS: 42, Status: 200, In: "step"},
		{Ref: "hx2", Endpoint: "pay", Method: "POST", Path: "/charge", LatencyMS: 310, Error: &domain.ExchangeError{Code: "unavailable.http_timeout", Reason: "timed out", Retryable: true}, In: "tool", Pos: 17},
	}, v.HTTP)

	first, err := views.Step(context.Background(), ops, 1)
	require.NoError(t, err)
	assert.Equal(t, []usecase.StepHTTPCall{}, first.HTTP, "a step that made none lists none")

	diag, err := views.Diagnostics(context.Background(), ops, usecase.DiagnosticsQuery{})
	require.NoError(t, err)
	var refs []string
	for _, x := range diag.Exchanges {
		if x.Kind == "http" {
			refs = append(refs, x.Ref)
			assert.EqualValues(t, 5, x.SessionStep)
		}
	}
	assert.Equal(t, []string{"hx1", "hx2"}, refs)
}

// views/nodes names each store's address and the node's placer, and each
// placement its placer and the store it is in (the kernel store of the
// nodes holding it).
func TestH1_NodesNameTheStoresAddressAndThePlacements(t *testing.T) {
	now := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	views := usecase.EnvViews{Clock: fixedClock{now},
		Nodes: func(context.Context) ([]usecase.NodeStatus, error) {
			return []usecase.NodeStatus{{NodeReflection: domain.NodeReflection{ID: "n1", Seen: now, StartedAt: now.Add(-time.Hour), Placer: "by_app",
				Stores:    []domain.NodeStore{{Kind: domain.StoreCoordination, Backend: "postgres", Address: "db.internal:5432/arbor", Reachable: true, Since: now}},
				Residents: []domain.NodeResident{{AgentID: "eu.a1", SessionID: "eu.s1", DefinitionURN: "care:front:1"}}}}}, nil
		}}
	v, err := views.NodesList(context.Background(), usecase.EnvNodesQuery{})
	require.NoError(t, err)
	require.Len(t, v.Stores, 1)
	assert.Equal(t, "db.internal:5432/arbor", v.Stores[0].Address)
	require.Len(t, v.Nodes, 1)
	assert.Equal(t, "by_app", v.Nodes[0].Placer)
	require.Len(t, v.Placements, 1)
	assert.Equal(t, "by_app", v.Placements[0].Placer)
	assert.Equal(t, &usecase.EnvPlacementStore{Backend: "postgres", Address: "db.internal:5432/arbor"}, v.Placements[0].Store)
}

// The actor page lists the memory notes the actor sees (the memory
// module's reading, handed in as SessionViews.Notes): a ledger reader's
// part, absent where no module is wired.
func TestH1_TheActorPageListsItsMemoryNotes(t *testing.T) {
	f, views, _ := timerFixture()
	ops := domain.SessionCaller(employee, f.session)
	v, err := views.Actor(context.Background(), ops, "front")
	require.NoError(t, err)
	assert.Nil(t, v.Memory, "no module: no part")

	at := f.session.CreatedAt.Add(time.Minute)
	var asked []string
	views.Notes = func(_ context.Context, s domain.Session, a domain.Agent) ([]usecase.ActorNote, error) {
		asked = append(asked, s.ID+"/"+a.ID)
		return []usecase.ActorNote{{Key: "tone", Scope: "session/actor", Owner: a.ID, Text: "brief", By: a.ID, Version: 2, UpdatedAt: at}}, nil
	}
	v, err = views.Actor(context.Background(), ops, "front")
	require.NoError(t, err)
	assert.Equal(t, []string{"eu.s1/front-1"}, asked)
	require.NotNil(t, v.Memory)
	assert.Equal(t, []usecase.ActorNote{{Key: "tone", Scope: "session/actor", Owner: "front-1", Text: "brief", By: "front-1", Version: 2, UpdatedAt: at}}, v.Memory.Notes)

	ana := domain.SessionCaller(domain.Identity{Subject: "ana", Audience: domain.AudienceCustomer}, f.session)
	pv, err := views.Actor(context.Background(), ana, "front")
	require.NoError(t, err)
	assert.Nil(t, pv.Memory, "a ledger reader's")
}

// view/diagnostics' actors name their parent as the other views' do:
// parent_id on a child, omitted on a root.
func TestDiagnosticsActorsNameTheirParent(t *testing.T) {
	f, views := diagFixture()
	ops := domain.SessionCaller(employee, f.session)
	v, err := views.Diagnostics(context.Background(), ops, usecase.DiagnosticsQuery{})
	require.NoError(t, err)
	parents := map[string]string{}
	for _, a := range v.Actors {
		parents[a.ID] = a.ParentID
	}
	require.Contains(t, parents, "scout-1")
	assert.Equal(t, "front-1", parents["scout-1"])
	assert.Empty(t, parents["front-1"], "a root has none")
	raw, err := json.Marshal(v.Actors)
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(string(raw), `"parent_id"`), "omitted on a root: %s", raw)
}
