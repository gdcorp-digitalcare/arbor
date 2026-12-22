package usecase_test

import (
	"context"
	"encoding/json"
	"github.com/loaapp/arbor/domain/coordtest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// What a participant reads (docs/2026-10-04-design-access.md §4 "Decided" 1): the
// outbox, never the ledger. A table with a gm, two players and a scribe
// whose role is granted ledger.read: lore and handouts the table's agent
// writes (an artifact's entry is For none: no participant reads it on the
// outbox, whatever the artifacts module grants their role).
const taleManifest = `{"app": "tale", "roots": ["table"], "session": {"roles": {"gm": {"max": 1, "principal": true}, "player": {"max": 4}, "scribe": {"max": 1, "may": ["ledger.read"]}}, "exposed": ["table"]},
  "agents": {"table": {"participants": ["gm", "player"], "modules": {"artifacts": {"kinds": ["lore", "handout"], "write": ["lore", "handout"]}}}}}`

var (
	taleAna = domain.Identity{Subject: "ana", Audience: "player", Scopes: []string{domain.ScopeSessionsRead, domain.ScopeSessionsWrite}}
	taleBo  = domain.Identity{Subject: "bo", Audience: "player", Scopes: []string{domain.ScopeSessionsRead, domain.ScopeSessionsWrite}}
	taleSam = domain.Identity{Subject: "sam", Audience: "player", Scopes: []string{domain.ScopeSessionsRead, domain.ScopeSessionsWrite}}
)

type taleEnv struct {
	*env
	sid, table string
	ana, bo    string // participant ids
}

// newTale opens an evening with ana and bo at the table, ana says a line,
// and the table commits one step that does everything an agent's working
// does: a journal entry with a tool call, a note among the narrators (an
// old ledger's row: notes are the memory module's now), a
// memory write, a snapshot, a tool's own event (a secret roll), lore and a
// handout written, a self-addressed wake, and three held calls (a roll
// asked of bo, one asked of ana, an approval) with their call_waiting
// signals and ledger events.
func newTale(t *testing.T) *taleEnv {
	t.Helper()
	e := newEnv(t)
	e.publishManifest(t, taleManifest)
	_, err := e.putSettings.Do(as(service), envDoc(domain.AppSettings{App: "tale",
		Roles: map[string][]domain.Admit{"gm": {domain.AdmitAudience(domain.AudienceService)}, "player": {domain.AdmitAudience("player")}, "scribe": {domain.AdmitAudience("player")}}}))
	require.NoError(t, err)
	e.revise(t, "tale")
	res, err := e.create.Do(as(service), usecase.CreateSessionCmd{App: "tale"})
	require.NoError(t, err)
	r := &taleEnv{env: e, sid: res.Session.ID, table: res.Roots["table"]}
	join := usecase.JoinParticipant{Coord: e.coord, Clock: e.clock, IDs: e.ids}
	for _, who := range []domain.Identity{taleAna, taleBo, taleSam} {
		role := "player"
		if who.Subject == "sam" {
			role = "scribe"
		}
		p, err := call(as(who), join.Coord, r.sid, "", join.Do, usecase.JoinParticipantCmd{Role: role})
		require.NoError(t, err)
		switch who.Subject {
		case "ana":
			r.ana = p.ID
		case "bo":
			r.bo = p.ID
		}
	}
	_, err = call(as(taleAna), e.post.Coord, r.sid, "", e.post.Do, usecase.PostMessageCmd{AgentID: r.table, Payload: json.RawMessage(`{"text":"we enter the hall"}`)})
	require.NoError(t, err)

	ctx := context.Background()
	c, ok, err := e.coord.ClaimAgent(ctx, r.table, "node-a", 30*time.Second, e.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	var seqs []int64
	for _, m := range c.Due {
		seqs = append(seqs, m.Seq)
	}
	now := e.clock.Now()
	raw := func(v any) json.RawMessage { b, _ := json.Marshal(v); return b }
	held := &domain.HoldState{Calls: []domain.HeldCall{
		{CallID: "c-bo", Tool: "player_roll", Reason: domain.HoldClient, Arguments: raw(map[string]any{"for": "bo", "stat": "stealth"}), To: &domain.CallAddressee{Participant: r.bo}, RequestedAt: now, ExpiresAt: now.Add(time.Hour)},
		{CallID: "c-ana", Tool: "player_roll", Reason: domain.HoldClient, Arguments: raw(map[string]any{"for": "ana", "stat": "wits"}), To: &domain.CallAddressee{Participant: r.ana}, RequestedAt: now, ExpiresAt: now.Add(time.Hour)},
		{CallID: "c-ok", Tool: "open_door", Reason: domain.HoldApproval, Arguments: raw(map[string]any{"door": "north"}), RequestedAt: now, ExpiresAt: now.Add(time.Hour)},
		{CallID: "c-job", Tool: "summon", Reason: domain.HoldExternal, Correlation: "job-42", RequestedAt: now, ExpiresAt: now.Add(time.Hour)},
	}}
	waiting := func(i int, hc domain.HeldCall) domain.OutboxEvent {
		p := map[string]any{"call_id": hc.CallID, "tool": hc.Tool, "reason": string(hc.Reason), "agent_id": r.table, "expires_at": hc.ExpiresAt}
		if hc.Reason != domain.HoldExternal {
			p["arguments"] = hc.Arguments
		}
		if hc.To != nil {
			p["to"] = hc.To
		}
		if hc.Correlation != "" {
			p["correlation"] = hc.Correlation
		}
		return domain.OutboxEvent{AgentID: r.table, Epoch: c.Agent.Epoch, Kind: domain.OutboxCallWaiting, Payload: raw(p), CreatedAt: now}
	}
	lore := map[string]any{"agent_id": r.table, "kind": "lore", "name": "duke", "scope": "session:" + r.sid, "version": 2, "by": r.table, "patch": map[string]any{"secret": "a vampire"}}
	handout := map[string]any{"agent_id": r.table, "kind": "handout", "name": "map", "scope": "session:" + r.sid, "version": 1, "by": r.table, "patch": map[string]any{"text": "a map of the vale"}}
	var outbox []domain.OutboxEvent
	for i, hc := range held.Calls {
		outbox = append(outbox, waiting(i, hc))
	}
	outbox = append(outbox, domain.OutboxEvent{AgentID: r.table, Epoch: c.Agent.Epoch, Kind: "reply", Payload: raw(map[string]any{"text": "The duke smiles."}), CreatedAt: now})
	whisper := domain.Send{To: domain.ToOutside, Type: "reply", Body: raw(map[string]any{"text": "psst, bo: the duke bites"}), For: domain.ForParticipant(r.bo)}
	require.NoError(t, coordtest.CommitStamped(ctx, e.coord, c.Due, domain.StepCommit{AgentID: r.table, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a", Out: domain.Step{Recorded: raw([]map[string]any{{"type": "function_call", "name": "roll", "arguments": `{"dice":"1d20+3 behind the screen"}`}}), Consumed: seqs, State: domain.WithHeld(json.RawMessage(`{}`), held), Projection: domain.ProjectAgent(domain.WithHeld(json.RawMessage(`{}`), held)), Status: domain.AgentRunning, Send: append(append([]domain.Send{domain.MessageSend(domain.Message{ID: "wake-1", SessionID: r.sid, ToAgent: r.table, FromAgent: r.table, Kind: domain.KindWake,
		Payload: raw(map[string]any{"kind": "call_timeout", "call_id": "c-bo", "text": "nobody answered the vampire roll"}), DeliverAt: now.Add(time.Hour), CreatedAt: now})}, append(domain.OutboxSends(outbox), whisper)...), []domain.Send{domain.EventSend(domain.LedgerEventInput{Kind: "note_write", Payload: raw(map[string]any{"key": "secrets", "text": "the duke is a vampire", "by": r.table, "scope": "session/narrator", "owner": "narrator"})}), domain.EventSend(domain.LedgerEventInput{Kind: "memory_write", Payload: raw(map[string]any{"agent_id": r.table, "key": "m1", "kind": "fact", "text": "the vampire duke"})}), domain.EventSend(domain.LedgerEventInput{Kind: "state_snapshot", Payload: raw(map[string]any{"agent_id": r.table, "notes": map[string]string{"secrets": "the duke is a vampire"}})}), domain.EventSend(domain.LedgerEventInput{Kind: "tale.roll", Payload: raw(map[string]any{"dice": "1d20+3", "total": 17, "secret": true, "why": "vampire check"})}), domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventToolsChanged, Payload: raw(domain.ToolsChangedPayload{AgentID: r.table, Hash: "h"})}), domain.EventSend(domain.LedgerEventInput{Kind: "artifact_written", Payload: raw(lore)}), domain.EventSend(domain.LedgerEventInput{Kind: "artifact_written", Payload: raw(handout)}), domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventCallRequested, Payload: raw(map[string]any{"call_id": "c-bo", "tool": "player_roll", "reason": "client", "to": map[string]string{"participant": r.bo}})}), domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventCallRequested, Payload: raw(map[string]any{"call_id": "c-ana", "tool": "player_roll", "reason": "client", "to": map[string]string{"participant": r.ana}})}), domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventCallRequested, Payload: raw(map[string]any{"call_id": "c-job", "tool": "summon", "reason": "external", "correlation": "job-42"})}), domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventApprovalRequested, Payload: raw(map[string]any{"call_id": "c-ok", "tool": "open_door"})}), domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventCallTimedOut, Payload: raw(map[string]any{"call_id": "c-old", "tool": "player_roll", "reason": "client", "to": map[string]string{"participant": r.bo}})})}...), Done: true}}, now))
	require.NoError(t, e.coord.ReleaseLease(ctx, r.table, c.Agent.Epoch))
	return r
}

// outsideKey names an outbox entry for an assertion: entry, kind, and the
// call it is about.
func outsideKey(e domain.OutsideEntry) string {
	k := e.Entry + ":" + e.Kind
	var p struct {
		CallID string `json:"call_id"`
	}
	_ = json.Unmarshal(e.Payload, &p)
	if p.CallID != "" {
		k += ":" + p.CallID
	}
	return k
}

func outsideKeys(entries []domain.OutsideEntry) []string {
	var out []string
	for _, e := range entries {
		out = append(out, outsideKey(e))
	}
	return out
}

// The leak this guards (found 2026-10-04): a participant's ledger read kept
// every step row and every event of an agent it reaches. Since step 4b the
// ledger is not a participant's at all: they read the outbox, from the
// first entry, each entry admitted by its audience.
func TestAParticipantReadsTheOutboxNeverTheLedger(t *testing.T) {
	r := newTale(t)
	read := usecase.ReadLedger{Coord: r.coord}
	outbox := usecase.ReadOutbox{Coord: r.coord}

	// Operators and the service read the journal: everything.
	for _, who := range []domain.Identity{employee, service} {
		res, err := call(as(who), read.Coord, r.sid, "", read.Do, usecase.ReadLedgerQuery{})
		require.NoError(t, err)
		assert.NotEmpty(t, res.Steps, who.Subject)
	}
	// A participant is refused the ledger, a role granted ledger.read is not.
	for _, who := range []domain.Identity{taleAna, taleBo} {
		_, err := call(as(who), read.Coord, r.sid, "", read.Do, usecase.ReadLedgerQuery{})
		assert.True(t, domain.HasCode(err, "auth.forbidden"), "%s: %v", who.Subject, err)
	}
	scribe, err := call(as(taleSam), read.Coord, r.sid, "", read.Do, usecase.ReadLedgerQuery{})
	require.NoError(t, err, "a role granted ledger.read reads the journal")
	assert.NotEmpty(t, scribe.Steps)

	res, err := call(as(taleAna), outbox.Coord, r.sid, "", outbox.Do, usecase.ReadOutboxQuery{})
	require.NoError(t, err)
	keys := outsideKeys(res.Entries)
	assert.Equal(t, []string{"fact:participant_joined", "fact:participant_joined", "fact:participant_joined", "fact:participant_joined", "posted:user_msg",
		"emitted:call_waiting:c-bo", "emitted:call_waiting:c-ana", "emitted:call_waiting:c-ok", "emitted:call_waiting:c-job", "emitted:reply"}, keys,
		"who joined, what ana said, the table's voice; never a step, an event, a wake or bo's whisper")
	for _, e := range res.Entries {
		s := string(e.Payload)
		assert.NotContains(t, s, "vampire", "%s leaks a secret", outsideKey(e))
		assert.NotContains(t, s, "the duke bites", "%s: bo's whisper", outsideKey(e))
		switch outsideKey(e) {
		case "emitted:call_waiting:c-bo":
			assert.NotContains(t, s, "arguments", "a call asked of bo shows ana that it waits")
			assert.Contains(t, s, `"to":{"participant":"`+r.bo+`"}`, "and for whom")
			assert.Contains(t, s, "player_roll")
		case "emitted:call_waiting:c-job":
			assert.NotContains(t, s, "job-42", "an external call's job is the service's")
		case "emitted:call_waiting:c-ana":
			assert.Contains(t, s, "wits", "ana reads what she is asked")
		case "emitted:call_waiting:c-ok":
			assert.Contains(t, s, "north", "an approval is anyone's who may post to answer, arguments and all")
		}
	}
	// the scribe's ledger grant opens the journal, not another's whisper
	sam, err := call(as(taleSam), outbox.Coord, r.sid, "", outbox.Do, usecase.ReadOutboxQuery{})
	require.NoError(t, err)
	for _, e := range sam.Entries {
		assert.NotContains(t, string(e.Payload), "the duke bites", "the outbox's floor holds for a role granted ledger.read")
	}

	// The session read: a held call shows ana it waits, its arguments only
	// when she may answer it.
	got, err := call0(as(taleAna), r.get.Coord, r.sid, r.get.Do)
	require.NoError(t, err)
	held := heldOfTable(t, got.Agents, r.table)
	assert.Empty(t, held["c-bo"].Arguments, "the session read applies the outbox's rule")
	assert.Empty(t, held["c-job"].Correlation)
	assert.JSONEq(t, `{"for":"ana","stat":"wits"}`, string(held["c-ana"].Arguments))
	assert.JSONEq(t, `{"door":"north"}`, string(held["c-ok"].Arguments))
	op, err := call0(as(employee), r.get.Coord, r.sid, r.get.Do)
	require.NoError(t, err)
	assert.NotEmpty(t, heldOfTable(t, op.Agents, r.table)["c-bo"].Arguments, "an operator reads every call whole")

	// bo reads his own call whole and his whisper, and not ana's arguments.
	theirs, err := call(as(taleBo), outbox.Coord, r.sid, "", outbox.Do, usecase.ReadOutboxQuery{})
	require.NoError(t, err)
	var whispered bool
	for _, e := range theirs.Entries {
		if outsideKey(e) == "emitted:call_waiting:c-bo" {
			assert.Contains(t, string(e.Payload), "stealth")
		}
		if outsideKey(e) == "emitted:call_waiting:c-ana" {
			assert.NotContains(t, string(e.Payload), "wits")
		}
		whispered = whispered || strings.Contains(string(e.Payload), "the duke bites")
	}
	assert.True(t, whispered, "the whisper is bo's")

	// calls.list: a participant lists the calls it may answer, whole.
	calls, err := call0(as(taleAna), r.coord, r.sid, usecase.ListCalls{Coord: r.coord}.Do)
	require.NoError(t, err)
	var ids []string
	for _, c := range calls {
		ids = append(ids, c.Call.CallID)
		assert.NotEmpty(t, c.Call.Arguments, c.Call.CallID)
	}
	assert.ElementsMatch(t, []string{"c-ana", "c-ok"}, ids)
}

func heldOfTable(t *testing.T, agents []domain.Agent, table string) map[string]domain.HeldCall {
	t.Helper()
	for _, a := range agents {
		if a.ID == table {
			hs, ok := domain.HeldOf(a.State)
			require.True(t, ok)
			out := map[string]domain.HeldCall{}
			for _, c := range hs.Calls {
				out[c.CallID] = c
			}
			return out
		}
	}
	t.Fatalf("no agent %s", table)
	return nil
}

// Paging stays right when entries are dropped: a page a participant sees
// nothing of (bo's whisper) still advances the cursor and says more may
// follow, and a reader going one entry at a time ends with what one whole
// read keeps.
func TestAParticipantsOutboxPagesPastWhatIsNotTheirs(t *testing.T) {
	r := newTale(t)
	outbox := usecase.ReadOutbox{Coord: r.coord}
	whole, err := call(as(taleAna), outbox.Coord, r.sid, "", outbox.Do, usecase.ReadOutboxQuery{})
	require.NoError(t, err)

	var paged []domain.OutsideEntry
	q := usecase.ReadOutboxQuery{Limit: 1}
	emptyFull := false
	for i := 0; ; i++ {
		require.Less(t, i, 100, "the cursor stalled")
		page, err := call(as(taleAna), outbox.Coord, r.sid, "", outbox.Do, q)
		require.NoError(t, err)
		if len(page.Entries) == 0 && page.More {
			emptyFull = true
			assert.Greater(t, page.Next, q.After, "the cursor moves past what she may not see")
		}
		paged = append(paged, page.Entries...)
		if !page.More {
			break
		}
		q.After = page.Next
	}
	assert.True(t, emptyFull, "bo's whisper made a page she sees nothing of")
	assert.Equal(t, outsideKeys(whole.Entries), outsideKeys(paged), "paging keeps exactly what one read keeps")
}

// The journal's other reads (the model's exchanges, the agents' logs, the
// costs) are a ledger reader's (the notes are the memory module's, whose
// routes check memory.read): a participant is refused before anything is
// looked up.
func TestAParticipantDoesNotReadTheJournalsOtherViews(t *testing.T) {
	r := newTale(t)
	_, err := call(as(taleAna), r.coord, r.sid, "", usecase.GetExchange{}.Do, usecase.GetExchangeQuery{Ref: "art_1"})
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
	_, err = call(as(taleAna), r.coord, r.sid, "", usecase.ReadLogs{}.Do, domain.LogQuery{SessionID: r.sid})
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
	assert.True(t, strings.Contains(err.Error(), "operator"), "the refusal says whose read it is: %v", err)
	_, err = call0(as(taleAna), r.coord, r.sid, usecase.ReadCosts{Coord: r.coord}.Do)
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
}
