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
	"github.com/loaapp/arbor/usecase"
)

// The recovery checks (docs/2026-10-21-design-eval.md §10 "Chaos": the actor
// recovered, nothing was sent twice): recovered, a slot of its own, and
// sent's once. "The session closed with an outcome" is a sent check
// already (the outcome is an outbox event of the entry root,
// domain.KindOutcome: {"slot":"sent","kind":"outcome"}), so it is no
// shape of its own (TestASessionsOutcomeIsASentCheck).

func TestParseReadsTheRecoveryShapes(t *testing.T) {
	for _, raw := range []string{
		`{"slot":"recovered"}`,
		`{"slot":"recovered","actor":"front","not":true,"name":"never faulted"}`,
		`{"slot":"sent","once":true}`,
		`{"slot":"sent","kind":"reply","to":"all","once":true}`,
	} {
		c, err := check.Parse(json.RawMessage(raw))
		require.NoError(t, err, raw)
		back, err := json.Marshal(c)
		require.NoError(t, err)
		assert.JSONEq(t, raw, string(back), "a check reads back as written")
	}
	for _, tc := range []struct{ raw, field, code string }{
		{`{"slot":"recovered","kind":"reply"}`, "kind", "not_allowed"},
		{`{"slot":"consumed","kind":"x","once":true}`, "once", "not_allowed"},
		{`{"slot":"sent","once":false}`, "kind", "required"},
		{`{"slot":"sent"}`, "kind", "required"},
	} {
		_, err := check.Parse(json.RawMessage(tc.raw))
		require.Error(t, err, tc.raw)
		var found bool
		for _, d := range domain.As(err).Details {
			found = found || (d.Field == tc.field && d.Code == tc.code)
		}
		assert.True(t, found, "%s: want %s/%s in %+v", tc.raw, tc.field, tc.code, domain.As(err).Details)
	}
	_, err := check.Parse(json.RawMessage(`{"slot":"vibes"}`))
	require.Error(t, err)
	assert.Equal(t, `invalid check: "vibes" is no slot: consumed, recorded, sent, state, meter or recovered`, domain.As(err).Reason)
	assert.Equal(t, "recovered", parse(t, `{"slot":"recovered"}`).Label())
	assert.Equal(t, "never faulted of front", parse(t, `{"slot":"recovered","not":true,"actor":"front"}`).Label())
	assert.Equal(t, "sent reply once", parse(t, `{"slot":"sent","kind":"reply","once":true}`).Label())
}

// fact is a step's published fact (a turn_crashed, a park).
func fact(kind string, payload any) domain.SentEntry {
	b, _ := json.Marshal(payload)
	var v any
	_ = json.Unmarshal(b, &v)
	return domain.SentEntry{Entry: "event", Kind: kind, Payload: string(b), Value: v}
}

func reply(text string) domain.SentEntry {
	return domain.SentEntry{Entry: "outbox", Kind: "reply", For: domain.ForAll, Payload: `{"text":"` + text + `"}`, Value: map[string]any{"text": text}}
}

// front's steps: the lookup (10), a crash marker (11), the resume's first
// step, which carries the lost turn's record (12), its final step (13);
// then a turn parked (14, final, with its park) that never came back.
func chaosSteps() []domain.CanonicalStep {
	crash := fact(domain.LedgerEventTurnCrashed, domain.TurnCrashedPayload{Epoch: 2, Step: 2, Reason: domain.TurnEndCrash, Recorded: domain.TurnCrashedMarked})
	lost := fact(domain.LedgerEventTurnCrashed, domain.TurnCrashedPayload{Epoch: 2, Step: 2, Reason: domain.TurnEndLeaseLost, Recorded: "resume"})
	return []domain.CanonicalStep{
		{AgentID: "f", Pos: 10},
		{AgentID: "f", Pos: 11, Sent: []domain.SentEntry{crash}},
		{AgentID: "f", Pos: 12, Sent: []domain.SentEntry{lost}},
		{AgentID: "f", Pos: 13, Final: true, Sent: []domain.SentEntry{reply("ships Monday")}},
		{AgentID: "h", Pos: 14, Final: true, Sent: []domain.SentEntry{fact(domain.LedgerEventPark, map[string]any{"reason": "retries_exhausted"})}},
	}
}

func TestRecoveredReadsTheFaultsAndTheFinalStepAfter(t *testing.T) {
	faulted := side(`{}`, chaosSteps()...)
	calm := side(`{}`, frontSteps()...)
	resumedFinal := side(`{}`, domain.CanonicalStep{AgentID: "f", Pos: 20, Final: true,
		Sent: []domain.SentEntry{fact(domain.LedgerEventTurnCrashed, domain.TurnCrashedPayload{Reason: domain.TurnEndLeaseLost, Recorded: "resume"}), reply("ok")}})
	unrecovered := side(`{}`, chaosSteps()[:3]...)
	for _, tc := range []struct {
		name, raw string
		side      check.Side
		status    check.Status
		step      int
		pos       int64
	}{
		{"a crash, then a final step", `{"slot":"recovered"}`, faulted, check.Pass, 4, 13},
		{"the resume's own step is final", `{"slot":"recovered"}`, resumedFinal, check.Pass, 1, 20},
		{"faulted, no final step after", `{"slot":"recovered"}`, unrecovered, check.Fail, 3, 12},
		{"parked, never back", `{"slot":"recovered","actor":"helper"}`, faulted, check.Fail, 1, 14},
		{"never faulted: nothing recovered", `{"slot":"recovered"}`, calm, check.Fail, 0, 0},
		{"not: never faulted", `{"slot":"recovered","not":true}`, calm, check.Pass, 0, 0},
		{"not: faulted", `{"slot":"recovered","not":true}`, faulted, check.Fail, 2, 11},
		{"not on an unrecovered fault is still a fault", `{"slot":"recovered","not":true}`, unrecovered, check.Fail, 2, 11},
		{"no step past the point", `{"slot":"recovered","actor":"back"}`, faulted, check.NA, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := check.Evaluate([]check.Check{parse(t, tc.raw)}, tc.side, nil)
			require.Len(t, v, 1)
			assert.Equal(t, tc.status, v[0].Status, v[0].Reason)
			assert.Equal(t, tc.step, v[0].Step)
			assert.Equal(t, tc.pos, v[0].Pos)
			assert.NotEmpty(t, v[0].Reason)
			assert.Equal(t, check.SlotRecovered, v[0].Slot)
		})
	}
}

func TestSentOnceFindsAnEntrySentTwice(t *testing.T) {
	twice := side(`{}`,
		domain.CanonicalStep{AgentID: "f", Pos: 10, Sent: []domain.SentEntry{reply("ships Monday"), {Entry: "message", Kind: "peer_msg", To: "h", Payload: `{"ask":"stock"}`}}},
		domain.CanonicalStep{AgentID: "f", Pos: 11, Sent: []domain.SentEntry{reply("ships Monday")}},
		domain.CanonicalStep{AgentID: "f", Pos: 12, Sent: []domain.SentEntry{{Entry: "message", Kind: "peer_msg", To: "b", Payload: `{"ask":"stock"}`}}})
	once := side(`{}`, frontSteps()...)
	for _, tc := range []struct {
		name, raw string
		side      check.Side
		status    check.Status
		step      int
		pos       int64
	}{
		{"a reply sent twice", `{"slot":"sent","once":true}`, twice, check.Fail, 2, 11},
		{"of a kind sent twice", `{"slot":"sent","kind":"reply","once":true}`, twice, check.Fail, 2, 11},
		{"the same payload to two actors is two entries", `{"slot":"sent","kind":"peer_msg","once":true}`, twice, check.Pass, 3, 12},
		{"nothing twice", `{"slot":"sent","once":true}`, once, check.Pass, 2, 12},
		{"none of the kind: nothing twice", `{"slot":"sent","kind":"card","once":true}`, once, check.Pass, 2, 12},
		{"not once: something twice", `{"slot":"sent","once":true,"not":true}`, twice, check.Pass, 2, 11},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := check.Evaluate([]check.Check{parse(t, tc.raw)}, tc.side, nil)
			require.Len(t, v, 1)
			assert.Equal(t, tc.status, v[0].Status, v[0].Reason)
			assert.Equal(t, tc.step, v[0].Step)
			assert.Equal(t, tc.pos, v[0].Pos)
		})
	}
}

// "The session closed with an outcome" (§10) is a sent check: the outcome
// is the one outbox event of kind outcome the entry root sends, or the
// store derives for it at the close (domain.KindOutcome); a match names
// the outcome (its status or its end reason). A session that has not
// closed has none.
func TestASessionsOutcomeIsASentCheck(t *testing.T) {
	n := arbortest.New(t, arbortest.WithResponder(supportModel))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(supportApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceService)}}})
	svc := arbortest.Caller{Identity: arbortest.Service}
	sid := n.Open(app, nil).Session.ID
	front := n.Say(sid, "front", "where is A-1", svc)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) > 0 })
	n.WaitQuiet(sid)
	read := func() check.Side {
		snap, err := domain.SessionSnapshotOf(n.Ctx, n.App.Stores.Coord, domain.SnapshotQuery{SessionIDs: []string{sid}, Ledger: true, Outside: true})
		require.NoError(t, err)
		return check.SideOf(snap, 0)
	}
	outcome := parse(t, `{"slot":"sent","kind":"outcome"}`)
	assert.Equal(t, check.Fail, check.Evaluate([]check.Check{outcome}, read(), nil)[0].Status, "running: no outcome yet")

	c, err := n.App.Callers.Session(svc.Context(n.Ctx), sid)
	require.NoError(t, err)
	_, err = n.App.TerminateSession.Do(svc.Context(n.Ctx), c)
	require.NoError(t, err)
	var got domain.Outcome
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		for _, e := range r.Entries {
			if e.Kind == domain.KindOutcome {
				return json.Unmarshal(e.Payload, &got) == nil && r.Session.Status == domain.SessionClosed
			}
		}
		return false
	})
	require.NotEmpty(t, got.EndReason)
	v := check.Evaluate([]check.Check{outcome,
		parse(t, `{"slot":"sent","kind":"outcome","match":"/^`+got.EndReason+`$/"}`),
		parse(t, `{"slot":"sent","kind":"outcome","match":"/^`+got.Status+`$/"}`),
		parse(t, `{"slot":"sent","kind":"outcome","match":"/^resolved$/"}`),
	}, read(), nil)
	assert.Equal(t, []check.Status{check.Pass, check.Pass, check.Pass, check.Fail}, []check.Status{v[0].Status, v[1].Status, v[2].Status, v[3].Status}, "%+v", v)
}

// SideOf reads a step's finality from the ledger (TurnStep.Final).
func TestSideOfReadsTheFinalSteps(t *testing.T) {
	front := domain.Agent{ID: "f", SessionID: "s", DefinitionURN: "shop:front:1", Name: "front", State: json.RawMessage(`{}`)}
	snap := domain.SessionSnapshot{Session: domain.Session{ID: "s", EntryAgent: "f"}, Agents: []domain.Agent{front},
		Entries: []domain.LedgerEntry{
			{Pos: 1, Entry: domain.EntryStep, Step: &domain.TurnStep{AgentID: "f", Pos: 1, Step: 1}},
			{Pos: 2, Entry: domain.EntryStep, Step: &domain.TurnStep{AgentID: "f", Pos: 2, Step: 2, Final: true}},
		}}
	s := check.SideOf(snap, 0)
	require.Len(t, s.Steps, 2)
	assert.False(t, s.Steps[0].Final)
	assert.True(t, s.Steps[1].Final)
}
