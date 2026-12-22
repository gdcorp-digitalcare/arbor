package arbor_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

// Seed 19 (examples/seed/19-typed-reply): the desk answers with one JSON
// object under its schema; the hook routes it to the queues actor by its
// category. The scripted model answers by the customer's message: good,
// fenced, bad until the note arrives, or bad every time.

const seedTriage = `{"category":"billing","urgency":"high","summary":"Charged twice for one renewal.","needs_human":true}`

// noted reports whether the request carries the typed reply's retry note.
func noted(req model.Request) bool {
	for _, it := range req.Items {
		if it.Kind() == domain.ItemMessage && it.Role == domain.RoleSystem && strings.HasPrefix(it.Text(), loop.ReplyInvalidNote) {
			return true
		}
	}
	return false
}

func seedReplyNode(t *testing.T) (*arbortest.Node, string) {
	t.Helper()
	n := arbortest.New(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
		if !strings.HasPrefix(req.Instructions, "You triage") {
			return scripted.Text("ok")
		}
		// the app has two roles, so the platform tags who spoke ("[employee] ...")
		text := scripted.LastUserText(req)
		if i := strings.Index(text, "] "); strings.HasPrefix(text, "[") && i > 0 {
			text = text[i+2:]
		}
		switch text {
		case "fenced":
			return scripted.Text("Here is the classification:\n```json\n" + seedTriage + "\n```")
		case "bad first":
			if noted(req) {
				return scripted.Text(seedTriage)
			}
			return scripted.Text(`{"category":"refund","urgency":"urgent","summary":"Charged twice."}`)
		case "always bad":
			return scripted.Text("It is a billing problem and they are upset.")
		}
		return scripted.Text(seedTriage)
	}))
	app := n.PublishDir("examples/seed/19-typed-reply")
	settings, err := arbor.ReadSettingsFile("examples/seed/19-typed-reply/settings.yaml")
	require.NoError(t, err)
	settings.App = app
	// the service that opens a session is an employee there; a customer joins
	settings.Roles = map[string][]domain.Admit{"customer": arbortest.AdmitsOf([]domain.Audience{domain.AudienceCustomer}),
		"employee": arbortest.AdmitsOf([]domain.Audience{domain.AudienceService, domain.AudienceEmployee})}
	n.PutSettings(settings)
	return n, app
}

// replyPayloads is every reply the agent sent, as its outbox carries it.
func replyPayloads(r usecase.ReadLedgerResult, agentID string) []map[string]json.RawMessage {
	var out []map[string]json.RawMessage
	for _, e := range r.Entries {
		if e.Entry == "outbox" && e.Kind == "reply" && e.FromAgent == agentID {
			var p map[string]json.RawMessage
			_ = json.Unmarshal(e.Payload, &p)
			out = append(out, p)
		}
	}
	return out
}

func outboxOfKind(r usecase.ReadLedgerResult, agentID, kind string) []json.RawMessage {
	var out []json.RawMessage
	for _, e := range r.Entries {
		if e.Entry == "outbox" && e.Kind == kind && e.FromAgent == agentID {
			out = append(out, e.Payload)
		}
	}
	return out
}

func agentState(t *testing.T, r usecase.ReadLedgerResult, id string) map[string]any {
	t.Helper()
	for _, a := range r.Agents {
		if a.ID == id {
			var s map[string]any
			require.NoError(t, json.Unmarshal(a.State, &s))
			return s
		}
	}
	t.Fatalf("no agent %s", id)
	return nil
}

func deskRequests(n *arbortest.Node) []model.Request {
	var out []model.Request
	for _, r := range n.Model.Requests() {
		if strings.HasPrefix(r.Instructions, "You triage") {
			out = append(out, r)
		}
	}
	return out
}

// A good reply leaves as {text, value}, and the queue routes it by its
// category; nothing of it streamed.
func TestSeedTypedReplyRoutesByTheValue(t *testing.T) {
	n, app := seedReplyNode(t)
	ses := n.Open(app, nil)
	sid, desk, queues := ses.Session.ID, ses.Roots["desk"], ses.Roots["queues"]
	n.Say(sid, "desk", "I was charged twice for my renewal and I want my money back!", arbortest.ServiceCaller)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(outboxOfKind(r, queues, "handoff")) == 1 })
	got := replyPayloads(r, desk)
	require.Len(t, got, 1)
	var text string
	require.NoError(t, json.Unmarshal(got[0]["text"], &text))
	assert.JSONEq(t, seedTriage, text)
	assert.JSONEq(t, seedTriage, string(got[0]["value"]))
	assert.JSONEq(t, `{"category":"billing","urgency":"high","summary":"Charged twice for one renewal."}`, string(outboxOfKind(r, queues, "handoff")[0]))
	state := agentState(t, r, queues)
	assert.Equal(t, float64(1), state["billing"])
	assert.Equal(t, float64(1), state["handed_off"])
	reqs := deskRequests(n)
	require.Len(t, reqs, 1)
	assert.Equal(t, model.FormatSchema, reqs[0].Format, "the call asked for the schema")
	assert.False(t, reqs[0].Stream, "no delta: the reply arrives whole")
}

// A reply in a fence is read from the fence: the value is the same, and
// the text is the JSON, not the prose around it.
func TestSeedTypedReplyInAFence(t *testing.T) {
	n, app := seedReplyNode(t)
	ses := n.Open(app, nil)
	sid, desk := ses.Session.ID, ses.Roots["desk"]
	n.Say(sid, "desk", "fenced", arbortest.ServiceCaller)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(replyPayloads(r, desk)) == 1 })
	got := replyPayloads(r, desk)[0]
	assert.JSONEq(t, seedTriage, string(got["value"]))
	assert.JSONEq(t, seedTriage, arbortest.Replies(r, desk)[0])
	assert.Len(t, deskRequests(n), 1)
}

// A bad reply then a good one: two model calls, one reply; the second call
// carries the note, which names the problems and never the value.
func TestSeedTypedReplyBadThenGood(t *testing.T) {
	n, app := seedReplyNode(t)
	ses := n.Open(app, nil)
	sid, desk := ses.Session.ID, ses.Roots["desk"]
	n.Say(sid, "desk", "bad first", arbortest.ServiceCaller)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(replyPayloads(r, desk)) == 1 })
	n.WaitQuiet(sid)
	reqs := deskRequests(n)
	require.Len(t, reqs, 2)
	assert.False(t, noted(reqs[0]))
	require.True(t, noted(reqs[1]))
	var note string
	for _, it := range reqs[1].Items {
		if it.Role == domain.RoleSystem && strings.HasPrefix(it.Text(), loop.ReplyInvalidNote) {
			note = it.Text()
		}
	}
	assert.Contains(t, note, "category must be one of")
	assert.Contains(t, note, "needs_human is required")
	assert.NotContains(t, note, "refund")
	assert.NotContains(t, note, "urgent")
	assert.Len(t, replyPayloads(n.Ledger(sid), desk), 1, "one reply")
	assert.JSONEq(t, seedTriage, string(replyPayloads(r, desk)[0]["value"]))
}

// A model that never matches the schema runs out of retries: the turn
// fails with model.invalid_reply, not retryable, and no reply leaves. The
// agent parks at once with an error entry (reason invalid_reply): the crash
// policy does not run the turn again, so the model is asked once and then
// once per retry, never more.
func TestSeedTypedReplyOutOfRetries(t *testing.T) {
	n, app := seedReplyNode(t)
	ses := n.Open(app, nil)
	sid, desk := ses.Session.ID, ses.Roots["desk"]
	n.Say(sid, "desk", "always bad", arbortest.ServiceCaller)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(outboxOfKind(r, desk, "error")) == 1 })
	assert.Empty(t, replyPayloads(r, desk), "no reply leaves")
	failure := string(outboxOfKind(r, desk, "error")[0])
	assert.Contains(t, failure, `"reason":"invalid_reply"`)
	assert.Contains(t, failure, domain.CodeInvalidReply)
	var parked bool
	for _, a := range r.Agents {
		parked = parked || (a.ID == desk && a.Status == domain.AgentParked)
	}
	assert.True(t, parked, "the batch is not redelivered")
	assert.Len(t, deskRequests(n), 1+domain.DefaultReplyRetries, "every retry is spent once, and the turn is not run again")
}

// A ticket that needs a person closes the desk to the customer (the inbox
// control, docs/model.md §2.2): the queue's handoff goes on, the customer's
// next message is refused with the desk's words and stored nowhere, and an
// employee's /reopen opens it again without a model call.
func TestSeedTypedReplyHandsOffAndClosesTheDesk(t *testing.T) {
	n, app := seedReplyNode(t)
	ses := n.Open(app, nil)
	sid, desk, queues := ses.Session.ID, ses.Roots["desk"], ses.Roots["queues"]
	cust := n.Identity("cust-1", domain.AudienceCustomer)
	_, err := arbortest.CallAs(cust.Context(n.Ctx), n.App.JoinParticipant.Coord, sid, "", n.App.JoinParticipant.Do, usecase.JoinParticipantCmd{Role: "customer"})
	require.NoError(t, err)
	n.Say(sid, "desk", "I was charged twice for my renewal and I want my money back!", cust)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		return len(outboxOfKind(r, queues, "handoff")) == 1 && len(inboxEntries(r, desk)) == 1 && arbortest.Quiet(r)
	})
	in := inboxEntries(r, desk)[0]
	assert.Equal(t, []string{"customer"}, in.Refuse)
	assert.Equal(t, "handed off", in.Reason)
	assert.Equal(t, domain.InboxBySelf, in.By)
	assert.Equal(t, domain.SessionRunning, r.Session.Status, "the session stays open")

	post := func(text string, as arbortest.Caller) error {
		ctx := as.Context(n.Ctx)
		c, err := n.App.Callers.Session(ctx, sid)
		require.NoError(t, err)
		b, _ := json.Marshal(map[string]string{"text": text})
		_, err = n.App.PostMessage.Do(ctx, c, usecase.PostMessageCmd{AgentID: desk, Payload: b})
		n.Kick()
		return err
	}
	err = post("hello? anyone?", cust)
	require.Error(t, err)
	assert.Equal(t, domain.CodeInboxRefused, domain.CodeOf(err))
	assert.Equal(t, "A person from our team has your ticket and will write to you here.", domain.As(err).Reason)
	asked := len(deskRequests(n))

	staff := n.Identity("emp-1", domain.AudienceEmployee)
	_, err = arbortest.CallAs(staff.Context(n.Ctx), n.App.JoinParticipant.Coord, sid, "", n.App.JoinParticipant.Do, usecase.JoinParticipantCmd{Role: "employee"})
	require.NoError(t, err)
	require.NoError(t, post("/reopen", staff))
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(inboxEntries(r, desk)) == 2 && arbortest.Quiet(r) })
	assert.Equal(t, []string{}, inboxEntries(r, desk)[1].Refuse, "reopened")
	assert.Equal(t, asked, len(deskRequests(n)), "no model call")
	assert.Len(t, outboxOfKind(r, queues, "handoff"), 1, "the reopen is no ticket")
	require.NoError(t, post("thanks, got it", cust), "the customer is heard again")
}
