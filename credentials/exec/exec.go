// Package exec is the credential source whose token a configured command
// prints (the idea of AWS's credential_process): one JSON object,
// {"token": "...", "expires_at": "RFC3339"}, an expiry required. It is the
// one package of ours that imports os/exec (TestOSExecStaysApart).
//
// A command is code the node runs, so it is allowed only inside the
// directory the node was started with (Config.Dir): the command's absolute
// path, its symlinks resolved, must be within it, and an empty directory
// refuses every command. argv only, no shell, stdin closed, an environment
// built from scratch plus the names listed, a deadline that kills the whole
// process group (and the group is killed after a normal exit too), stdout capped (one byte more is an error, never truncated
// and parsed), stderr capped and logged at WARN (never stdout).
package exec

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	osexec "os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/loaapp/arbor/credentials"
	"github.com/loaapp/arbor/domain"
)

// The limits of a command's run.
const (
	DefaultTimeout   = 10 * time.Second
	MaxTimeout       = 60 * time.Second
	DefaultMaxOutput = 16 * 1024
	MaxMaxOutput     = 64 * 1024
	// StderrCap is how much of a command's stderr is kept and logged.
	StderrCap = 2 * 1024
)

// Config is one command.
type Config struct {
	// Command is the argv: an absolute path to the program, then its
	// arguments. Never a shell line; never a place for a secret.
	Command []string
	// Env names the variables passed through to the command; the rest of
	// its environment is empty.
	Env []string
	// LookupEnv resolves a name of Env (the node's own environment, through
	// the caller's allowlist); a name it does not find is not passed.
	LookupEnv func(name string) (string, bool)
	// Timeout is the deadline of one run: 0 is DefaultTimeout, at most
	// MaxTimeout.
	Timeout time.Duration
	// MaxOutput is the most stdout a run may write: 0 is DefaultMaxOutput,
	// at most MaxMaxOutput.
	MaxOutput int
	// Dir is the directory commands are allowed in; "" refuses every one.
	Dir string
	// Clock is the node's: a token's expiry is judged against it. The run's
	// deadline is context.WithTimeout's (the real clock, the one place a
	// deadline is wall time: domain.Clock has no timer, and a process has to
	// be killed by real time whatever the node's clock says).
	Clock  domain.Clock
	Logger *slog.Logger
}

// Command is a credential command; Fetch is its credentials.Fetch.
type Command struct {
	cfg Config
	log *slog.Logger
}

func invalid(field, msg string) error {
	return domain.New("req.invalid.params", "credential command: "+msg).WithDetails(domain.FieldDetail(field, "invalid", msg))
}

// New checks cfg and is the command it describes. It runs nothing.
func New(cfg Config) (*Command, error) {
	if len(cfg.Command) == 0 || cfg.Command[0] == "" {
		return nil, invalid("command", "a command names a program")
	}
	if cfg.Timeout < 0 || cfg.Timeout > MaxTimeout {
		return nil, invalid("timeout", "at most 60s")
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = DefaultTimeout
	}
	if cfg.MaxOutput < 0 || cfg.MaxOutput > MaxMaxOutput {
		return nil, invalid("max_output", "at most 64 KiB")
	}
	if cfg.MaxOutput == 0 {
		cfg.MaxOutput = DefaultMaxOutput
	}
	for _, n := range cfg.Env {
		if n == "" || strings.ContainsAny(n, "=\x00") {
			return nil, invalid("env", "a name of an environment variable, without '='")
		}
	}
	if cfg.Dir != "" && !filepath.IsAbs(cfg.Dir) {
		return nil, invalid("dir", "the credential exec directory is an absolute path")
	}
	if cfg.Clock == nil {
		return nil, invalid("clock", "the node's clock")
	}
	log := cfg.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Command{cfg: cfg, log: log}, nil
}

func forbidden(reason, code string) error {
	return domain.Forbidden(reason).WithDetails(domain.FieldDetail("command", code, reason))
}

func failed(reason, code string) error {
	return domain.New(domain.CodeCredentialSource, reason).WithRetryable(true).
		WithDetails(domain.Detail{Code: code, Message: reason})
}

// resolve is the program's absolute path, symlinks resolved, when it lies
// within the allowed directory.
func (c *Command) resolve() (string, error) {
	if c.cfg.Dir == "" {
		return "", forbidden("credential commands are not allowed on this node: no credential exec directory is set", "exec_dir_unset")
	}
	prog := c.cfg.Command[0]
	if !filepath.IsAbs(prog) {
		return "", forbidden("a credential command is an absolute path inside the credential exec directory", "not_absolute")
	}
	dir, err := filepath.EvalSymlinks(c.cfg.Dir)
	if err != nil || !filepath.IsAbs(dir) {
		return "", forbidden("the credential exec directory cannot be resolved", "exec_dir_unresolved")
	}
	real, err := filepath.EvalSymlinks(prog)
	if err != nil {
		return "", forbidden("the credential command cannot be resolved", "command_unresolved")
	}
	rel, err := filepath.Rel(dir, real)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", forbidden("the credential command is outside the credential exec directory", "outside_exec_dir")
	}
	return real, nil
}

// limited is a writer that keeps at most max bytes and, on the byte after
// them, says so and has the process killed; the rest it drops.
type limited struct {
	buf  bytes.Buffer
	max  int
	over bool
	kill context.CancelFunc
}

func (l *limited) Write(p []byte) (int, error) {
	if room := l.max - l.buf.Len(); len(p) > room {
		l.buf.Write(p[:room])
		if !l.over {
			l.over = true
			if l.kill != nil {
				l.kill()
			}
		}
		return len(p), nil
	}
	return l.buf.Write(p)
}

// Fetch runs the command and answers the token it printed
// (credentials.Fetch).
func (c *Command) Fetch(ctx context.Context, _ domain.SecretContext) (domain.AccessToken, error) {
	if err := ctx.Err(); err != nil {
		return domain.AccessToken{}, domain.Unavailable("credential command: the caller's context is done", err)
	}
	path, err := c.resolve()
	if err != nil {
		c.log.WarnContext(ctx, "a credential command was refused", slog.String("reason", domain.As(err).Reason))
		return domain.AccessToken{}, err
	}
	tctx, cancelTimeout := context.WithTimeout(ctx, c.cfg.Timeout)
	defer cancelTimeout()
	rctx, kill := context.WithCancel(tctx)
	defer kill()

	cmd := osexec.CommandContext(rctx, path, c.cfg.Command[1:]...)
	cmd.Dir = filepath.Dir(path)
	cmd.Env = c.environment()
	cmd.Stdin = nil // the null device
	stdout := &limited{max: c.cfg.MaxOutput, kill: kill}
	stderr := &limited{max: StderrCap}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	own(cmd)
	cmd.WaitDelay = time.Second // a descendant outside the group does not hold the pipes forever

	runErr := cmd.Run()
	reap(cmd) // whatever the command forked does not outlive it, a normal exit included
	if n := stderr.buf.Len(); n > 0 {
		// what a command writes to stderr may be a secret: only its size
		// and a short hash (to tell two outputs apart) are logged
		sum := sha256.Sum256(stderr.buf.Bytes())
		c.log.WarnContext(ctx, "a credential command wrote to stderr", slog.Int("stderr_bytes", n),
			slog.String("stderr_sha256", hex.EncodeToString(sum[:4])), slog.Bool("truncated", stderr.over))
	}
	switch {
	case stdout.over:
		return domain.AccessToken{}, failed("the credential command's output is over the limit ("+itoa(c.cfg.MaxOutput)+" bytes)", "output_too_large")
	case ctx.Err() != nil:
		return domain.AccessToken{}, domain.Unavailable("credential command: the caller's context is done", ctx.Err())
	case errors.Is(tctx.Err(), context.DeadlineExceeded):
		return domain.AccessToken{}, failed("the credential command timed out after "+c.cfg.Timeout.String(), "timeout")
	case runErr != nil:
		var ee *osexec.ExitError
		if errors.As(runErr, &ee) {
			return domain.AccessToken{}, failed("the credential command exited with code "+itoa(ee.ExitCode()), "exit")
		}
		return domain.AccessToken{}, failed("the credential command could not be run", "start_failed")
	}
	tok, err := parse(stdout.buf.Bytes())
	if err != nil {
		return domain.AccessToken{}, err
	}
	if err := credentials.ValidateToken(tok, c.cfg.Clock.Now()); err != nil {
		return domain.AccessToken{}, err
	}
	return tok, nil
}

// environment is the command's environment: the listed names that resolve,
// and nothing else.
func (c *Command) environment() []string {
	env := []string{}
	if c.cfg.LookupEnv == nil {
		return env
	}
	for _, n := range c.cfg.Env {
		if v, ok := c.cfg.LookupEnv(n); ok {
			env = append(env, n+"="+v)
		}
	}
	return env
}

func badOutput(why string) error {
	return failed("the credential command's output is not one JSON object {\"token\", \"expires_at\"}: "+why, "bad_output")
}

// parse reads the one JSON object a command prints.
func parse(out []byte) (domain.AccessToken, error) {
	var o struct {
		Token     *string `json:"token"`
		ExpiresAt *string `json:"expires_at"`
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&o); err != nil {
		return domain.AccessToken{}, badOutput("it does not parse")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return domain.AccessToken{}, badOutput("it holds more than one value")
	}
	if o.Token == nil {
		return domain.AccessToken{}, badOutput("token is required")
	}
	if o.ExpiresAt == nil {
		return domain.AccessToken{}, badOutput("expires_at is required: a token without an expiry is refused")
	}
	at, err := time.Parse(time.RFC3339, *o.ExpiresAt)
	if err != nil {
		return domain.AccessToken{}, badOutput("expires_at is not RFC 3339")
	}
	return domain.AccessToken{Value: *o.Token, ExpiresAt: at}, nil
}

func itoa(n int) string { return strconv.Itoa(n) }
