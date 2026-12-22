package memory_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	mem "github.com/loaapp/arbor/module/memory"
)

// The write and delete routes read the Idempotency-Key as every keyed
// route does (domain.CheckIdempotencyKey).
func TestTheNoteRoutesCheckTheIdempotencyKey(t *testing.T) {
	m, _, d := newModule(t)
	op := module.Request{Scope: domain.ModuleScope{App: "rpg", Partition: "camp"}, Declared: d,
		Caller: domain.Caller{Identity: domain.Identity{Subject: "gm", Audience: "employee", Scopes: []string{domain.ScopeSessionsReadAll}}, Kind: domain.CallerOperator}}
	send := func(method, path string, keys []string) error {
		rt, vals, ok := module.Match(m, method, strings.SplitN(path, "?", 2)[0])
		require.True(t, ok)
		r := httptest.NewRequest(method, "/x"+path, strings.NewReader(`{"text":"x","scope":"partition/all"}`))
		r.Header["Idempotency-Key"] = keys
		return module.Serve(httptest.NewRecorder(), r, rt, vals, op)
	}
	for _, c := range []struct{ method, path string }{
		{http.MethodPut, "/notes/world?partition=camp"},
		{http.MethodDelete, "/notes/world?partition=camp&scope=partition/all"},
	} {
		for name, keys := range map[string][]string{"empty": {""}, "a space": {"a b"}, "too long": {strings.Repeat("k", 257)}} {
			err := send(c.method, c.path, keys)
			require.Error(t, err, c.method+" "+name)
			assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
			assert.Equal(t, "Idempotency-Key", domain.As(err).Details[0].Field)
		}
	}
	assert.NoError(t, send(http.MethodPut, "/notes/world?partition=camp", []string{"k-1"}))
}

// A route's key repeated with another request is refused
// conflict.idempotency_key (Op.Route); the same request answers the first
// result and stores nothing new.
func TestARoutesKeyRepeatedWithAnotherRequestIsRefused(t *testing.T) {
	ctx := context.Background()
	m, store, declared := newModule(t)
	d, err := mem.Check(json.RawMessage(declared))
	require.NoError(t, err)
	v := mem.Viewer{App: "rpg", Partition: "camp", Session: "ev1", By: "operator:gm", Operator: true}
	op := func(key, text, desc string) mem.Op {
		return mem.Op{Route: true, Key: key, Text: text, Description: desc, Scope: "partition/all"}
	}
	first, err := m.Write(ctx, v, d, "k-1", op("world", "first", "where we are"))
	require.NoError(t, err)
	require.True(t, first.Written)

	again, err := m.Write(ctx, v, d, "k-1", op("world", "first", "where we are"))
	require.NoError(t, err)
	assert.Equal(t, first, again, "the same request answers the first result")

	for name, o := range map[string]mem.Op{
		"other text":        op("world", "second", "where we are"),
		"other description": op("world", "first", "somewhere else"),
		"another note":      {Route: true, Key: "scene", Text: "first", Description: "where we are", Scope: "session/all"},
	} {
		_, err := m.Write(ctx, v, d, "k-1", o)
		require.Error(t, err, name)
		assert.True(t, domain.HasCode(err, domain.CodeIdempotencyKey), "%s: %v", name, err)
	}
	_, err = m.Delete(ctx, v, d, "k-1", mem.Op{Route: true, Key: "world", Scope: "partition/all"})
	assert.True(t, domain.HasCode(err, domain.CodeIdempotencyKey), "a delete after a write: %v", err)

	n, ok, err := store.Get(ctx, mem.Ref{App: "rpg", Partition: "camp", Among: mem.AmongAll, Key: "world"})
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "first", n.Text)
	assert.Equal(t, int64(1), n.Version, "nothing new stored")
	_, ok, _ = store.Get(ctx, mem.Ref{App: "rpg", Partition: "camp", Among: mem.AmongAll, Key: "scene"})
	assert.False(t, ok)

	// a delete repeated: the same request answers the first result, even
	// unscoped (the note is gone, the request is the same), another is refused
	del, err := m.Delete(ctx, v, d, "k-2", mem.Op{Route: true, Key: "world"})
	require.NoError(t, err)
	assert.True(t, del.Deleted)
	del2, err := m.Delete(ctx, v, d, "k-2", mem.Op{Route: true, Key: "world"})
	require.NoError(t, err)
	assert.Equal(t, del, del2)
	_, err = m.Write(ctx, v, d, "k-2", op("world", "x", ""))
	assert.True(t, domain.HasCode(err, domain.CodeIdempotencyKey), "a write after a delete: %v", err)
}

// A tool's or a method's call id repeated with another request answers the
// first result and stores nothing (first-wins): a behavior's recorded call
// reruns on resume and may write new text under the same id
// (docs/scripting.md), so only a route refuses it (Op.Route).
func TestAToolsOrAMethodsCallIDRepeatedAnswersTheFirstResult(t *testing.T) {
	ctx := context.Background()
	m, store, declared := newModule(t)
	d, err := mem.Check(json.RawMessage(declared))
	require.NoError(t, err)
	v := mem.Viewer{App: "rpg", Partition: "camp", Session: "ev1", By: "operator:gm", Operator: true}
	first, err := m.Write(ctx, v, d, "c-1", mem.Op{Key: "world", Text: "first", Scope: "partition/all"})
	require.NoError(t, err)
	require.True(t, first.Written)
	again, err := m.Write(ctx, v, d, "c-1", mem.Op{Key: "world", Text: "rerun with other text", Scope: "partition/all"})
	require.NoError(t, err, "a rerun's write under the same call id is not refused")
	assert.Equal(t, first, again, "it answers the first result")
	del, err := m.Delete(ctx, v, d, "c-1", mem.Op{Key: "world", Scope: "partition/all"})
	require.NoError(t, err)
	assert.Equal(t, first, del, "the call id's first result, whatever the request")
	n, ok, err := store.Get(ctx, mem.Ref{App: "rpg", Partition: "camp", Among: mem.AmongAll, Key: "world"})
	require.NoError(t, err)
	require.True(t, ok, "nothing deleted")
	assert.Equal(t, "first", n.Text, "nothing new stored")
	assert.Equal(t, int64(1), n.Version)
}

// The same through the routes: a PUT repeated under one Idempotency-Key with
// other text is refused, with the same text it answers again.
func TestTheNoteRoutesRefuseAKeyReusedForAnotherRequest(t *testing.T) {
	m, _, d := newModule(t)
	op := module.Request{Scope: domain.ModuleScope{App: "rpg", Partition: "camp"}, Declared: d,
		Caller: domain.Caller{Identity: domain.Identity{Subject: "gm", Audience: "employee", Scopes: []string{domain.ScopeSessionsReadAll}}, Kind: domain.CallerOperator}}
	send := func(method, path, key, body string) error {
		rt, vals, ok := module.Match(m, method, strings.SplitN(path, "?", 2)[0])
		require.True(t, ok)
		r := httptest.NewRequest(method, "/x"+path, strings.NewReader(body))
		r.Header["Idempotency-Key"] = []string{key}
		return module.Serve(httptest.NewRecorder(), r, rt, vals, op)
	}
	put := "/notes/world?partition=camp"
	require.NoError(t, send(http.MethodPut, put, "k-1", `{"text":"one","scope":"partition/all"}`))
	require.NoError(t, send(http.MethodPut, put, "k-1", `{"text":"one","scope":"partition/all"}`))
	err := send(http.MethodPut, put, "k-1", `{"text":"two","scope":"partition/all"}`)
	assert.True(t, domain.HasCode(err, domain.CodeIdempotencyKey), "%v", err)
	err = send(http.MethodDelete, "/notes/world?partition=camp&scope=partition/all", "k-1", ``)
	assert.True(t, domain.HasCode(err, domain.CodeIdempotencyKey), "%v", err)
}
