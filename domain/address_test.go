package domain_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// a small forest: root p with children a, b (peer group "research") and c;
// a's child g; another root q.
func addrForest() map[string]domain.Agent {
	research := []domain.Address{domain.PeersAddress("research")}
	rows := map[string]domain.Agent{
		"p": {ID: "p", SessionID: "s"},
		"q": {ID: "q", SessionID: "s"},
		"a": {ID: "a", SessionID: "s", ParentID: "p", Granted: research},
		"b": {ID: "b", SessionID: "s", ParentID: "p", Granted: research},
		"c": {ID: "c", SessionID: "s", ParentID: "p"},
		"g": {ID: "g", SessionID: "s", ParentID: "a"},
		"x": {ID: "x", SessionID: "other"},
	}
	return rows
}

func lookupIn(rows map[string]domain.Agent) func(string) (*domain.Agent, error) {
	return func(id string) (*domain.Agent, error) {
		if a, ok := rows[id]; ok {
			return &a, nil
		}
		return nil, nil
	}
}

func TestHolds_ItselfParentChildrenAndGrants(t *testing.T) {
	r := addrForest()
	cases := []struct {
		from, to string
		want     bool
		why      string
	}{
		{"a", "a", true, "itself (a timer)"},
		{"a", "p", true, "its parent"},
		{"p", "a", true, "its child"},
		{"a", "g", true, "its child"},
		{"p", "g", false, "a grandchild is not held"},
		{"a", "b", true, "a peer: both hold the group, one parent"},
		{"b", "a", true, "and back"},
		{"a", "c", false, "a sibling outside the group"},
		{"p", "q", false, "another root"},
		{"a", "x", false, "never another session"},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, domain.Holds(r[c.from], r[c.to]), "%s -> %s: %s", c.from, c.to, c.why)
	}
	c := r["c"]
	c.Granted = []domain.Address{"b"}
	assert.True(t, domain.Holds(c, r["b"]), "an actor's address granted")
	q := r["q"]
	q.Granted = []domain.Address{domain.AddressSession}
	assert.True(t, domain.Holds(q, r["g"]), "@session reaches the whole session")
	assert.False(t, domain.Holds(q, r["x"]), "but no other")
	assert.Equal(t, []string{"research"}, r["a"].PeerGroups())
	assert.True(t, r["a"].InPeerGroup("research"))
	assert.False(t, r["c"].InPeerGroup("research"))
}

func TestCheckSends_TheAddressRule(t *testing.T) {
	r := addrForest()
	look := lookupIn(r)
	msg := func(to string) domain.Send {
		return domain.Send{To: domain.Address(to), Type: string(domain.KindPeerMsg), Body: json.RawMessage(`{}`)}
	}
	refused := func(err error) bool { return domain.HasCode(err, domain.CodeNotAddressable) }

	assert.NoError(t, domain.CheckSends(r["a"], []domain.Send{msg("p"), msg("b"), msg("g"), msg("a"),
		{To: domain.ToOutside, Type: "reply"}, {To: domain.ToNoOne, Type: "x.y"}}, look))
	assert.True(t, refused(domain.CheckSends(r["a"], []domain.Send{msg("c")}, look)), "not held")
	assert.True(t, refused(domain.CheckSends(r["a"], []domain.Send{msg("nobody")}, look)), "no such actor")
	assert.True(t, refused(domain.CheckSends(r["p"], []domain.Send{domain.TerminateSend("g")}, look)), "a terminate needs the address too")

	// a spawn's address is held in the same commit, and so are its grants
	child := domain.SpawnSend(domain.Agent{ID: "n"}, domain.Message{Kind: domain.KindBoot})
	child.Grant = []domain.Address{domain.PeersAddress("research"), "a"}
	assert.NoError(t, domain.CheckSends(r["p"], []domain.Send{child, msg("n")}, look))
	assert.NoError(t, domain.CheckSends(r["p"], []domain.Send{msg("n"), child}, look), "whatever the order")
	sib := domain.SpawnSend(domain.Agent{ID: "m"}, domain.Message{Kind: domain.KindBoot})
	sib.Grant = []domain.Address{"n"}
	assert.NoError(t, domain.CheckSends(r["p"], []domain.Send{child, sib}, look), "a sibling spawned alongside")

	// a grant of what one does not hold
	steal := msg("p")
	steal.Grant = []domain.Address{"c"}
	assert.True(t, refused(domain.CheckSends(r["a"], []domain.Send{steal}, look)), "a holds no c")
	group := msg("p")
	group.Grant = []domain.Address{domain.PeersAddress("crew")}
	assert.True(t, refused(domain.CheckSends(r["a"], []domain.Send{group}, look)), "a group the sender neither holds nor founds")
	pass := msg("g")
	pass.Grant = []domain.Address{domain.PeersAddress("research")}
	assert.NoError(t, domain.CheckSends(r["a"], []domain.Send{pass}, look), "a member hands its group on")
	session := msg("p")
	session.Grant = []domain.Address{domain.AddressSession}
	assert.True(t, refused(domain.CheckSends(r["a"], []domain.Send{session}, look)))

	// another's outbox: the holder of @session, for a root of its session
	q := r["q"]
	q.Granted = []domain.Address{domain.AddressSession}
	assert.NoError(t, domain.CheckSends(q, []domain.Send{{To: domain.OutsideOf("p"), Type: "reply"}}, look))
	assert.True(t, refused(domain.CheckSends(q, []domain.Send{{To: domain.OutsideOf("a"), Type: "reply"}}, look)), "a root's only")
	assert.True(t, refused(domain.CheckSends(r["p"], []domain.Send{{To: domain.OutsideOf("q"), Type: "reply"}}, look)), "the supervisor's only")
	assert.NoError(t, domain.CheckSends(r["p"], []domain.Send{{To: domain.OutsideOf("p"), Type: "reply"}}, look), "its own, named")
}

func TestCheckSendShape(t *testing.T) {
	bad := []domain.Send{
		{Type: "x"},
		{To: domain.ToOutside},
		{To: "@nonsense", Type: "x"},
		{To: domain.PeersAddress("g"), Type: "x"},
		{To: domain.AddressSession, Type: "x"},
		{To: domain.ToNoOne, Type: "x", Grant: []domain.Address{"a"}},
		{To: domain.ToOutside, Type: "x", Spawn: &domain.ChildSpec{}},
		{To: "a", Type: "boot", Spawn: &domain.ChildSpec{Agent: domain.Agent{ID: "b"}}},
		{To: "a", Type: "x", Grant: []domain.Address{domain.ToOutside}},
	}
	for _, s := range bad {
		assert.True(t, domain.HasCode(domain.CheckSendShape(s), "req.invalid"), "%+v", s)
	}
	assert.NoError(t, domain.CheckSendShape(domain.Send{To: "a", Type: "x", Grant: []domain.Address{"b", domain.PeersAddress("g")}}))
}

func TestTerminates_AChildOrForTheSessionsHolder(t *testing.T) {
	r := addrForest()
	assert.True(t, domain.Terminates(r["p"], r["a"], domain.TerminateSend("a")))
	assert.False(t, domain.Terminates(r["a"], r["p"], domain.TerminateSend("p")), "a child does not close its parent")
	assert.False(t, domain.Terminates(r["a"], r["b"], domain.TerminateSend("b")), "nor a peer")
	assert.False(t, domain.Send{To: "a", Type: string(domain.KindTerminate)}.IsTerminate("a"), "to oneself: a message")
	q := r["q"]
	q.Granted = []domain.Address{domain.AddressSession}
	assert.True(t, domain.Terminates(q, r["g"], domain.TerminateSend("g")), "the supervisor closes any subtree")
}

func TestStatusSend_IsAnEntryForNoParticipant(t *testing.T) {
	s := domain.StatusSend("a", domain.TaskStatus{Text: "busy", By: domain.TaskStatusByAgent})
	assert.Equal(t, domain.ToNoOne, s.To)
	assert.Equal(t, domain.LedgerEventStatus, s.Type)
	assert.JSONEq(t, `{"agent_id":"a","text":"busy","by":"agent"}`, string(s.Body))
	c := domain.StepCommit{AgentID: "a", Out: domain.Step{Send: []domain.Send{{To: domain.ToOutside, Type: "reply"}}}}
	assert.Len(t, c.Sends(), 1, "a commit writes the step's sends and nothing of its own")
}

func TestSendMessage_DefaultsAreTheCommits(t *testing.T) {
	now := time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC)
	from := domain.Agent{ID: "a", SessionID: "s"}
	m := domain.SendMessage(from, 3, 2, 1, domain.Send{To: "p", Type: string(domain.KindTerminate)}, now)
	assert.Equal(t, domain.SendID("a", 3, 2, 1), m.ID)
	assert.Equal(t, "s", m.SessionID)
	assert.Equal(t, "a", m.FromAgent)
	assert.True(t, m.DeliverAt.Equal(now))
	assert.JSONEq(t, `{"reason":"terminated"}`, string(m.Payload))
	later := now.Add(time.Hour)
	m = domain.SendMessage(from, 3, 2, 1, domain.Send{ID: "mine", To: "a", Type: "wake", At: later}, now)
	assert.Equal(t, "mine", m.ID)
	assert.True(t, m.DeliverAt.Equal(later))
	assert.JSONEq(t, `null`, string(m.Payload))
}

func TestStepStaged_PublishedFactsAloneDoNotForce(t *testing.T) {
	assert.False(t, domain.Step{Send: []domain.Send{{To: domain.ToNoOne, Type: "x"}}}.Staged())
	assert.True(t, domain.Step{Send: []domain.Send{{To: domain.ToOutside, Type: "x"}}}.Staged())
	assert.True(t, domain.Step{Labels: map[string]string{"k": "v"}}.Staged())
	assert.True(t, domain.Step{Subscribe: []domain.Binding{{ID: "b"}}}.Staged())
}

func TestDigestOf_TheLastResponsesItem(t *testing.T) {
	d1 := &domain.StepDigest{ContextHash: "one"}
	d2 := &domain.StepDigest{ContextHash: "two"}
	raw, err := json.Marshal([]any{
		map[string]any{"role": "user", "text": "a host line"},
		domain.Item{Type: domain.ItemMessage, Role: domain.RoleAssistant, Arbor: &domain.ItemMeta{Digest: d1}},
		domain.Item{Type: domain.ItemMessage, Role: domain.RoleAssistant, Arbor: &domain.ItemMeta{Digest: d2}},
		domain.Item{Type: domain.ItemFunctionCall, Name: "x"},
	})
	require.NoError(t, err)
	assert.Equal(t, d2, domain.DigestOf(raw))
	assert.Nil(t, domain.DigestOf(json.RawMessage(`[]`)))
	assert.Nil(t, domain.DigestOf(nil))
}
