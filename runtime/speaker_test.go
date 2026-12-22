package runtime

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The speaker rule (docs/model.md §4.1 "The identity a turn runs as"):
// every message a turn sends carries the turn's speaker, so a turn woken by
// a child's report, a timer or another actor runs as the person whose
// message started the chain, through any depth; nobody present falls back
// to the principal, never to a seat chosen by its id.

// worker is a child (or grandchild) of parent that runs at once.
func worker(f forest, parent string) domain.Agent {
	return domain.Agent{ID: id("worker"), SessionID: f.session.ID, ParentID: parent, DefinitionURN: "care:worker:1",
		Modules: map[string]json.RawMessage{domain.ModuleWake: raw(zeroWake)}, State: raw(`{}`),
		MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0}
}

// spawn is a step that spawns child with a boot.
func spawn(child domain.Agent) domain.Step {
	boot := domain.Message{ID: id("boot"), SessionID: child.SessionID, ToAgent: child.ID, FromAgent: child.ParentID,
		Kind: domain.KindBoot, Payload: raw(`{"task":"go"}`)}
	return domain.Step{Recorded: raw(`[]`), Send: []domain.Send{domain.SpawnSend(child, boot)}, Done: true}
}

// reportStep is a child's step that reports to its parent.
func reportStep(text string) domain.Step {
	return domain.Step{Recorded: raw(`[]`), Status: domain.AgentRunning, Send: []domain.Send{domain.ReportSend(raw(`{"text":"` + text + `"}`))}, Done: true}
}

// activations receives n turns' activations, by agent in the order they
// started.
func (h *harness) activations(n int) map[string][]domain.Activation {
	h.t.Helper()
	out := map[string][]domain.Activation{}
	for i := range n {
		tc := recv(h.t, h.beh.started, "Receive "+string(rune('0'+i)))
		out[tc.Agent.ID] = append(out[tc.Agent.ID], tc)
	}
	return out
}

// A session opened by an operator, seated as p1 (the creator's subject,
// with the operator's scopes), where p2 speaks: the root answers p2 by
// spawning a child, which spawns a grandchild; the grandchild reports to
// the child, the child to the root. Every turn of that chain runs as p2
// (subject, audience, scopes), the root's review of the report too, and
// none carries p1's scopes.
func TestAReportTwoLevelsDownRunsAsWhoStartedTheChain(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(exposed())
	h.bootDirect(f)
	op := h.joinOperator(f, "cust-1", "employee", domain.ScopeAdminRead, domain.ScopeSettingsWrite)
	require.Equal(t, "p1", op.ID)
	bob := h.joinOperator(f, "bob", "contractor", domain.ScopeSessionsWrite)
	require.Equal(t, "p2", bob.ID)
	h.start()

	child := worker(f, f.root.ID)
	grand := worker(f, child.ID)
	h.beh.script(f.root.ID, spawn(child), reply("thanks"))
	h.beh.script(child.ID, spawn(grand), reportStep("child done"))
	h.beh.script(grand.ID, reportStep("grandchild done"))
	h.postAs(f, bob, "find out")

	// root (bob's post), child (boot), grandchild (boot), child (the
	// grandchild's report), root (the child's report)
	got := h.activations(5)
	require.Len(t, got[f.root.ID], 2)
	require.Len(t, got[child.ID], 2)
	require.Len(t, got[grand.ID], 1)
	asBob := domain.Identity{Subject: "bob", Audience: "contractor", Scopes: []string{domain.ScopeSessionsWrite}}
	for who, tcs := range got {
		for i, tc := range tcs {
			assert.Equal(t, asBob, tc.Identity, "%s turn %d runs as p2", who, i+1)
			assert.NotContains(t, tc.Identity.Scopes, domain.ScopeAdminRead, "%s turn %d carries none of p1's scopes", who, i+1)
		}
	}
	review := got[f.root.ID][1]
	require.Len(t, review.Batch, 1)
	assert.Equal(t, domain.KindChildReport, review.Batch[0].Kind)
	assert.Equal(t, &domain.Speaker{Participant: bob.ID, Role: bob.Role}, review.Batch[0].Speaker, "the report carries who woke the child")
}

// A timer a turn sets to itself wakes a turn that runs as who set it.
//
// The steps are ordered as the runtime runs them, so nothing races
// (TestFutureWakeInInboxCutsIdleWindow's sequence): the setter's turn
// ends, the resident arms its hold cut to the timer (the idle hook: a
// clock advanced before the arming would put the hold's deadline a
// minute past the Fire), the hold ends at the timer and the resident
// hibernates, releasing its lease, and only then the poll claims the
// timer's turn. The lease outlives the minute, so no renewal or expiry
// races the poll either (a renewal landing before the Kick left the
// agent leased and the timer's turn unclaimed: the flake under
// -race -count=30).
func TestATimerRunsAsWhoSetIt(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.LeaseTTL = time.Hour })
	f := h.createForest(exposed())
	h.bootDirect(f)
	h.joinOperator(f, "cust-1", "employee", domain.ScopeAdminRead)
	bob := h.joinOperator(f, "bob", "contractor", domain.ScopeSessionsWrite)
	h.start()

	later := h.clock.Now().Add(time.Minute)
	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[]`), Done: true, Send: []domain.Send{
		{To: domain.Address(f.root.ID), Type: string(domain.KindWake), Body: raw(`{"kind":"checkup"}`), At: later}}},
		reply("checked"))
	h.postAs(f, bob, "check back in a minute")
	first := recv(t, h.beh.started, "Receive")
	recv(t, h.turnEnds, "turn end")
	recv(t, h.idles, "the hold, cut to the timer")
	asBob := domain.Identity{Subject: "bob", Audience: "contractor", Scopes: []string{domain.ScopeSessionsWrite}}
	assert.Equal(t, asBob, first.Identity)

	h.clock.Advance(time.Minute)
	require.GreaterOrEqual(t, h.timers.Fire(), 1)
	recv(t, h.hibernates, "released when the timer is due")
	h.node.Kick()
	tc := recv(t, h.beh.started, "Receive the timer")
	require.Len(t, tc.Batch, 1)
	assert.Equal(t, domain.KindWake, tc.Batch[0].Kind)
	assert.Equal(t, asBob, tc.Identity, "the timer's turn runs as who set it")
	recv(t, h.turnEnds, "turn end")
}

// A speaker who left before the report arrives is no one's to run as: the
// review falls back to the principal (here the creator from its grants:
// the session pins no definition to name a principal role), never to the
// seat p1 holds.
func TestAReportWhoseSpeakerLeftFallsBack(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(exposed())
	h.bootDirect(f)
	h.joinOperator(f, "cust-1", "employee", domain.ScopeAdminRead)
	bob := h.joinOperator(f, "bob", "contractor", domain.ScopeSessionsWrite)
	h.start()

	child := worker(f, f.root.ID)
	h.beh.script(f.root.ID, spawn(child), reply("thanks"))
	h.beh.script(child.ID, reportStep("done"))
	h.beh.set(func(b *fakeBehavior) {
		b.before = func(ctx context.Context, tc domain.Activation, _ int) error {
			if tc.Agent.ID != child.ID {
				return nil
			}
			_, err := h.coord.LeaveParticipant(ctx, f.session.ID, bob.ID, h.clock.Now())
			return err
		}
	})
	h.postAs(f, bob, "find out")
	got := h.activations(3)
	require.Len(t, got[f.root.ID], 2)
	review := got[f.root.ID][1]
	assert.Equal(t, domain.KindChildReport, review.Batch[0].Kind)
	assert.Equal(t, domain.Identity{Subject: "cust-1", Audience: domain.AudienceAnonymous}, review.Identity,
		"the creator from its grants, with no seat's scopes")
}

// A turn woken by a participant fact (no speaker) on a session whose
// principal role is held by p2 while p1 holds another runs as p2.
func TestAParticipantFactRunsAsThePrincipal(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForestWith(forestOpts{modules: exposed(), manifest: raw(`{"app":"care","roots":["root"], "session": {"roles": {"host":{"max":1},"guest":{"max":1,"principal":true}}, "exposed": ["root"]},"agents":{"root":{"modules":{}}}}`)})
	h.bootDirect(f)
	ctx := context.Background()
	host, err := h.coord.JoinParticipant(ctx, f.session.ID, domain.Participant{Role: "host", Subject: "cust-1", Audience: "employee",
		Scopes: []string{domain.ScopeAdminRead}, JoinedAt: h.clock.Now()}, 0)
	require.NoError(t, err)
	require.Equal(t, "p1", host.ID)
	guest, err := h.coord.JoinParticipant(ctx, f.session.ID, domain.Participant{Role: "guest", Subject: "gina", Audience: "customer",
		Scopes: []string{domain.ScopeSessionsWrite}, JoinedAt: h.clock.Now()}, 0)
	require.NoError(t, err)
	require.Equal(t, "p2", guest.ID)
	h.start()

	_, _, err = h.coord.InsertMessage(ctx, domain.Message{ID: id("fact"), SessionID: f.session.ID, ToAgent: f.root.ID, Kind: domain.KindClientEvent,
		Payload: raw(`{"subtype":"participant_joined","participant":"p2","role":"guest"}`), DeliverAt: h.clock.Now(), CreatedAt: h.clock.Now()}, h.clock.Now())
	require.NoError(t, err)
	tc := recv(t, h.beh.started, "Receive")
	assert.Equal(t, domain.Identity{Subject: "gina", Audience: "customer", Scopes: []string{domain.ScopeSessionsWrite}}, tc.Identity,
		"the principal role's participant, not seat p1")
	recv(t, h.turnEnds, "turn end")
}

// What a turn's sends commit, read at the commit (the memory store keeps a
// fact's row without a speaker, so the store cannot show it): a fact (to no
// one) carries no speaker though the behavior set one; a message carries the
// turn's speaker, never the one the behavior named; a user message forwarded
// to an inside actor has its body's speaker and posted_by keys stripped, and
// a send of another type, or a user message to the outside, keeps its body as
// written (stampSends).
func TestASendsSpeakerAndBodyAreShapedAtTheCommit(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(exposed())
	h.bootDirect(f)
	h.joinOperator(f, "cust-1", "employee", domain.ScopeAdminRead)
	bob := h.joinOperator(f, "bob", "contractor", domain.ScopeSessionsWrite)
	h.start()

	named := &domain.Speaker{Participant: "p1", Role: "operator"}
	const body = `{"text":"hi","speaker":{"participant":"p1","role":"operator"},"posted_by":"cust-1"}`
	child := worker(f, f.root.ID)
	var mu sync.Mutex
	var seen []domain.Send
	h.coord.FailCommitWhen(func(c domain.StepCommit) bool {
		if c.AgentID == f.root.ID && len(c.Out.Send) > 0 {
			mu.Lock()
			seen = append(seen, c.Out.Send...)
			mu.Unlock()
		}
		return false // watching the commit, never failing it
	}, nil)
	step := spawn(child)
	step.Send = append(step.Send,
		domain.Send{To: domain.ToNoOne, Type: "x.fact", Body: raw(`{}`), Speaker: named},
		domain.Send{To: domain.Address(child.ID), Type: string(domain.KindUserMsg), Body: raw(body), Speaker: named},
		domain.Send{To: domain.Address(f.root.ID), Type: string(domain.KindWake), Body: raw(body), At: h.clock.Now().Add(time.Hour), Speaker: named},
		domain.Send{To: domain.ToOutside, Type: string(domain.KindUserMsg), Body: raw(body), Speaker: named},
	)
	h.beh.script(f.root.ID, step)
	h.postAs(f, bob, "go")
	recv(t, h.turnEnds, "turn end")

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, seen, 5)
	asBob := &domain.Speaker{Participant: bob.ID, Role: bob.Role}
	assert.Nil(t, seen[1].Speaker, "a fact carries no speaker, though the code set one")
	assert.Equal(t, asBob, seen[2].Speaker, "a message carries the turn's speaker, not the code's")
	assert.JSONEq(t, `{"text":"hi"}`, string(seen[2].Body), "a forwarded user message loses its body's speaker and posted_by")
	assert.Equal(t, asBob, seen[3].Speaker)
	assert.JSONEq(t, body, string(seen[3].Body), "another type keeps its body as written")
	assert.Equal(t, asBob, seen[4].Speaker)
	assert.JSONEq(t, body, string(seen[4].Body), "a user message to the outside keeps its body as written")
}
