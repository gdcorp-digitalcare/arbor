package runtime

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
)

// A step that changes its actor's state keeps the document once, in the
// session's home in the blob store, named by the hash its note records;
// the note says the hash it had before, so a reader tells a change from a
// rewrite of the same state without reading the steps before it. A step
// that writes the state it had keeps nothing more.
func TestAStepKeepsItsStateDocumentOncePerDistinctHash(t *testing.T) {
	blobs := memory.NewArtifactStore()
	h := newHarnessDeps(t, nil, func(d *Deps) { d.States = blobs })
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	one, two := raw(`{"n":1}`), raw(`{ "n" : 2 }`)
	h.beh.script(f.root.ID,
		domain.Step{Recorded: raw(`[]`), State: one},
		domain.Step{Recorded: raw(`[]`), State: one},
		domain.Step{Recorded: raw(`[]`), State: two, Done: true})
	h.post(f, "hi", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	for range 3 {
		recv(t, h.beh.steps, "step")
	}
	recv(t, h.turnEnds, "turn end")

	st := h.steps(f.root.ID, tc.Agent.Epoch)
	require.Len(t, st, 3)
	c1, ok := domain.StateChangeOf(st[0].Notes)
	require.True(t, ok)
	c2, _ := domain.StateChangeOf(st[1].Notes)
	c3, _ := domain.StateChangeOf(st[2].Notes)
	assert.True(t, c1.Changed)
	assert.False(t, c2.Changed, "the same state again")
	assert.Equal(t, c1.SHA256, c2.Before)
	assert.True(t, c3.Changed)
	assert.Equal(t, c1.SHA256, c3.Before)

	arts, err := blobs.List(context.Background(), f.session.ID)
	require.NoError(t, err)
	require.Len(t, arts, 3, "one document per distinct state, the state the turn was claimed with among them")
	for _, c := range []domain.StateChange{c1, c3, {SHA256: c1.Before}} {
		art, data, err := blobs.Get(context.Background(), f.session.ID, domain.StateRef(c.SHA256))
		require.NoError(t, err)
		assert.Equal(t, domain.StateMIME, art.Mime)
		assert.Equal(t, domain.StateDocCreatedBy, art.CreatedBy)
		assert.Equal(t, c.SHA256, domain.StateHash(json.RawMessage(data)))
	}
}

// A state document the blob store will not take is lost, never the step
// (the blob store down never fails a turn, as a model call's exchange
// record): the step commits with its hash, and the next step that changes
// the state keeps the lost one as its before.
func TestAStateDocumentThatCannotBeKeptIsLostNotTheStep(t *testing.T) {
	blobs := memory.NewArtifactStore()
	h := newHarnessDeps(t, nil, func(d *Deps) { d.States = blobs })
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	blobs.Unavailable(true)
	one, two := raw(`{"n":1}`), raw(`{"n":2}`)
	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[]`), State: one}, domain.Step{Recorded: raw(`[]`), State: two, Done: true})
	h.beh.set(func(b *fakeBehavior) {
		b.before = func(_ context.Context, _ domain.Activation, step int) error {
			if step == 2 {
				blobs.Unavailable(false)
			}
			return nil
		}
	})
	h.post(f, "hi", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	recv(t, h.beh.steps, "step 2")
	end := recv(t, h.turnEnds, "turn end")
	assert.Equal(t, exitFinal, end.Outcome, "no step failed")
	st := h.steps(f.root.ID, tc.Agent.Epoch)
	require.Len(t, st, 2)
	c1, ok := domain.StateChangeOf(st[0].Notes)
	require.True(t, ok, "the step commits with its hash")
	assert.JSONEq(t, `{"n":2}`, string(h.agent(f.root.ID).State))
	_, data, err := blobs.Get(context.Background(), f.session.ID, domain.StateRef(c1.SHA256))
	require.NoError(t, err, "the next change kept the lost state as its before")
	assert.JSONEq(t, `{"n":1}`, string(data))
}

// countingBlobs counts the puts into a blob store.
type countingBlobs struct {
	*memory.ArtifactStore
	puts int
}

func (c *countingBlobs) Put(ctx context.Context, sessionID, mime string, data []byte, createdBy string, now time.Time) (domain.Artifact, error) {
	c.puts++
	return c.ArtifactStore.Put(ctx, sessionID, mime, data, createdBy, now)
}

// Every hash a step notes has its document, put at the step that notes it:
// a fresh claim's first step that writes back the state the actor had (its
// note says no change) puts that document once, since nothing knew it kept;
// a later step writing it back again, the resident knowing it kept, puts
// nothing.
func TestAStepThatWritesBackAnUnchangedStatePutsItsDocumentOnce(t *testing.T) {
	blobs := &countingBlobs{ArtifactStore: memory.NewArtifactStore()}
	h := newHarnessDeps(t, nil, func(d *Deps) { d.States = blobs })
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	same := h.agent(f.root.ID).State // the state it was created with
	if len(same) == 0 {
		same = raw(`{}`)
	}
	h.beh.script(f.root.ID,
		domain.Step{Recorded: raw(`[]`), State: same},
		domain.Step{Recorded: raw(`[]`), State: same, Done: true})
	h.post(f, "hi", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "the first step")
	recv(t, h.beh.steps, "the second step")
	recv(t, h.turnEnds, "turn end")

	st := h.steps(f.root.ID, tc.Agent.Epoch)
	require.Len(t, st, 2)
	c, ok := domain.StateChangeOf(st[0].Notes)
	require.True(t, ok)
	_, _, err := blobs.Get(context.Background(), f.session.ID, domain.StateRef(c.SHA256))
	require.NoError(t, err, "the hash the first step noted has its document")
	assert.Equal(t, 1, blobs.puts, "put once, by the first step; the second knew it kept")
}
