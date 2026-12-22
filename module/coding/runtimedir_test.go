package coding_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/coding"
	codingmem "github.com/loaapp/arbor/module/coding/store/memory"
	"github.com/loaapp/arbor/module/coding/storetest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/workspace/engine/gitws"
)

// logLines is a slog handler's output, one JSON record a line.
type logLines struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logLines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

// matching are the records whose message starts with prefix.
func (l *logLines) matching(t *testing.T, prefix string) []map[string]any {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(l.buf.String()), "\n") {
		if line == "" {
			continue
		}
		var r map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &r))
		if msg, _ := r["msg"].(string); strings.HasPrefix(msg, prefix) {
			out = append(out, r)
		}
	}
	return out
}

type runtimeFixture struct {
	m     *coding.Module
	store coding.Store
	clock *memory.Clock
	root  string
	logs  *logLines
	ref   module.SessionRef
	// waiting is told when Run's start is done
	waiting chan struct{}
}

// newRuntimeFixture is a module over a runtime root of the test's own
// (removed at its end), with no git: the purge's removal needs none.
func newRuntimeFixture(t *testing.T) *runtimeFixture {
	t.Helper()
	return newRuntimeFixtureOver(t, nil)
}

// newRuntimeFixtureOver is newRuntimeFixture over the store wrap makes of
// the memory one (nil: the memory one).
func newRuntimeFixtureOver(t *testing.T, wrap func(coding.Store) coding.Store) *runtimeFixture {
	t.Helper()
	root := shortTemp(t)
	logs := &logLines{}
	var store coding.Store = codingmem.New()
	if wrap != nil {
		store = wrap(store)
	}
	clock := memory.NewClock(storetest.T0)
	never, waiting := make(chan time.Time), make(chan struct{}, 1)
	// Run asks for its timers once its start (the sweep, the recovery) is done
	after := func(time.Duration) <-chan time.Time {
		select {
		case waiting <- struct{}{}:
		default:
		}
		return never
	}
	m, err := coding.New(coding.Deps{Runtime: root, Store: store, Clock: clock, IDs: memory.NewIDGen("id"),
		After: after, Logger: slog.New(slog.NewJSONHandler(logs, nil))})
	require.NoError(t, err)
	return &runtimeFixture{m: m, store: store, clock: clock, root: root, logs: logs, waiting: waiting, ref: module.SessionRef{ID: "p.11aa-0b5c9e2a", App: "fixer"}}
}

// row stores a closed workspace of the fixture's session for actor.
func (f *runtimeFixture) row(t *testing.T, actor string) {
	t.Helper()
	_, _, err := f.store.Create(context.Background(), coding.Workspace{Actor: actor, Session: f.ref.ID, App: f.ref.App, Name: actor,
		State: coding.StateOpen, OpenedAt: storetest.T0})
	require.NoError(t, err)
	require.NoError(t, f.store.Close(context.Background(), actor, storetest.T0))
}

// key makes actor's runtime directory as a dead node's command left it:
// out/ with a spill file in it.
func (f *runtimeFixture) key(t *testing.T, actor string) string {
	t.Helper()
	dir := filepath.Join(f.root, coding.RuntimeKey(actor))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "out"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "out", "cmd-1.log"), []byte("the command's output"), 0o600))
	return dir
}

// age sets the times of dir and everything in it to at, links untouched.
func age(t *testing.T, dir string, at time.Time) {
	t.Helper()
	require.NoError(t, filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		return os.Chtimes(p, at, at)
	}))
}

func past(f *runtimeFixture) time.Time { return f.clock.Now().Add(-coding.RuntimeMargin - time.Minute) }

const leftMsg = "coding: a workspace's runtime directory was left for the next start's sweep"

// A session's removal (its archive or purge) removes each workspace's
// runtime directory the guard lets go: a spill file does not outlive it.
func TestThePurgeRemovesAWorkspacesRuntimeDirectory(t *testing.T) {
	f := newRuntimeFixture(t)
	f.row(t, "p.ws1")
	dir := f.key(t, "p.ws1")
	age(t, dir, past(f))
	require.NoError(t, f.m.SessionDeleted(context.Background(), f.ref))
	_, err := os.Lstat(dir)
	assert.True(t, os.IsNotExist(err), "the key is gone: %v", err)
	assert.Empty(t, f.logs.matching(t, leftMsg))
}

// A key something changed in within the margin is left, the purge
// completes, and one line says so with the session and the key.
func TestAPurgeLeavesAFreshRuntimeDirectory(t *testing.T) {
	f := newRuntimeFixture(t)
	f.row(t, "p.ws1")
	dir := f.key(t, "p.ws1")
	age(t, dir, past(f))
	fresh := f.clock.Now().Add(-time.Minute)
	require.NoError(t, os.Chtimes(filepath.Join(dir, "out", "cmd-1.log"), fresh, fresh))
	require.NoError(t, f.m.SessionDeleted(context.Background(), f.ref))
	_, err := os.Lstat(filepath.Join(dir, "out", "cmd-1.log"))
	require.NoError(t, err, "the key is left")
	lines := f.logs.matching(t, leftMsg)
	require.Len(t, lines, 1)
	assert.Equal(t, f.ref.ID, lines[0]["session"])
	assert.Equal(t, coding.RuntimeKey("p.ws1"), lines[0]["key"])
	assert.Contains(t, lines[0]["why"], "changed within")
	_, err = f.store.Get(context.Background(), "p.ws1")
	assert.Error(t, err, "the purge completed: the row is gone")
}

// A key whose proxy socket answers is left; the purge completes.
func TestAPurgeLeavesARuntimeDirectoryWhoseSocketAnswers(t *testing.T) {
	f := newRuntimeFixture(t)
	f.row(t, "p.ws1")
	dir := f.key(t, "p.ws1")
	ln, err := net.Listen("unix", filepath.Join(dir, "proxy.sock"))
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
	age(t, dir, past(f))
	require.NoError(t, f.m.SessionDeleted(context.Background(), f.ref))
	_, err = os.Lstat(dir)
	require.NoError(t, err, "the key is left")
	lines := f.logs.matching(t, leftMsg)
	require.Len(t, lines, 1)
	assert.Equal(t, "its proxy socket answers", lines[0]["why"])
}

// A socket nobody listens on any more does not hold a key back.
func TestADeadSocketDoesNotHoldAKey(t *testing.T) {
	f := newRuntimeFixture(t)
	dir := f.key(t, "p.ws1")
	ln, err := net.Listen("unix", filepath.Join(dir, "proxy.sock"))
	require.NoError(t, err)
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	require.NoError(t, ln.Close())
	age(t, dir, past(f))
	removed, kept, err := f.m.RemoveKey(coding.RuntimeKey("p.ws1"), f.clock.Now())
	require.NoError(t, err)
	assert.Empty(t, kept)
	assert.True(t, removed)
}

// The age guard, both sides: kept while something in it changed within the
// margin of the clock, removed once the clock has passed it.
func TestTheRuntimeAgeGuard(t *testing.T) {
	f := newRuntimeFixture(t)
	dir := f.key(t, "p.ws1")
	age(t, dir, f.clock.Now().Add(-coding.RuntimeMargin+time.Minute))
	key := coding.RuntimeKey("p.ws1")
	removed, kept, err := f.m.RemoveKey(key, f.clock.Now())
	require.NoError(t, err)
	assert.False(t, removed)
	assert.Contains(t, kept, "changed within")
	f.clock.Advance(2 * time.Minute)
	removed, kept, err = f.m.RemoveKey(key, f.clock.Now())
	require.NoError(t, err)
	assert.Empty(t, kept)
	assert.True(t, removed)
	_, err = os.Lstat(dir)
	assert.True(t, os.IsNotExist(err))
}

// A key that is not a plain directory of this user's with mode 0700 is
// kept, and the guard never follows a link: a link's target is untouched.
func TestTheRuntimeGuardKeepsWhatIsNotItsOwn(t *testing.T) {
	t.Run("a symbolic link", func(t *testing.T) {
		f := newRuntimeFixture(t)
		target := shortTemp(t)
		require.NoError(t, os.WriteFile(filepath.Join(target, "keep"), []byte("x"), 0o600))
		age(t, target, past(f))
		key := coding.RuntimeKey("p.ws1")
		require.NoError(t, os.Symlink(target, filepath.Join(f.root, key)))
		removed, kept, err := f.m.RemoveKey(key, f.clock.Now())
		require.NoError(t, err)
		assert.False(t, removed)
		assert.Equal(t, "it is a symbolic link", kept)
		_, err = os.Stat(filepath.Join(target, "keep"))
		assert.NoError(t, err, "the link's target is untouched")
	})
	t.Run("mode 0755", func(t *testing.T) {
		f := newRuntimeFixture(t)
		dir := f.key(t, "p.ws1")
		require.NoError(t, os.Chmod(dir, 0o755))
		age(t, dir, past(f))
		removed, kept, err := f.m.RemoveKey(coding.RuntimeKey("p.ws1"), f.clock.Now())
		require.NoError(t, err)
		assert.False(t, removed)
		assert.Contains(t, kept, "not 0700")
		_, err = os.Lstat(dir)
		assert.NoError(t, err)
	})
	t.Run("another user's", func(t *testing.T) {
		t.Skip("a directory owned by another user needs privileges this test does not take (chown); the owner check reads Stat_t.Uid against os.Getuid")
	})
	t.Run("a purge with a linked key completes and logs it", func(t *testing.T) {
		f := newRuntimeFixture(t)
		f.row(t, "p.ws1")
		target := shortTemp(t)
		require.NoError(t, os.Symlink(target, filepath.Join(f.root, coding.RuntimeKey("p.ws1"))))
		require.NoError(t, f.m.SessionDeleted(context.Background(), f.ref))
		lines := f.logs.matching(t, leftMsg)
		require.Len(t, lines, 1)
		assert.Equal(t, "it is a symbolic link", lines[0]["why"])
		_, err := os.Stat(target)
		assert.NoError(t, err)
	})
}

// A workspace with no runtime directory (a forked row never made one)
// leaves nothing to say.
func TestAPurgeWithNoRuntimeDirectorySaysNothing(t *testing.T) {
	f := newRuntimeFixture(t)
	f.row(t, "p.ws1")
	require.NoError(t, f.m.SessionDeleted(context.Background(), f.ref))
	assert.Empty(t, f.logs.matching(t, "coding: a workspace's runtime directory"))
}

// At its start the node writes runtime-dir in the coding home, holding the
// runtime root's path, and logs it once.
func TestTheNodeWritesWhereItsRuntimeRootIs(t *testing.T) {
	home, root := realDir(t), shortTemp(t)
	clock := memory.NewClock(storetest.T0)
	g, err := gitws.New(gitws.Options{Runner: gitws.Exec{Path: gitBin(t)}, Home: home, Clock: clock, CheckpointPrefix: coding.CheckpointPrefix, SavedRefs: coding.SavedRefs})
	require.NoError(t, err)
	logs := &logLines{}
	never := make(chan time.Time)
	m, err := coding.New(coding.Deps{Runtime: root, Store: codingmem.New(), Clock: clock, IDs: memory.NewIDGen("id"), Git: g,
		After: func(time.Duration) <-chan time.Time { return never }, Logger: slog.New(slog.NewJSONHandler(logs, nil))})
	require.NoError(t, err)
	assert.Equal(t, root, m.RuntimeRoot())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m.Run(ctx)
	raw, err := os.ReadFile(filepath.Join(home, coding.RuntimeDirFile))
	require.NoError(t, err)
	assert.Equal(t, root+"\n", string(raw))
	lines := logs.matching(t, "coding: the workspaces' runtime directories")
	require.Len(t, lines, 1)
	assert.Equal(t, root, lines[0]["root"])
}
