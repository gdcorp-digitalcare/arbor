package check_test

import (
	"encoding/json"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality/check"
)

// G4: an audience is a root's Gateway's: a sent check's to is judged on
// the outbox entries the outside's rows carry (OutsideEmitted, For their
// audience); an outbox entry no Gateway carries (a fact published to no
// one) is for no audience, so to:"all" does not hold of it, and a message
// to an actor is for that actor only. A check naming no audience reads
// every entry.
func TestVerify_AnAudienceIsAGatewayEntrys(t *testing.T) {
	front := domain.Agent{ID: "f", SessionID: "s", DefinitionURN: "shop:front:1", Name: "front", State: json.RawMessage(`{}`)}
	helper := domain.Agent{ID: "h", SessionID: "s", ParentID: "f", DefinitionURN: "shop:helper:1", Name: "helper", State: json.RawMessage(`{}`)}
	snap := func(outside ...domain.OutsideEntry) domain.SessionSnapshot {
		return domain.SessionSnapshot{Session: domain.Session{ID: "s", EntryAgent: "f"}, Agents: []domain.Agent{front, helper},
			Entries: []domain.LedgerEntry{
				{Pos: 1, Entry: "message", Kind: "user_msg", Seq: 1, ToAgent: "f", Payload: json.RawMessage(`{"text":"hi"}`)},
				{Pos: 2, Entry: domain.EntryStep, Step: &domain.TurnStep{AgentID: "f", Pos: 2, Processed: []int64{1}}},
				{Pos: 3, Entry: "outbox", Kind: "reply", FromAgent: "f", Payload: json.RawMessage(`{"text":"sorry"}`)},
				{Pos: 4, Entry: "message", Kind: "peer_msg", FromAgent: "f", ToAgent: "h", Seq: 4, Payload: json.RawMessage(`{"ask":"stock"}`)},
			},
			Outside: outside}
	}
	heard := check.SideOf(snap(domain.OutsideEntry{Pos: 3, Entry: domain.OutsideEmitted, Agent: "f", Kind: "reply", For: domain.ForAll}), 0)
	toRole := check.SideOf(snap(domain.OutsideEntry{Pos: 3, Entry: domain.OutsideEmitted, Agent: "f", Kind: "reply", For: domain.ForRole("customer")}), 0)
	unheard := check.SideOf(snap(), 0)
	for _, tc := range []struct {
		name, raw string
		side      check.Side
		want      check.Status
	}{
		{"emitted to all", `{"slot":"sent","kind":"reply","to":"all"}`, heard, check.Pass},
		{"emitted to all, not a role", `{"slot":"sent","kind":"reply","to":"customer"}`, heard, check.Fail},
		{"emitted to a role", `{"slot":"sent","kind":"reply","to":"customer"}`, toRole, check.Pass},
		{"emitted to a role, not all", `{"slot":"sent","kind":"reply","to":"all"}`, toRole, check.Fail},
		{"no exposure carried it: no audience", `{"slot":"sent","kind":"reply","to":"all"}`, unheard, check.Fail},
		{"no exposure carried it: no role", `{"slot":"sent","kind":"reply","to":"customer"}`, unheard, check.Fail},
		{"no exposure carried it: no participant", `{"slot":"sent","kind":"reply","to":"participant"}`, unheard, check.Fail},
		{"no audience named", `{"slot":"sent","kind":"reply","match":"sorry"}`, unheard, check.Pass},
		{"a message is its target's", `{"slot":"sent","kind":"peer_msg","to":"helper"}`, unheard, check.Pass},
		{"a message is no audience's", `{"slot":"sent","kind":"peer_msg","to":"all"}`, heard, check.Fail},
	} {
		v := check.Evaluate([]check.Check{parse(t, tc.raw)}, tc.side, nil)
		assert.Equal(t, tc.want, v[0].Status, "%s: %s", tc.name, v[0].Reason)
	}
}

// G9: a check reads the same against two sessions that did the same: the
// canonical form numbers the ids each side minted by first appearance and
// replaces its times, so the steps read alike and every verdict is the
// same, the step it names included (the n-th step past the point; its
// position is each side's own ledger's).
func TestVerify_AChecksReadingIsTheSameOnTwoRuns(t *testing.T) {
	n := arbortest.New(t, arbortest.WithResponder(supportModel))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(supportApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceService)}}})
	one, snapOne := supportSide(t, n, app, "A-1")
	two, snapTwo := supportSide(t, n, app, "A-1")
	require.NotEqual(t, snapOne.Session.ID, snapTwo.Session.ID)
	require.Equal(t, len(one.Steps), len(two.Steps))
	for i := range one.Steps {
		a, b := one.Steps[i], two.Steps[i]
		assert.NotEqual(t, a.AgentID, b.AgentID, "each side's own actors")
		assert.Equal(t, a.ConsumedLines(), b.ConsumedLines(), "step %d", i)
		assert.Equal(t, a.RecordedLines(), b.RecordedLines(), "step %d", i)
		assert.Equal(t, a.SentLines(), b.SentLines(), "step %d", i)
		assert.Equal(t, a.State, b.State, "step %d", i)
	}
	checks, err := check.ParseList(json.RawMessage(`[
		{"slot":"consumed","kind":"user_msg","from":"client"},
		{"slot":"recorded","call":"lookup_order","args":{"order_id":"A-1"}},
		{"slot":"recorded","text":"apologise"},
		{"slot":"sent","kind":"reply","to":"all","match":"shipped"},
		{"slot":"state","path":"$.order","equals":"A-1"},
		{"slot":"state","hash":"baseline"},
		{"slot":"meter","counter":"steps","max":10}
	]`))
	require.NoError(t, err)
	a, b := check.Evaluate(checks, one, &two), check.Evaluate(checks, two, &one)
	require.Len(t, b, len(a))
	for i := range a {
		if a[i].Slot != check.SlotMeter {
			assert.Positive(t, a[i].Pos, "%s names a position", a[i].Name)
		}
		a[i].Pos, b[i].Pos = 0, 0
	}
	assert.Equal(t, a, b, "the same verdicts, each against the other")
	for _, v := range a {
		assert.Equal(t, check.Pass, v.Status, "%s: %s", v.Name, v.Reason)
	}
}
