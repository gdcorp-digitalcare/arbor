package exec_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/credentials"
	"github.com/loaapp/arbor/credentials/credentialstest"
	credexec "github.com/loaapp/arbor/credentials/exec"
	"github.com/loaapp/arbor/domain"
)

// The helper: this test binary, copied into the allowed directory and run
// with its mode after "--" (TestHelperProcess). The environment of a
// credential command is built from scratch, so the mode travels in argv.
var allowed, outside, helper string

func TestMain(m *testing.M) {
	if helperArgs() != nil {
		os.Exit(runHelper(helperArgs()))
	}
	code := func() int {
		root, err := os.MkdirTemp("", "credexec")
		if err != nil {
			panic(err)
		}
		defer os.RemoveAll(root)
		root, _ = filepath.EvalSymlinks(root)
		allowed = filepath.Join(root, "allowed")
		outside = filepath.Join(root, "outside")
		for _, d := range []string{allowed, outside} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				panic(err)
			}
		}
		self, err := os.Executable()
		if err != nil {
			panic(err)
		}
		helper = filepath.Join(allowed, "helper")
		if err := copyFile(self, helper); err != nil {
			panic(err)
		}
		if err := copyFile(self, filepath.Join(outside, "helper")); err != nil {
			panic(err)
		}
		return m.Run()
	}()
	os.Exit(code)
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// helperArgs is the helper's mode and arguments, nil when this process is
// the tests'.
func helperArgs() []string {
	for i, a := range os.Args {
		if a == "--credential-helper" {
			return os.Args[i+1:]
		}
	}
	return nil
}

// TestHelperProcess is the child's entry when go test lists it; the helper
// itself runs from TestMain.
func TestHelperProcess(t *testing.T) {}

const goodToken = "tok-abc123"

func runHelper(args []string) int {
	mode, expires := args[0], args[1]
	rest := args[2:]
	out := func(token string) { fmt.Printf(`{"token":%q,"expires_at":%q}`, token, expires) }
	switch mode {
	case "ok":
		out(goodToken)
	case "env":
		var kv []string
		for _, e := range os.Environ() {
			kv = append(kv, e)
		}
		out("E:" + strings.Join(sortStrings(kv), ","))
	case "hang":
		c := make(chan os.Signal, 1)
		signal.Notify(c, syscall.SIGTERM)
		<-c
	case "spawnhang": // a child that keeps the output pipe open, its pid in a file
		cmd := osExec(os.Args[0], "--credential-helper", "hang", expires)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Start(); err != nil {
			return 9
		}
		_ = os.WriteFile(rest[0], []byte(strconv.Itoa(cmd.Process.Pid)), 0o600)
		c := make(chan os.Signal, 1)
		signal.Notify(c, syscall.SIGTERM)
		<-c
	case "forkexit": // forks a long-lived child that does not hold the pipes, then exits 0
		cmd := osExec(os.Args[0], "--credential-helper", "hang", expires)
		if err := cmd.Start(); err != nil {
			return 9
		}
		_ = os.WriteFile(rest[0], []byte(strconv.Itoa(cmd.Process.Pid)), 0o600)
		out(goodToken)
	case "pad": // valid JSON padded with spaces to exactly N bytes
		n, _ := strconv.Atoi(rest[0])
		body := fmt.Sprintf(`{"token":%q,"expires_at":%q}`, goodToken, expires)
		fmt.Print(body + strings.Repeat(" ", n-len(body)))
	case "badjson":
		fmt.Print(`{"token": "` + goodToken)
	case "notobject":
		fmt.Print(`["a"]`)
	case "unknownfield":
		fmt.Printf(`{"token":%q,"expires_at":%q,"extra":1}`, goodToken, expires)
	case "trailing":
		fmt.Printf(`{"token":%q,"expires_at":%q} {}`, goodToken, expires)
	case "noexpiry":
		fmt.Printf(`{"token":%q}`, goodToken)
	case "badexpiry":
		fmt.Printf(`{"token":%q,"expires_at":"tomorrow"}`, goodToken)
	case "badtoken":
		out("two words")
	case "exit3":
		fmt.Fprint(os.Stderr, "boom-stderr")
		fmt.Printf(`{"token":%q,"expires_at":%q}`, "STDOUT-"+goodToken, expires)
		return 3
	case "stderrbig":
		fmt.Fprint(os.Stderr, strings.Repeat("e", 5000))
		out(goodToken)
	}
	return 0
}

func sortStrings(s []string) []string {
	for i := range s {
		for j := i + 1; j < len(s); j++ {
			if s[j] < s[i] {
				s[i], s[j] = s[j], s[i]
			}
		}
	}
	return s
}

type logs struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

type fx struct {
	clock *credentialstest.ManualClock
	logs  *logs
}

func newFx() *fx { return &fx{clock: credentialstest.NewManualClock(), logs: &logs{}} }

func (f *fx) expires(d time.Duration) string { return f.clock.Now().Add(d).Format(time.RFC3339) }

func (f *fx) config(mode string, extra ...string) credexec.Config {
	return credexec.Config{
		Command: append([]string{helper, "--credential-helper", mode, f.expires(time.Hour)}, extra...),
		Dir:     allowed,
		Timeout: 10 * time.Second,
		Clock:   f.clock,
		Logger:  slog.New(slog.NewTextHandler(f.logs, nil)),
	}
}

func (f *fx) fetch(t *testing.T, cfg credexec.Config) (domain.AccessToken, error) {
	t.Helper()
	c, err := credexec.New(cfg)
	require.NoError(t, err)
	return c.Fetch(context.Background(), domain.SecretContext{})
}

func requireUnavailable(t *testing.T, err error, detail string) {
	t.Helper()
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeCredentialSource), "%v", err)
	assert.True(t, domain.IsRetryable(err))
	if detail != "" {
		var codes []string
		for _, d := range domain.As(err).Details {
			codes = append(codes, d.Code)
		}
		assert.Contains(t, codes, detail)
	}
}

func TestAGoodCommand(t *testing.T) {
	f := newFx()
	tok, err := f.fetch(t, f.config("ok"))
	require.NoError(t, err)
	assert.Equal(t, goodToken, tok.Value)
	assert.Equal(t, f.clock.Now().Add(time.Hour).Truncate(time.Second), tok.ExpiresAt)
}

func TestTheEnvironmentIsBuiltFromScratch(t *testing.T) {
	t.Setenv("CRED_NODE_ONLY", "leaked")
	f := newFx()
	cfg := f.config("env")
	cfg.Env = []string{"CRED_LISTED", "CRED_UNSET"}
	cfg.LookupEnv = func(name string) (string, bool) {
		if name == "CRED_LISTED" {
			return "yes", true
		}
		return "", false
	}
	tok, err := f.fetch(t, cfg)
	require.NoError(t, err)
	assert.Equal(t, "E:CRED_LISTED=yes", tok.Value, "the listed names that resolve, and nothing of the node's")
}

func TestATimeoutKillsTheWholeProcessGroup(t *testing.T) {
	f := newFx()
	pidFile := filepath.Join(t.TempDir(), "pid")
	cfg := f.config("spawnhang", pidFile)
	cfg.Timeout = 300 * time.Millisecond
	_, err := f.fetch(t, cfg)
	requireUnavailable(t, err, "timeout")
	raw, rerr := os.ReadFile(pidFile)
	require.NoError(t, rerr)
	pid, _ := strconv.Atoi(string(raw))
	require.Positive(t, pid)
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	for i := 0; ; i++ {
		if syscall.Kill(pid, 0) != nil {
			break // the grandchild is gone
		}
		require.Less(t, i, 20_000_000, "the child outlived the group's kill")
		runtime.Gosched()
	}
}

func TestATimeoutOfTheCommandItself(t *testing.T) {
	f := newFx()
	cfg := f.config("hang")
	cfg.Timeout = 200 * time.Millisecond
	_, err := f.fetch(t, cfg)
	requireUnavailable(t, err, "timeout")
}

func TestTheOutputCapIsOneByte(t *testing.T) {
	f := newFx()
	cfg := f.config("pad", "1024")
	cfg.MaxOutput = 1024
	_, err := f.fetch(t, cfg)
	require.NoError(t, err, "exactly the cap is allowed")

	cfg = f.config("pad", "1025")
	cfg.MaxOutput = 1024
	_, err = f.fetch(t, cfg)
	requireUnavailable(t, err, "output_too_large")
}

func TestTheDefaultOutputCapIs16KiB(t *testing.T) {
	f := newFx()
	cfg := f.config("pad", strconv.Itoa(16*1024))
	_, err := f.fetch(t, cfg)
	require.NoError(t, err)
	cfg = f.config("pad", strconv.Itoa(16*1024+1))
	_, err = f.fetch(t, cfg)
	requireUnavailable(t, err, "output_too_large")
}

func TestABadAnswer(t *testing.T) {
	for _, mode := range []string{"badjson", "notobject", "unknownfield", "trailing", "noexpiry", "badexpiry", "badtoken"} {
		t.Run(mode, func(t *testing.T) {
			f := newFx()
			tok, err := f.fetch(t, f.config(mode))
			requireUnavailable(t, err, "")
			assert.Empty(t, tok.Value)
			assert.NotContains(t, err.Error(), goodToken)
			assert.NotContains(t, err.Error(), "two words")
		})
	}
}

func TestAnExpiryInThePastIsRefused(t *testing.T) {
	f := newFx()
	cfg := f.config("ok")
	cfg.Command[3] = f.expires(-time.Minute)
	_, err := f.fetch(t, cfg)
	requireUnavailable(t, err, "")
}

func TestANonZeroExitIsAFailureAndEchoesNothing(t *testing.T) {
	f := newFx()
	tok, err := f.fetch(t, f.config("exit3"))
	requireUnavailable(t, err, "exit")
	assert.Empty(t, tok.Value)
	assert.Contains(t, err.Error(), "3", "the exit code")
	assert.NotContains(t, err.Error(), "STDOUT", "stdout is never echoed")
	assert.NotContains(t, err.Error(), "boom-stderr")
	assert.NotContains(t, f.logs.String(), "STDOUT", "stdout is never logged")
	assert.NotContains(t, f.logs.String(), "boom-stderr", "stderr is never logged")
}

func TestStderrIsNeverLogged(t *testing.T) {
	f := newFx()
	_, err := f.fetch(t, f.config("stderrbig"))
	require.NoError(t, err)
	log := f.logs.String()
	assert.NotContains(t, log, "eeee", "what a command wrote to stderr may be a secret")
	assert.Contains(t, log, "stderr_bytes=2048")
	assert.Contains(t, log, "stderr_sha256=")
	assert.Contains(t, log, "level=WARN")
}

func TestAChildOfANormalExitDoesNotOutliveIt(t *testing.T) {
	f := newFx()
	pidFile := filepath.Join(t.TempDir(), "pid")
	tok, err := f.fetch(t, f.config("forkexit", pidFile))
	require.NoError(t, err)
	assert.Equal(t, goodToken, tok.Value)
	raw, rerr := os.ReadFile(pidFile)
	require.NoError(t, rerr)
	pid, _ := strconv.Atoi(string(raw))
	require.Positive(t, pid)
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	for i := 0; ; i++ {
		if syscall.Kill(pid, 0) != nil {
			break
		}
		require.Less(t, i, 3_000_000, "the forked child outlived the command's normal exit")
		runtime.Gosched()
	}
}

func TestACommandOutsideTheAllowedDirectoryIsRefused(t *testing.T) {
	f := newFx()
	cfg := f.config("ok")
	cfg.Command[0] = filepath.Join(outside, "helper")
	_, err := f.fetch(t, cfg)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
	assert.False(t, domain.IsRetryable(err))
}

func TestASymlinkOutOfTheDirectoryIsRefused(t *testing.T) {
	f := newFx()
	link := filepath.Join(allowed, "link-out")
	require.NoError(t, os.Symlink(filepath.Join(outside, "helper"), link))
	t.Cleanup(func() { os.Remove(link) })
	cfg := f.config("ok")
	cfg.Command[0] = link
	_, err := f.fetch(t, cfg)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
}

func TestASymlinkWithinTheDirectoryIsAllowed(t *testing.T) {
	f := newFx()
	link := filepath.Join(allowed, "link-in")
	require.NoError(t, os.Symlink(helper, link))
	t.Cleanup(func() { os.Remove(link) })
	cfg := f.config("ok")
	cfg.Command[0] = link
	tok, err := f.fetch(t, cfg)
	require.NoError(t, err)
	assert.Equal(t, goodToken, tok.Value)
}

func TestADotDotOutOfTheDirectoryIsRefused(t *testing.T) {
	f := newFx()
	cfg := f.config("ok")
	cfg.Command[0] = filepath.Join(allowed, "..", "outside", "helper")
	_, err := f.fetch(t, cfg)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
}

func TestASiblingWithTheDirectorysNameAsPrefixIsRefused(t *testing.T) {
	f := newFx()
	cfg := f.config("ok")
	cfg.Dir = filepath.Join(filepath.Dir(allowed), "allo") // a prefix of "allowed"
	require.NoError(t, os.MkdirAll(cfg.Dir, 0o755))
	_, err := f.fetch(t, cfg)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
}

func TestARelativeCommandIsRefused(t *testing.T) {
	f := newFx()
	cfg := f.config("ok")
	cfg.Command[0] = "helper"
	_, err := f.fetch(t, cfg)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
}

func TestAnEmptyAllowedDirectoryRefusesEverything(t *testing.T) {
	f := newFx()
	cfg := f.config("ok")
	cfg.Dir = ""
	_, err := f.fetch(t, cfg)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
	assert.False(t, domain.IsRetryable(err))
}

func TestAMissingCommandIsUnavailable(t *testing.T) {
	f := newFx()
	cfg := f.config("ok")
	cfg.Command[0] = filepath.Join(allowed, "nothing-here")
	_, err := f.fetch(t, cfg)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeForbidden) || domain.HasCode(err, domain.CodeCredentialSource), "%v", err)
}

func TestTheConfigIsChecked(t *testing.T) {
	f := newFx()
	for name, mutate := range map[string]func(*credexec.Config){
		"no command":        func(c *credexec.Config) { c.Command = nil },
		"empty program":     func(c *credexec.Config) { c.Command = []string{""} },
		"timeout over 60s":  func(c *credexec.Config) { c.Timeout = 61 * time.Second },
		"negative timeout":  func(c *credexec.Config) { c.Timeout = -time.Second },
		"output over 64KiB": func(c *credexec.Config) { c.MaxOutput = 64*1024 + 1 },
		"negative output":   func(c *credexec.Config) { c.MaxOutput = -1 },
		"a name with =":     func(c *credexec.Config) { c.Env = []string{"A=B"} },
		"no clock":          func(c *credexec.Config) { c.Clock = nil },
		"a relative dir":    func(c *credexec.Config) { c.Dir = "relative/dir" },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := f.config("ok")
			mutate(&cfg)
			_, err := credexec.New(cfg)
			require.Error(t, err)
			assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
		})
	}
	t.Run("the limits themselves", func(t *testing.T) {
		cfg := f.config("ok")
		cfg.Timeout, cfg.MaxOutput = 60*time.Second, 64*1024
		_, err := credexec.New(cfg)
		require.NoError(t, err)
	})
}

func TestACancelledCallerIsUnavailable(t *testing.T) {
	f := newFx()
	c, err := credexec.New(f.config("hang"))
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = c.Fetch(ctx, domain.SecretContext{})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeCredentialSource) || domain.HasCode(err, domain.CodeUnavailable), "%v", err)
}

// The command is a Fetch of the shared cache.
func TestTheCommandPlugsIntoTheCache(t *testing.T) {
	f := newFx()
	c, err := credexec.New(f.config("ok"))
	require.NoError(t, err)
	src := credentials.New(credentials.Config{Name: "gw", Fetch: c.Fetch, Clock: f.clock, Random: domain.SeededRandom(1), Logger: slog.New(slog.NewTextHandler(f.logs, nil))})
	defer src.Close()
	tok, err := src.Credential(context.Background(), domain.SecretContext{})
	require.NoError(t, err)
	assert.Equal(t, goodToken, tok.Value)
}
