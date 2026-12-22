package domain_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// What a step commits, in the words of its helpers
// (docs/2026-11-15-report-mutation-triage-kernel-a.md, domain/step.go):
// the notes a step keeps, who a terminate reaches, the sends made out of
// messages, outbox rows, facts and terminates and the views over them back,
// a withdrawal, and the shapes of a commit no store may apply.

func TestAStatesNoteIsReadOnlyFromANoteOfItsType(t *testing.T) {
	state := domain.StateNoteAfter(json.RawMessage(`{"a":1}`), "")
	// a note of another type that happens to name a hash is not the state's
	other := domain.Note{Type: "loop.x", Body: json.RawMessage(`{"sha256":"decoy","before":"decoy0"}`)}
	got, ok := domain.StateChangeOf([]domain.Note{other, state})
	require.True(t, ok)
	assert.Equal(t, domain.StateHash(json.RawMessage(`{"a":1}`)), got.SHA256)
	assert.Equal(t, "", got.Before)
	assert.True(t, got.Changed)
	assert.Equal(t, domain.StateHash(json.RawMessage(`{"a":1}`)), domain.StateHashOf([]domain.Note{other, state}))

	// a state note that names no hash says nothing; one before and after the same is no change
	_, ok = domain.StateChangeOf([]domain.Note{{Type: domain.NoteState, Body: json.RawMessage(`{}`)}})
	assert.False(t, ok)
	same := domain.StateNoteAfter(json.RawMessage(`{"a":1}`), domain.StateHash(json.RawMessage(`{"a":1}`)))
	got, ok = domain.StateChangeOf([]domain.Note{same})
	require.True(t, ok)
	assert.False(t, got.Changed)
	assert.Equal(t, "", domain.StateHashOf(nil))
	assert.Equal(t, "", domain.StateHashOf([]domain.Note{other}))
}

func TestTheLabelsANoteRecordsAreTheOnesItsTypeNames(t *testing.T) {
	labels := domain.LabelsNote(map[string]string{"k": "v"})
	decoy := domain.Note{Type: "loop.x", Body: json.RawMessage(`{"a":"b"}`)}
	assert.Equal(t, map[string]string{"k": "v"}, domain.LabelsOf([]domain.Note{decoy, labels}), "a note of another type is passed over")
	assert.Equal(t, map[string]string{"k": "v"}, domain.LabelsOf([]domain.Note{labels}), "one label is a label")
	assert.Nil(t, domain.LabelsOf([]domain.Note{decoy}))
	assert.Nil(t, domain.LabelsOf([]domain.Note{{Type: domain.NoteLabels, Body: json.RawMessage(`{}`)}}), "a note of none is none")
	assert.Nil(t, domain.LabelsOf([]domain.Note{{Type: domain.NoteLabels, Body: json.RawMessage(`null`)}}))
	assert.Equal(t, map[string]string{"z": "y"}, domain.LabelsOf([]domain.Note{{Type: domain.NoteLabels, Body: json.RawMessage(`{}`)}, domain.LabelsNote(map[string]string{"z": "y"})}),
		"an empty note is passed over for the next")
}

func TestCloningNotes(t *testing.T) {
	assert.Nil(t, domain.CloneNotes(nil))
	assert.NotNil(t, domain.CloneNotes([]domain.Note{}))
	src := []domain.Note{{Type: "t", Body: json.RawMessage(`{"a":1}`)}}
	cp := domain.CloneNotes(src)
	src[0].Body[2] = 'b'
	assert.JSONEq(t, `{"a":1}`, string(cp[0].Body))
}

func TestAddressForms(t *testing.T) {
	_, ok := domain.Address("@root:").RootDefinition()
	assert.False(t, ok, "a root address names a definition")
	def, ok := domain.RootAddress("table").RootDefinition()
	assert.True(t, ok)
	assert.Equal(t, "table", def)
	assert.False(t, domain.Address("").IsActor())
	assert.False(t, domain.Address("@session").IsActor())
	assert.True(t, domain.Address("agent-1").IsActor())
	assert.True(t, domain.ToOutside.IsOutside())
	assert.True(t, domain.OutsideOf("x").IsOutside())
	assert.Equal(t, "x", domain.OutsideOf("x").OutsideActor("me"))
	assert.Equal(t, "me", domain.ToOutside.OutsideActor("me"))
}

func TestWhichSendsAreTerminates(t *testing.T) {
	term := func(to domain.Address) domain.Send { return domain.Send{To: to, Type: string(domain.KindTerminate)} }
	assert.True(t, term("kid").IsTerminate("me"))
	assert.False(t, term("me").IsTerminate("me"), "a terminate to oneself is an ordinary message")
	assert.False(t, term(domain.AddressSession).IsTerminate("me"), "an address that is no actor's")
	assert.False(t, term(domain.ToOutside).IsTerminate("me"))
	assert.False(t, domain.Send{To: "kid", Type: "wake"}.IsTerminate("me"))
	spawn := term("kid")
	spawn.Spawn = &domain.ChildSpec{}
	assert.False(t, spawn.IsTerminate("me"), "a spawn is not a close")

	me := domain.Agent{ID: "me", SessionID: "s"}
	kid := domain.Agent{ID: "kid", SessionID: "s", ParentID: "me"}
	other := domain.Agent{ID: "other", SessionID: "s"}
	assert.True(t, domain.Terminates(me, kid, term("kid")))
	assert.False(t, domain.Terminates(me, other, term("kid")), "the send names kid, not the agent asked about")
	sibling := domain.Agent{ID: "sibling", SessionID: "s", ParentID: "me"}
	assert.False(t, domain.Terminates(me, sibling, term("kid")), "a child of mine, but not the one the send names")
	assert.False(t, domain.Terminates(me, other, term("other")), "other is no child of mine")
}

func TestWhoMayCloseWhom(t *testing.T) {
	me := domain.Agent{ID: "me", SessionID: "s"}
	supervisor := domain.Agent{ID: "rg", SessionID: "s", Granted: []domain.Address{domain.AddressSession}}
	other := domain.Agent{ID: "other", SessionID: "s"}
	elsewhere := domain.Agent{ID: "far", SessionID: "t"}
	assert.False(t, domain.MayTerminate(supervisor, supervisor), "no one closes itself this way, whatever it holds")
	assert.False(t, domain.MayTerminate(me, me))
	assert.True(t, domain.MayTerminate(supervisor, other), "the holder of @session reaches the session")
	assert.False(t, domain.MayTerminate(supervisor, elsewhere), "and no other session")
	assert.False(t, domain.MayTerminate(me, other), "a peer is no child")
	assert.True(t, domain.MayTerminate(me, domain.Agent{ID: "kid", SessionID: "s", ParentID: "me"}))
}

func TestWhatTerminatesItselfIsOnlyATerminateToSelf(t *testing.T) {
	term := func(to string) domain.Send {
		return domain.Send{To: domain.Address(to), Type: string(domain.KindTerminate)}
	}
	assert.True(t, domain.TerminatesItself("me", []domain.Send{{To: "x", Type: "m"}, term("me")}))
	assert.False(t, domain.TerminatesItself("me", []domain.Send{term("kid")}), "a terminate to a child is the child's")
	assert.False(t, domain.TerminatesItself("me", []domain.Send{{To: "me", Type: "wake"}}), "a message to itself is a timer")
	spawn := term("me")
	spawn.Spawn = &domain.ChildSpec{}
	assert.False(t, domain.TerminatesItself("me", []domain.Send{spawn}))
	assert.False(t, domain.TerminatesItself("me", nil))
}

// The sends made of other things are made one for one, and nothing is nil.
func TestSendsMadeOfMessagesOutboxRowsFactsAndTerminates(t *testing.T) {
	at := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	assert.Nil(t, domain.MessageSends(nil))
	assert.Nil(t, domain.OutboxSends(nil))
	assert.Nil(t, domain.EventSends(nil))
	assert.Nil(t, domain.TerminateSends(nil))

	msgs := domain.MessageSends([]domain.Message{{ID: "m1", ToAgent: "a", Kind: "k1", Payload: json.RawMessage(`1`), DeliverAt: at, TraceContext: "tc"}})
	require.Len(t, msgs, 1)
	assert.Equal(t, domain.Send{To: "a", Type: "k1", Body: json.RawMessage(`1`), At: at, ID: "m1", Trace: "tc"}, msgs[0])
	msgs = domain.MessageSends([]domain.Message{{ToAgent: "a", Kind: "k1"}, {ToAgent: "b", Kind: "k2"}})
	require.Len(t, msgs, 2)
	assert.Equal(t, domain.Address("b"), msgs[1].To)

	rows := domain.OutboxSends([]domain.OutboxEvent{{Kind: "reply", Payload: json.RawMessage(`{"a":1}`), For: domain.ForRole("gm")}, {AgentID: "other", Kind: "say"}})
	require.Len(t, rows, 2)
	assert.Equal(t, domain.ToOutside, rows[0].To)
	assert.Equal(t, "reply", rows[0].Type)
	assert.Equal(t, domain.ForRole("gm"), rows[0].For)
	assert.Equal(t, domain.OutsideOf("other"), rows[1].To, "a root's, written by the supervisor")
	assert.Len(t, domain.OutboxSends([]domain.OutboxEvent{{Kind: "reply"}}), 1)

	facts := domain.EventSends([]domain.LedgerEventInput{{Kind: "joined", Payload: json.RawMessage(`{}`)}})
	require.Len(t, facts, 1)
	assert.Equal(t, domain.Send{To: domain.ToNoOne, Type: "joined", Body: json.RawMessage(`{}`)}, facts[0])
	assert.Len(t, domain.EventSends([]domain.LedgerEventInput{{Kind: "a"}, {Kind: "b"}, {Kind: "c"}}), 3)

	terms := domain.TerminateSends([]string{"kid1", "kid2"})
	require.Len(t, terms, 2)
	assert.Equal(t, domain.Address("kid2"), terms[1].To)
	assert.Equal(t, string(domain.KindTerminate), terms[1].Type)
	assert.Len(t, domain.TerminateSends([]string{"kid1"}), 1)
}

func TestASpawnsFirstMessageIsABootUnlessItSaysOtherwise(t *testing.T) {
	child := domain.Agent{ID: "kid"}
	boot := domain.SpawnSend(child, domain.Message{ID: "x"})
	assert.Equal(t, string(domain.KindBoot), boot.Type)
	assert.Equal(t, domain.Address("kid"), boot.To)
	assert.Equal(t, domain.SpawnMessageID("kid"), boot.ID)
	require.NotNil(t, boot.Spawn)
	custom := domain.SpawnSend(child, domain.Message{Kind: "wake"})
	assert.Equal(t, "wake", custom.Type)
}

// The views over a list of sends pick out each kind of send, in order.
func TestTheViewsOverAListOfSends(t *testing.T) {
	spawn := domain.Send{To: "kid", Type: "boot", Spawn: &domain.ChildSpec{Agent: domain.Agent{ID: "kid"}}}
	sends := []domain.Send{
		{To: "a", Type: "k1", Body: json.RawMessage(`1`), ID: "m1"},
		spawn,
		{To: domain.ToOutside, Type: "reply", Body: json.RawMessage(`2`), For: domain.ForRole("gm")},
		{To: domain.ToNoOne, Type: "fact", Body: json.RawMessage(`3`)},
		{To: "c", Type: "k2", ID: "m2"},
		{To: domain.OutsideOf("r"), Type: "say"},
		{To: "kid2", Type: string(domain.KindTerminate)},
		{To: "me", Type: string(domain.KindTerminate)},
	}
	msgs := domain.SentMessages(sends)
	require.Len(t, msgs, 4, "a, c and the two terminates: not the spawn, the outside, the fact")
	assert.Equal(t, "a", msgs[0].ToAgent)
	assert.Equal(t, "c", msgs[1].ToAgent)
	assert.Equal(t, "kid2", msgs[2].ToAgent)

	assert.Equal(t, []domain.Send{spawn}, domain.SentSpawns(sends))

	out := domain.SentOutbox(sends)
	require.Len(t, out, 2)
	assert.Equal(t, "", out[0].AgentID, "the sender's own")
	assert.Equal(t, "reply", out[0].Kind)
	assert.Equal(t, domain.ForRole("gm"), out[0].For)
	assert.Equal(t, "r", out[1].AgentID)

	events := domain.SentEvents(sends)
	require.Len(t, events, 1)
	assert.Equal(t, "fact", events[0].Kind)

	assert.Equal(t, []string{"kid2"}, domain.SentTerminates("me", sends), "a terminate to oneself is not a close")
	assert.Nil(t, domain.SentTerminates("me", nil))
}

func TestAWithdrawalIsRefusedForWhatIsNotTheActorsAndEmptyForWhatIsGone(t *testing.T) {
	mine := domain.Message{ID: "m", FromAgent: "me", ToAgent: "me"}
	ok, err := domain.CheckWithdrawal("me", mine)
	require.NoError(t, err)
	assert.True(t, ok)
	done := time.Now()
	consumed := mine
	consumed.ProcessedAt = &done
	ok, err = domain.CheckWithdrawal("me", consumed)
	require.NoError(t, err, "nothing left to withdraw is no error")
	assert.False(t, ok)
	_, err = domain.CheckWithdrawal("me", domain.Message{ID: "m", FromAgent: "you", ToAgent: "me"})
	assert.True(t, domain.HasCode(err, domain.CodeNotWithdrawable))
	_, err = domain.CheckWithdrawal("me", domain.Message{ID: "m", FromAgent: "me", ToAgent: "you"})
	assert.True(t, domain.HasCode(err, domain.CodeNotWithdrawable))
}

func TestAWithdrawalNamesEachMessageOnce(t *testing.T) {
	assert.Nil(t, domain.WithdrawIDs(nil))
	assert.Nil(t, domain.WithdrawIDs([]string{}))
	assert.Equal(t, []string{"a", "b", "c"}, domain.WithdrawIDs([]string{"a", "b", "a", "c", "b"}), "in the order named, once")
}

// The shape of a commit is checked whole, however late in its lists the
// fault is.
func TestACommitIsCheckedWholeBeforeAStoreReadsAnything(t *testing.T) {
	good := domain.Binding{ID: "b1", Session: "s", Source: domain.BindingSource{Kind: domain.BindActor, Actor: "x"}, Target: domain.BindingTarget{Actor: "me"}}
	bad := domain.Binding{ID: "", Session: "s", Source: domain.BindingSource{Kind: domain.BindActor, Actor: "x"}, Target: domain.BindingTarget{Actor: "me"}}
	message := domain.Send{To: "friend", Type: "m"}
	spawnWith := func(bs ...domain.Binding) domain.Send {
		return domain.Send{To: "kid", Type: "boot", Spawn: &domain.ChildSpec{Agent: domain.Agent{ID: "kid"}, Bindings: bs}}
	}
	commit := func(sends []domain.Send, subs ...domain.Binding) domain.StepCommit {
		return domain.StepCommit{AgentID: "me", Out: domain.Step{Send: sends, Subscribe: subs}}
	}
	require.NoError(t, domain.CheckCommitShape(commit([]domain.Send{message, spawnWith(good)}, good)))

	for name, c := range map[string]domain.StepCommit{
		"an invalid binding of the first spawn":             commit([]domain.Send{spawnWith(bad)}),
		"an invalid binding of a spawn after a message":     commit([]domain.Send{message, spawnWith(bad)}),
		"an invalid second binding of a spawn":              commit([]domain.Send{spawnWith(good, bad)}),
		"a spawn whose binding to its parent has no parent": {Out: domain.Step{Send: []domain.Send{spawnWith()}}},
		"an invalid subscription":                           commit(nil, bad),
		"an invalid second subscription":                    commit(nil, good, bad),
		"an invalid subscription after a good spawn":        commit([]domain.Send{spawnWith(good)}, bad),
		"a withdrawal that names no message":                {AgentID: "me", Out: domain.Step{Withdraw: []string{"a", ""}}},
		"two ends of the session":                           commit([]domain.Send{domain.EndSessionSend("done"), domain.EndSessionSend("done")}),
		"a send to a child before the send that spawns it":  commit([]domain.Send{{To: "kid", Type: "m"}, spawnWith()}),
		"a send that needs an addressee":                    commit([]domain.Send{{Type: "m"}}),
	} {
		err := domain.CheckCommitShape(c)
		require.Error(t, err, name)
		assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%s: %v", name, err)
	}
}

func TestASendToAChildBeforeItsSpawnIsRefusedAndAfterIsNot(t *testing.T) {
	spawn := domain.Send{To: "kid", Type: "boot", Spawn: &domain.ChildSpec{Agent: domain.Agent{ID: "kid"}}}
	assert.NoError(t, domain.CheckSpawnOrder([]domain.Send{spawn, {To: "kid", Type: "m"}}))
	assert.NoError(t, domain.CheckSpawnOrder([]domain.Send{{To: "other", Type: "m"}, spawn}))
	err := domain.CheckSpawnOrder([]domain.Send{{To: "other", Type: "m"}, {To: "kid", Type: "m"}, spawn})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "send 1 to kid comes before send 2")
}

// The words a refused send is refused in.
func TestARefusedSendSaysWhatIsWrongWithIt(t *testing.T) {
	refused := func(s domain.Send) string {
		t.Helper()
		err := domain.CheckSendShape(s)
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
		return err.Error()
	}
	child := &domain.ChildSpec{Agent: domain.Agent{ID: "kid"}}
	term := string(domain.KindTerminate)

	assert.Contains(t, refused(domain.Send{Type: "m"}), "needs an addressee")
	assert.Contains(t, refused(domain.Send{To: "a"}), "needs a type")
	assert.Contains(t, refused(domain.Send{To: "a", Type: string(domain.KindUndeliverable)}), "the kernel's")

	end := domain.AddressEndSession
	assert.Contains(t, refused(domain.Send{To: end, Type: "m"}), "terminate and nothing else")
	assert.Contains(t, refused(domain.Send{To: end, Type: term, Spawn: child}), "terminate and nothing else")
	assert.Contains(t, refused(domain.Send{To: end, Type: term, Grant: []domain.Address{"x"}}), "terminate and nothing else")
	assert.Contains(t, refused(domain.Send{To: end, Type: term, For: domain.ForRole("gm")}), "terminate and nothing else")
	assert.NoError(t, domain.CheckSendShape(domain.EndSessionSend("done")))

	assert.Contains(t, refused(domain.Send{To: domain.AddressSession, Type: "m"}), "held, not sent to")
	assert.Contains(t, refused(domain.Send{To: domain.RootAddress("table"), Type: "m"}), "a definition, not an addressee")
	assert.Contains(t, refused(domain.Send{To: domain.PeersAddress("crew"), Type: "m"}), "a group, not an addressee")
	assert.Contains(t, refused(domain.Send{To: "@elsewhere", Type: "m"}), "is not an address")
	assert.Contains(t, refused(domain.Send{To: domain.ToOutside, Type: "m", Spawn: child}), "a spawn or a grant goes to an actor")
	assert.Contains(t, refused(domain.Send{To: domain.ToOutside, Type: "m", Grant: []domain.Address{"x"}}), "a spawn or a grant goes to an actor")
	assert.Contains(t, refused(domain.Send{To: "other", Type: "boot", Spawn: child}), "the spawn's row is kid, the send's addressee other")
	assert.Contains(t, refused(domain.Send{To: "a", Type: "m", For: "everyone"}), "is not an audience")
	assert.Contains(t, refused(domain.Send{To: "a", Type: "m", For: domain.ForRole("gm")}), "an audience is an outbox entry's")
}

func TestASpawnWhoseRowNamesNoIdIsTheSendsAddressee(t *testing.T) {
	assert.NoError(t, domain.CheckSendShape(domain.Send{To: "kid", Type: "boot", Spawn: &domain.ChildSpec{}}), "the id is the addressee's, filled in")
	assert.NoError(t, domain.CheckSendShape(domain.Send{To: "kid", Type: "boot", Spawn: &domain.ChildSpec{Agent: domain.Agent{ID: "kid"}}}))
}

func TestAnAddressOneCannotHandOnIsRefusedWhoeverItIs(t *testing.T) {
	for _, g := range []domain.Address{"", domain.ToOutside, domain.ToNoOne, domain.OutsideOf("x"), domain.RootAddress("table")} {
		err := domain.CheckSendShape(domain.Send{To: "kid", Type: "m", Grant: []domain.Address{"fine", g}})
		require.Error(t, err, "grant %q", g)
		assert.Contains(t, err.Error(), "not an address one can hand on", "grant %q", g)
	}
	assert.NoError(t, domain.CheckSendShape(domain.Send{To: "kid", Type: "m", Grant: []domain.Address{"fine", domain.PeersAddress("crew"), domain.AddressSession}}))
}
