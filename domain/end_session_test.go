package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A root may end its own session (docs/model.md §7.5): the definition
// declares it, off by default and for roots only.
func TestParseManifest_EndsSessionIsARootsDeclaration(t *testing.T) {
	m, err := domain.ParseManifest(json.RawMessage(`{
	  "app": "desk", "roots": ["lifecycle", "front"], "session": {"exposed": ["lifecycle", "front"]},
	  "agents": {
	    "lifecycle": {"kind": "actor", "modules": {}, "ends_session": true},
	    "front":     {"instructions": "help", "modules": {"subagents": {"templates": [{"template": "helper"}]}}},
	    "helper":    {"kind": "actor", "modules": {}}
	  }
	}`))
	require.NoError(t, err)
	assert.True(t, m.Agents["lifecycle"].EndsSession)
	assert.False(t, m.Agents["front"].EndsSession, "off by default")

	_, err = domain.ParseManifest(json.RawMessage(`{
	  "app": "desk", "roots": ["front"], "session": {"exposed": ["front"]},
	  "agents": {
	    "front":  {"instructions": "help", "modules": {}},
	    "helper": {"kind": "actor", "modules": {}, "ends_session": true}
	  }
	}`))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	assert.Equal(t, "not_root", detailCodes(t, err)["agents.helper.ends_session"], "details: %v", domain.As(err).Details)
}

// The declaration is a grant on the root's row at creation: what the kernel
// admits (a terminate to any actor of the session) rests on the row alone.
func TestRootGrants_EndsSession(t *testing.T) {
	root := domain.Agent{ID: "r", SessionID: "s"}
	assert.Empty(t, domain.RootGrants(root, domain.AgentDef{}))
	assert.Equal(t, []domain.Address{domain.AddressEndSession}, domain.RootGrants(root, domain.AgentDef{EndsSession: true}))
	root.Granted = domain.RootGrants(root, domain.AgentDef{EndsSession: true})
	assert.True(t, root.EndsSession())

	child := domain.Agent{ID: "c", SessionID: "s", ParentID: "r", Granted: []domain.Address{domain.AddressEndSession}}
	assert.False(t, child.EndsSession(), "a child never ends the session, whatever it holds")
}

// A root that ends its session reaches every actor of its session with a
// terminate, which closes it and its subtree; with nothing else (it holds
// no other root's address for a message), and nothing in another session.
func TestEndSession_AdmitsTerminateOnlyWithinTheSession(t *testing.T) {
	r := addrForest()
	p := r["p"]
	p.Granted = []domain.Address{domain.AddressEndSession}
	r["p"] = p
	look := lookupIn(r)

	q := r["q"]
	require.NoError(t, domain.CheckSends(p, []domain.Send{domain.TerminateSend("q")}, look), "another root, by terminate")
	assert.True(t, domain.Terminates(p, q, domain.TerminateSend("q")), "the kernel closes it and its subtree")
	assert.True(t, domain.Terminates(p, r["a"], domain.TerminateSend("a")), "its own child, as ever")

	err := domain.CheckSends(p, []domain.Send{{To: "q", Type: "peer_msg"}}, look)
	assert.True(t, domain.HasCode(err, "conflict.not_addressable"), "a message other than terminate: %v", err)
	err = domain.CheckSends(p, []domain.Send{domain.TerminateSend("x")}, look)
	assert.True(t, domain.HasCode(err, "conflict.not_addressable"), "another session's actor: %v", err)
	assert.False(t, domain.Terminates(p, r["x"], domain.TerminateSend("x")))

	// without the grant, a terminate to another root is not held at all
	plain := r["q"]
	err = domain.CheckSends(plain, []domain.Send{domain.TerminateSend("p")}, look)
	assert.True(t, domain.HasCode(err, "conflict.not_addressable"), "%v", err)

	// the grant is never handed on, and addressed with a terminate alone
	// (the end, EndSessionSend, which the commit expands)
	err = domain.CheckSends(p, []domain.Send{{To: "a", Type: "task", Grant: []domain.Address{domain.AddressEndSession}}}, look)
	assert.True(t, domain.HasCode(err, "conflict.not_addressable"), "%v", err)
	assert.NoError(t, domain.CheckSendShape(domain.EndSessionSend("")))
	assert.True(t, domain.HasCode(domain.CheckSendShape(domain.Send{To: domain.AddressEndSession, Type: "peer_msg"}), "req.invalid"))
	assert.True(t, domain.HasCode(domain.CheckSendShape(domain.Send{To: domain.AddressEndSession, Type: "terminate", Grant: []domain.Address{"q"}}), "req.invalid"))
	assert.True(t, domain.HasCode(domain.CheckCommitShape(domain.StepCommit{Out: domain.Step{Send: []domain.Send{domain.EndSessionSend(""), domain.EndSessionSend("")}}}), "req.invalid"), "one end per commit")
	// unexpanded, it is held by no one: the store expands it first
	err = domain.CheckSends(p, []domain.Send{domain.EndSessionSend("")}, look)
	assert.True(t, domain.HasCode(err, "conflict.not_addressable"), "%v", err)
}

// The end's send becomes, in place, a terminate to each target over the
// rows the commit reads, with the id every store gives it; a target the
// commit names itself is not sent a second; a sender that does not end its
// session holds no such address, and a commit without one reads nothing.
func TestExpandEndSession(t *testing.T) {
	self := domain.Agent{ID: "r", SessionID: "s", Status: domain.AgentRunning, Granted: []domain.Address{domain.AddressEndSession}}
	rows := []domain.Agent{self,
		{ID: "q", SessionID: "s", Status: domain.AgentRunning},
		{ID: "c", SessionID: "s", ParentID: "r", Status: domain.AgentRunning},
		{ID: "late", SessionID: "s", Status: domain.AgentInitializing}}
	read := func() ([]domain.Agent, error) { return rows, nil }
	out := domain.Send{To: domain.ToOutside, Type: domain.KindOutcome, Body: json.RawMessage(`{}`)}
	sp := &domain.Speaker{Participant: "p1"}
	end := domain.EndSessionSend("")
	end.Trace, end.Speaker = "00-t-s-01", sp
	got, err := domain.ExpandEndSession(self, 3, 2, []domain.Send{out, domain.TerminateSend("q"), end}, read)
	require.NoError(t, err)
	require.Len(t, got, 4)
	assert.Equal(t, out, got[0])
	numbered := domain.TerminateSend("q")
	numbered.ID = domain.SendID("r", 3, 2, 1)
	assert.Equal(t, numbered, got[1], "an actor send left without an id keeps its place's (SendID), whatever the end expands to")
	for i, id := range []string{"c", "late"} {
		s := got[2+i]
		assert.Equal(t, domain.Address(id), s.To)
		assert.Equal(t, string(domain.KindTerminate), s.Type)
		assert.Equal(t, domain.EndSessionSendID("r", 3, 2, 2, id), s.ID)
		assert.JSONEq(t, `{"reason":"terminated"}`, string(s.Body))
		assert.Equal(t, "00-t-s-01", s.Trace)
		assert.Equal(t, sp, s.Speaker)
	}

	plain := self
	plain.Granted = nil
	_, err = domain.ExpandEndSession(plain, 1, 1, []domain.Send{end}, read)
	assert.True(t, domain.HasCode(err, "conflict.not_addressable"), "%v", err)

	same, err := domain.ExpandEndSession(self, 1, 1, []domain.Send{out}, func() ([]domain.Agent, error) { panic("read") })
	require.NoError(t, err)
	assert.Equal(t, []domain.Send{out}, same)
}

// An end terminates every other live root and the root's own live
// children, in the rows' order; what is below them closes with them, and
// what is already closing or closed is left alone.
func TestEndSessionTargets(t *testing.T) {
	self := domain.Agent{ID: "r", SessionID: "s", Status: domain.AgentRunning}
	rows := []domain.Agent{
		self,
		{ID: "q", SessionID: "s", Status: domain.AgentRunning},
		{ID: "c1", SessionID: "s", ParentID: "r", Status: domain.AgentParked},
		{ID: "g", SessionID: "s", ParentID: "c1", Status: domain.AgentRunning},
		{ID: "qc", SessionID: "s", ParentID: "q", Status: domain.AgentRunning},
		{ID: "z", SessionID: "s", Status: domain.AgentClosing},
		{ID: "c2", SessionID: "s", ParentID: "r", Status: domain.AgentClosed},
		{ID: "w", SessionID: "s", Status: domain.AgentInitializing},
		{ID: "x", SessionID: "other", Status: domain.AgentRunning},
	}
	assert.Equal(t, []string{"q", "c1", "w"}, domain.EndSessionTargets(self, rows))
	assert.Empty(t, domain.EndSessionTargets(self, []domain.Agent{self}))
}

// The outcome an end records: the root's own, with what it leaves out
// filled in (succeeded, resolved), refused when it is not one.
func TestEndSessionOutcome(t *testing.T) {
	got, err := domain.EndSessionOutcome(nil)
	require.NoError(t, err)
	assert.Equal(t, domain.Outcome{Status: domain.OutcomeSucceeded, EndReason: domain.EndReasonResolved}, got)

	got, err = domain.EndSessionOutcome(json.RawMessage(`{"summary":"ticket filed","artifacts":["a1"]}`))
	require.NoError(t, err)
	assert.Equal(t, domain.Outcome{Status: domain.OutcomeSucceeded, EndReason: domain.EndReasonResolved, Summary: "ticket filed", Artifacts: []string{"a1"}}, got)

	got, err = domain.EndSessionOutcome(json.RawMessage(`{"end_reason":"transferred"}`))
	require.NoError(t, err)
	assert.Equal(t, domain.OutcomeSucceeded, got.Status, "the status follows the reason")
	assert.Equal(t, domain.EndReasonTransferred, got.EndReason)

	got, err = domain.EndSessionOutcome(json.RawMessage(`{"status":"failed","summary":"gave up"}`))
	require.NoError(t, err)
	assert.Equal(t, domain.OutcomeFailed, got.Status)
	assert.Equal(t, domain.EndReasonResolved, got.EndReason)

	for _, bad := range []string{`{"status":"maybe"}`, `{"end_reason":"bored"}`, `[1]`, `{"summary":5}`} {
		_, err := domain.EndSessionOutcome(json.RawMessage(bad))
		assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %v", bad, err)
	}
}
