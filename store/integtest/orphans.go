package integtest

// The orphan guard: an embedded Postgres whose test process died (a panic,
// a kill, go test's -timeout) never ran its stop, and the server stays,
// reparented to init, holding a port, memory and its data directory. Every
// server StartPostgres boots is registered here, one small file per server,
// and each test process reaps, once, before it boots its own, the
// registered servers whose test process is gone.
//
// Where the registry lives and what that means on CI: it is under the
// user's cache directory (os.UserCacheDir()/arbor-test/pg: ~/Library/Caches
// on macOS, $XDG_CACHE_HOME or ~/.cache on Linux), never the job's temp, so
// it survives the process and the job. The AWS runners are fresh instances
// per job, so nothing survives there and nothing needs reaping. The hyperv
// runners keep the runner user's home between jobs, so a killed job's
// server is reaped by the next integration job on that host. ARBOR_TEST_PG_REGISTRY
// names another directory (this package's own end-to-end test uses it).
//
// Only what is registered is reaped: a server started before the guard
// existed, or by anything else, is in no registry and is left alone. The
// process table is never scanned.
//
// What makes a registered server an orphan, and what is checked before it
// is stopped (reapOne): its test process is gone, or its pid now names a
// process with another start time; and the server's own pid exists, its
// start time is the recorded one (a recycled pid is not the server), its
// command line is the embedded binary (a path under /.embedded-postgres-go/
// ending in /bin/postgres) with -D the recorded data directory, whose
// parent is named arbor-pg-…, and it belongs to this user. Only then is it sent
// SIGTERM (smart shutdown), then SIGINT (fast) if it is still there after a
// bounded wait, never SIGKILL. Its runtime directory (the data directory's
// parent) is removed only when it is named arbor-pg-<digits> and sits
// directly in a temp root: the system temp directory, this process's
// runtime root, or a directory of a runner's temp shape (<work>/_work/_temp:
// a server on CI is made under its job's RUNNER_TEMP, and the reaper may run
// in another runner's job on the same host, with another RUNNER_TEMP). A
// directory already gone (the runner empties RUNNER_TEMP between jobs) is
// not an error. Two reapers at once are safe: a signal to a process already
// gone and a removal of a file already removed are not errors.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// RegistryEnv names the registry directory instead of the default under
// the user's cache directory.
const RegistryEnv = "ARBOR_TEST_PG_REGISTRY"

// registration is one registered server, the file's shape.
type registration struct {
	PostgresPID     int    `json:"postgres_pid"`
	PostgresStarted string `json:"postgres_started"` // as ps prints lstart, spaces collapsed
	Port            int    `json:"port"`
	DataDir         string `json:"data_dir"`
	TestPID         int    `json:"test_pid"`
	TestStarted     string `json:"test_started"`
}

// proc is what the guard reads of a running process.
type proc struct {
	UID     int
	Started string // lstart, spaces collapsed
	Command string // the full command line
}

// processes is the guard's view of the OS, a fake in the tests.
type processes interface {
	// inspect reads pid: alive false (and no error) when no such process
	// exists.
	inspect(pid int) (p proc, alive bool, err error)
	// signal sends sig to pid; a process already gone is not an error.
	signal(pid int, sig os.Signal) error
}

// registryDir is where registrations are kept.
func registryDir() (string, error) {
	if d := os.Getenv(RegistryEnv); d != "" {
		return d, nil
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cache, "arbor-test", "pg"), nil
}

// register writes r into dir atomically (a temp file renamed), returning
// its path.
func register(dir string, r registration) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	b, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, ".reg-*.tmp")
	if err != nil {
		return "", err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return "", err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	path := filepath.Join(dir, fmt.Sprintf("pg-%d-%d.json", r.PostgresPID, r.Port))
	if err := os.Rename(tmp.Name(), path); err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	return path, nil
}

// removeQuietly removes path; already gone is not an error.
func removeQuietly(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// reaper stops the registered servers whose test process is gone.
type reaper struct {
	dir   string   // the registry
	roots []string // the temp roots a runtime directory may sit directly in
	uid   int      // this user
	procs processes
	logf  func(format string, args ...any)
	poll  time.Duration // how often a stopping server is looked at
	grace time.Duration // how long each signal is given
}

func newReaper(dir string, logf func(string, ...any)) *reaper {
	return &reaper{
		dir: dir, roots: []string{os.TempDir(), runtimeRoot(os.Getenv(RunnerTempEnv))}, uid: os.Getuid(), procs: psProcesses{},
		logf: logf, poll: 100 * time.Millisecond, grace: 15 * time.Second,
	}
}

// reap goes through the registry once.
func (r *reaper) reap(ctx context.Context) {
	ents, err := os.ReadDir(r.dir)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			r.logf("integtest: orphan guard: read registry %s: %v", r.dir, err)
		}
		return
	}
	for _, e := range ents {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(name, "pg-") || !strings.HasSuffix(name, ".json") {
			continue // a temp file being renamed, or not ours
		}
		r.reapOne(ctx, filepath.Join(r.dir, name))
	}
}

func (r *reaper) reapOne(ctx context.Context, path string) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return // another reaper took it, or its run stopped cleanly
	}
	if err != nil {
		r.logf("integtest: orphan guard: leaving %s: read: %v", path, err)
		return
	}
	var reg registration
	if err := json.Unmarshal(b, &reg); err != nil || reg.PostgresPID <= 1 || reg.TestPID <= 1 {
		r.logf("integtest: orphan guard: leaving %s: not a registration (%v)", path, err)
		return
	}

	// the test process that started it: alive and the same one means a run
	// in progress, which is never touched
	parent, alive, err := r.procs.inspect(reg.TestPID)
	if err != nil {
		r.logf("integtest: orphan guard: leaving %s: cannot read test process %d: %v", path, reg.TestPID, err)
		return
	}
	if alive && parent.Started == reg.TestStarted {
		return
	}

	pg, alive, err := r.procs.inspect(reg.PostgresPID)
	if err != nil {
		r.logf("integtest: orphan guard: leaving %s: cannot read server %d: %v", path, reg.PostgresPID, err)
		return
	}
	if !alive {
		_ = removeQuietly(path) // the server is gone: nothing to stop
		return
	}
	if pg.Started != reg.PostgresStarted {
		// the pid was recycled: the registered server is gone, and this
		// process is someone else's
		r.logf("integtest: orphan guard: not stopping pid %d: start time %q is not the registered %q; dropping %s", reg.PostgresPID, pg.Started, reg.PostgresStarted, path)
		_ = removeQuietly(path)
		return
	}
	if err := checkCommand(pg.Command, reg.DataDir); err != nil {
		r.logf("integtest: orphan guard: not stopping pid %d: command line: %v", reg.PostgresPID, err)
		return
	}
	if pg.UID != r.uid {
		r.logf("integtest: orphan guard: not stopping pid %d: owned by uid %d, not %d", reg.PostgresPID, pg.UID, r.uid)
		return
	}

	stopped := false
	for _, sig := range []os.Signal{syscall.SIGTERM, syscall.SIGINT} {
		if err := r.procs.signal(reg.PostgresPID, sig); err != nil {
			r.logf("integtest: orphan guard: signal %v to pid %d: %v", sig, reg.PostgresPID, err)
			return
		}
		if r.waitGone(ctx, reg.PostgresPID, reg.PostgresStarted) {
			stopped = true
			break
		}
	}
	if !stopped {
		r.logf("integtest: orphan guard: pid %d still running after SIGTERM and SIGINT; leaving %s", reg.PostgresPID, path)
		return
	}
	runtimeDir := filepath.Dir(reg.DataDir)
	if err := r.checkRuntimeDir(runtimeDir); err != nil {
		r.logf("integtest: orphan guard: stopped pid %d (port %d); not removing %s: %v", reg.PostgresPID, reg.Port, runtimeDir, err)
	} else if err := os.RemoveAll(runtimeDir); err != nil {
		r.logf("integtest: orphan guard: stopped pid %d (port %d); remove %s: %v", reg.PostgresPID, reg.Port, runtimeDir, err)
	} else {
		r.logf("integtest: orphan guard: stopped orphaned postgres pid %d (port %d, test process %d gone) and removed %s", reg.PostgresPID, reg.Port, reg.TestPID, runtimeDir)
	}
	_ = removeQuietly(path)
}

// waitGone polls pid until it is gone (or names another process) or the
// grace runs out. The server is not this process's child, so it cannot be
// waited on; the ticker paces a poll of a condition, and the context's
// deadline bounds it (no time.Sleep: internal/boundaries' TestTestsNeverSleep).
func (r *reaper) waitGone(ctx context.Context, pid int, started string) bool {
	ctx, cancel := context.WithTimeout(ctx, r.grace)
	defer cancel()
	tick := time.NewTicker(r.poll)
	defer tick.Stop()
	for {
		p, alive, err := r.procs.inspect(pid)
		if err == nil && (!alive || p.Started != started) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-tick.C:
		}
	}
}

// checkCommand says whether cmd is the embedded postmaster on dataDir:
// the binary under /.embedded-postgres-go/ ending in /bin/postgres, then
// -D dataDir as a whole argument, dataDir under a directory named
// arbor-pg-… (stricter than its path containing arbor-pg- anywhere).
func checkCommand(cmd, dataDir string) error {
	if !strings.HasPrefix(filepath.Base(filepath.Dir(dataDir)), "arbor-pg-") {
		return fmt.Errorf("registered data directory %q is not under an arbor-pg- directory", dataDir)
	}
	bin, rest, ok := strings.Cut(cmd, " -D ")
	if !ok {
		return fmt.Errorf("%q has no -D", cmd)
	}
	if !strings.Contains(bin, "/.embedded-postgres-go/") || !strings.HasSuffix(bin, "/bin/postgres") {
		return fmt.Errorf("%q is not the embedded postgres binary", bin)
	}
	if rest != dataDir && !strings.HasPrefix(rest, dataDir+" ") {
		return fmt.Errorf("-D is not the registered %q in %q", dataDir, cmd)
	}
	return nil
}

var runtimeDirName = regexp.MustCompile(`^arbor-pg-[0-9]+$`)

// checkRuntimeDir says whether dir may be removed: named arbor-pg-<digits>,
// directly in one of the reaper's roots or in a runner's temp (a directory
// named _temp in one named _work), resolved through symlinks (macOS's /var
// is /private/var). A directory already gone has nothing to remove.
func (r *reaper) checkRuntimeDir(dir string) error {
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("not absolute")
	}
	if !runtimeDirName.MatchString(filepath.Base(dir)) {
		return fmt.Errorf("not named arbor-pg-<digits>")
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil // nothing to remove; RemoveAll of nothing is fine
	}
	if err != nil {
		return err
	}
	if !runtimeDirName.MatchString(filepath.Base(resolved)) {
		return fmt.Errorf("resolves to %s, not named arbor-pg-<digits>", resolved)
	}
	parent := filepath.Dir(resolved)
	if filepath.Base(parent) == "_temp" && filepath.Base(filepath.Dir(parent)) == "_work" {
		return nil // a runner's temp, this job's or another's
	}
	for _, root := range r.roots {
		if root == "" {
			continue
		}
		if res, err := filepath.EvalSymlinks(root); err == nil && res == parent {
			return nil
		}
	}
	return fmt.Errorf("not directly in a temp directory (%s, or a runner's _work/_temp)", strings.Join(r.roots, ", "))
}

// psProcesses reads processes with ps (macOS and Linux alike, no new
// dependency) and signals them by pid.
type psProcesses struct{}

func (psProcesses) inspect(pid int) (proc, bool, error) {
	cmd := exec.Command("ps", "-ww", "-o", "uid=,lstart=,command=", "-p", strconv.Itoa(pid))
	cmd.Env = append(os.Environ(), "LC_ALL=C") // lstart in one spelling
	out, err := cmd.Output()
	line := strings.TrimSpace(string(out))
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 && line == "" {
		return proc{}, false, nil // no such process
	}
	if err != nil {
		return proc{}, false, fmt.Errorf("ps -p %d: %w", pid, err)
	}
	return parsePS(line)
}

// parsePS reads one line of ps -o uid=,lstart=,command=: the uid, five
// fields of start time, then the command as printed.
func parsePS(line string) (proc, bool, error) {
	f := strings.Fields(line)
	if len(f) < 7 {
		return proc{}, false, fmt.Errorf("ps line %q: too few fields", line)
	}
	uid, err := strconv.Atoi(f[0])
	if err != nil {
		return proc{}, false, fmt.Errorf("ps line %q: uid: %w", line, err)
	}
	rest := line
	for range 6 {
		rest = strings.TrimLeft(rest, " \t")
		i := strings.IndexAny(rest, " \t")
		rest = rest[i:]
	}
	return proc{UID: uid, Started: strings.Join(f[1:6], " "), Command: strings.TrimLeft(rest, " \t")}, true, nil
}

func (psProcesses) signal(pid int, sig os.Signal) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return nil // on unix FindProcess fails only for a process already gone
	}
	if err := p.Signal(sig); err != nil && !errors.Is(err, os.ErrProcessDone) && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	return nil
}

// postmasterPID reads the server's pid from its data directory's
// postmaster.pid (its first line).
func postmasterPID(dataDir string) (int, error) {
	b, err := os.ReadFile(filepath.Join(dataDir, "postmaster.pid"))
	if err != nil {
		return 0, err
	}
	first, _, _ := strings.Cut(string(b), "\n")
	return strconv.Atoi(strings.TrimSpace(first))
}

// registerServer records a server StartPostgres just booted, returning a
// func that removes the record (when the server is stopped cleanly). A
// failure to register is logged and never fails the run.
func registerServer(procs processes, dir string, port int, dataDir string, logf func(string, ...any)) (unregister func()) {
	none := func() {}
	pid, err := postmasterPID(dataDir)
	if err != nil {
		logf("integtest: orphan guard: not registering the server: %v", err)
		return none
	}
	pg, alive, err := procs.inspect(pid)
	if err != nil || !alive {
		logf("integtest: orphan guard: not registering pid %d: alive %v, %v", pid, alive, err)
		return none
	}
	self, alive, err := procs.inspect(os.Getpid())
	if err != nil || !alive {
		logf("integtest: orphan guard: not registering pid %d: this process: %v", pid, err)
		return none
	}
	path, err := register(dir, registration{
		PostgresPID: pid, PostgresStarted: pg.Started, Port: port, DataDir: dataDir,
		TestPID: os.Getpid(), TestStarted: self.Started,
	})
	if err != nil {
		logf("integtest: orphan guard: not registering pid %d: %v", pid, err)
		return none
	}
	return func() { _ = removeQuietly(path) }
}

// reapOnce runs the guard once per test process, before its first server.
var reapOnce sync.Once

func reapOrphans(logf func(string, ...any)) {
	reapOnce.Do(func() {
		dir, err := registryDir()
		if err != nil {
			logf("integtest: orphan guard: no registry: %v", err)
			return
		}
		newReaper(dir, logf).reap(context.Background())
	})
}

// stderrf is the guard's logger in StartPostgres, which runs in TestMain
// with no testing.T.
func stderrf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
}
