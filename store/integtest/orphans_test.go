package integtest

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeProcs is the OS as the guard sees it: processes by pid, each exiting
// on the signals it heeds.
type fakeProcs struct {
	mu      sync.Mutex
	procs   map[int]*fakeProc
	signals []string // "pid:SIG"
}

type fakeProc struct {
	proc
	ignoresTERM bool
}

func newFakeProcs() *fakeProcs { return &fakeProcs{procs: map[int]*fakeProc{}} }

func (f *fakeProcs) add(pid int, p fakeProc) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.procs[pid] = &p
}

func (f *fakeProcs) inspect(pid int) (proc, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.procs[pid]
	if !ok {
		return proc{}, false, nil
	}
	return p.proc, true, nil
}

func (f *fakeProcs) signal(pid int, sig os.Signal) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.signals = append(f.signals, fmt.Sprintf("%d:%v", pid, sig))
	p, ok := f.procs[pid]
	if !ok {
		return nil // already gone
	}
	if sig == syscall.SIGTERM && p.ignoresTERM {
		return nil
	}
	delete(f.procs, pid)
	return nil
}

func (f *fakeProcs) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.signals...)
}

type logs struct {
	mu    sync.Mutex
	lines []string
}

func (l *logs) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func (l *logs) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.lines...)
}

const (
	testPID  = 4100
	pgPID    = 4200
	testT0   = "Mon Nov 9 10:00:00 2026"
	pgT0     = "Mon Nov 9 10:00:02 2026"
	pgBinary = "/home/dev/.embedded-postgres-go/bin-17.5.0/bin/postgres"
)

// world is one registry, one temp directory and one registered server.
type world struct {
	t        *testing.T
	procs    *fakeProcs
	logs     *logs
	registry string
	temp     string
	runtime  string // the server's runtime directory (arbor-pg-<digits>)
	entry    string // its registration file
}

func newWorld(t *testing.T, runtimeDir func(temp string) string) *world {
	t.Helper()
	root := t.TempDir()
	w := &world{t: t, procs: newFakeProcs(), logs: &logs{}, registry: filepath.Join(root, "registry"), temp: filepath.Join(root, "tmp")}
	require.NoError(t, os.MkdirAll(w.temp, 0o700))
	if runtimeDir == nil {
		runtimeDir = func(temp string) string { return filepath.Join(temp, "arbor-pg-123456") }
	}
	w.runtime = runtimeDir(w.temp)
	data := cfgDataDir(w.runtime)
	require.NoError(t, os.MkdirAll(data, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(data, "PG_VERSION"), []byte("17\n"), 0o600))
	var err error
	w.entry, err = register(w.registry, registration{
		PostgresPID: pgPID, PostgresStarted: pgT0, Port: 54321, DataDir: data,
		TestPID: testPID, TestStarted: testT0,
	})
	require.NoError(t, err)
	return w
}

// server puts the registered postmaster in the process table.
func (w *world) server(mod func(*fakeProc)) {
	p := fakeProc{proc: proc{UID: os.Getuid(), Started: pgT0, Command: pgBinary + " -D " + cfgDataDir(w.runtime) + " -p 54321"}}
	if mod != nil {
		mod(&p)
	}
	w.procs.add(pgPID, p)
}

func (w *world) reaper() *reaper {
	return &reaper{dir: w.registry, roots: []string{w.temp}, uid: os.Getuid(), procs: w.procs, logf: w.logs.logf, poll: time.Millisecond, grace: 50 * time.Millisecond}
}

func (w *world) reap() { w.reaper().reap(context.Background()) }

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func (w *world) assertUntouched() {
	w.t.Helper()
	assert.Empty(w.t, w.procs.sent(), "no signal")
	_, alive, _ := w.procs.inspect(pgPID)
	assert.True(w.t, alive, "the server still runs")
	assert.True(w.t, exists(w.runtime), "its directory stays")
}

func TestAServerWhoseTestProcessRunsIsLeftAlone(t *testing.T) {
	w := newWorld(t, nil)
	w.procs.add(testPID, fakeProc{proc: proc{UID: os.Getuid(), Started: testT0, Command: "/tmp/go-build/x.test"}})
	w.server(nil)
	w.reap()
	w.assertUntouched()
	assert.True(t, exists(w.entry), "its registration stays")
	assert.Empty(t, w.logs.all())
}

func TestAnOrphanIsStoppedAndItsFilesRemoved(t *testing.T) {
	w := newWorld(t, nil)
	w.server(nil)
	w.reap()
	assert.Equal(t, []string{fmt.Sprintf("%d:terminated", pgPID)}, w.procs.sent(), "SIGTERM only")
	_, alive, _ := w.procs.inspect(pgPID)
	assert.False(t, alive)
	assert.False(t, exists(w.runtime), "the runtime directory is removed")
	assert.True(t, exists(w.temp), "the temp directory itself stays")
	assert.False(t, exists(w.entry), "the registration is removed")
	require.Len(t, w.logs.all(), 1)
	assert.Contains(t, w.logs.all()[0], "stopped orphaned postgres pid 4200")
}

func TestARecycledTestPIDDoesNotKeepAnOrphan(t *testing.T) {
	w := newWorld(t, nil)
	w.procs.add(testPID, fakeProc{proc: proc{UID: os.Getuid(), Started: "Tue Nov 10 09:00:00 2026", Command: "/usr/bin/vim"}})
	w.server(nil)
	w.reap()
	_, alive, _ := w.procs.inspect(pgPID)
	assert.False(t, alive, "a test pid now naming another process is not the run that started the server")
	assert.False(t, exists(w.entry))
}

func TestAnOrphanThatIgnoresSmartShutdownGetsFastShutdown(t *testing.T) {
	w := newWorld(t, nil)
	w.server(func(p *fakeProc) { p.ignoresTERM = true })
	w.reap()
	assert.Equal(t, []string{fmt.Sprintf("%d:terminated", pgPID), fmt.Sprintf("%d:interrupt", pgPID)}, w.procs.sent(), "SIGTERM, then SIGINT, never SIGKILL")
	assert.False(t, exists(w.runtime))
	assert.False(t, exists(w.entry))
}

func TestAPIDWithAnotherCommandLineIsNotStopped(t *testing.T) {
	for name, cmd := range map[string]string{
		"another program":        "/usr/bin/python3 -D " + "%s",
		"postgres not embedded":  "/opt/homebrew/opt/postgresql@17/bin/postgres -D %s",
		"another data directory": pgBinary + " -D /var/lib/postgres/data",
		"a longer data path":     pgBinary + " -D %s2 -p 1",
		"no -D":                  pgBinary + " -p 54321",
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, nil)
			c := cmd
			if strings.Contains(c, "%s") {
				c = fmt.Sprintf(c, cfgDataDir(w.runtime))
			}
			w.server(func(p *fakeProc) { p.Command = c })
			w.reap()
			w.assertUntouched()
			assert.True(t, exists(w.entry), "the registration stays")
			require.Len(t, w.logs.all(), 1)
			assert.Contains(t, w.logs.all()[0], "not stopping pid 4200: command line")
		})
	}
}

func TestAStartTimeThatDoesNotMatchIsNotStopped(t *testing.T) {
	w := newWorld(t, nil)
	w.server(func(p *fakeProc) { p.Started = "Wed Nov 11 08:00:00 2026" })
	w.reap()
	w.assertUntouched()
	assert.False(t, exists(w.entry), "the registered server is gone (its pid was recycled): its registration is dropped")
	require.Len(t, w.logs.all(), 1)
	assert.Contains(t, w.logs.all()[0], "not stopping pid 4200: start time")
}

func TestAnotherUsersProcessIsNotStopped(t *testing.T) {
	w := newWorld(t, nil)
	w.server(func(p *fakeProc) { p.UID = os.Getuid() + 1 })
	w.reap()
	w.assertUntouched()
	assert.True(t, exists(w.entry))
	require.Len(t, w.logs.all(), 1)
	assert.Contains(t, w.logs.all()[0], "owned by uid")
}

func TestADataDirectoryNotArborsIsNotRemoved(t *testing.T) {
	t.Run("outside the temp directory", func(t *testing.T) {
		w := newWorld(t, func(temp string) string { return filepath.Join(filepath.Dir(temp), "elsewhere", "arbor-pg-777") })
		w.server(nil)
		w.reap()
		_, alive, _ := w.procs.inspect(pgPID)
		assert.False(t, alive, "the server, whose identity checked, is stopped")
		assert.True(t, exists(w.runtime), "its directory, outside the temp directory, is not removed")
		assert.False(t, exists(w.entry))
		require.Len(t, w.logs.all(), 1)
		assert.Contains(t, w.logs.all()[0], "not directly in a temp directory")
	})
	t.Run("deeper inside the temp directory", func(t *testing.T) {
		w := newWorld(t, func(temp string) string { return filepath.Join(temp, "keep", "arbor-pg-777") })
		w.server(nil)
		w.reap()
		assert.True(t, exists(w.runtime), "only a directory directly in a temp root is removed")
		require.Len(t, w.logs.all(), 1)
		assert.Contains(t, w.logs.all()[0], "not directly in a temp directory")
	})
	t.Run("in a _temp not under _work", func(t *testing.T) {
		w := newWorld(t, func(temp string) string { return filepath.Join(filepath.Dir(temp), "other", "_temp", "arbor-pg-777") })
		w.server(nil)
		w.reap()
		assert.True(t, exists(w.runtime), "a _temp of no runner's shape is not a temp root")
		require.Len(t, w.logs.all(), 1)
		assert.Contains(t, w.logs.all()[0], "not directly in a temp directory")
	})
	t.Run("a symlink named arbor-pg-<digits> to a directory not named so", func(t *testing.T) {
		w := newWorld(t, func(temp string) string { return filepath.Join(filepath.Dir(temp), "precious") })
		link := filepath.Join(w.temp, "arbor-pg-999")
		require.NoError(t, os.Symlink(w.runtime, link))
		w.server(nil)
		// the registration names the link's data directory
		require.NoError(t, os.Remove(w.entry))
		var err error
		w.entry, err = register(w.registry, registration{PostgresPID: pgPID, PostgresStarted: pgT0, Port: 54321, DataDir: cfgDataDir(link), TestPID: testPID, TestStarted: testT0})
		require.NoError(t, err)
		w.server(func(p *fakeProc) { p.Command = pgBinary + " -D " + cfgDataDir(link) })
		w.reap()
		assert.True(t, exists(w.runtime), "what the link resolves to is not removed")
		require.Len(t, w.logs.all(), 1)
		assert.Contains(t, w.logs.all()[0], "not named arbor-pg-<digits>")
	})
	t.Run("not named arbor-pg-<digits>", func(t *testing.T) {
		w := newWorld(t, func(temp string) string { return filepath.Join(temp, "arbor-pg-12ab") })
		w.server(nil)
		w.reap()
		_, alive, _ := w.procs.inspect(pgPID)
		assert.False(t, alive)
		assert.True(t, exists(w.runtime), "a directory not named arbor-pg-<digits> is not removed")
		require.Len(t, w.logs.all(), 1)
		assert.Contains(t, w.logs.all()[0], "not named arbor-pg-<digits>")
	})
	t.Run("no arbor-pg- in the data directory at all", func(t *testing.T) {
		w := newWorld(t, func(temp string) string { return filepath.Join(temp, "pgdata-1") })
		w.server(nil)
		w.reap()
		w.assertUntouched()
		assert.True(t, exists(w.entry))
	})
}

// A server made under one runner's RUNNER_TEMP is an orphan another runner's
// job reaps: the same user, the same registry, another RUNNER_TEMP.
func TestAnOrphanInAnotherRunnersTempIsRemoved(t *testing.T) {
	var other string
	w := newWorld(t, func(temp string) string {
		other = filepath.Join(filepath.Dir(temp), "runners", "hyperv-i9-1", "_work", "_temp")
		return filepath.Join(other, "arbor-pg-123456")
	})
	w.server(nil)
	w.reap()
	_, alive, _ := w.procs.inspect(pgPID)
	assert.False(t, alive)
	assert.False(t, exists(w.runtime), "its directory, directly in a runner's temp, is removed")
	assert.True(t, exists(other), "the runner's temp itself stays")
	assert.False(t, exists(w.entry))
	require.Len(t, w.logs.all(), 1)
	assert.Contains(t, w.logs.all()[0], "stopped orphaned postgres pid 4200")
}

// The runner empties RUNNER_TEMP between jobs, so an orphan's directory, and
// the runner's temp itself, may be gone by the time a reaper looks.
func TestAnOrphanWhoseDirectoryIsGoneIsStillReaped(t *testing.T) {
	var other string
	w := newWorld(t, func(temp string) string {
		other = filepath.Join(filepath.Dir(temp), "actions-runner", "_work", "_temp")
		return filepath.Join(other, "arbor-pg-123456")
	})
	require.NoError(t, os.RemoveAll(other))
	w.server(nil)
	w.reap()
	_, alive, _ := w.procs.inspect(pgPID)
	assert.False(t, alive)
	assert.False(t, exists(w.entry))
	require.Len(t, w.logs.all(), 1)
	assert.Contains(t, w.logs.all()[0], "stopped orphaned postgres pid 4200", "a directory already gone is no failure")
}

func TestARegistrationWhoseServerIsGoneIsDroppedQuietly(t *testing.T) {
	w := newWorld(t, nil)
	w.reap()
	assert.False(t, exists(w.entry))
	assert.Empty(t, w.procs.sent())
	assert.Empty(t, w.logs.all(), "quietly")
}

func TestTwoReapersAtOnce(t *testing.T) {
	w := newWorld(t, nil)
	w.server(nil)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w.reap()
		}()
	}
	wg.Wait()
	_, alive, _ := w.procs.inspect(pgPID)
	assert.False(t, alive)
	assert.False(t, exists(w.runtime))
	assert.False(t, exists(w.entry))
	for _, l := range w.logs.all() {
		assert.Contains(t, l, "stopped orphaned postgres", "no reaper reports a failure")
	}
	for _, s := range w.procs.sent() {
		assert.Equal(t, fmt.Sprintf("%d:terminated", pgPID), s, "only SIGTERM, at most once per reaper")
	}
}

func TestTheRegistryIgnoresWhatIsNotARegistration(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, ".reg-1.tmp"), []byte("{"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "notes.txt"), []byte("x"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "pg-1-2.json"), []byte("{not json"), 0o600))
	l := &logs{}
	(&reaper{dir: root, roots: []string{root}, uid: os.Getuid(), procs: newFakeProcs(), logf: l.logf, poll: time.Millisecond, grace: time.Millisecond}).reap(context.Background())
	assert.True(t, exists(filepath.Join(root, "pg-1-2.json")), "an unreadable registration is left")
	require.Len(t, l.all(), 1)
	assert.Contains(t, l.all()[0], "not a registration")
	(&reaper{dir: filepath.Join(root, "missing"), procs: newFakeProcs(), logf: l.logf}).reap(context.Background())
	assert.Len(t, l.all(), 1, "no registry is not worth a line")
}

func TestRegisterServerRecordsBothProcesses(t *testing.T) {
	root := t.TempDir()
	data := cfgDataDir(filepath.Join(root, "arbor-pg-42"))
	require.NoError(t, os.MkdirAll(data, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(data, "postmaster.pid"), []byte("4200\n"+data+"\n1731400000\n54321\n"), 0o600))
	f := newFakeProcs()
	f.add(pgPID, fakeProc{proc: proc{UID: os.Getuid(), Started: pgT0, Command: pgBinary + " -D " + data}})
	f.add(os.Getpid(), fakeProc{proc: proc{UID: os.Getuid(), Started: testT0, Command: "x.test"}})
	l := &logs{}
	registry := filepath.Join(root, "registry")
	unregister := registerServer(f, registry, 54321, data, l.logf)
	assert.Empty(t, l.all())
	b, err := os.ReadFile(filepath.Join(registry, "pg-4200-54321.json"))
	require.NoError(t, err)
	assert.JSONEq(t, fmt.Sprintf(`{"postgres_pid":4200,"postgres_started":%q,"port":54321,"data_dir":%q,"test_pid":%d,"test_started":%q}`, pgT0, data, os.Getpid(), testT0), string(b))
	unregister()
	assert.False(t, exists(filepath.Join(registry, "pg-4200-54321.json")))
	unregister() // twice is fine
}

func TestParsePS(t *testing.T) {
	p, alive, err := parsePS("  501 Thu Nov  5 09:01:02 2026     /Users/a b/.embedded-postgres-go/bin-17.5.0/bin/postgres -D /tmp/arbor-pg-1/data -p 5")
	require.NoError(t, err)
	assert.True(t, alive)
	assert.Equal(t, proc{UID: 501, Started: "Thu Nov 5 09:01:02 2026", Command: "/Users/a b/.embedded-postgres-go/bin-17.5.0/bin/postgres -D /tmp/arbor-pg-1/data -p 5"}, p)
	_, _, err = parsePS("501 Thu Nov 5")
	assert.Error(t, err)
}

func TestPSInspectsThisProcessAndNoOther(t *testing.T) {
	p, alive, err := psProcesses{}.inspect(os.Getpid())
	require.NoError(t, err)
	assert.True(t, alive)
	assert.Equal(t, os.Getuid(), p.UID)
	assert.Len(t, strings.Fields(p.Started), 5)
	again, _, err := psProcesses{}.inspect(os.Getpid())
	require.NoError(t, err)
	assert.Equal(t, p.Started, again.Started, "a process's start time reads the same twice")
	// a pid past every system's pid_max names no process
	_, alive, err = psProcesses{}.inspect(99_999_999)
	require.NoError(t, err)
	assert.False(t, alive)
}

func TestRuntimeRootIsTheRunnersTempWhenItExists(t *testing.T) {
	runner := t.TempDir()
	assert.Equal(t, runner, runtimeRoot(runner), "RUNNER_TEMP naming a directory")
	assert.Equal(t, os.TempDir(), runtimeRoot(""), "RUNNER_TEMP unset")
	assert.Equal(t, os.TempDir(), runtimeRoot(filepath.Join(runner, "missing")), "RUNNER_TEMP naming nothing")
	file := filepath.Join(runner, "a-file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	assert.Equal(t, os.TempDir(), runtimeRoot(file), "RUNNER_TEMP naming a file")
	assert.Equal(t, os.TempDir(), runtimeRoot("relative/dir"), "RUNNER_TEMP not absolute")
}
