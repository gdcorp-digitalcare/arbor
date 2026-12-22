package runtime

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A step that writes bindings keeps them on its row as the arbor.bound
// note, computed at the commit from the step's own writes (a spawn's
// binding to its parent, the child's declared bindings, the step's
// subscriptions); a step that binds nothing carries none.
func TestAStepThatBindsKeepsWhatItBoundAsANote(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	child := domain.Agent{
		ID: id("child"), SessionID: f.session.ID, ParentID: f.root.ID, DefinitionURN: "care:worker:1",
		Modules: map[string]json.RawMessage{domain.ModuleWake: raw(zeroWake)}, State: raw(`{}`),
		MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0,
	}
	boot := domain.Message{ID: id("boot"), SessionID: f.session.ID, ToAgent: child.ID, FromAgent: f.root.ID, Kind: domain.KindBoot, Payload: raw(`{}`)}
	sub := domain.Binding{ID: id("sub"), Source: domain.BindingSource{Kind: domain.BindActor, Actor: child.ID}, Types: []string{"found"},
		Target: domain.BindingTarget{Actor: f.root.ID}, Made: domain.MadeByBehavior, StartNow: true}
	h.beh.script(f.root.ID,
		domain.Step{Recorded: raw(`[]`), Send: []domain.Send{domain.SpawnSend(child, boot)}, Subscribe: []domain.Binding{sub}},
		reply("done"))
	h.beh.script(child.ID, domain.Step{Recorded: raw(`[]`), Done: true})
	h.post(f, "spawn", h.clock.Now())
	tc := recv(t, h.beh.started, "parent Receive")
	recv(t, h.beh.steps, "step 1")
	recv(t, h.beh.steps, "step 2")
	for range 2 {
		recv(t, h.turnEnds, "turn end")
	}

	st := h.steps(f.root.ID, tc.Agent.Epoch)
	require.Len(t, st, 2)
	assert.Equal(t, []domain.Bound{
		{Binding: domain.SpawnBindingID(child.ID), Address: child.ID, Actor: f.root.ID, Types: domain.DefaultReportTypes(), Op: domain.BoundSpawn},
		{Binding: sub.ID, Address: child.ID, Actor: f.root.ID, Types: []string{"found"}, Op: domain.BoundSubscribe},
	}, domain.BoundOf(st[0].Notes), "the step that spawned and subscribed")
	assert.Nil(t, domain.BoundOf(st[1].Notes), "a step that binds nothing")
}
