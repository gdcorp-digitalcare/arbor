package coordtest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Bindings (docs/2026-10-04-design-kernel.md §5): a binding watches an outbox,
// matches by type, and pushes each match to a target. Every store matches
// a write's new entries inside the write and delivers them to an actor as
// one inbox message per (binding, entry), or leaves them for a stream.
// The suite pins the outcome, not the method.

var bindingScenarios = map[string]func(*testing.T, BindingsStore){
	"IdsOrderByteByByte":                            testIdsOrderByteByByte,
	"BindingDeliversEachEntryOnceInOrder":           testBindingDelivers,
	"BindingMatchesByTypeAndWhatTheSourceHeard":     testBindingTypes,
	"BindingWithDescendants":                        testBindingDescendants,
	"BindingSpawnCarriesTheReport":                  testBindingSpawn,
	"BindingDefinitionPicksUpALaterInstance":        testBindingDefinition,
	"BindingForestLeavesTheTargetOut":               testBindingForest,
	"BindingSubscribeStartNowOrHistory":             testBindingSubscribe,
	"BindingRefusals":                               testBindingRefusals,
	"BindingSubscribeToAChildOfTheSameStep":         testBindingSubscribeSameStep,
	"BindingSessionFactsReachABoundRoot":            testBindingSessionFacts,
	"BindingRacingCommitsDeliverExactlyOnce":        testBindingRacing,
	"BindingFencedOrRefusedCommitDeliversNothing":   testBindingFenced,
	"BindingClosedTargetHearsNothing":               testBindingClosedTarget,
	"StreamBacklogAndFor":                           testStreamBacklog,
	"StreamBacklogRefusesEverySessionDelivered":     testStreamBacklogRefusesEverySessionDelivered,
	"StreamNoneNeverReachesAListener":               testStreamForNone,
	"StreamRowsAfterAPositionAndTheirPrev":          testStreamRowsAfter,
	"StreamPrevWhereTwoBindingsShareAnActor":        testStreamPrevTwoBindings,
	"StreamPrevIsTheDefinitionsOnGeneratedSessions": testStreamPrevGenerated,
	"StreamSkipLeavesABindingsRowsOut":              testStreamSkip,
	"BindingCallsRefuseADoneContext":                testBindingCancelled,
}

// emit commits one step of a: it consumes what is due and sends sends.
func emit(t *testing.T, s turner, a domain.Agent, now time.Time, sends ...domain.Send) {
	t.Helper()
	ctx := context.Background()
	c, ok, err := s.ClaimAgent(ctx, a.ID, nodeA, ttl, now)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true, Send: sends}}, now))
	require.NoError(t, s.ReleaseLease(ctx, a.ID, c.Agent.Epoch))
}

func out(kind, body string) domain.Send {
	return domain.Send{To: domain.ToOutside, Type: kind, Body: raw(body)}
}

func fact(kind, body string) domain.Send {
	return domain.Send{To: domain.ToNoOne, Type: kind, Body: raw(body)}
}

// delivered is what the bindings delivered to a: its unprocessed messages
// that name a binding, in arrival order.
func delivered(t *testing.T, s domain.Inbox, a string, now time.Time) []domain.Message {
	t.Helper()
	due, err := s.PeekDue(context.Background(), a, now)
	require.NoError(t, err)
	var outm []domain.Message
	for _, m := range due {
		if m.Via != nil {
			outm = append(outm, m)
		}
	}
	return outm
}

func deliveryKinds(ms []domain.Message) []string {
	outk := make([]string, 0, len(ms))
	for _, m := range ms {
		outk = append(outk, m.Via.Entry+":"+string(m.Kind))
	}
	return outk
}

func bindingByID(t *testing.T, s domain.Bindings, session, id string) domain.Binding {
	t.Helper()
	bs, err := s.ListBindings(context.Background(), session)
	require.NoError(t, err)
	for _, b := range bs {
		if b.ID == id {
			return b
		}
	}
	t.Fatalf("no binding %s in %s", id, session)
	return domain.Binding{}
}

// tapForest is a forest whose root two is bound to one's outbox (types),
// and a binding to the session's facts for one.
func tapForest(t *testing.T, s domain.Sessions, sessionID string, b domain.Binding) forest {
	t.Helper()
	f := newForest(sessionID)
	b.Session = sessionID
	if b.Source.Actor == "" && b.Source.Kind == domain.BindActor {
		b.Source.Actor = f.one.ID
	}
	if b.Target.Actor == "" && b.Target.Stream == "" {
		b.Target.Actor = f.two.ID
	}
	require.NoError(t, s.CreateSession(context.Background(), f.session, []domain.Agent{f.one, f.two},
		[]domain.Message{boot(f, f.one), boot(f, f.two)}, []domain.Binding{b}))
	return f
}

func testBindingDelivers(t *testing.T, s BindingsStore) {
	ctx := context.Background()
	bid := id("bind")
	f := tapForest(t, s, s1ID, domain.Binding{ID: bid, Source: domain.BindingSource{Kind: domain.BindActor}, Types: []string{"reply"}, Made: domain.MadeByDefinition})
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	assert.Empty(t, delivered(t, s, two.ID, T0()), "a boot is no entry")

	work := watchWork(t, s)
	t1 := T0().Add(time.Second)
	emit(t, s, one, t1, out("reply", `{"text":"a"}`), out("status", `{}`), domain.Send{To: domain.ToOutside, Type: "reply", Body: raw(`{"text":"b"}`), Trace: "00-aa-bb-01"})
	assert.True(t, agentIDs(collect(t, work, 1))[two.ID], "the target is woken")

	got := delivered(t, s, two.ID, t1)
	require.Equal(t, []string{"outbox:reply", "outbox:reply"}, deliveryKinds(got), "status is not a bound type; order kept")
	rows, err := s.LedgerSince(ctx, s1ID, 0, 1000)
	require.NoError(t, err)
	var replies []int64
	for _, r := range rows {
		if r.Entry == "outbox" && r.Kind == "reply" {
			replies = append(replies, r.Pos)
		}
	}
	require.Len(t, replies, 2)
	for i, m := range got {
		assert.Equal(t, one.ID, m.FromAgent, "from the source")
		assert.Equal(t, two.ID, m.ToAgent)
		assert.Equal(t, bid, m.Via.Binding, "it names the binding")
		assert.Equal(t, domain.MadeByDefinition, m.Via.Made)
		assert.Equal(t, replies[i], m.Via.Pos, "and the entry")
		assert.Equal(t, domain.DeliveryID(bid, replies[i]), m.ID, "one message per (binding, entry)")
		assert.Equal(t, "care:one:1", m.Via.SourceURN)
		assert.Equal(t, 0, m.Via.Depth)
		assert.True(t, t1.Equal(m.DeliverAt), "dated at the entry")
	}
	assert.JSONEq(t, `{"text":"a"}`, string(got[0].Payload))
	assert.JSONEq(t, `{"text":"b"}`, string(got[1].Payload))
	assert.Equal(t, "00-aa-bb-01", got[1].TraceContext, "the producer's trace rides along")
	assert.Less(t, got[0].Seq, got[1].Seq)
	assert.Equal(t, replies[1], bindingByID(t, s, s1ID, bid).Position, "delivered through the last entry")

	// a delivery is an ordinary message: consumed once, gone
	emit(t, s, two, T0().Add(2*time.Second))
	assert.Empty(t, delivered(t, s, two.ID, T0().Add(2*time.Second)))
	// a later entry is delivered once more, nothing before it again
	emit(t, s, one, T0().Add(3*time.Second), out("reply", `{"text":"c"}`))
	got = delivered(t, s, two.ID, T0().Add(3*time.Second))
	require.Len(t, got, 1)
	assert.JSONEq(t, `{"text":"c"}`, string(got[0].Payload))

	// an exposed root has its stream binding, made with it (one carries the
	// http module); an internal root (two) has none (docs/2026-11-06-design-exposure.md D3)
	bs, err := s.ListBindings(ctx, s1ID)
	require.NoError(t, err)
	var streams []string
	for _, b := range bs {
		if b.IsStream() {
			streams = append(streams, b.Target.Stream)
			assert.Equal(t, domain.StreamBindingID(b.Target.Stream), b.ID)
			assert.Equal(t, domain.BindingSource{Kind: domain.BindActor, Actor: b.Target.Stream, Descendants: true}, b.Source,
				"the root and its subtree (of which the stream hears the exposed actors)")
		}
	}
	assert.ElementsMatch(t, []string{one.ID}, streams)
	_, err = s.ListBindings(ctx, "nope")
	assert.True(t, domain.HasCode(err, "not_found.session"), "%v", err)
}

func testBindingTypes(t *testing.T, s BindingsStore) {
	ctx := context.Background()
	f := tapForest(t, s, s1ID, domain.Binding{ID: id("bind"), Source: domain.BindingSource{Kind: domain.BindActor},
		Types: []string{"reply", domain.LedgerEventPark, domain.TypeHeard}, Made: domain.MadeByDefinition})
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())

	seq, _, err := s.InsertMessage(ctx, userMsg(f, one, "hi", T0()), T0())
	require.NoError(t, err)
	assert.Empty(t, delivered(t, s, two.ID, T0()), "a message to the source is not its entry")
	t1 := T0().Add(time.Second)
	c, _, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, t1)
	require.NoError(t, err)
	heard := domain.Send{To: domain.ToNoOne, Type: domain.TypeHeard, Body: raw(`{"type":"user_msg","body":{"text":"hi"}}`)}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: []int64{seq}, Done: true,
		Send: []domain.Send{heard, out("reply", `{"text":"hello"}`), fact(domain.LedgerEventModelFailure, `{}`), fact(domain.LedgerEventPark, `{"reason":"crash"}`)}}}, t1))
	got := delivered(t, s, two.ID, t1)
	require.Equal(t, []string{"event:heard", "outbox:reply", "event:park"}, deliveryKinds(got),
		"what the source consumed is never matched (it emits what it heard); model_failure is not bound; positions order them")
	assert.JSONEq(t, `{"type":"user_msg","body":{"text":"hi"}}`, string(got[0].Payload))
	assert.JSONEq(t, `{"reason":"crash"}`, string(got[2].Payload))

	// a heard type names the heard message's kind (domain.HeardType): the
	// binding hears the heard entries of that kind alone; plain heard
	// hears them all
	f2 := tapForest(t, s, s2ID, domain.Binding{ID: id("bind"), Source: domain.BindingSource{Kind: domain.BindActor},
		Types: []string{"reply", domain.HeardType(string(domain.KindUserMsg))}, Made: domain.MadeByDefinition})
	one2 := bootAgent(t, s, f2.one, T0())
	bootAgent(t, s, f2.two, T0())
	emit(t, s, one2, t1,
		domain.Send{To: domain.ToNoOne, Type: domain.TypeHeard, Body: raw(`{"type":"client_event","body":{}}`)},
		domain.Send{To: domain.ToNoOne, Type: domain.TypeHeard, Body: raw(`{"type":"user_msg","body":{"text":"hi"}}`)},
		out("reply", `{}`))
	got2 := delivered(t, s, f2.two.ID, t1)
	require.Equal(t, []string{"event:heard", "outbox:reply"}, deliveryKinds(got2), "the heard user_msg and the reply, not the heard client_event")
	assert.JSONEq(t, `{"type":"user_msg","body":{"text":"hi"}}`, string(got2[0].Payload))

	// no types at all: every emitted type
	f3 := tapForest(t, s, s3ID, domain.Binding{ID: id("bind"), Source: domain.BindingSource{Kind: domain.BindActor}, Made: domain.MadeByDefinition})
	one3 := bootAgent(t, s, f3.one, T0())
	bootAgent(t, s, f3.two, T0())
	emit(t, s, one3, t1, out("reply", `{}`), out("status", `{}`), fact("x.y", `{}`))
	assert.Equal(t, []string{"outbox:reply", "outbox:status", "event:x.y"}, deliveryKinds(delivered(t, s, f3.two.ID, t1)))
}

func testBindingDescendants(t *testing.T, s BindingsStore) {
	for _, descendants := range []bool{true, false} {
		t.Run(fmt.Sprint("descendants=", descendants), func(t *testing.T) {
			sid := id("s")
			f := tapForest(t, s, sid, domain.Binding{ID: id("bind"), Source: domain.BindingSource{Kind: domain.BindActor, Descendants: descendants},
				Types: []string{"reply", string(domain.KindChildReport)}, Made: domain.MadeByDefinition})
			one := bootAgent(t, s, f.one, T0())
			two := bootAgent(t, s, f.two, T0())
			child := spawnChild(t, s, f, one, T0())
			grand := spawnChild(t, s, f, child, T0())
			emit(t, s, grand, T0().Add(time.Second), domain.ReportSend(raw(`{"text":"deep"}`)))
			got := delivered(t, s, two.ID, T0().Add(time.Second))
			if !descendants {
				assert.Empty(t, got, "a descendant is not the source")
				return
			}
			require.Len(t, got, 1)
			assert.Equal(t, grand.ID, got[0].FromAgent)
			assert.Equal(t, 2, got[0].Via.Depth)
			assert.Equal(t, "care:researcher:1", got[0].Via.SourceURN)
		})
	}
}

// Spawn makes the child's binding to its parent: the closing report and
// the child_event notices by default, the types the spec names otherwise.
func testBindingSpawn(t *testing.T, s BindingsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	child := spawnChild(t, s, f, one, T0())

	b := bindingByID(t, s, s1ID, domain.SpawnBindingID(child.ID))
	assert.Equal(t, domain.BindingSource{Kind: domain.BindActor, Actor: child.ID}, b.Source)
	assert.Equal(t, domain.BindingTarget{Actor: one.ID}, b.Target)
	assert.Equal(t, domain.DefaultReportTypes(), b.Types)
	assert.Equal(t, domain.MadeBySpawn, b.Made)

	work := watchWork(t, s)
	emit(t, s, child, T0().Add(time.Second), out("progress", `{}`), domain.ReportSend(raw(`{"text":"found it"}`)))
	assert.True(t, agentIDs(collect(t, work, 1))[one.ID], "the parent wakes on its child's report")
	got := delivered(t, s, one.ID, T0().Add(time.Second))
	require.Len(t, got, 1, "progress is not a report type")
	assert.Equal(t, domain.KindChildReport, got[0].Kind)
	assert.Equal(t, child.ID, got[0].FromAgent)
	assert.Equal(t, domain.MadeBySpawn, got[0].Via.Made)
	assert.JSONEq(t, `{"text":"found it"}`, string(got[0].Payload))

	// a spec naming its types
	c, _, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0().Add(2*time.Second))
	require.NoError(t, err)
	kid := domain.Agent{ID: id("child"), SessionID: s1ID, ParentID: one.ID, DefinitionURN: "care:researcher:1", Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: T0().Add(time.Hour), CreatedAt: T0()}
	sp := domain.SpawnSend(kid, domain.Message{ID: id("boot"), SessionID: s1ID, ToAgent: kid.ID, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: T0(), CreatedAt: T0()})
	sp.Spawn.Report = []string{"progress"}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true, Send: []domain.Send{sp}}}, T0().Add(2*time.Second)))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	emit(t, s, kid, T0().Add(3*time.Second), out("progress", `{"pct":50}`), domain.ReportSend(raw(`{}`)))
	got = delivered(t, s, one.ID, T0().Add(3*time.Second))
	require.Len(t, got, 1)
	assert.Equal(t, "progress", string(got[0].Kind))
}

func testBindingDefinition(t *testing.T, s BindingsStore) {
	ctx := context.Background()
	f := tapForest(t, s, s1ID, domain.Binding{ID: id("bind"), Source: domain.BindingSource{Kind: domain.BindDefinition, Definition: "assist"},
		Types: []string{"reply"}, Made: domain.MadeByDefinition})
	bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())

	inst, created, err := s.EnsureRootInstance(ctx, instance(f, "assist", "p2"), T0().Add(time.Second))
	require.NoError(t, err)
	require.True(t, created)
	assert.Equal(t, domain.StreamBindingID(inst.ID), bindingByID(t, s, s1ID, domain.StreamBindingID(inst.ID)).ID, "an exposed instance has its stream")
	internal := instance(f, "assist", "p9")
	internal.Agent.Modules = map[string]json.RawMessage{}
	in, created, err := s.EnsureRootInstance(ctx, internal, T0().Add(time.Second))
	require.NoError(t, err)
	require.True(t, created)
	all, err := s.ListBindings(ctx, s1ID)
	require.NoError(t, err)
	for _, b := range all {
		assert.NotEqual(t, domain.StreamBindingID(in.ID), b.ID, "an internal instance has no stream (docs/2026-11-06-design-exposure.md D3)")
	}
	inst = bootAgent(t, s, inst, T0().Add(time.Second))
	emit(t, s, inst, T0().Add(2*time.Second), out("reply", `{"text":"from p2"}`))
	emit(t, s, f.one, T0().Add(2*time.Second), out("reply", `{"text":"not assist"}`))
	got := delivered(t, s, two.ID, T0().Add(2*time.Second))
	require.Len(t, got, 1, "an instance opened after the binding is matched by its definition")
	assert.Equal(t, inst.ID, got[0].FromAgent)
}

func testBindingForest(t *testing.T, s BindingsStore) {
	f := newForest(s1ID)
	b := domain.Binding{ID: id("bind"), Session: s1ID, Source: domain.BindingSource{Kind: domain.BindForest, Actor: f.two.ID, Descendants: true},
		Types: []string{"reply", string(domain.KindChildReport)}, Target: domain.BindingTarget{Actor: f.two.ID}, Made: domain.MadeByDefinition}
	require.NoError(t, s.CreateSession(context.Background(), f.session, []domain.Agent{f.one, f.two},
		[]domain.Message{boot(f, f.one), boot(f, f.two)}, []domain.Binding{b}))
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	mine := spawnChild(t, s, f, two, T0())
	theirs := spawnChild(t, s, f, one, T0())
	emit(t, s, mine, T0().Add(time.Second), domain.ReportSend(raw(`{}`)))
	emit(t, s, theirs, T0().Add(time.Second), domain.ReportSend(raw(`{}`)))
	emit(t, s, one, T0().Add(2*time.Second), out("reply", `{}`))
	var from []string
	for _, m := range delivered(t, s, two.ID, T0().Add(2*time.Second)) {
		if m.Via.Binding == b.ID {
			from = append(from, m.FromAgent)
		}
	}
	assert.Equal(t, []string{theirs.ID, one.ID}, from, "every other tree; never the target's own")
}

// A behavior's subscription (Step.Subscribe): StartNow begins at the
// current position; without it the source's history is delivered at once.
func testBindingSubscribe(t *testing.T, s BindingsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	child := spawnChild(t, s, f, one, T0())
	emit(t, s, child, T0().Add(time.Second), out("note", `{"n":1}`), out("note", `{"n":2}`))

	subscribe := func(b domain.Binding, now time.Time) error {
		c, _, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, now)
		require.NoError(t, err)
		err = s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true, Subscribe: []domain.Binding{b}}}, now)
		require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
		return err
	}
	src := domain.BindingSource{Kind: domain.BindActor, Actor: child.ID}
	now := domain.Binding{ID: id("bind"), Session: s1ID, Source: src, Types: []string{"note"}, Target: domain.BindingTarget{Actor: one.ID}, Made: domain.MadeByBehavior, StartNow: true}
	require.NoError(t, subscribe(now, T0().Add(2*time.Second)))
	b := bindingByID(t, s, s1ID, now.ID)
	assert.Greater(t, b.Position, int64(0), "StartNow begins at the current position")
	assert.False(t, b.StartNow, "a creation-time instruction, not stored")
	assert.Equal(t, domain.MadeByBehavior, b.Made)

	hist := domain.Binding{ID: id("bind"), Session: s1ID, Source: src, Types: []string{"note"}, Target: domain.BindingTarget{Actor: one.ID}, Made: domain.MadeByBehavior}
	require.NoError(t, subscribe(hist, T0().Add(3*time.Second)))
	byBinding := func() map[string][]string {
		m := map[string][]string{}
		for _, d := range delivered(t, s, one.ID, T0().Add(5*time.Second)) {
			var c bytes.Buffer
			require.NoError(t, json.Compact(&c, d.Payload))
			m[d.Via.Binding] = append(m[d.Via.Binding], c.String())
		}
		return m
	}
	got := byBinding()
	assert.Empty(t, got[now.ID], "no history for StartNow")
	assert.Equal(t, []string{`{"n":1}`, `{"n":2}`}, got[hist.ID], "the history, in order, at creation")

	emit(t, s, child, T0().Add(4*time.Second), out("note", `{"n":3}`))
	got = byBinding()
	assert.Equal(t, []string{`{"n":3}`}, got[now.ID])
	assert.Equal(t, []string{`{"n":1}`, `{"n":2}`, `{"n":3}`}, got[hist.ID])
}

func testBindingRefusals(t *testing.T, s BindingsStore) {
	ctx := context.Background()
	other := createForest(t, s, s0ID)
	work := watchWork(t, s)

	f := newForest(s1ID)
	roots := []domain.Agent{f.one, f.two}
	boots := []domain.Message{boot(f, f.one), boot(f, f.two)}
	bind := func(src, target string) domain.Binding {
		return domain.Binding{ID: id("bind"), Session: s1ID, Source: domain.BindingSource{Kind: domain.BindActor, Actor: src}, Types: []string{"reply"},
			Target: domain.BindingTarget{Actor: target}, Made: domain.MadeByDefinition}
	}
	nothing := func(err error, code string) {
		t.Helper()
		assert.True(t, domain.HasCode(err, code), "%v", err)
		_, err = s.GetSession(ctx, s1ID)
		assert.True(t, domain.HasCode(err, "not_found.session"), "nothing created: %v", err)
		assertQuiet(t, s, work)
	}
	nothing(s.CreateSession(ctx, f.session, roots, boots, []domain.Binding{bind("nope", f.two.ID)}), "not_found.agent")
	nothing(s.CreateSession(ctx, f.session, roots, boots, []domain.Binding{bind(f.one.ID, "nope")}), "not_found.agent")
	nothing(s.CreateSession(ctx, f.session, roots, boots, []domain.Binding{bind(other.one.ID, f.two.ID)}), "not_found.agent")
	nothing(s.CreateSession(ctx, f.session, roots, boots, []domain.Binding{bind(f.one.ID, f.two.ID), bind(f.one.ID, other.two.ID)}), "not_found.agent")
	nothing(s.CreateSession(ctx, f.session, roots, boots, []domain.Binding{{ID: id("bind"), Session: s1ID, Source: domain.BindingSource{Kind: "nope"}, Target: domain.BindingTarget{Actor: f.two.ID}}}), "req.invalid")
	dup := bind(f.one.ID, f.two.ID)
	nothing(s.CreateSession(ctx, f.session, roots, boots, []domain.Binding{dup, dup}), domain.CodeDuplicate)
	require.NoError(t, s.CreateSession(ctx, f.session, roots, boots, []domain.Binding{dup}))
	collect(t, work, 2)

	// a behavior binds only itself, and only to a source it holds
	one := bootAgent(t, s, f.one, T0())
	child := spawnChild(t, s, f, one, T0())
	refuse := func(b domain.Binding, code string) {
		t.Helper()
		c, ok, err := s.ClaimAgent(ctx, child.ID, nodeA, ttl, T0())
		require.NoError(t, err)
		require.True(t, ok)
		err = s.CommitStep(ctx, domain.StepCommit{AgentID: child.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true, Subscribe: []domain.Binding{b}}}, T0())
		assert.True(t, domain.HasCode(err, code), "%v", err)
		require.NoError(t, s.ReleaseLease(ctx, child.ID, c.Agent.Epoch))
		bs, err := s.ListBindings(ctx, s1ID)
		require.NoError(t, err)
		for _, x := range bs {
			assert.NotEqual(t, b.ID, x.ID, "a refused commit binds nothing")
		}
	}
	refuse(domain.Binding{ID: id("bind"), Session: s1ID, Source: domain.BindingSource{Kind: domain.BindActor, Actor: f.two.ID}, Target: domain.BindingTarget{Actor: child.ID}, Made: domain.MadeByBehavior}, domain.CodeNotAddressable)
	refuse(domain.Binding{ID: id("bind"), Session: s1ID, Source: domain.BindingSource{Kind: domain.BindForest, Actor: f.one.ID}, Target: domain.BindingTarget{Actor: child.ID}, Made: domain.MadeByBehavior}, domain.CodeNotAddressable)
	refuse(domain.Binding{ID: id("bind"), Session: s1ID, Source: domain.BindingSource{Kind: domain.BindActor, Actor: one.ID}, Target: domain.BindingTarget{Actor: f.two.ID}, Made: domain.MadeByBehavior}, "req.invalid")
	// its parent it holds
	c, _, err := s.ClaimAgent(ctx, child.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: child.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true,
		Subscribe: []domain.Binding{{ID: id("bind"), Session: s1ID, Source: domain.BindingSource{Kind: domain.BindActor, Actor: one.ID}, Types: []string{"reply"}, Target: domain.BindingTarget{Actor: child.ID}, Made: domain.MadeByBehavior, StartNow: true}}}}, T0()))
}

// The session's own facts (no actor) are a source: a root the definition
// bound to them hears who joins and who leaves; the creator's joining at
// creation is history it does not hear.
func testBindingSessionFacts(t *testing.T, s BindingsStore) {
	ctx := context.Background()
	f := newForest(s1ID)
	f.session.Participants = []domain.Participant{{ID: "p1", Role: "customer", Subject: domain.SessionTokenSubject(s1ID), Audience: domain.AudienceAnonymous, JoinedAt: T0()}}
	b := domain.Binding{ID: id("bind"), Session: s1ID, Source: domain.BindingSource{Kind: domain.BindSession}, Types: domain.SessionFactTypes(),
		Target: domain.BindingTarget{Actor: f.one.ID}, Made: domain.MadeByDefinition, StartNow: true}
	require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, []domain.Message{boot(f, f.one), boot(f, f.two)}, []domain.Binding{b}))
	one := bootAgent(t, s, f.one, T0())
	assert.Empty(t, delivered(t, s, one.ID, T0()), "the creator's join is history")

	work := watchWork(t, s)
	p, err := s.JoinParticipant(ctx, s1ID, staff("s-1", T0().Add(time.Second)), 0)
	require.NoError(t, err)
	assert.True(t, agentIDs(collect(t, work, 1))[one.ID])
	_, err = s.IdentifyParticipant(ctx, s1ID, "p1", "cust-2", domain.AudienceCustomer, nil, T0().Add(2*time.Second))
	require.NoError(t, err)
	_, err = s.LeaveParticipant(ctx, s1ID, p.ID, T0().Add(3*time.Second))
	require.NoError(t, err)
	got := delivered(t, s, one.ID, T0().Add(3*time.Second))
	require.Equal(t, []string{"event:participant_joined", "event:participant_identified", "event:participant_left"}, deliveryKinds(got))
	assert.Equal(t, "", got[0].FromAgent, "a session fact has no actor")
	var ev domain.ParticipantEventPayload
	require.NoError(t, json.Unmarshal(got[0].Payload, &ev))
	assert.Equal(t, p.ID, ev.Participant)
	assert.Equal(t, "staff", ev.Role)
	assert.Empty(t, delivered(t, s, f.two.ID, T0().Add(3*time.Second)), "an unbound root hears nothing")

	// a binding over one type only
	f2 := newForest(s2ID)
	only := domain.Binding{ID: id("bind"), Session: s2ID, Source: domain.BindingSource{Kind: domain.BindSession}, Types: []string{domain.LedgerEventParticipantLeft},
		Target: domain.BindingTarget{Actor: f2.one.ID}, Made: domain.MadeByDefinition, StartNow: true}
	require.NoError(t, s.CreateSession(ctx, f2.session, []domain.Agent{f2.one, f2.two}, []domain.Message{boot(f2, f2.one), boot(f2, f2.two)}, []domain.Binding{only}))
	_, err = s.JoinParticipant(ctx, s2ID, staff("s-2", T0()), 0)
	require.NoError(t, err)
	assert.Empty(t, delivered(t, s, f2.one.ID, T0()))

	// a binding over the roles a root admits (field report 2026-10-28,
	// finding 9): a join in another role is not delivered, one in a role it
	// names is; the roles round-trip through the store
	f3 := newForest(s3ID)
	roles := domain.Binding{ID: id("bind"), Session: s3ID, Source: domain.BindingSource{Kind: domain.BindSession, Roles: []string{"customer"}},
		Types: domain.SessionFactTypes(), Target: domain.BindingTarget{Actor: f3.one.ID}, Made: domain.MadeByDefinition, StartNow: true}
	staffRole := domain.Binding{ID: id("bind"), Session: s3ID, Source: domain.BindingSource{Kind: domain.BindSession, Roles: []string{"staff"}},
		Types: domain.SessionFactTypes(), Target: domain.BindingTarget{Actor: f3.two.ID}, Made: domain.MadeByDefinition, StartNow: true}
	require.NoError(t, s.CreateSession(ctx, f3.session, []domain.Agent{f3.one, f3.two}, []domain.Message{boot(f3, f3.one), boot(f3, f3.two)}, []domain.Binding{roles, staffRole}))
	listed, err := s.ListBindings(ctx, s3ID)
	require.NoError(t, err)
	byID := map[string][]string{}
	for _, b := range listed {
		byID[b.ID] = b.Source.Roles
	}
	assert.Equal(t, []string{"customer"}, byID[roles.ID])
	assert.Equal(t, []string{"staff"}, byID[staffRole.ID])
	_, err = s.JoinParticipant(ctx, s3ID, staff("s-3", T0()), 0)
	require.NoError(t, err)
	assert.Empty(t, delivered(t, s, f3.one.ID, T0()), "a staff member's join does not reach a root bound to customer facts")
	assert.Equal(t, []string{"event:participant_joined"}, deliveryKinds(delivered(t, s, f3.two.ID, T0())), "it reaches the root bound to staff facts")
}

// Two sources commit at once, many times: the target gets exactly one
// message per entry, and each source's entries in its order.
func testBindingRacing(t *testing.T, s BindingsStore) {
	ctx := context.Background()
	f := newForest(s1ID)
	b := domain.Binding{ID: id("bind"), Session: s1ID, Source: domain.BindingSource{Kind: domain.BindForest, Actor: f.two.ID, Descendants: true},
		Types: []string{"n"}, Target: domain.BindingTarget{Actor: f.two.ID}, Made: domain.MadeByDefinition}
	require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, []domain.Message{boot(f, f.one), boot(f, f.two)}, []domain.Binding{b}))
	one := bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	a := spawnChild(t, s, f, one, T0())
	c := spawnChild(t, s, f, one, T0())
	const n = 8
	var wg sync.WaitGroup
	for _, src := range []domain.Agent{a, c} {
		wg.Add(1)
		go func(src domain.Agent) {
			defer wg.Done()
			cl, ok, err := s.ClaimAgent(ctx, src.ID, nodeA, ttl, T0())
			if !assert.NoError(t, err) || !assert.True(t, ok) {
				return
			}
			for i := 1; i <= n; i++ {
				var err error
				for range 5 { // a store may ask for a retry under contention
					err = s.CommitStep(ctx, domain.StepCommit{AgentID: src.ID, Epoch: cl.Agent.Epoch, Step: i, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqsIf(i == 1, cl.Due), Done: i == n,
						Send: []domain.Send{out("n", fmt.Sprintf(`{"i":%d}`, i))}}}, T0())
					if !domain.HasCode(err, domain.CodeStoreRetry) {
						break
					}
				}
				assert.NoError(t, err)
			}
		}(src)
	}
	wg.Wait()
	got := delivered(t, s, f.two.ID, T0())
	require.Len(t, got, 2*n, "one per entry")
	seen := map[string]bool{}
	last := map[string]int{}
	for _, m := range got {
		assert.False(t, seen[m.ID], "never twice")
		seen[m.ID] = true
		var body struct{ I int }
		require.NoError(t, json.Unmarshal(m.Payload, &body))
		assert.Equal(t, last[m.FromAgent]+1, body.I, "per source, in order")
		last[m.FromAgent] = body.I
	}
}

func seqsIf(ok bool, ms []domain.Message) []int64 {
	if !ok {
		return nil
	}
	return seqs(ms)
}

// A commit the store refuses (fenced, or breaking the address rule)
// delivers nothing: matching is part of the commit.
func testBindingFenced(t *testing.T, s BindingsStore) {
	ctx := context.Background()
	f := tapForest(t, s, s1ID, domain.Binding{ID: id("bind"), Source: domain.BindingSource{Kind: domain.BindActor}, Types: []string{"reply"}, Made: domain.MadeByDefinition})
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	cA, _, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	_, ok, err := s.ClaimAgent(ctx, one.ID, nodeB, ttl, T0().Add(ttl))
	require.NoError(t, err)
	require.True(t, ok)
	err = s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: cA.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Done: true, Send: []domain.Send{out("reply", `{}`)}}}, T0().Add(ttl))
	assert.True(t, domain.HasCode(err, domain.CodeStaleEpoch), "%v", err)
	assert.Empty(t, delivered(t, s, two.ID, T0().Add(ttl)), "a fenced commit delivers nothing")

	cB := claims0(t, s, one.ID)
	err = s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: cB.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Done: true, Send: []domain.Send{out("reply", `{}`), {To: domain.Address(f.two.ID + "-nobody"), Type: "x"}}}}, T0().Add(ttl))
	assert.True(t, domain.HasCode(err, domain.CodeNotAddressable), "%v", err)
	assert.Empty(t, delivered(t, s, two.ID, T0().Add(ttl)), "a refused commit delivers nothing")
	// the retried commit delivers once
	for range 2 {
		err = s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: cB.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Done: true, Send: []domain.Send{out("reply", `{}`)}}}, T0().Add(ttl))
	}
	assert.True(t, domain.HasCode(err, domain.CodeTurnFinal), "the second try is refused: %v", err)
	assert.Len(t, delivered(t, s, two.ID, T0().Add(ttl)), 1)
}

func testBindingClosedTarget(t *testing.T, s BindingsStore) {
	ctx := context.Background()
	f := tapForest(t, s, s1ID, domain.Binding{ID: id("bind"), Source: domain.BindingSource{Kind: domain.BindActor}, Types: []string{"reply"}, Made: domain.MadeByDefinition})
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	_, err := s.KillSubtree(ctx, two.ID, T0())
	require.NoError(t, err)
	emit(t, s, one, T0().Add(time.Second), out("reply", `{}`))
	rows, err := s.LedgerSince(ctx, s1ID, 0, 1000)
	require.NoError(t, err)
	for _, r := range rows {
		if r.Entry == "message" {
			assert.False(t, r.ToAgent == two.ID && r.Kind == "reply", "nothing reaches a closed target")
		}
	}
}

// A backlog read of every session with the delivered rows included is not a
// query the model has: every store refuses it (StreamQuery.Check), and the
// shapes the model has still answer.
func testStreamBacklogRefusesEverySessionDelivered(t *testing.T, s BindingsStore) {
	ctx := context.Background()
	createForest(t, s, s1ID)

	_, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: "", Delivered: true})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "code %q", domain.CodeOf(err))
	de := domain.As(err)
	require.NotNil(t, de)
	require.Len(t, de.Details, 1)
	assert.Equal(t, "session", de.Details[0].Field)

	_, err = s.StreamBacklog(ctx, domain.StreamQuery{Session: s1ID, Delivered: true})
	require.NoError(t, err)
	_, err = s.StreamBacklog(ctx, domain.StreamQuery{})
	require.NoError(t, err)
}

// The stream: a root's outbox entries wait in the backlog until the pump
// appends them; For none never waits there; For one member carries it.
func testStreamBacklog(t *testing.T, s BindingsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	child := spawnChild(t, s, f, one, T0())
	f2 := createForest(t, s, s2ID)
	other := bootAgent(t, s, f2.one, T0())

	emit(t, s, one, T0(), out("status", `{}`), domain.Send{To: domain.ToOutside, Type: "reply", Body: raw(`{"text":"psst"}`), For: domain.ForParticipant("p2"), Trace: "00-1-2-01"},
		domain.Send{To: domain.ToOutside, Type: "secret", Body: raw(`{}`), For: domain.ForNone}, fact("x.y", `{}`))
	emit(t, s, child, T0(), out("progress", `{}`))
	emit(t, s, other, T0().Add(time.Second), out("reply", `{}`))

	none, err := s.StreamBacklog(ctx, domain.StreamQuery{OlderThan: T0()})
	require.NoError(t, err)
	assert.Empty(t, none, "OlderThan is exclusive")
	all, err := s.StreamBacklog(ctx, domain.StreamQuery{})
	require.NoError(t, err)
	require.Len(t, all, 3, "a root's outbox for all and for one; never For none, a fact, or a child's (no stream)")
	assert.Equal(t, []string{"status", "reply", "reply"}, []string{all[0].Kind, all[1].Kind, all[2].Kind})
	assert.Equal(t, domain.StreamBindingID(one.ID), all[0].Binding)
	assert.Equal(t, one.ID, all[0].Stream)
	assert.Equal(t, s1ID, all[0].SessionID)
	assert.Equal(t, domain.ForAll, all[0].For)
	assert.Equal(t, domain.ForParticipant("p2"), all[1].For)
	assert.Equal(t, "00-1-2-01", all[1].TraceContext)
	assert.JSONEq(t, `{"text":"psst"}`, string(all[1].Payload))
	assert.Less(t, all[0].Pos, all[1].Pos)
	assert.Less(t, all[1].Pos, all[2].Pos)

	s1, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: s1ID, Limit: 1})
	require.NoError(t, err)
	require.Len(t, s1, 1)
	assert.Equal(t, all[0].Pos, s1[0].Pos)

	require.NoError(t, s.MarkDelivered(ctx, all[0].Binding, all[0].Pos, T0().Add(time.Second)))
	require.NoError(t, s.MarkDelivered(ctx, all[0].Binding, all[0].Pos, T0().Add(time.Second)), "idempotent")
	s1, err = s.StreamBacklog(ctx, domain.StreamQuery{Session: s1ID})
	require.NoError(t, err)
	require.Len(t, s1, 1)
	assert.Equal(t, all[1].Pos, s1[0].Pos)
	assert.Equal(t, all[0].Pos, bindingByID(t, s, s1ID, all[0].Binding).Position)
	require.NoError(t, s.MarkDelivered(ctx, all[1].Binding, all[1].Pos, T0().Add(time.Second)))
	assert.Equal(t, all[1].Pos, bindingByID(t, s, s1ID, all[0].Binding).Position)
	assert.True(t, domain.HasCode(s.MarkDelivered(ctx, "nope", 1, T0()), "not_found.binding"))
}

// Prev where two stream bindings carry one actor's rows: a row belongs to
// the stream binding with the lowest id that carries it, so with the lower
// one naming types (a plain type, and a heard type read from the body) a
// row it does not carry is the higher one's, and each stream's Prev skips
// the other's rows, for a page's rows as for the row before a page (the
// search a store may make apart from the page's read: Postgres's
// _stream_prev writes the binding test out, and this case fails it if
// that copy and the read's test disagree).
func testStreamPrevTwoBindings(t *testing.T, s BindingsStore) {
	ctx := context.Background()
	f := newForest(s1ID)
	src := domain.BindingSource{Kind: domain.BindActor, Actor: f.one.ID}
	low := domain.Binding{ID: "care.a-low", Session: s1ID, Source: src, Types: []string{"line", domain.HeardType("ping")},
		Target: domain.BindingTarget{Stream: f.two.ID}, Made: domain.MadeByDefinition}
	high := domain.Binding{ID: "care.b-high", Session: s1ID, Source: src, Target: domain.BindingTarget{Stream: f.one.ID}, Made: domain.MadeByDefinition}
	require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two},
		[]domain.Message{boot(f, f.one), boot(f, f.two)}, []domain.Binding{high, low}))
	one := bootAgent(t, s, f.one, T0())

	// in position order, the stream each belongs to: low, high, low, high, low, high
	emit(t, s, one, T0(), out("line", `{"n":1}`), out("note", `{"n":2}`))
	emit(t, s, one, T0(), out(domain.TypeHeard, `{"type":"ping","n":3}`), out(domain.TypeHeard, `{"type":"pong","n":4}`))
	emit(t, s, one, T0(), out("line", `{"n":5}`), out("note", `{"n":6}`))

	ns := func(es []domain.StreamEntry) []int {
		out := []int{}
		for _, e := range es {
			var b struct{ N int }
			require.NoError(t, json.Unmarshal(e.Payload, &b))
			out = append(out, b.N)
		}
		return out
	}
	for _, c := range []struct {
		stream, binding string
		rows            []int
	}{{f.two.ID, low.ID, []int{1, 3, 5}}, {f.one.ID, high.ID, []int{2, 4, 6}}} {
		q := domain.StreamQuery{Session: s1ID, Stream: c.stream, Delivered: true}
		all, err := s.StreamBacklog(ctx, q)
		require.NoError(t, err)
		require.Equal(t, c.rows, ns(all), "stream %s: the rows its binding carries, the lowest id that carries a row its owner", c.stream)
		for i, e := range all {
			assert.Equal(t, c.binding, e.Binding)
			if i == 0 {
				assert.Zero(t, e.Prev, "stream %s: its first row", c.stream)
				continue
			}
			assert.Equal(t, all[i-1].Pos, e.Prev, "stream %s: Prev skips the other stream's row between", c.stream)
		}
		// each row alone on its page: its Prev is the search before a page
		for i := 1; i < len(all); i++ {
			q.After, q.Limit = all[i].Pos-1, 1
			page, err := s.StreamBacklog(ctx, q)
			require.NoError(t, err)
			require.Len(t, page, 1)
			assert.Equal(t, all[i].Pos, page[0].Pos)
			assert.Equal(t, all[i-1].Pos, page[0].Prev, "stream %s: the row before a page, past the other stream's row", c.stream)
		}
	}
	// the backlog of every stream at once carries the same Prev
	both, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: s1ID})
	require.NoError(t, err)
	require.Equal(t, []int{1, 2, 3, 4, 5, 6}, ns(both))
	for i := 2; i < len(both); i++ {
		assert.Equal(t, both[i-2].Pos, both[i].Prev, "row %d names its own stream's previous row", i+1)
	}
}

// A stream's rows after a position (StreamQuery Stream, After, Delivered:
// a tail's heal): with Delivered the rows the binding already delivered
// are read too, without it only the backlog; After is strict, Limit pages,
// and nothing of another stream or another session is read. Every row
// carries Prev, the stream's previous row (whoever either is addressed to,
// delivered or not; zero for its first), in the backlog as in this read.
// An unknown or archived session answers as the backlog does: nothing.
func testStreamRowsAfter(t *testing.T, s BindingsStore) {
	ctx := context.Background()
	f := newForest(s1ID)
	f.two.Modules = map[string]json.RawMessage{domain.ModuleHTTP: raw(`{}`)} // a second exposed root: a second stream
	require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two},
		[]domain.Message{boot(f, f.one), boot(f, f.two)}, nil))
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	quiet := bootAgent(t, s, spawnChild(t, s, f, one, T0()), T0())
	exposed := bootAgent(t, s, spawnExposed(t, s, f, one, T0()), T0())
	f2 := createForest(t, s, s2ID)
	other := bootAgent(t, s, f2.one, T0())

	emit(t, s, one, T0(), out("a", `{"n":"a"}`))
	emit(t, s, two, T0(), out("t", `{}`))
	emit(t, s, one, T0(), domain.Send{To: domain.ToOutside, Type: "secret", Body: raw(`{}`), For: domain.ForNone}, fact("x.y", `{}`))
	emit(t, s, exposed, T0(), domain.Send{To: domain.ToOutside, Type: "c", Body: raw(`{}`), For: domain.ForParticipant("p1")})
	emit(t, s, quiet, T0(), out("q", `{}`))
	emit(t, s, other, T0(), out("x", `{}`))
	emit(t, s, one, T0(), domain.Send{To: domain.ToOutside, Type: "b", Body: raw(`{}`), For: domain.ForParticipant("p2")})
	emit(t, s, one, T0(), out("d", `{}`))

	kinds := func(es []domain.StreamEntry) []string {
		out := []string{}
		for _, e := range es {
			out = append(out, e.Kind)
		}
		return out
	}
	byKind := func(es []domain.StreamEntry) map[string]domain.StreamEntry {
		m := map[string]domain.StreamEntry{}
		for _, e := range es {
			m[e.Kind] = e
		}
		return m
	}
	stream := domain.StreamQuery{Session: s1ID, Stream: one.ID, Delivered: true}
	all, err := s.StreamBacklog(ctx, stream)
	require.NoError(t, err)
	require.Equal(t, []string{"a", "c", "b", "d"}, kinds(all), "the root's and its exposed child's rows, for all and for one; never For none, a fact, an unexposed child's or the other root's")
	r := byKind(all)
	assert.Zero(t, r["a"].Prev, "the stream's first row")
	assert.Equal(t, r["a"].Pos, r["c"].Prev, "the previous row whoever it is addressed to")
	assert.Equal(t, r["c"].Pos, r["b"].Prev, "a row for p2 after a row for p1")
	assert.Equal(t, r["b"].Pos, r["d"].Prev)
	for _, e := range all {
		assert.Equal(t, domain.StreamBindingID(one.ID), e.Binding)
		assert.Equal(t, one.ID, e.Stream)
		assert.Equal(t, s1ID, e.SessionID)
	}
	assert.Equal(t, domain.ForParticipant("p1"), r["c"].For)
	assert.JSONEq(t, `{"n":"a"}`, string(r["a"].Payload))

	backlog, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: s1ID})
	require.NoError(t, err)
	require.Equal(t, []string{"a", "t", "c", "b", "d"}, kinds(backlog))
	assert.Zero(t, byKind(backlog)["t"].Prev, "the other stream's first row")
	assert.Equal(t, r["c"].Pos, byKind(backlog)["b"].Prev, "the backlog carries Prev as the read does")

	// a and c delivered: the backlog leaves them out, the read keeps them,
	// and b still names c, across the delivered boundary
	for _, e := range all[:2] {
		require.NoError(t, s.MarkDelivered(ctx, e.Binding, e.Pos, T0().Add(time.Second)))
	}
	backlog, err = s.StreamBacklog(ctx, domain.StreamQuery{Session: s1ID, Stream: one.ID})
	require.NoError(t, err)
	require.Equal(t, []string{"b", "d"}, kinds(backlog), "without Delivered: the backlog alone")
	assert.Equal(t, r["c"].Pos, backlog[0].Prev, "the previous row delivered, still the previous row")
	assert.Equal(t, r["b"].Pos, backlog[1].Prev)
	again, err := s.StreamBacklog(ctx, stream)
	require.NoError(t, err)
	assert.Equal(t, all, again, "with Delivered: every row, delivered or not, as before")

	// After is strict
	q := stream
	q.After = r["a"].Pos
	got, err := s.StreamBacklog(ctx, q)
	require.NoError(t, err)
	assert.Equal(t, []string{"c", "b", "d"}, kinds(got))
	assert.Equal(t, r["a"].Pos, got[0].Prev, "the first row after the position still names its previous row")
	q.After = r["d"].Pos
	got, err = s.StreamBacklog(ctx, q)
	require.NoError(t, err)
	assert.Empty(t, got)

	// Limit pages: the caller asks again after the last position
	q = stream
	q.Limit = 3
	var paged []domain.StreamEntry
	for i := 0; i < 4; i++ {
		page, err := s.StreamBacklog(ctx, q)
		require.NoError(t, err)
		require.LessOrEqual(t, len(page), q.Limit)
		paged = append(paged, page...)
		if len(page) < q.Limit {
			break
		}
		q.After = page[len(page)-1].Pos
	}
	assert.Equal(t, all, paged, "the pages are the read, in order")

	// another stream of the session, another session
	got, err = s.StreamBacklog(ctx, domain.StreamQuery{Session: s1ID, Stream: two.ID, Delivered: true})
	require.NoError(t, err)
	require.Equal(t, []string{"t"}, kinds(got))
	assert.Zero(t, got[0].Prev)
	got, err = s.StreamBacklog(ctx, domain.StreamQuery{Session: s1ID, Stream: other.ID, Delivered: true})
	require.NoError(t, err)
	assert.Empty(t, got, "another session's stream is not this session's")
	got, err = s.StreamBacklog(ctx, domain.StreamQuery{Session: s2ID, Stream: other.ID, Delivered: true})
	require.NoError(t, err)
	assert.Equal(t, []string{"x"}, kinds(got))

	// an unknown session, an archived one: nothing, as the backlog answers
	got, err = s.StreamBacklog(ctx, domain.StreamQuery{Session: sid("care", "nope"), Stream: one.ID, Delivered: true})
	require.NoError(t, err)
	assert.Empty(t, got)
	closeSession(t, s, s2ID, T0().Add(time.Minute))
	require.NoError(t, s.ArchiveSession(ctx, s2ID, archiveOf(t, s, s2ID, "art_s2", T0().Add(2*time.Minute))))
	got, err = s.StreamBacklog(ctx, domain.StreamQuery{Session: s2ID, Stream: other.ID, Delivered: true})
	require.NoError(t, err)
	assert.Empty(t, got)
	backlog, err = s.StreamBacklog(ctx, domain.StreamQuery{Session: s2ID})
	require.NoError(t, err)
	assert.Empty(t, backlog)
}

func testStreamForNone(t *testing.T, s BindingsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	emit(t, s, one, T0(), domain.Send{To: domain.ToOutside, Type: "secret", Body: raw(`{}`), For: domain.ForNone}, fact("park", `{}`))
	got, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: s1ID})
	require.NoError(t, err)
	assert.Empty(t, got)
	// a malformed audience is refused
	c, _, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	err = s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Done: true, Send: []domain.Send{{To: domain.ToOutside, Type: "x", For: "everyone"}}}}, T0())
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
}

func testBindingCancelled(t *testing.T, s BindingsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	emit(t, s, one, T0(), out("reply", `{}`))
	dead, cancel := context.WithCancel(ctx)
	cancel()
	_, err := s.ListBindings(dead, s1ID)
	assert.True(t, domain.HasCode(err, "unavailable"), "%v", err)
	_, err = s.StreamBacklog(dead, domain.StreamQuery{})
	assert.True(t, domain.HasCode(err, "unavailable"), "%v", err)
	got, err := s.StreamBacklog(ctx, domain.StreamQuery{})
	require.NoError(t, err)
	require.Len(t, got, 1)
	err = s.MarkDelivered(dead, got[0].Binding, got[0].Pos, T0())
	assert.True(t, domain.HasCode(err, "unavailable"), "%v", err)
	again, err := s.StreamBacklog(ctx, domain.StreamQuery{})
	require.NoError(t, err)
	assert.Len(t, again, 1, "a refused mark changes nothing")
}

// A step that spawns a child may bind to it in the same step: the child's
// address is the parent's from the spawn on, as for a send.
func testBindingSubscribeSameStep(t *testing.T, s BindingsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	c, _, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	kid := domain.Agent{ID: id("child"), SessionID: s1ID, ParentID: one.ID, DefinitionURN: "care:researcher:1", Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: T0().Add(time.Hour), CreatedAt: T0()}
	sp := domain.SpawnSend(kid, domain.Message{ID: id("boot"), SessionID: s1ID, ToAgent: kid.ID, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: T0(), CreatedAt: T0()})
	b := domain.Binding{ID: id("bind"), Session: s1ID, Source: domain.BindingSource{Kind: domain.BindActor, Actor: kid.ID}, Types: []string{"found"},
		Target: domain.BindingTarget{Actor: one.ID}, Made: domain.MadeByBehavior, StartNow: true}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true,
		Send: []domain.Send{sp}, Subscribe: []domain.Binding{b}}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	assert.Equal(t, domain.MadeByBehavior, bindingByID(t, s, s1ID, b.ID).Made)
	got, err := s.GetAgent(ctx, kid.ID)
	require.NoError(t, err)
	emit(t, s, got, T0().Add(time.Second), out("found", `{"what":"a key"}`))
	var hits []string
	for _, m := range delivered(t, s, one.ID, T0().Add(time.Second)) {
		hits = append(hits, m.Via.Binding)
	}
	assert.Equal(t, []string{b.ID}, hits)
}

// testIdsOrderByteByByte: a read ordered by id orders ids byte by byte,
// whatever the database's collation (found by the stress test: Postgres put
// "b6~f30" before "b60", the other stores after): actors made at one
// instant, and bindings.
func testIdsOrderByteByByte(t *testing.T, s BindingsStore) {
	ctx := context.Background()
	// the default placement: the ids as they are
	sesID := rawID("bytes")
	ses := domain.Session{ID: sesID, Definition: domain.Definition{App: "care", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: T0()}
	var roots []domain.Agent
	for _, rid := range []string{"r6~f", "r60", "R7", "r6"} {
		roots = append(roots, domain.Agent{ID: rid, SessionID: sesID, DefinitionURN: "care:one:1", Modules: map[string]json.RawMessage{domain.ModuleHTTP: raw(`{}`)},
			Status: domain.AgentInitializing, MaxLifetimeAt: T0().Add(time.Hour), CreatedAt: T0()})
	}
	binds := []domain.Binding{
		{ID: "b6~f", Source: domain.BindingSource{Kind: domain.BindSession}, Target: domain.BindingTarget{Actor: "r6"}, Made: domain.MadeByDefinition},
		{ID: "b60", Source: domain.BindingSource{Kind: domain.BindSession}, Target: domain.BindingTarget{Actor: "r6"}, Made: domain.MadeByDefinition},
		{ID: "B7", Source: domain.BindingSource{Kind: domain.BindSession}, Target: domain.BindingTarget{Actor: "r6"}, Made: domain.MadeByDefinition},
	}
	require.NoError(t, s.CreateSession(ctx, ses, roots, nil, binds))
	agents, err := s.ListAgents(ctx, sesID)
	require.NoError(t, err)
	var got []string
	for _, a := range agents {
		got = append(got, a.ID)
	}
	assert.Equal(t, []string{"R7", "r6", "r60", "r6~f"}, got)
	bs, err := s.ListBindings(ctx, sesID)
	require.NoError(t, err)
	got = nil
	for _, b := range bs {
		got = append(got, b.ID)
	}
	assert.Equal(t, []string{"B7", "R7:stream", "b60", "b6~f", "r60:stream", "r6:stream", "r6~f:stream"}, got)
}

// StreamQuery.Skip leaves the rows of the bindings it names out of the
// read: none of them is returned, none counts toward Limit, and the other
// bindings' rows come back as without Skip, Prev included (it is per
// binding). An id no binding has changes nothing. Held for the session's
// backlog, the stream read with delivered rows, and every session's
// backlog (the sweeper's), each a different statement on Postgres.
func testStreamSkip(t *testing.T, s BindingsStore) {
	ctx := context.Background()
	f := newForest(s1ID)
	src := domain.BindingSource{Kind: domain.BindActor, Actor: f.one.ID}
	low := domain.Binding{ID: "care.a-low", Session: s1ID, Source: src, Types: []string{"line"},
		Target: domain.BindingTarget{Stream: f.two.ID}, Made: domain.MadeByDefinition}
	high := domain.Binding{ID: "care.b-high", Session: s1ID, Source: src, Target: domain.BindingTarget{Stream: f.one.ID}, Made: domain.MadeByDefinition}
	require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two},
		[]domain.Message{boot(f, f.one), boot(f, f.two)}, []domain.Binding{high, low}))
	one := bootAgent(t, s, f.one, T0())
	// in position order: low, high, low, high, low, high, low, high
	for n := 1; n <= 4; n++ {
		emit(t, s, one, T0(), out("line", fmt.Sprintf(`{"n":%d}`, 2*n-1)), out("note", fmt.Sprintf(`{"n":%d}`, 2*n)))
	}
	for _, q := range []domain.StreamQuery{{Session: s1ID}, {Session: s1ID, Delivered: true}, {}} {
		all, err := s.StreamBacklog(ctx, q)
		require.NoError(t, err)
		require.Len(t, all, 8)
		for _, c := range []struct{ skip, keep string }{{low.ID, high.ID}, {high.ID, low.ID}} {
			var want []domain.StreamEntry
			for _, e := range all {
				if e.Binding == c.keep {
					want = append(want, e)
				}
			}
			require.Len(t, want, 4)
			sq := q
			sq.Skip = []string{c.skip}
			got, err := s.StreamBacklog(ctx, sq)
			require.NoError(t, err)
			assert.Equal(t, want, got, "%+v: skipping %s leaves exactly %s's rows, each with the Prev it has without Skip", q, c.skip, c.keep)

			sq.Limit = 3
			got, err = s.StreamBacklog(ctx, sq)
			require.NoError(t, err)
			assert.Equal(t, want[:3], got, "Limit counts the returned rows alone: a page of 3 is 3 of %s's", c.keep)

			sq.After, sq.Limit = want[1].Pos, 0
			got, err = s.StreamBacklog(ctx, sq)
			require.NoError(t, err)
			assert.Equal(t, want[2:], got, "After and Skip together; Prev reaches back past the cursor")
		}
		unk := q
		unk.Skip = []string{"no-such-binding"}
		got, err := s.StreamBacklog(ctx, unk)
		require.NoError(t, err)
		assert.Equal(t, all, got, "an id no binding has changes nothing")
		both := q
		both.Skip = []string{low.ID, high.ID}
		got, err = s.StreamBacklog(ctx, both)
		require.NoError(t, err)
		assert.Empty(t, got)
	}
}

// StreamBacklogRefusesEverySessionDelivered is the contract case of that
// name, for a store that is not run through the groups: the stress
// harness's reference model.
func StreamBacklogRefusesEverySessionDelivered(t *testing.T, s BindingsStore) {
	testStreamBacklogRefusesEverySessionDelivered(t, s)
}
