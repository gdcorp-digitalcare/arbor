package coordtest

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The outbox read (docs/2026-10-04-design-access.md §4 "Decided" 1): a session's
// exchange with the outside, from its first entry, whatever the stream's
// pump has delivered: what its roots' streams carry (never For none),
// what was posted to its actors from outside, and its participant facts.
var outsideScenarios = map[string]func(*testing.T, BindingsStore){
	"OutsideReadsTheStreamsPostsAndFacts":  testOutsideSince,
	"OutsideRefusesADoneContext":           testOutsideCancelled,
	"OutsideCarriesAnExposedChild":         testOutsideExposedChild,
	"OutsidePagesAreTheHistorysSlices":     testOutsidePages,
	"OutsidePositionsAreUniqueAcrossKinds": testOutsideUniquePositions,
}

func testOutsideSince(t *testing.T, s BindingsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	child := spawnChild(t, s, f, one, T0())
	f2 := createForest(t, s, s2ID)
	other := bootAgent(t, s, f2.one, T0())

	p, err := s.JoinParticipant(ctx, s1ID, staff("s-1", T0()), 0)
	require.NoError(t, err)
	_, _, err = s.InsertMessage(ctx, userMsg(f, one, "hello", T0()), T0())
	require.NoError(t, err)
	_, _, err = s.InsertMessage(ctx, userMsg(f2, other, "elsewhere", T0()), T0())
	require.NoError(t, err)
	emit(t, s, one, T0(), out("status", `{}`),
		domain.Send{To: domain.ToOutside, Type: "reply", Body: raw(`{"text":"psst"}`), For: domain.ForParticipant(p.ID)},
		domain.Send{To: domain.ToOutside, Type: "secret", Body: raw(`{}`), For: domain.ForNone},
		fact("x.y", `{}`),
		domain.Send{To: domain.Address(child.ID), Type: "task", Body: raw(`{}`)})
	emit(t, s, child, T0(), out("progress", `{}`))
	emit(t, s, other, T0(), out("reply", `{}`))

	all, err := s.OutsideSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	kinds := make([]string, 0, len(all))
	for _, e := range all {
		kinds = append(kinds, e.Entry+":"+e.Kind)
	}
	assert.Equal(t, []string{"fact:participant_joined", "posted:user_msg", "emitted:status", "emitted:reply"}, kinds,
		"a fact, a post from outside, the root's stream: never For none, an event, a message between actors, a child's outbox or another session's")
	require.Len(t, all, 4)
	assert.Equal(t, "", all[0].Agent)
	assert.JSONEq(t, `{"participant":"`+p.ID+`","role":"staff","subject":"s-1","audience":"employee","name":"S s-1"}`, string(all[0].Payload))
	assert.Equal(t, one.ID, all[1].Agent, "a post names the actor it went to")
	assert.JSONEq(t, `{"text":"hello"}`, string(all[1].Payload))
	assert.Equal(t, one.ID, all[2].Agent, "an emitted entry names its actor (a root's: its stream's)")
	assert.Equal(t, domain.ForAll, all[2].For)
	assert.Equal(t, domain.ForParticipant(p.ID), all[3].For, "the audience is kept: admission is the reader's")
	assert.JSONEq(t, `{"text":"psst"}`, string(all[3].Payload))
	for i := 1; i < len(all); i++ {
		assert.Less(t, all[i-1].Pos, all[i].Pos, "in position order")
	}

	// delivering an entry to the stream does not take it out of the history
	backlog, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: s1ID})
	require.NoError(t, err)
	for _, e := range backlog {
		require.NoError(t, s.MarkDelivered(ctx, e.Binding, e.Pos, T0().Add(time.Second)))
	}
	again, err := s.OutsideSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, all, again, "the history is the durable rows, delivered or not")

	page, err := s.OutsideSince(ctx, s1ID, 0, 2)
	require.NoError(t, err)
	assert.Equal(t, all[:2], page, "limit")
	rest, err := s.OutsideSince(ctx, s1ID, page[1].Pos, 0)
	require.NoError(t, err)
	assert.Equal(t, all[2:], rest, "paged by position")

	left, err := s.LeaveParticipant(ctx, s1ID, p.ID, T0().Add(time.Minute))
	require.NoError(t, err)
	assert.False(t, left.Present())
	last, err := s.OutsideSince(ctx, s1ID, all[3].Pos, 0)
	require.NoError(t, err)
	require.Len(t, last, 1)
	assert.Equal(t, domain.LedgerEventParticipantLeft, last[0].Kind)

	_, err = s.OutsideSince(ctx, "nope", 0, 0)
	assert.True(t, domain.HasCode(err, "not_found.session"), "%v", err)
}

func testOutsideCancelled(t *testing.T, s BindingsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	emit(t, s, one, T0(), out("reply", `{}`))
	dead, cancel := context.WithCancel(ctx)
	cancel()
	_, err := s.OutsideSince(dead, s1ID, 0, 0)
	assert.True(t, domain.HasCode(err, "unavailable"), "%v", err)
	got, err := s.OutsideSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	assert.Len(t, got, 1)
}

// An exposed child (its row carries the http module, domain.IsExposed;
// docs/model.md §2.6) speaks to the clients itself: its emits are carried
// by the stream of the root above it, as the root's are, and they stay
// its own (the entry names the child, the backlog the root's stream). An
// exposed grandchild under it the same; an unexposed child's never.
func testOutsideExposedChild(t *testing.T, s BindingsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	quiet := bootAgent(t, s, spawnChild(t, s, f, one, T0()), T0())
	exposed := bootAgent(t, s, spawnExposed(t, s, f, one, T0()), T0())
	grand := bootAgent(t, s, spawnExposed(t, s, f, exposed, T0()), T0())

	emit(t, s, quiet, T0(), out("found", `{}`))
	emit(t, s, exposed, T0(), domain.Send{To: domain.ToOutside, Type: "reply", Body: raw(`{"text":"the step speaks"}`)},
		domain.Send{To: domain.ToOutside, Type: "secret", Body: raw(`{}`), For: domain.ForNone})
	emit(t, s, grand, T0(), out("progress", `{}`))
	emit(t, s, one, T0(), out("reply", `{}`))

	all, err := s.OutsideSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	var got []string
	for _, e := range all {
		if e.Entry == domain.OutsideEmitted {
			got = append(got, e.Agent+":"+e.Kind)
		}
	}
	assert.Equal(t, []string{exposed.ID + ":reply", grand.ID + ":progress", one.ID + ":reply"}, got,
		"the exposed descendants' emits, under their own ids (never For none); an unexposed child's stay its own")

	backlog, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: s1ID})
	require.NoError(t, err)
	got = got[:0]
	for _, e := range backlog {
		assert.Equal(t, domain.StreamBindingID(one.ID), e.Binding, "the root's stream binding")
		got = append(got, e.Stream+":"+e.Kind)
	}
	assert.Equal(t, []string{one.ID + ":reply", one.ID + ":progress", one.ID + ":reply"}, got,
		"the pump appends an exposed descendant's emits to the root's stream")
}

// spawnExposed spawns a child of parent that is exposed: its row carries
// the http module (the script's ctx.spawn(..., { expose: true })).
func spawnExposed(t *testing.T, s turner, f forest, parent domain.Agent, now time.Time) domain.Agent {
	t.Helper()
	ctx := context.Background()
	c, ok, err := s.ClaimAgent(ctx, parent.ID, nodeA, ttl, now)
	require.NoError(t, err)
	require.True(t, ok)
	child := domain.Agent{ID: id("child"), SessionID: f.session.ID, ParentID: parent.ID, DefinitionURN: "care:researcher:1",
		Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: now.Add(time.Hour), CreatedAt: now,
		Modules: map[string]json.RawMessage{domain.ModuleHTTP: raw(`{}`)}}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: parent.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true,
		Send: []domain.Send{domain.SpawnSend(child, domain.Message{ID: id("boot"), SessionID: f.session.ID, ToAgent: child.ID, FromAgent: parent.ID, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: now, CreatedAt: now})}}}, now))
	require.NoError(t, s.ReleaseLease(ctx, parent.ID, c.Agent.Epoch))
	got, err := s.GetAgent(ctx, child.ID)
	require.NoError(t, err)
	require.True(t, domain.IsExposed(got), "the row keeps its modules")
	return got
}

// testOutsidePages holds a page of the read to the history's own slice: a
// page of any limit after any position is the first limit entries of the
// full read past that position, across the three kinds of entry, and when
// many rows between them are never carried (a child's outbox, 300 rows,
// more than a store's chunk).
func testOutsidePages(t *testing.T, s BindingsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	child := spawnChild(t, s, f, one, T0())
	at := T0()
	step := func(i int) time.Time { return at.Add(time.Duration(i) * time.Second) }
	for i := range 4 {
		_, err := s.JoinParticipant(ctx, s1ID, staff("p-"+string(rune('a'+i)), at), 0)
		require.NoError(t, err)
		_, _, err = s.InsertMessage(ctx, userMsg(f, one, "hello", step(i)), step(i))
		require.NoError(t, err)
		emit(t, s, one, step(i), out("reply", `{"n":1}`), out("status", `{}`))
		var noise []domain.Send
		for range 300 {
			noise = append(noise, out("progress", `{}`))
		}
		emit(t, s, child, step(i), noise...)
	}
	all, err := s.OutsideSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	require.Len(t, all, 4*4)
	for i := 1; i < len(all); i++ {
		require.Less(t, all[i-1].Pos, all[i].Pos)
	}
	afters := append([]int64{0}, nil...)
	for _, e := range all {
		afters = append(afters, e.Pos)
	}
	afters = append(afters, all[len(all)-1].Pos+1000)
	for ai, after := range afters {
		var rest []domain.OutsideEntry
		for _, e := range all {
			if e.Pos > after {
				rest = append(rest, e)
			}
		}
		for _, limit := range []int{0, 1, 2, 3, 5, 16, 100} {
			want := rest
			if limit > 0 && len(want) > limit {
				want = want[:limit]
			}
			got, err := s.OutsideSince(ctx, s1ID, after, limit)
			require.NoError(t, err)
			if len(want) == 0 {
				assert.Empty(t, got, "after %d (#%d), limit %d", after, ai, limit)
				continue
			}
			assert.Equal(t, want, got, "after %d (#%d), limit %d", after, ai, limit)
		}
	}
}

// testOutsideUniquePositions: a message's seq, an outbox row's pos and a
// participant fact's pos are one sequence's, so no two entries of a session
// share a position, and a read paged by the last position it returned
// (limit 1) walks every entry once. OutsideSince orders and pages by position
// alone: a store that reused a position across the kinds would drop a row at
// a page's edge.
func testOutsideUniquePositions(t *testing.T, s BindingsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	child := spawnChild(t, s, f, one, T0())
	for i := range 5 {
		at := T0().Add(time.Duration(i) * time.Second)
		_, err := s.JoinParticipant(ctx, s1ID, staff("u-"+string(rune('a'+i)), at), 0)
		require.NoError(t, err)
		_, _, err = s.InsertMessage(ctx, userMsg(f, one, "hi", at), at)
		require.NoError(t, err)
		emit(t, s, one, at, out("reply", `{}`), fact("x.y", `{}`), out("status", `{}`))
		emit(t, s, child, at, out("progress", `{}`))
	}
	all, err := s.OutsideSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	require.NotEmpty(t, all)
	seen := map[int64]string{}
	kinds := map[string]bool{}
	for _, e := range all {
		prev, dup := seen[e.Pos]
		require.False(t, dup, "position %d is held by %s and %s", e.Pos, prev, e.Entry)
		seen[e.Pos] = e.Entry
		kinds[e.Entry] = true
	}
	require.Len(t, kinds, 3, "the mix holds an emitted entry, a post and a fact")
	var walked []domain.OutsideEntry
	for after := int64(0); ; {
		page, err := s.OutsideSince(ctx, s1ID, after, 1)
		require.NoError(t, err)
		if len(page) == 0 {
			break
		}
		require.Len(t, page, 1)
		walked = append(walked, page[0])
		after = page[0].Pos
	}
	assert.Equal(t, all, walked, "a walk by the last position, one entry a page, drops nothing")
}
