package coding_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/coding"
	codingmem "github.com/loaapp/arbor/module/coding/store/memory"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/workspace/engine"
	"github.com/loaapp/workspace/engine/sandbox"
)

// heldFixture is a shell fixture whose module keeps its waits and its
// approvals, posts its notices to n and answers its held calls into ans.
type heldFixture struct {
	*shellFixture
	ts        *timers
	n         *notices
	ans       *answers
	approvals *codingmem.Store
	waits     *codingmem.Store
}

func newHeldFixture(t *testing.T) *heldFixture {
	t.Helper()
	f := newShellFixture(t, nil, hosts{})
	h := &heldFixture{shellFixture: f, ts: newTimers(), n: newNotices(), ans: &answers{}, approvals: f.store, waits: f.store}
	m, err := coding.New(coding.Deps{Store: f.store, Clock: f.clock, IDs: f.ids(), Config: f.set, Git: f.m.Git(), Roots: []string{f.roots},
		Sandbox: f.m.Sandboxes(), Proxy: f.px, Runtime: shortTemp(t), PATH: "/usr/bin:/bin:/usr/sbin:/sbin", Blobs: memory.NewArtifactStore(),
		After: h.ts.after, Post: h.n, Answer: h.ans, Node: "node-1", Actors: &actors{}})
	require.NoError(t, err)
	f.m = m
	t.Cleanup(func() { _, _ = m.Close(context.Background(), "p.held", "the test ended") })
	return h
}

// A held wait on a local workspace's process is answered when the
// workspace closes, from the row its end left, and kept no longer.
func TestAHeldWaitIsAnsweredAtTheClose(t *testing.T) {
	ctx := context.Background()
	f := newHeldFixture(t)
	openShell(t, f.shellFixture, "p.held", sandbox.None)
	done := make(chan reply, 1)
	go func() {
		done <- f.call(t, "p.held", "shell", map[string]any{"command": "while [ ! -e go ]; do sleep 0.05; done", "background": true})
	}()
	f.ts.fire(t, time.Second)
	bg := <-done
	require.Nil(t, bg.Error, "%+v", bg.Error)
	id := bg.str(t, "process")

	raw, _ := json.Marshal(map[string]any{"action": "wait", "id": id, "until": "listening", "call": map[string]any{"id": "c7", "agent": "p.a1"}})
	ws := module.ActorScope{Session: f.ref, Actor: "p.held", Definition: coding.Definition, Kind: domain.DefinitionActor}
	out, err := f.m.For(ws, nil).Methods()["process"](ctx, module.CallInfo{CallID: "w", Session: f.ref, Actor: "p.held"}, raw)
	require.NoError(t, err)
	var held struct {
		Held bool `json:"held"`
	}
	require.NoError(t, json.Unmarshal(out, &held), string(out))
	require.True(t, held.Held, string(out))
	kept, err := f.waits.ListWaits(ctx, "p.held")
	require.NoError(t, err)
	require.Len(t, kept, 1)

	_, err = f.m.Close(ctx, "p.held", "done")
	require.NoError(t, err)
	got := f.ans.got
	require.Len(t, got, 1)
	assert.Equal(t, "p.a1/c7", got[0].CallID, "the agent's call")
	var res map[string]any
	require.NoError(t, json.Unmarshal(got[0].Result, &res))
	assert.Equal(t, engine.ProcessKilled, res["state"])
	assert.Contains(t, res["text"], "before it was listening")
	kept, err = f.waits.ListWaits(ctx, "p.held")
	require.NoError(t, err)
	assert.Empty(t, kept)
}

// An agent's command the rules hold, sent to the workspace's method with
// the agent's call: the engine refuses it until a person's approval of it
// is remembered for the session, and then runs it. A participant's is
// theirs to confirm, as before.
func TestAnAgentsHeldCommandRunsOnlyApproved(t *testing.T) {
	ctx := context.Background()
	f := newHeldFixture(t)
	openShell(t, f.shellFixture, "p.held", sandbox.None)
	command := "rm -rf scratch"
	asked := map[string]any{"command": command, "call": map[string]any{"id": "c1", "agent": "p.a1"}}

	r := f.call(t, "p.held", "shell", asked)
	require.NotNil(t, r.Error, "an approval nobody gave")
	assert.Equal(t, engine.CodeNeedsApproval, r.Error.Code)

	require.NoError(t, f.approvals.RememberApproval(ctx, f.ref.ID, engine.ApprovalKey(command), "ops", f.clock.Now()))
	r = f.call(t, "p.held", "shell", asked)
	require.Nil(t, r.Error, "%+v", r.Error)
	assert.Contains(t, r.text(t), "exit code 0")

	r = f.call(t, "p.held", "shell", map[string]any{"command": "rm -rf other", "asker": "participant"})
	require.NotNil(t, r.Error)
	assert.Equal(t, "conflict.confirm_required", r.Error.Code)
	assert.Contains(t, r.Error.Reason, "this command needs your confirmation: ")
	assert.Contains(t, r.Error.Reason, "; post it again with confirm: true (or as `$! <command>`)")
	r = f.call(t, "p.held", "shell", map[string]any{"command": "rm -rf other", "asker": "participant", "confirm": true})
	require.Nil(t, r.Error, "%+v", r.Error)

	r = f.call(t, "p.held", "shell", map[string]any{"command": "rm -rf third"})
	require.Nil(t, r.Error, "an actor's command was never asked about: %+v", r.Error)
}
