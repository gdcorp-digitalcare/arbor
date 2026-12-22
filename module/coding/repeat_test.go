package coding_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/workspace/engine"
	"github.com/loaapp/workspace/engine/files"
	"github.com/loaapp/workspace/engine/state"
)

// callAs is call under the call's id the test gives, as a recorded call
// made again (a resumed turn) carries it.
func callAs(t *testing.T, f *gitFixture, id, method string, args any) reply {
	t.Helper()
	ws := module.ActorScope{Session: f.ref, Actor: "p.w1", Definition: coding.Definition, Kind: domain.DefinitionActor}
	raw, _ := json.Marshal(args)
	out, err := f.m.For(ws, nil).Methods()[method](context.Background(), module.CallInfo{CallID: id, Session: f.ref, Actor: "p.w1"}, raw)
	require.NoError(t, err, "%s: a refusal is a reply, never a method's error (which would try the step again)", method)
	var r reply
	require.NoError(t, json.Unmarshal(out, &r), string(out))
	return r
}

// The engine's id rule as the module meets it (engine.Asked): a write
// sent again under its id with the same arguments is answered from its
// receipt, nothing written twice and its fact said again marked repeated,
// whatever the names the engine leaves out
// (at, asker, call, confirm, timeout) say the second time; the same id with
// other arguments is another call, refused req.invalid.params as a reply
// the agent reads, with nothing changed. A field present and empty is not
// the field left out: shown "" is another call than no shown, which is why
// the SDK's workspace must send the same args on a resume as on the first
// send (it does: they are a function of the actor's committed book and the
// message, docs/2026-11-09-design-coding-tools.md §4).
func TestARepeatedCallIdIsTheEnginesRepeat(t *testing.T) {
	f := newGitFixture(t)
	require.Nil(t, call(t, f, "open", map[string]any{"repo": "app", "name": "repo"}).Error)
	w, err := f.store.Get(context.Background(), "p.w1")
	require.NoError(t, err)
	content := func() string {
		b, err := os.ReadFile(filepath.Join(w.Clone, "new.txt"))
		require.NoError(t, err)
		return string(b)
	}

	first := callAs(t, f, "c1", "write", map[string]any{"path": "new.txt", "content": "one\n", "at": w.Head})
	require.Nil(t, first.Error, "%+v", first.Error)
	assert.Equal(t, "coding.write", first.Fact.Kind)

	again := callAs(t, f, "c1", "write", map[string]any{"path": "new.txt", "content": "one\n", "at": "elsewhere", "asker": "participant"})
	require.Nil(t, again.Error, "the same call sent again: %+v", again.Error)
	assert.Contains(t, again.text(t), "a repeated call")
	require.NotNil(t, again.Fact, "the repeat says the change again from its receipt (v0.8.1)")
	assert.Equal(t, "coding.write", again.Fact.Kind)
	assert.JSONEq(t, "true", string(again.Fact.Body["repeated"]))
	delete(again.Fact.Body, "repeated")
	assert.Equal(t, first.Fact.Body, again.Fact.Body, "the first answer's fact, but for repeated")
	assert.Equal(t, "one\n", content())

	for name, args := range map[string]map[string]any{
		"other content":         {"path": "new.txt", "content": "two\n"},
		"shown given, empty":    {"path": "new.txt", "content": "one\n", "shown": ""},
		"another file, same id": {"path": "other.txt", "content": "one\n"},
	} {
		other := callAs(t, f, "c1", "write", args)
		require.NotNil(t, other.Error, name)
		assert.Equal(t, files.CodeOtherCall, other.Error.Code, name)
		assert.Equal(t, "req.invalid.params", other.Error.Code, name)
		assert.Equal(t, "one\n", content(), "%s: nothing was changed", name)
	}
	_, err = os.Stat(filepath.Join(w.Clone, "other.txt"))
	assert.True(t, os.IsNotExist(err), "the other call wrote nothing")
}

// The engine's refusal of another call under a repeated id crosses into
// Arbor as a domain error with its code (domain.As reads its envelope
// through the fault it unwraps to), and is not retryable: the step that
// meets it reads a refusal and is never tried again for it.
func TestAnOtherCallIsADomainRefusal(t *testing.T) {
	var err error = &files.OtherCall{Receipt: state.Receipt{ID: "r1", Call: "c1", Asked: "h"}}
	e := domain.As(err)
	require.NotNil(t, e, "%v", err)
	assert.Equal(t, "req.invalid.params", e.Code)
	assert.False(t, e.Retryable)
	assert.True(t, domain.HasCode(err, "req.invalid"))
	assert.False(t, domain.IsRetryable(err))
	r, rerr := engine.Refusal(err)
	require.NoError(t, rerr, "a refusal the asker reads, not the node's failure")
	require.NotNil(t, r.Error)
	assert.Equal(t, "req.invalid.params", r.Error.Code)
}
