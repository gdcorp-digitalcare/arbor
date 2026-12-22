package coding_test

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/coding"
)

// openFork calls the open method as the fork's workspace actor p.w2.
func openFork(t *testing.T, f *pushFixture, fork module.SessionRef) reply {
	t.Helper()
	ws := module.ActorScope{Session: fork, Actor: "p.w2", Definition: coding.Definition, Kind: domain.DefinitionActor}
	out, err := f.m.For(ws, nil).Methods()["open"](context.Background(),
		module.CallInfo{CallID: fmt.Sprintf("x%d", callIDs.Add(1)), Session: fork, Actor: "p.w2"}, json.RawMessage(`{"repo":"app","name":"repo"}`))
	require.NoError(t, err)
	var r reply
	require.NoError(t, json.Unmarshal(out, &r), string(out))
	return r
}

// A fork of a head whose checkpoint left a path out says so in its open
// reply: the names, the total and a sentence that says what to do; a fork
// of a head that left nothing out carries no such field.
func TestAForksOpenReplyNamesWhatItsOriginLeftOut(t *testing.T) {
	ctx := context.Background()
	fork := module.SessionRef{ID: "p.22-77ffee00", App: "fixer"}
	actors := map[string]string{"p.w1": "p.w2"}

	t.Run("a head that left a path out", func(t *testing.T) {
		f := newPushFixture(t)
		f.write(t, workflow, "on: push\n")
		f.write(t, "kept.txt", "kept\n")
		require.Nil(t, call(t, f.gitFixture, "checkpoint", nil).Error)
		require.NoError(t, f.m.SessionForkedAs(ctx, f.ref, fork, 9, time.Time{}, actors))
		r := openFork(t, f, fork)
		require.Nil(t, r.Error, "%+v", r.Error)
		assert.JSONEq(t, `["`+workflow+` (added)"]`, string(r.Result["left_out"]))
		assert.JSONEq(t, "1", string(r.Result["left_out_total"]))
		assert.Contains(t, r.text(t), "left out 1 protected or hidden path(s)")
		assert.Contains(t, r.text(t), workflow)
		assert.Contains(t, r.text(t), "recreate")
	})
	t.Run("a head that left nothing out", func(t *testing.T) {
		f := newPushFixture(t)
		f.write(t, "kept.txt", "kept\n")
		require.Nil(t, call(t, f.gitFixture, "checkpoint", nil).Error)
		require.NoError(t, f.m.SessionForkedAs(ctx, f.ref, fork, 9, time.Time{}, actors))
		r := openFork(t, f, fork)
		require.Nil(t, r.Error, "%+v", r.Error)
		assert.NotContains(t, r.Result, "left_out")
		assert.NotContains(t, r.Result, "left_out_total")
		assert.NotContains(t, r.text(t), "left out")
	})
}

const droppedMsg = "coding: a workspace's tree was dropped with paths its checkpoint left out"

// A prune and a purge drop a tree whose row keeps left-out paths and say
// so once, with the session, the workspace and the names.
func TestADroppedTreeLogsWhatItsCheckpointLeftOut(t *testing.T) {
	ctx := context.Background()
	for _, how := range []string{"prune", "purge"} {
		t.Run(how, func(t *testing.T) {
			logs := &logLines{}
			f := newLoggedPushFixture(t, nil, slog.New(slog.NewJSONHandler(logs, nil)))
			f.write(t, workflow, "on: push\n")
			require.Nil(t, call(t, f.gitFixture, "checkpoint", nil).Error)
			require.Nil(t, call(t, f.gitFixture, "close", map[string]any{"reason": "done"}).Error)
			if how == "prune" {
				f.clock.Advance(coding.DefaultKeep() + time.Hour)
				n, err := f.m.Prune(ctx)
				require.NoError(t, err)
				require.Equal(t, 1, n)
			} else {
				require.NoError(t, f.m.SessionDeleted(ctx, f.ref))
			}
			lines := logs.matching(t, droppedMsg)
			require.Len(t, lines, 1)
			assert.Equal(t, f.ref.ID, lines[0]["session"])
			assert.Equal(t, "p.w1", lines[0]["workspace"])
			assert.Equal(t, []any{workflow + " (added)"}, lines[0]["left_out"])
			assert.True(t, strings.HasPrefix(lines[0]["msg"].(string), "coding:"))
		})
	}
}

// What a fork lacks is fixed when it is forked: a later checkpoint of the
// origin that left out another set changes nothing in the fork's reply, and
// neither does the origin's prune.
func TestAForkNamesTheSetItWasForkedWith(t *testing.T) {
	ctx := context.Background()
	fork := module.SessionRef{ID: "p.22-77ffee00", App: "fixer"}
	actors := map[string]string{"p.w1": "p.w2"}
	second := ".github/workflows/y.yml"

	t.Run("the origin checkpoints again with another set", func(t *testing.T) {
		f := newPushFixture(t)
		f.write(t, workflow, "on: push\n")
		require.Nil(t, call(t, f.gitFixture, "checkpoint", nil).Error)
		require.NoError(t, f.m.SessionForkedAs(ctx, f.ref, fork, 9, time.Time{}, actors))
		f.write(t, second, "on: push\n")
		again := call(t, f.gitFixture, "checkpoint", nil)
		require.Nil(t, again.Error, "%+v", again.Error)
		require.JSONEq(t, "2", string(again.Result["left_out_total"]), "the origin's set changed")
		r := openFork(t, f, fork)
		require.Nil(t, r.Error, "%+v", r.Error)
		assert.JSONEq(t, `["`+workflow+` (added)"]`, string(r.Result["left_out"]))
		assert.JSONEq(t, "1", string(r.Result["left_out_total"]))
	})
	t.Run("the origin is pruned", func(t *testing.T) {
		f := newPushFixture(t)
		f.write(t, workflow, "on: push\n")
		require.Nil(t, call(t, f.gitFixture, "checkpoint", nil).Error)
		require.NoError(t, f.m.SessionForkedAs(ctx, f.ref, fork, 9, time.Time{}, actors))
		require.Nil(t, call(t, f.gitFixture, "close", map[string]any{"reason": "done"}).Error)
		f.clock.Advance(coding.DefaultKeep() + time.Hour)
		n, err := f.m.Prune(ctx)
		require.NoError(t, err)
		require.Equal(t, 1, n)
		r := openFork(t, f, fork)
		require.Nil(t, r.Error, "%+v", r.Error)
		assert.JSONEq(t, `["`+workflow+` (added)"]`, string(r.Result["left_out"]))
	})
	t.Run("the origin is purged", func(t *testing.T) {
		f := newPushFixture(t)
		f.write(t, workflow, "on: push\n")
		require.Nil(t, call(t, f.gitFixture, "checkpoint", nil).Error)
		require.NoError(t, f.m.SessionForkedAs(ctx, f.ref, fork, 9, time.Time{}, actors))
		require.Nil(t, call(t, f.gitFixture, "close", map[string]any{"reason": "done"}).Error)
		require.NoError(t, f.m.SessionDeleted(ctx, f.ref))
		r := openFork(t, f, fork)
		require.Nil(t, r.Error, "%+v", r.Error)
		assert.JSONEq(t, `["`+workflow+` (added)"]`, string(r.Result["left_out"]))
	})
}

// callFork calls method as the fork's workspace actor p.w2.
func callFork(t *testing.T, f *pushFixture, fork module.SessionRef, method string, args any) reply {
	t.Helper()
	ws := module.ActorScope{Session: fork, Actor: "p.w2", Definition: coding.Definition, Kind: domain.DefinitionActor}
	raw, _ := json.Marshal(args)
	out, err := f.m.For(ws, nil).Methods()[method](context.Background(),
		module.CallInfo{CallID: fmt.Sprintf("x%d", callIDs.Add(1)), Session: fork, Actor: "p.w2"}, raw)
	require.NoError(t, err, method)
	var r reply
	require.NoError(t, json.Unmarshal(out, &r), string(out))
	return r
}

// Until a fork's own first checkpoint the set on its row is its origin's,
// and its status says so (the paths are not in its tree); after its own
// checkpoint the set is its own and the status uses the normal wording. The
// rule: the row's left-out fact carries `inherited`, set when the fork's row
// is made and replaced, with the rest, by a checkpoint of the fork's own.
func TestAForksStatusSaysWhoseLeftOutSetItIs(t *testing.T) {
	ctx := context.Background()
	fork := module.SessionRef{ID: "p.22-77ffee00", App: "fixer"}
	f := newPushFixture(t)
	f.write(t, workflow, "on: push\n")
	require.Nil(t, call(t, f.gitFixture, "checkpoint", nil).Error)
	require.NoError(t, f.m.SessionForkedAs(ctx, f.ref, fork, 9, time.Time{}, map[string]string{"p.w1": "p.w2"}))

	before := callFork(t, f, fork, "status", nil)
	require.Nil(t, before.Error, "%+v", before.Error)
	assert.Contains(t, before.text(t), "origin's checkpoint this fork was made from")
	assert.Contains(t, before.text(t), "not in this tree")
	assert.Contains(t, before.text(t), "recreate")
	assert.NotContains(t, before.text(t), "until a person removes them")

	// the origin's own status keeps the normal wording
	own := call(t, f.gitFixture, "status", nil)
	assert.Contains(t, own.text(t), "left out 1 protected or hidden path(s)")
	assert.NotContains(t, own.text(t), "origin's checkpoint")

	// the fork makes the same path itself, and its checkpoint leaves it out: its own set
	w, err := f.m.Ready(ctx, "p.w2", "")
	require.NoError(t, err)
	abs := filepath.Join(w.Clone, filepath.FromSlash(workflow))
	require.NoError(t, os.MkdirAll(filepath.Dir(abs), 0o755))
	require.NoError(t, os.WriteFile(abs, []byte("on: push\n"), 0o644))
	cp := callFork(t, f, fork, "checkpoint", nil)
	require.Nil(t, cp.Error, "%+v", cp.Error)
	after := callFork(t, f, fork, "status", nil)
	require.Nil(t, after.Error, "%+v", after.Error)
	assert.Contains(t, after.text(t), "last checkpoint left out 1 protected or hidden path(s)")
	assert.NotContains(t, after.text(t), "origin's checkpoint")
}

const droppedForkMsg = "coding: a workspace's tree was dropped with paths its origin's checkpoint left out"

// A fork's drop logs the inherited set in its own words.
func TestAForksDropLogsItsOriginsSet(t *testing.T) {
	ctx := context.Background()
	fork := module.SessionRef{ID: "p.22-77ffee00", App: "fixer"}
	logs := &logLines{}
	f := newLoggedPushFixture(t, nil, slog.New(slog.NewJSONHandler(logs, nil)))
	f.write(t, workflow, "on: push\n")
	require.Nil(t, call(t, f.gitFixture, "checkpoint", nil).Error)
	require.NoError(t, f.m.SessionForkedAs(ctx, f.ref, fork, 9, time.Time{}, map[string]string{"p.w1": "p.w2"}))
	require.NoError(t, f.m.SessionDeleted(ctx, fork))
	lines := logs.matching(t, droppedForkMsg)
	require.Len(t, lines, 1)
	assert.Equal(t, fork.ID, lines[0]["session"])
	assert.Equal(t, "p.w2", lines[0]["workspace"])
	assert.Equal(t, []any{workflow + " (added)"}, lines[0]["left_out"])
	assert.Empty(t, logs.matching(t, droppedMsg), "not the checkpoint's own wording")
}
