package coordtest

import (
	"context"
	"encoding/json"
	"regexp"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// LedgerBlobs holds a store to the ledger's content-addressed bytes
// (model.md §2.12 "Fork"): a step's entries and an outbox row's payload are
// stored once per content (blobs counts the store's ledger_blob rows), a
// fork copies the rows and shares the bytes, every read of a fork (and of a
// fork of a fork) returns them re-keyed, and a session's removal (an
// archive's or a purge's) takes the blobs no remaining row names. Run it on
// a fresh store: the counts are the store's whole.
func LedgerBlobs(t *testing.T, s SessionsStore, blobs func() int) {
	ctx := context.Background()
	fx := buildForkFixture(t, s, s1ID)
	one := fx.f.one
	// a turn of the origin's root whose step entries and outbox payload
	// name the child (the fixture's reply names no one)
	later := T0().Add(3 * time.Minute)
	_, _, err := s.InsertMessage(ctx, userMsg(fx.f, one, "who", later), later)
	require.NoError(t, err)
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, later)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{
		Recorded: raw(`[{"type":"message","text":"asked ` + fx.child.ID + `"}]`), Consumed: seqs(c.Due), Done: true,
		Send: []domain.Send{domain.OutboxSend(domain.OutboxEvent{AgentID: one.ID, Epoch: c.Agent.Epoch, Kind: "reply", Payload: raw(`{"text":"asked","who":"` + fx.child.ID + `"}`)})}}}, later))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	origin, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	inOrigin := blobs()
	require.NotZero(t, inOrigin, "the origin's steps and outbox rows store their bytes")

	// the fork copies rows, not bytes, and reads them re-keyed
	cmd, ids := fx.forkCmd(origin[len(origin)-1].Pos)
	f1, err := s.ForkSession(ctx, cmd, T0().Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, inOrigin, blobs(), "a fork stores no bytes")
	fOne := ids[one.ID]
	assertForkReads(t, s, f1.ID, fOne, fx.child.ID, ids[fx.child.ID])

	// a step of the fork's own, naming its child: as stored
	now := T0().Add(time.Hour + time.Minute)
	_, _, err = s.InsertMessage(ctx, domain.Message{ID: id("msg"), SessionID: f1.ID, ToAgent: fOne, Kind: domain.KindUserMsg, Payload: raw(`{"text":"own"}`), DeliverAt: now, CreatedAt: now}, now)
	require.NoError(t, err)
	c, ok, err = s.ClaimAgent(ctx, fOne, nodeB, ttl, now)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: fOne, Epoch: c.Agent.Epoch, Step: 1, Node: nodeB, Out: domain.Step{
		Recorded: raw(`[{"type":"message","text":"own ` + ids[fx.child.ID] + `"}]`), Consumed: seqs(c.Due), Done: true}}, now))
	require.NoError(t, s.ReleaseLease(ctx, fOne, c.Agent.Epoch))
	withOwn := blobs()
	assert.Equal(t, inOrigin+1, withOwn, "the fork's own step stores its bytes")

	// a fork of the fork: one map covers the origin's ids and the fork's
	fl, err := s.LedgerSince(ctx, f1.ID, 0, 0)
	require.NoError(t, err)
	agents, err := s.ListAgents(ctx, f1.ID)
	require.NoError(t, err)
	binds, err := s.ListBindings(ctx, f1.ID)
	require.NoError(t, err)
	ids2 := map[string]string{}
	for _, a := range agents {
		ids2[a.ID] = id("ff")
	}
	bids2 := map[string]string{}
	for _, b := range binds {
		bids2[b.ID] = id("ffbind")
	}
	f2, err := s.ForkSession(ctx, domain.ForkCmd{From: f1.ID, At: fl[len(fl)-1].Pos, NewID: beside(f1.ID, id("fork")), AgentIDs: ids2, BindingIDs: bids2, By: "op-2"}, now.Add(time.Minute))
	require.NoError(t, err)
	assert.Equal(t, withOwn, blobs(), "nor does a fork of a fork")
	assertForkReads(t, s, f2.ID, ids2[fOne], fx.child.ID, ids2[ids[fx.child.ID]])
	f2l, err := s.LedgerSince(ctx, f2.ID, 0, 0)
	require.NoError(t, err)
	assert.True(t, anyEntries(f2l, `"own `+ids2[ids[fx.child.ID]]+`"`), "the intermediate fork's own step, re-keyed: %s", entriesOf(f2l))

	// identical bytes, one blob: two steps and two outbox rows of the fork
	now = now.Add(2 * time.Minute)
	_, _, err = s.InsertMessage(ctx, domain.Message{ID: id("msg"), SessionID: f1.ID, ToAgent: fOne, Kind: domain.KindUserMsg, Payload: raw(`{"text":"twice"}`), DeliverAt: now, CreatedAt: now}, now)
	require.NoError(t, err)
	c, ok, err = s.ClaimAgent(ctx, fOne, nodeB, ttl, now)
	require.NoError(t, err)
	require.True(t, ok)
	same, said := raw(`[{"type":"message","text":"the same bytes twice"}]`), raw(`{"text":"said twice"}`)
	for step := 1; step <= 2; step++ {
		out := domain.Step{Recorded: same, Done: step == 2,
			Send: []domain.Send{domain.OutboxSend(domain.OutboxEvent{AgentID: fOne, Epoch: c.Agent.Epoch, Kind: "reply", Payload: said})}}
		if step == 1 {
			out.Consumed = seqs(c.Due)
		}
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: fOne, Epoch: c.Agent.Epoch, Step: step, Node: nodeB, Out: out}, now))
	}
	require.NoError(t, s.ReleaseLease(ctx, fOne, c.Agent.Epoch))
	assert.Equal(t, withOwn+2, blobs(), "two steps of the same entries share one blob, two outbox rows of the same payload another")

	// removals: the blobs no remaining row names go, the rest stay
	for _, sid := range []string{s1ID, f1.ID, f2.ID} {
		closeSession(t, s, sid, now.Add(time.Hour))
	}
	closed := blobs() // the closes' outcomes: one content, one blob
	snap, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{f1.ID}})
	require.NoError(t, err)
	require.NoError(t, s.ArchiveSession(ctx, f1.ID, domain.SessionArchive{Ref: "a1", Size: 1, Head: snap.Head, At: now.Add(2 * time.Hour)}))
	assert.Equal(t, closed-2, blobs(), "archiving the fork takes the bytes only it named; its own step's, which its fork copied, stay")
	assertForkReads(t, s, f2.ID, ids2[fOne], fx.child.ID, ids2[ids[fx.child.ID]])
	f2l, err = s.LedgerSince(ctx, f2.ID, 0, 0)
	require.NoError(t, err)
	assert.True(t, anyEntries(f2l, `"own `+ids2[ids[fx.child.ID]]+`"`), "the fork of the fork reads the step its origin is gone with")
	deleted, err := s.DeleteSession(ctx, f2.ID)
	require.NoError(t, err)
	require.True(t, deleted)
	assert.Equal(t, closed-3, blobs(), "purging the fork of the fork takes the last row naming that step's bytes")
	after, err := s.LedgerSince(ctx, s1ID, 0, len(origin))
	require.NoError(t, err)
	require.Len(t, after, len(origin))
	for i := range origin {
		if origin[i].Entry == domain.EntryStep || origin[i].Entry == "outbox" {
			assert.Equal(t, shapeOf(t, origin[i], nil), shapeOf(t, after[i], nil), "the origin's row %d reads its bytes as before", i)
		}
	}
	deleted, err = s.DeleteSession(ctx, s1ID)
	require.NoError(t, err)
	require.True(t, deleted)
	assert.Zero(t, blobs(), "purging the last session leaves no blob")

	// a session whose only bytes are its close's outcome: one blob, taken
	// with the last row that names it (a removal of exactly one blob)
	g := createForest(t, s, s2ID)
	closeSession(t, s, g.session.ID, T0())
	assert.Equal(t, 1, blobs(), "the outcome's bytes, once")
	deleted, err = s.DeleteSession(ctx, g.session.ID)
	require.NoError(t, err)
	require.True(t, deleted)
	assert.Zero(t, blobs(), "the last blob goes with the last row that names it")
}

// assertForkReads checks every read of fork session that returns step
// entries or outbox payloads: the child's id in them is the fork's (newID),
// never the one the bytes were written with (oldID).
func assertForkReads(t *testing.T, s SessionsStore, session, root, oldID, newID string) {
	t.Helper()
	ctx := context.Background()
	old := regexp.MustCompile(`(^|[^A-Za-z0-9_-])` + regexp.QuoteMeta(oldID) + `([^A-Za-z0-9_-]|$)`)
	clean := func(what string, raw json.RawMessage) {
		t.Helper()
		assert.NotRegexp(t, old, string(raw), "%s names the origin's id", what)
	}
	ledger, err := s.LedgerSince(ctx, session, 0, 0)
	require.NoError(t, err)
	var steps, outbox int
	for _, e := range ledger {
		switch {
		case e.Entry == domain.EntryStep:
			clean("a step's entries (LedgerSince)", e.Step.Entries)
			if bytesHave(e.Step.Entries, newID) {
				steps++
			}
		case e.Entry == "outbox":
			clean("an outbox payload (LedgerSince)", e.Payload)
			if bytesHave(e.Payload, newID) {
				outbox++
			}
		}
	}
	assert.NotZero(t, steps, "a copied step names the fork's child: %s", entriesOf(ledger))
	assert.NotZero(t, outbox, "a copied outbox row names the fork's child")
	a, err := s.GetAgent(ctx, root)
	require.NoError(t, err)
	n := 0
	for e := int64(1); e <= a.Epoch; e++ {
		st, err := s.LoadSteps(ctx, root, e)
		require.NoError(t, err)
		for _, x := range st {
			clean("a step's entries (LoadSteps)", x.Entries)
			if bytesHave(x.Entries, newID) {
				n++
			}
		}
	}
	assert.NotZero(t, n, "LoadSteps re-keys")
	whole, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{session}, Steps: true})
	require.NoError(t, err)
	n = 0
	for _, x := range whole.Steps {
		clean("a step's entries (the snapshot's steps)", x.Entries)
		if bytesHave(x.Entries, newID) {
			n++
		}
	}
	assert.NotZero(t, n, "the snapshot's read of every step re-keys")
	own, err := s.ActorLedger(ctx, session, root, 1, 0, false)
	require.NoError(t, err)
	n = 0
	for _, e := range own {
		if e.Entry == domain.EntryStep || e.Entry == "outbox" {
			clean("an actor ledger body", e.Body)
			if bytesHave(e.Body, newID) {
				n++
			}
		}
	}
	assert.NotZero(t, n, "ActorLedger re-keys")
	outside, err := s.OutsideSince(ctx, session, 0, 0)
	require.NoError(t, err)
	n = 0
	for _, e := range outside {
		clean("an outside entry", e.Payload)
		if bytesHave(e.Payload, newID) {
			n++
		}
	}
	assert.NotZero(t, n, "OutsideSince re-keys")
	snap, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{session}, Ledger: true, Steps: true, Outside: true})
	require.NoError(t, err)
	for _, e := range snap.Entries {
		if e.Step != nil {
			clean("a snapshot's step", e.Step.Entries)
		} else if e.Entry == "outbox" {
			clean("a snapshot's outbox row", e.Payload)
		}
	}
	for _, x := range snap.Steps {
		clean("a snapshot's steps", x.Entries)
	}
	for _, e := range snap.Outside {
		clean("a snapshot's outside", e.Payload)
	}
}

func bytesHave(raw json.RawMessage, s string) bool {
	return regexp.MustCompile(`(^|[^A-Za-z0-9_-])` + regexp.QuoteMeta(s) + `([^A-Za-z0-9_-]|$)`).Match(raw)
}

func anyEntries(l []domain.LedgerEntry, sub string) bool {
	for _, e := range l {
		if e.Step != nil && regexp.MustCompile(regexp.QuoteMeta(sub)).Match(e.Step.Entries) {
			return true
		}
	}
	return false
}

func entriesOf(l []domain.LedgerEntry) []string {
	var out []string
	for _, e := range l {
		if e.Step != nil {
			out = append(out, string(e.Step.Entries))
		}
	}
	return out
}
