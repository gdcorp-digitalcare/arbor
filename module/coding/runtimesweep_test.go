package coding_test

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/storetest"
)

const (
	sweptMsg   = "coding: swept workspaces' runtime directories no workspace needs"
	skippedMsg = "coding: a runtime directory was skipped by the sweep"
)

// start runs the module's node service until its start (the sweep among
// it) is done, then stops it.
func (f *runtimeFixture) start(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); f.m.Run(ctx) }()
	select {
	case <-f.waiting:
	case <-time.After(10 * time.Second):
		t.Fatal("the module's start did not finish")
	}
	cancel()
	<-done
	// Run asks for a second timer after the first: a later start waits for its own
	select {
	case <-f.waiting:
	default:
	}
}

// keyNaming makes actor's runtime directory with a spill file and an actor
// file holding names.
func (f *runtimeFixture) keyNaming(t *testing.T, actor, names string) string {
	t.Helper()
	dir := f.key(t, actor)
	require.NoError(t, os.WriteFile(filepath.Join(dir, coding.ActorFile), []byte(names), 0o600))
	return dir
}

func (f *runtimeFixture) openRow(t *testing.T, actor string) {
	t.Helper()
	_, _, err := f.store.Create(context.Background(), coding.Workspace{Actor: actor, Session: f.ref.ID, App: f.ref.App, Name: actor,
		State: coding.StateOpen, OpenedAt: storetest.T0})
	require.NoError(t, err)
}

func isGone(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Lstat(path)
	return os.IsNotExist(err)
}

// A node that died mid-command left a key with a spill file: its actor
// file names a closed workspace, or one no row knows; older than the
// margin, the next start sweeps it, and one line names it.
func TestTheSweepRemovesADeadNodesKey(t *testing.T) {
	for name, closed := range map[string]bool{"a closed workspace": true, "an unknown actor": false} {
		t.Run(name, func(t *testing.T) {
			f := newRuntimeFixture(t)
			if closed {
				f.row(t, "p.ws1")
			}
			dir := f.keyNaming(t, "p.ws1", "p.ws1")
			age(t, dir, past(f))
			f.start(t)
			assert.True(t, isGone(t, dir), "the key is swept")
			lines := f.logs.matching(t, sweptMsg)
			require.Len(t, lines, 1)
			assert.Equal(t, float64(1), lines[0]["count"])
			assert.Equal(t, []any{coding.RuntimeKey("p.ws1")}, lines[0]["keys"])
		})
	}
}

// The age guard at the start: a key changed within the margin is kept and
// said so; once the clock has passed the margin, the next start removes it.
func TestTheSweepsAgeGuard(t *testing.T) {
	f := newRuntimeFixture(t)
	dir := f.keyNaming(t, "p.ws1", "p.ws1")
	age(t, dir, f.clock.Now().Add(-coding.RuntimeMargin+time.Minute))
	f.start(t)
	assert.False(t, isGone(t, dir), "kept while fresh")
	assert.Empty(t, f.logs.matching(t, sweptMsg))
	lines := f.logs.matching(t, skippedMsg)
	require.Len(t, lines, 1)
	assert.Contains(t, lines[0]["why"], "changed within")
	f.clock.Advance(2 * time.Minute)
	f.start(t)
	assert.True(t, isGone(t, dir), "removed past the margin")
	require.Len(t, f.logs.matching(t, sweptMsg), 1)
}

// A key whose actor file names an open workspace is kept, and so is one
// whose file was forged to name a live one: the file can only keep a key.
func TestTheSweepKeepsALiveWorkspacesKey(t *testing.T) {
	f := newRuntimeFixture(t)
	f.openRow(t, "p.live")
	live := f.keyNaming(t, "p.live", "p.live")
	forged := f.keyNaming(t, "p.dead", "p.live")
	age(t, live, past(f))
	age(t, forged, past(f))
	f.start(t)
	assert.False(t, isGone(t, live), "an open workspace's key is kept")
	assert.False(t, isGone(t, forged), "a forged file naming a live workspace keeps its key")
	assert.Empty(t, f.logs.matching(t, "coding: "), "nothing to say")
}

// A key with no actor file is rowless: silent and old, it goes.
func TestTheSweepRemovesAKeyWithNoActorFile(t *testing.T) {
	f := newRuntimeFixture(t)
	dir := f.key(t, "p.ws1")
	age(t, dir, past(f))
	f.start(t)
	assert.True(t, isGone(t, dir))
	require.Len(t, f.logs.matching(t, sweptMsg), 1)
}

// Another node on the same coding home: its live keys name actors this
// node's store does not know, so they look rowless; an answering socket
// keeps one, a fresh file keeps one, and only a silent, old one goes.
func TestTheSweepKeepsAnotherNodesLiveKeys(t *testing.T) {
	f := newRuntimeFixture(t)
	answering := f.keyNaming(t, "p.other1", "p.other1")
	ln, err := net.Listen("unix", filepath.Join(answering, "proxy.sock"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	age(t, answering, past(f))
	fresh := f.keyNaming(t, "p.other2", "p.other2")
	age(t, fresh, f.clock.Now().Add(-time.Minute))
	old := f.keyNaming(t, "p.other3", "p.other3")
	age(t, old, past(f))
	f.start(t)
	assert.False(t, isGone(t, answering), "its socket answers")
	assert.False(t, isGone(t, fresh), "it changed within the margin")
	assert.True(t, isGone(t, old), "silent and old")
	whys := map[any]any{}
	for _, l := range f.logs.matching(t, skippedMsg) {
		whys[l["key"]] = l["why"]
	}
	assert.Equal(t, "its proxy socket answers", whys[coding.RuntimeKey("p.other1")])
	assert.Contains(t, whys[coding.RuntimeKey("p.other2")], "changed within")
	lines := f.logs.matching(t, sweptMsg)
	require.Len(t, lines, 1)
	assert.Equal(t, []any{coding.RuntimeKey("p.other3")}, lines[0]["keys"])
}

// A link and a key of the wrong mode are skipped and said so; the link's
// target is untouched.
func TestTheSweepSkipsWhatIsNotItsOwn(t *testing.T) {
	f := newRuntimeFixture(t)
	target := shortTemp(t)
	require.NoError(t, os.WriteFile(filepath.Join(target, "keep"), []byte("x"), 0o600))
	age(t, target, past(f))
	link := filepath.Join(f.root, coding.RuntimeKey("p.link"))
	require.NoError(t, os.Symlink(target, link))
	wide := f.key(t, "p.wide")
	require.NoError(t, os.Chmod(wide, 0o755))
	age(t, wide, past(f))
	f.start(t)
	assert.False(t, isGone(t, link))
	assert.False(t, isGone(t, filepath.Join(target, "keep")), "the link's target is untouched")
	assert.False(t, isGone(t, wide))
	whys := map[any]any{}
	for _, l := range f.logs.matching(t, skippedMsg) {
		whys[l["key"]] = l["why"]
	}
	assert.Equal(t, "it is a symbolic link", whys[coding.RuntimeKey("p.link")])
	assert.Contains(t, whys[coding.RuntimeKey("p.wide")], "not 0700")
	assert.Empty(t, f.logs.matching(t, sweptMsg))
}

// failingGet is a store whose read of one workspace fails.
type failingGet struct{ coding.Store }

func (failingGet) Get(context.Context, string) (coding.Workspace, error) {
	return coding.Workspace{}, domain.Unavailable("the store is down", nil)
}

// A store that errors keeps everything: the start goes on, and says why.
func TestTheSweepKeepsEverythingWhenTheStoreFails(t *testing.T) {
	f := newRuntimeFixtureOver(t, func(s coding.Store) coding.Store { return failingGet{s} })
	rowless := f.key(t, "p.a")
	named := f.keyNaming(t, "p.b", "p.b")
	age(t, rowless, past(f))
	age(t, named, past(f))
	f.start(t)
	assert.False(t, isGone(t, rowless), "nothing is removed, not even a rowless key")
	assert.False(t, isGone(t, named))
	assert.Empty(t, f.logs.matching(t, sweptMsg))
	require.Len(t, f.logs.matching(t, "coding: the workspaces could not be read: the sweep keeps every runtime directory"), 1)
}

// Nothing to remove: no line at all.
func TestTheSweepSaysNothingWhenNothingIsRemoved(t *testing.T) {
	f := newRuntimeFixture(t)
	f.start(t)
	require.NoError(t, os.RemoveAll(f.root))
	f.start(t)
	assert.Empty(t, f.logs.matching(t, "coding: "))
}

// The actor file is the first thing in a new key directory, holding only
// the actor's id.
func TestTheActorFileIsFirstInANewKey(t *testing.T) {
	f := newRuntimeFixture(t)
	dir, err := f.m.RuntimeOf("p.ws1")
	require.NoError(t, err)
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, coding.ActorFile, entries[0].Name())
	fi, err := os.Lstat(filepath.Join(dir, coding.ActorFile))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
	raw, err := os.ReadFile(filepath.Join(dir, coding.ActorFile))
	require.NoError(t, err)
	assert.Equal(t, "p.ws1", string(raw))
	_, err = f.m.RuntimeOf("p.ws1")
	require.NoError(t, err, "made again, the file stands")
}
