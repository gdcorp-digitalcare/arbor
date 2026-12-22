package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// tty is a stdin that says it is a terminal (the seam isTerminal asks
// first), reading from its reader.
type tty struct{ io.Reader }

func (tty) IsTerminal() bool { return true }

// unread is a stdin that fails the test when it is read: a command that
// must not ask reads nothing.
type unread struct {
	t        *testing.T
	terminal bool
}

func (u unread) Read([]byte) (int, error) {
	u.t.Error("stdin was read")
	return 0, io.EOF
}

func (u unread) IsTerminal() bool { return u.terminal }

// confirmRun runs a one-leaf tree whose leaf destroys "the thing named x",
// on stdin in, and says whether its RunE ran, with what it printed on
// stderr and the error.
func confirmRun(t *testing.T, in io.Reader, args ...string) (ran bool, stderr string, code int, err error) {
	t.Helper()
	root := &cobra.Command{Use: "arbor", SilenceUsage: true, SilenceErrors: true}
	var asJSON bool
	leaf := &cobra.Command{
		Use:  "zap <x>",
		Args: cobra.ExactArgs(1),
		RunE: func(*cobra.Command, []string) error { ran = true; return nil },
	}
	addJSONFlag(leaf, &asJSON, "print it as JSON")
	destructive(leaf, func(_ *cobra.Command, args []string) string { return "delete the thing named " + args[0] })
	root.AddCommand(leaf)
	var errb bytes.Buffer
	root.SetOut(io.Discard)
	root.SetErr(&errb)
	root.SetIn(in)
	root.SetArgs(append([]string{"zap"}, args...))
	_, err = root.ExecuteContextC(context.Background())
	if err != nil {
		code = ExitCode(err)
	}
	return ran, errb.String(), code, err
}

const zapPrompt = "arbor zap: delete the thing named x; this cannot be undone. Continue? [y/N] "

// With --yes the command runs and nothing is asked or read.
func TestConfirmYesRunsWithoutAsking(t *testing.T) {
	for _, terminal := range []bool{true, false} {
		ran, stderr, _, err := confirmRun(t, unread{t, terminal}, "x", "--yes")
		require.NoError(t, err)
		assert.True(t, ran)
		assert.Empty(t, stderr)
	}
}

// On a terminal the command asks one line on stderr and runs on y or yes,
// in any case.
func TestConfirmATerminalAnsweringYesRuns(t *testing.T) {
	for _, answer := range []string{"y\n", "Y\n", "yes\n", "YES\n", " yes \n", "y"} {
		ran, stderr, _, err := confirmRun(t, tty{strings.NewReader(answer)}, "x")
		require.NoError(t, err, "%q", answer)
		assert.True(t, ran, "%q", answer)
		assert.Equal(t, zapPrompt, stderr, "%q", answer)
	}
}

// Any other answer, an empty line or the end of stdin refuses, with the
// refusal's code and exit 2, and the command never runs.
func TestConfirmATerminalAnsweringAnythingElseRefuses(t *testing.T) {
	for _, answer := range []string{"n\n", "no\n", "\n", "yep\n", ""} {
		ran, stderr, code, err := confirmRun(t, tty{strings.NewReader(answer)}, "x")
		require.Error(t, err, "%q", answer)
		assert.False(t, ran, "%q", answer)
		assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%q: %v", answer, err)
		assert.Equal(t, 2, code)
		assert.Contains(t, err.Error(), "did not delete the thing named x")
		assert.Contains(t, err.Error(), "pass --yes")
		assert.Equal(t, zapPrompt, stderr, "%q", answer)
		de := domain.As(err)
		require.NotNil(t, de)
		require.Len(t, de.Details, 1)
		assert.Equal(t, "yes", de.Details[0].Field)
		assert.Equal(t, "declined", de.Details[0].Code)
	}
}

// A stdin that is not a terminal is never asked or read: the command
// refuses at once, even with a y waiting on it.
func TestConfirmRefusesAtOnceWhenStdinIsNoTerminal(t *testing.T) {
	ran, stderr, code, err := confirmRun(t, unread{t, false}, "x")
	require.Error(t, err)
	assert.False(t, ran)
	assert.Empty(t, stderr, "no prompt")
	assert.Equal(t, 2, code)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
	assert.Equal(t, "arbor zap would delete the thing named x, which cannot be undone: pass --yes to run it", domain.As(err).Reason)
	require.Len(t, domain.As(err).Details, 1)
	assert.Equal(t, domain.FieldDetail("yes", "required", "a destructive command runs only with --yes; it asks only on a terminal, and never under --json"), domain.As(err).Details[0])

	// a buffer with a y in it is not a terminal either
	ran, stderr, _, err = confirmRun(t, strings.NewReader("y\n"), "x")
	require.Error(t, err)
	assert.False(t, ran)
	assert.Empty(t, stderr)
}

// Under --json nothing is asked, even on a terminal.
func TestConfirmUnderJSONNeverAsks(t *testing.T) {
	ran, stderr, code, err := confirmRun(t, unread{t, true}, "x", "--json")
	require.Error(t, err)
	assert.False(t, ran)
	assert.Empty(t, stderr)
	assert.Equal(t, 2, code)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
}

// `arbor ingress rm` on a terminal against a real node: answering n
// leaves the ingress in place, answering y removes it.
func TestDestructiveCommandAsksOnATerminal(t *testing.T) {
	n := arbortest.New(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(arbortest.KeeperApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceEmployee)}}})
	cl := newClient(&cliConfig{Server: n.URL(), Token: opsToken(n)})
	_, err := releaseIngress(n.Ctx, cl, app, ingressChange{name: "canary", label: catalog.LabelLatest, hasLabel: true})
	require.NoError(t, err)

	rm := func(answer string) (string, string, error) {
		c := newIngressCmd(&cliConfig{Server: n.URL(), Token: opsToken(n)})
		c.SetArgs([]string{"rm", "--app", app, "canary"})
		var out, errb bytes.Buffer
		c.SetOut(&out)
		c.SetErr(&errb)
		c.SetIn(tty{strings.NewReader(answer)})
		c.SilenceUsage, c.SilenceErrors = true, true
		err := c.ExecuteContext(context.Background())
		return out.String(), errb.String(), err
	}

	_, stderr, err := rm("n\n")
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
	assert.Equal(t, "ingress rm: remove ingress canary (no session opens through it again); this cannot be undone. Continue? [y/N] ", stderr)
	_, err = n.App.Stores.Catalog.GetIngress(n.Ctx, app, "canary")
	require.NoError(t, err, "declined: the ingress stays")

	out, _, err := rm("y\n")
	require.NoError(t, err)
	assert.Contains(t, out, "canary")
	_, err = n.App.Stores.Catalog.GetIngress(n.Ctx, app, "canary")
	assert.True(t, domain.HasCode(err, "not_found"), "confirmed: the ingress is gone: %v", err)
}

// Through the binary's entry, a refusal is exit 2, prose on stderr, or
// the envelope alone under --json.
func TestConfirmRefusalAtTheEdge(t *testing.T) {
	var stderr bytes.Buffer
	root := NewRoot()
	root.SetOut(io.Discard)
	root.SetErr(&stderr)
	root.SetIn(strings.NewReader(""))
	code := execute(context.Background(), root, []string{"admin", "session", "purge", "--session", "s-1", "--server", "http://127.0.0.1:1", "--json"}, &stderr)
	assert.Equal(t, 2, code)
	var env struct {
		Code    string          `json:"code"`
		Reason  string          `json:"reason"`
		Details []domain.Detail `json:"details"`
	}
	require.NoError(t, json.Unmarshal(bytes.TrimSpace(stderr.Bytes()), &env), stderr.String())
	assert.Equal(t, domain.CodeInvalidParams, env.Code)
	assert.Contains(t, env.Reason, "pass --yes")
	require.Len(t, env.Details, 1)
	assert.Equal(t, "yes", env.Details[0].Field)
}
