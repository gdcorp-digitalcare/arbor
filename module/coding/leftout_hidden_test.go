package coding_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/workspace/engine/fault"
	"github.com/loaapp/workspace/engine/gitws"
)

const hiddenFile = "secrets/customers.csv"

func hidingFixture(t *testing.T) *pushFixture {
	t.Helper()
	return newConfiguredPushFixture(t, nil, nil, func(c *coding.Config) {
		c.Paths = &coding.Paths{DenyRead: []string{"secrets/**"}}
	})
}

// A checkpoint made through git with no live engine judges the paths the
// owner hides as the engine does: the file is not committed, the checkpoint
// does not fail for want of a rule, and the row says it was left out by a
// count, never by name.
func TestTheFinalCheckpointWithNoEngineLeavesAHiddenPathOut(t *testing.T) {
	ctx := context.Background()
	f := hidingFixture(t)
	f.write(t, hiddenFile, "acme\n")
	f.write(t, "kept.txt", "kept\n")
	require.Nil(t, call(t, f.gitFixture, "status", nil).Error)
	f.m.Stop(ctx)
	m, err := coding.New(coding.Deps{Runtime: shortTemp(t), Store: f.store, Clock: f.clock, IDs: memory.NewIDGen("id2"), Config: f.set,
		Git: f.m.Git(), Roots: []string{f.roots}, Actors: f.acts})
	require.NoError(t, err)
	require.False(t, m.Live("p.w1"))
	_, err = m.FinalCheckpoint(ctx, "p.w1", "the session closed")
	require.NoError(t, err)
	shown := git(t, f.clone(t), "show", "--name-only", "--format=", "HEAD")
	assert.Contains(t, shown, "kept.txt")
	assert.NotContains(t, shown, hiddenFile)
	w, err := f.store.Get(ctx, "p.w1")
	require.NoError(t, err)
	assert.Equal(t, coding.LeftOut{Total: 1, Hidden: 1, Only: true}, w.LeftOut)
}

// The name of a hidden path reaches no one: not the checkpoint's reply or
// fact, the row, the status, the close's reply and fact. A protected path is
// named as before.
func TestAHiddenPathIsNeverNamed(t *testing.T) {
	ctx := context.Background()
	f := hidingFixture(t)
	f.write(t, hiddenFile, "acme\n")
	f.write(t, workflow, "on: push\n")
	f.write(t, "kept.txt", "kept\n")

	cp := call(t, f.gitFixture, "checkpoint", nil)
	require.Nil(t, cp.Error, "%+v", cp.Error)
	st := call(t, f.gitFixture, "status", nil)
	require.Nil(t, st.Error, "%+v", st.Error)
	closed := call(t, f.gitFixture, "close", map[string]any{"reason": "done"})
	require.Nil(t, closed.Error, "%+v", closed.Error)
	w, err := f.store.Get(ctx, "p.w1")
	require.NoError(t, err)
	row, err := json.Marshal(w.LeftOut)
	require.NoError(t, err)

	// what Arbor says of the left-out set: the checkpoint's reply and fact, the
	// status's left_out fields and its note, the close's reply and fact, the row
	// (the status's own file list is the engine's)
	lines := strings.Split(st.text(t), "\n")
	for name, v := range map[string]any{"checkpoint": cp, "status left_out": st.Result["left_out"], "status note": lines[len(lines)-1],
		"close": closed, "row": string(row)} {
		raw, err := json.Marshal(v)
		require.NoError(t, err)
		assert.NotContains(t, string(raw), "customers", name)
		assert.NotContains(t, string(raw), "secrets/", name)
	}
	assert.JSONEq(t, "2", string(cp.Result["left_out_total"]))
	assert.Contains(t, string(cp.Result["left_out"]), workflow)
	assert.Contains(t, cp.text(t), workflow)
	assert.Contains(t, cp.text(t), "1 hidden path(s)")
	assert.Contains(t, st.text(t), "1 hidden path(s)")
	assert.Equal(t, coding.LeftOut{Names: []string{workflow + " (added)"}, Total: 2, Hidden: 1, Only: true}, w.LeftOut)
}

// The engine's refusals of a commit, a checkout and a push over a path the
// owner hides carry the path in their details (for the embedder); none of it
// leaves the module: the reply the agent reads (and the step records), the
// log. The code, the reason and the count stay, so the agent knows why.
func TestAHiddenPathIsNeverNamedInARefusal(t *testing.T) {
	check := func(t *testing.T, logs *bytes.Buffer, r reply) {
		t.Helper()
		require.NotNil(t, r.Error)
		assert.Equal(t, "auth.forbidden.protected_path", r.Error.Code)
		assert.Contains(t, r.Error.Reason, "hides from reading")
		raw, err := json.Marshal(r)
		require.NoError(t, err)
		assert.NotContains(t, string(raw), "customers")
		assert.NotContains(t, string(raw), "secrets/")
		assert.NotContains(t, logs.String(), "customers")
		kinds := map[string]string{}
		for _, d := range r.Error.Details {
			kinds[d.Code] = d.Value
		}
		assert.Equal(t, "1", kinds[gitws.DetailHiddenTotal], "the count stays")
		assert.NotContains(t, kinds, "hidden_path", "the engine counts hidden paths now, and says no path")
	}
	newFixture := func(t *testing.T) (*pushFixture, *bytes.Buffer) {
		logs := &bytes.Buffer{}
		return newConfiguredPushFixture(t, nil, slog.New(slog.NewJSONHandler(logs, nil)), func(c *coding.Config) {
			c.Paths = &coding.Paths{DenyRead: []string{"secrets/**"}}
		}), logs
	}
	t.Run("commit", func(t *testing.T) {
		f, logs := newFixture(t)
		f.write(t, hiddenFile, "acme\n")
		check(t, logs, call(t, f.gitFixture, "commit", map[string]any{"message": "all"}))
	})
	t.Run("checkout", func(t *testing.T) {
		f, logs := newFixture(t)
		w, err := f.store.Get(context.Background(), "p.w1")
		require.NoError(t, err)
		f.write(t, hiddenFile, "acme\n")
		f.commit(t, "a hidden file, by hand")
		f.write(t, hiddenFile, "acme again\n")
		check(t, logs, call(t, f.gitFixture, "checkout", map[string]any{"ref": w.Base}))
	})
	t.Run("push", func(t *testing.T) {
		f, logs := newFixture(t)
		f.write(t, hiddenFile, "acme\n")
		f.commit(t, "a hidden file, by hand")
		r := call(t, f.gitFixture, "push", nil)
		check(t, logs, r)
		var commit string
		for _, d := range r.Error.Details {
			if d.Code == gitws.DetailHiddenCommit {
				commit = d.Value
			}
		}
		assert.NotEmpty(t, commit, "the commit that carries it stays")
		// the push's ask is the same refusal, as an error
		_, _, err := f.m.PushPrompt(context.Background(), f.acts.agents[0])
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, "auth.forbidden.protected_path"), "%v", err)
		assert.NotContains(t, err.Error(), "customers")
		e := fault.As(err)
		require.NotNil(t, e)
		for _, d := range e.Details {
			assert.NotContains(t, d.Value+d.Message, "customers")
		}
	})
}

// A checkpoint's text that does not carry the marker the filter rebuilds
// from, or that names a hidden path past it, is replaced whole by Arbor's own
// sentence from the structured list.
func TestACheckpointTextWithoutItsMarkerIsReplaced(t *testing.T) {
	list := []gitws.ProtectedChange{{Path: workflow, Change: "added", Why: "w"}, {Path: hiddenFile, Change: "added", Hidden: true}}
	for name, text := range map[string]string{
		"no marker":              "checkpoint abc; 2 paths were set aside: " + workflow + " (added), " + hiddenFile + " (added)",
		"name before the marker": "checkpoint of " + hiddenFile + "; 2 protected or hidden path(s) were left out: x",
	} {
		t.Run(name, func(t *testing.T) {
			body, _ := json.Marshal(map[string]any{"text": text, "left_out": list, "left_out_total": 2})
			raw := coding.HideLeftOut(json.RawMessage(`{"result":` + string(body) + `}`))
			assert.NotContains(t, string(raw), "customers")
			var r reply
			require.NoError(t, json.Unmarshal(raw, &r))
			assert.Contains(t, r.text(t), workflow)
			assert.Contains(t, r.text(t), "1 hidden path(s)")
			assert.Contains(t, r.text(t), "2 protected or hidden path(s) were left out")
		})
	}
}

// A path is literal: a glob given as one finds nothing, and the reply says
// why instead of a bare "no changes" or a pathspec refusal.
func TestAGlobGivenAsAPathIsSaidToBeNoPattern(t *testing.T) {
	f := newPushFixture(t)
	f.write(t, "a.txt", "a\n")
	diff := call(t, f.gitFixture, "diff", map[string]any{"path": "*.txt"})
	require.Nil(t, diff.Error, "%+v", diff.Error)
	assert.Contains(t, diff.text(t), "no changes")
	assert.Contains(t, diff.text(t), "not a pattern")
	plain := call(t, f.gitFixture, "diff", map[string]any{"path": "nothing.txt"})
	assert.NotContains(t, plain.text(t), "not a pattern", "a path with no glob characters is told nothing")

	c := call(t, f.gitFixture, "commit", map[string]any{"message": "m", "paths": []string{"*.txt"}})
	require.NotNil(t, c.Error, "a pattern is no path")
	assert.Contains(t, c.Error.Reason, "not a pattern")
	assert.Contains(t, coding.ToolParamDescription("diff", "path"), "not a pattern")
	assert.Contains(t, coding.ToolParamDescription("commit", "paths"), "not a pattern")
}
