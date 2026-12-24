package remote_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding/remote"
	"github.com/loaapp/workspace/engine"
)

// A fixture is a shape of the workspace host's answer as the Workspace
// module's v0.12.0 defines it (its contract package and its tool layer: the
// file each came from is its source). Each was checked against that
// version's own result schemas and its text form's parser when it was written
// (testdata/README.md): none is a capture of a running host.
type fixture struct {
	Tool       string                     `json:"tool"`
	Source     string                     `json:"source"`
	IsError    bool                       `json:"is_error"`
	Structured json.RawMessage            `json:"structured"`
	Text       string                     `json:"text"`
	Meta       map[string]json.RawMessage `json:"meta"`
}

func fixtureFile(t *testing.T, file string) map[string]fixture {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + file + ".json")
	require.NoError(t, err)
	var m map[string]fixture
	require.NoError(t, json.Unmarshal(raw, &m))
	return m
}

var fixtures = map[string]fixture{}
var fixturesOnce sync.Once

// fx is the named fixture as a host's answer: a structured result is sent
// with its text beside it (the same JSON), a text-form result as text alone, a
// refusal as an error result with the refusal's text and its six fields.
func fx(t *testing.T, name string) (string, remote.Result) {
	t.Helper()
	fixturesOnce.Do(func() {
		for _, f := range []string{"files", "commands", "git", "refusals"} {
			for k, v := range fixtureFile(t, f) {
				fixtures[k] = v
			}
		}
	})
	f, ok := fixtures[name]
	require.True(t, ok, "no fixture %q", name)
	require.NotEmpty(t, f.Source, "fixture %q names no daemon source", name)
	res := remote.Result{IsError: f.IsError, Meta: f.Meta}
	switch {
	case f.IsError && len(f.Structured) > 0:
		var r struct{ Code, Reason, Now, Next, Retry string }
		require.NoError(t, json.Unmarshal(f.Structured, &r))
		res.Structured = f.Structured
		res.Text = "refused: " + r.Code + "\nreason: " + r.Reason + "\nnow: " + r.Now + "\nnext: " + r.Next + "\nretry: " + r.Retry
	case f.IsError:
		res.Text = f.Text
	case len(f.Structured) > 0:
		res.Structured = f.Structured
		res.Text = string(f.Structured)
	default:
		res.Text = f.Text
	}
	return f.Tool, res
}

// call is what the host was sent.
type call struct {
	Tool string
	Args json.RawMessage
	Meta map[string]json.RawMessage
}

// fake is a host that answers a script, one answer per call in order, and
// holds each call as it came.
type fake struct {
	t *testing.T
	// strict makes an unscripted read of the standing an unexpected call: by
	// default the host answers a clean tree and no processes to the reads
	// the translation makes after a call that can change the workspace.
	strict bool
	mu     sync.Mutex
	steps  []step
	Calls  []call
}

type step struct {
	tool string
	res  remote.Result
	err  error
}

// script is the host's answers, by fixture name, in the order the calls are
// expected.
func script(t *testing.T, names ...string) *fake {
	f := &fake{t: t}
	for _, n := range names {
		tool, res := fx(t, n)
		f.steps = append(f.steps, step{tool: tool, res: res})
	}
	return f
}

func (f *fake) then(s step) *fake { f.steps = append(f.steps, s); return f }

func (f *fake) Call(ctx context.Context, tool string, args json.RawMessage, meta map[string]json.RawMessage) (remote.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, call{tool, args, meta})
	if err := ctx.Err(); err != nil {
		return remote.Result{}, err
	}
	if !f.strict && (len(f.steps) == 0 || f.steps[0].tool != tool) {
		switch tool {
		case "git_status":
			return remote.Result{Structured: json.RawMessage(standingStatus), Text: standingStatus}, nil
		case "process_list":
			return remote.Result{Structured: json.RawMessage(standingProcesses), Text: standingProcesses}, nil
		}
	}
	require.NotEmpty(f.t, f.steps, "an unexpected call to %s %s", tool, args)
	s := f.steps[0]
	f.steps = f.steps[1:]
	require.Equal(f.t, s.tool, tool, "the call %d", len(f.Calls))
	return s.res, s.err
}

func (f *fake) done() { f.t.Helper(); require.Empty(f.t, f.steps, "answers never asked for") }

// argsOf is the arguments of call i as JSON text with its keys sorted.
func (f *fake) argsOf(i int) string {
	f.t.Helper()
	var m map[string]any
	dec := json.NewDecoder(bytes.NewReader(f.Calls[i].Args))
	dec.UseNumber()
	require.NoError(f.t, dec.Decode(&m))
	out, err := json.Marshal(m)
	require.NoError(f.t, err)
	return string(out)
}

func do(t *testing.T, d remote.Daemon, op string, args any) (engine.Reply, error) {
	t.Helper()
	return doWith(t, d, remote.Request{Call: engine.Call{ID: "call-1"}, Op: op, Args: asJSON(args)})
}

func doWith(t *testing.T, d remote.Daemon, req remote.Request) (engine.Reply, error) {
	t.Helper()
	return remote.New(d).Do(context.Background(), req)
}

func asJSON(v any) json.RawMessage {
	switch x := v.(type) {
	case nil:
		return nil
	case string:
		return json.RawMessage(x)
	}
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return raw
}

// object reads JSON into a map that keeps its numbers as written.
func object(t *testing.T, raw json.RawMessage) map[string]any {
	t.Helper()
	var m map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	require.NoError(t, dec.Decode(&m), string(raw))
	return m
}

// result is the reply's result as a map of its fields.
func result(t *testing.T, r engine.Reply) map[string]any { t.Helper(); return object(t, r.Result) }

func body(t *testing.T, f *engine.Fact) map[string]any {
	t.Helper()
	require.NotNil(t, f)
	return object(t, f.Body)
}

func num(v any) string { return fmt.Sprint(v) }

func contains(t *testing.T, v any, parts ...string) {
	t.Helper()
	for _, p := range parts {
		require.True(t, strings.Contains(fmt.Sprint(v), p), "%q is not in %q", p, v)
	}
}

// requireCode says err is a domain error with the code (by prefix) and the
// retryable flag.
func requireCode(t *testing.T, err error, code string, retryable bool) *domain.Error {
	t.Helper()
	require.Error(t, err)
	e := domain.As(err)
	require.NotNil(t, e, "%v is not a domain error", err)
	require.True(t, strings.HasPrefix(e.Code, code), "code %q is not %q (%s)", e.Code, code, e.Reason)
	require.Equal(t, retryable, e.Retryable, e.Code)
	return e
}

func detail(e *domain.Error, field string) string {
	for _, d := range e.Details {
		if d.Field == field {
			return d.Message
		}
	}
	return ""
}

func jsonUnmarshal(raw json.RawMessage, v any) error { return json.Unmarshal(raw, v) }

const (
	standingHead      = "0000000000000000000000000000000000000000"
	standingStatus    = `{"repo":".","branch":"b","head":"` + standingHead + `","files":[],"total":0,"cut":false}`
	standingProcesses = `{"processes":[],"total":0,"ended":0,"cut":false}`
)

// funcDaemon is a host that answers by a function.
type funcDaemon func(ctx context.Context, tool string, args json.RawMessage, meta map[string]json.RawMessage) (remote.Result, error)

func (f funcDaemon) Call(ctx context.Context, tool string, args json.RawMessage, meta map[string]json.RawMessage) (remote.Result, error) {
	return f(ctx, tool, args, meta)
}

func detailValue(e *domain.Error, field string) string {
	for _, d := range e.Details {
		if d.Field == field {
			return d.Value
		}
	}
	return ""
}
