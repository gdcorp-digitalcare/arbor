package nodemod_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/nodemod"
	"github.com/loaapp/arbor/script"
	"github.com/loaapp/arbor/script/build"
	"github.com/loaapp/arbor/script/build/buildtest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

var t0 = time.Date(2026, 10, 11, 12, 0, 0, 0, time.UTC)

// opsApp is an actor that calls the node's API as its message says, and
// keeps what came back (or the error's code) in its state.
const opsApp = `import { actor, bundle } from '@arbor/sdk';
import { node, isNodeError } from 'arbor:node';

const ops = actor('ops', {
  state: { got: null as unknown, err: null as unknown },
  async receive(ctx, batch) {
    for (const m of batch) {
      if (m.type !== 'user_msg') continue;
      const b = m.body as { do: string; arg?: any };
      try {
        switch (b.do) {
          case 'stats': ctx.state.got = await node.stats(b.arg); break;
          case 'find': ctx.state.got = await node.sessions.find(b.arg); break;
          case 'ledger': ctx.state.got = await node.sessions.ledger(b.arg.id, b.arg.opts); break;
          case 'put': ctx.state.got = await node.settings.put(b.arg.app, b.arg.patch, b.arg.opts); break;
          case 'stage': ctx.state.got = await node.drafts.stage(b.arg.app, b.arg.draft); break;
          case 'label': ctx.state.got = await node.labels.set(b.arg.app, 'stable', 2); break;
          case 'apps': ctx.state.got = await node.apps.list(); break;
        }
      } catch (e) {
        ctx.state.err = isNodeError(e) ? { code: e.code, reason: e.reason } : { other: String(e) };
      }
    }
  },
});

export default bundle({ app: 'monitor', roots: [ops], session: { exposed: [ops] } });
`

// fakeNode answers the calls the tests make and counts them; any other
// call panics (the embedded nil interface).
type fakeNode struct {
	nodemod.Node
	mu       sync.Mutex
	calls    []string
	puts     []nodemod.SettingsPut
	sessions map[string]string // id -> app
	caps     map[string]domain.CapabilityPolicy
	big      bool // FindSessions answers more than a record inlines
}

func (f *fakeNode) note(c string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, c)
}

func (f *fakeNode) count(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func (f *fakeNode) SessionApp(_ context.Context, id string) (string, error) {
	app, ok := f.sessions[id]
	if !ok {
		return "", domain.NotFound("session", id)
	}
	return app, nil
}

func (f *fakeNode) Capabilities(context.Context, string) (map[string]domain.CapabilityPolicy, error) {
	return f.caps, nil
}

func (f *fakeNode) Stats(ctx context.Context, q usecase.StatsQuery) (any, error) {
	f.note("stats " + q.App + " " + q.By + " as " + domain.IdentityFrom(ctx).Subject)
	return map[string]any{"by": q.By, "rows": []any{}}, nil
}

func (f *fakeNode) FindSessions(_ context.Context, sf domain.SessionFilter) (any, error) {
	f.note("find " + sf.App)
	if f.big {
		return map[string]any{"sessions": []any{strings.Repeat("x", nodemod.InlineBytes+1)}}, nil
	}
	return map[string]any{"sessions": []any{map[string]any{"session_id": "s-a", "app": sf.App}}}, nil
}

func (f *fakeNode) SessionLedger(_ context.Context, id string, q usecase.ReadLedgerQuery) (any, error) {
	f.note(fmt.Sprintf("ledger %s %d", id, q.AfterPos))
	return map[string]any{"entries": []any{}, "next": map[string]any{"after": q.AfterPos}}, nil
}

func (f *fakeNode) PutSettings(_ context.Context, cmd nodemod.SettingsPut) (any, error) {
	f.note("put " + cmd.App)
	f.mu.Lock()
	f.puts = append(f.puts, cmd)
	f.mu.Unlock()
	return map[string]any{"app": cmd.App, "kind": cmd.Kind}, nil
}

func (f *fakeNode) StageDraft(_ context.Context, app string, _ json.RawMessage) (any, error) {
	f.note("stage " + app)
	return map[string]any{"app": app}, nil
}

func (f *fakeNode) PutLabel(_ context.Context, cmd usecase.PutLabelCmd) (any, error) {
	f.note("label " + cmd.App)
	return map[string]any{"app": cmd.App}, nil
}

func (f *fakeNode) ListApps(context.Context) (any, error) {
	f.note("apps")
	return map[string]any{"apps": []any{map[string]any{"app": "monitor"}, map[string]any{"app": "assistant"}, map[string]any{"app": "steward"}}}, nil
}

type fixture struct {
	t     *testing.T
	node  *fakeNode
	arts  *memory.ArtifactStore
	spans *tracetest.InMemoryExporter
	app   *script.App
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, node: &fakeNode{sessions: map[string]string{"s-mine": "monitor", "s-asst": "assistant", "s-stew": "steward"}},
		arts: memory.NewArtifactStore(), spans: tracetest.NewInMemoryExporter()}
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(f.spans))
	mod := nodemod.New(nodemod.Config{Node: f.node, Artifacts: f.arts, Tracer: tp.Tracer("test")})
	mods := script.NewModules()
	require.NoError(t, mods.Register(nodemod.Name, mod.Build))
	loader, err := script.NewLoader(script.Options{Clock: memory.NewClock(t0), IDs: memory.NewIDGen("id"), Modules: mods})
	require.NoError(t, err)
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.ts"), []byte(opsApp), 0o644))
	sdk := buildtest.SDK(t)
	res, err := build.Build(context.Background(), loader, build.Options{Dir: dir, SDK: sdk})
	require.NoError(t, err, "%v", res.Diagnostics)
	f.app, err = loader.LoadCode(context.Background(), domain.Code{App: "monitor", Manifest: res.Manifest, Artifact: res.Bundle, SourceMap: res.SourceMap})
	require.NoError(t, err)
	assert.Contains(t, f.app.Manifest.Imports, nodemod.Name)
	return f
}

func session(p *domain.NodePolicy) domain.Session {
	params, _ := json.Marshal(domain.SessionParams{Imports: []string{nodemod.Name}, Node: p})
	return domain.Session{ID: "s1", Definition: domain.Definition{App: "monitor", Release: "1.0.0", Params: params}, Status: domain.SessionRunning}
}

func policy(apps []string, scopes ...string) *domain.NodePolicy {
	return &domain.NodePolicy{Scopes: scopes, Apps: apps}
}

func ops(epoch int64) domain.Agent {
	return domain.Agent{ID: "ops-1", SessionID: "s1", DefinitionURN: "monitor:ops:1", Status: domain.AgentRunning,
		State: json.RawMessage(`{"got":null,"err":null}`), Epoch: epoch}
}

func do(seq int64, what string, arg any) domain.Message {
	body, _ := json.Marshal(map[string]any{"do": what, "arg": arg})
	return domain.Message{Seq: seq, ID: fmt.Sprintf("m%d", seq), SessionID: "s1", Kind: domain.KindUserMsg, Payload: body, DeliverAt: t0, CreatedAt: t0}
}

type turn struct {
	out         domain.Step
	err         error
	checkpoints []domain.Step
}

func (f *fixture) run(ses domain.Session, tc domain.Activation) turn {
	f.t.Helper()
	var tr turn
	tc.Session = ses
	var mu sync.Mutex
	tc.Checkpoint = func(_ context.Context, s domain.Step, _ ...domain.CheckpointOpts) error {
		mu.Lock()
		defer mu.Unlock()
		tr.checkpoints = append(tr.checkpoints, s)
		return nil
	}
	tt, err := f.app.Receive(context.Background(), tc)
	require.NoError(f.t, err)
	tr.out, tr.err = tt.Step(context.Background(), nil)
	return tr
}

func (f *fixture) once(p *domain.NodePolicy, what string, arg any) turn {
	f.t.Helper()
	tr := f.run(session(p), domain.Activation{Agent: ops(1), Batch: []domain.Message{do(1, what, arg)}})
	require.NoError(f.t, tr.err)
	return tr
}

type state struct {
	Got json.RawMessage `json:"got"`
	Err *struct {
		Code   string `json:"code"`
		Reason string `json:"reason"`
		Other  string `json:"other"`
	} `json:"err"`
}

func stateOf(t *testing.T, out domain.Step) state {
	t.Helper()
	var s state
	require.NoError(t, json.Unmarshal(out.State, &s), "%s", out.State)
	return s
}

func entriesOf(t *testing.T, steps []domain.Step) []map[string]json.RawMessage {
	t.Helper()
	var out []map[string]json.RawMessage
	for _, s := range steps {
		var es []map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(s.Recorded, &es))
		out = append(out, es...)
	}
	return out
}

var monitorPolicy = policy([]string{"self"}, domain.ScopeAdminRead)

// A read in a receive is a recorded host call: one checkpoint, its entry of
// role host with the method, the app and the arguments, the answer inline;
// the counters on its meter; the use case called once, as the app's
// service identity; the span with the method and the app.
func TestAReadIsARecordedHostCall(t *testing.T) {
	f := newFixture(t)
	tr := f.once(monitorPolicy, "stats", nil)
	s := stateOf(t, tr.out)
	require.Nil(t, s.Err, "%s", tr.out.State)
	assert.JSONEq(t, `{"by":"revision","rows":[]}`, string(s.Got))
	assert.Equal(t, []string{"stats monitor revision as app:monitor"}, f.node.calls, "the importing app by default, as its service identity")

	require.Len(t, tr.checkpoints, 1)
	es := entriesOf(t, tr.checkpoints)
	require.Len(t, es, 1)
	assert.JSONEq(t, `"host"`, string(es[0]["role"]))
	assert.JSONEq(t, `"arbor:node"`, string(es[0]["module"]))
	assert.JSONEq(t, `"stats"`, string(es[0]["method"]))
	assert.JSONEq(t, `"monitor"`, string(es[0]["app"]))
	assert.JSONEq(t, `{"app":"monitor","by":"revision","window":""}`, string(es[0]["args"]))
	assert.JSONEq(t, `{"by":"revision","rows":[]}`, string(es[0]["result"]))
	assert.Contains(t, string(es[0]["key"]), "stats ")
	assert.JSONEq(t, `1`, string(es[0]["n"]))
	m := tr.checkpoints[0].Meter
	assert.Equal(t, int64(1), m.Get("node_calls"))
	assert.Equal(t, int64(1), m.Get("node_calls.stats"))

	spans := f.spans.GetSpans()
	require.Len(t, spans, 1)
	assert.Equal(t, "arbor.node.call", spans[0].Name)
	attrs := map[string]string{}
	for _, a := range spans[0].Attributes {
		attrs[string(a.Key)] = a.Value.Emit()
	}
	assert.Equal(t, "stats", attrs["node.method"])
	assert.Equal(t, "monitor", attrs["node.app"])
	assert.Equal(t, "s1", attrs["session.id"])
}

// The policy decides before anything runs: self, a named app, * across
// every app; an app it does not name is auth.forbidden.capability, a scope
// it does not give auth.forbidden; a structural change of the app itself
// is refused whatever the policy. A refusal calls nothing and records
// nothing, and the script catches it as a NodeError.
func TestThePolicy(t *testing.T) {
	cases := []struct {
		name   string
		policy *domain.NodePolicy
		what   string
		arg    any
		code   string // "" = allowed
		called string
	}{
		{"self by default", monitorPolicy, "find", nil, "", "find monitor"},
		{"self by name", monitorPolicy, "find", map[string]any{"app": "monitor"}, "", "find monitor"},
		{"a named app", policy([]string{"assistant"}, domain.ScopeAdminRead), "find", map[string]any{"app": "assistant"}, "", "find assistant"},
		{"every app", policy([]string{"*"}, domain.ScopeAdminRead), "find", map[string]any{"app": "steward"}, "", "find steward"},
		{"the rollup by app needs *", monitorPolicy, "stats", map[string]any{"by": "app"}, catalog.CodeCapabilityRefused, ""},
		{"the rollup by app with *", policy([]string{"*"}, domain.ScopeAdminRead), "stats", map[string]any{"by": "app"}, "", "stats  app as app:monitor"},
		{"an app outside the policy", monitorPolicy, "find", map[string]any{"app": "steward"}, catalog.CodeCapabilityRefused, ""},
		{"no apps at all", policy([]string{}, domain.ScopeAdminRead), "find", nil, catalog.CodeCapabilityRefused, ""},
		{"a missing scope", monitorPolicy, "put", map[string]any{"patch": map[string]any{"var": map[string]any{"A": "b"}}}, domain.CodeForbidden, ""},
		{"admin:write implies settings:write", policy([]string{"self"}, domain.ScopeAdminWrite), "put", map[string]any{"patch": map[string]any{"var": map[string]any{"A": "b"}}}, "", "put monitor"},
		{"a structural change of itself", policy([]string{"self"}, domain.ScopeAdminWrite), "label", nil, catalog.CodeCapabilityRefused, ""},
		{"a structural change of another", policy([]string{"assistant"}, domain.ScopeAdminWrite), "label", map[string]any{"app": "assistant"}, "", "label assistant"},
		{"a capability write", policy([]string{"self"}, domain.ScopeAdminWrite), "put", map[string]any{"patch": map[string]any{"capability": map[string]any{"arbor:node": map[string]any{"scopes": []string{"admin:write"}, "apps": []string{"*"}}}}}, catalog.CodeCapabilityRefused, ""},
		{"no policy pinned", nil, "stats", nil, catalog.CodeCapabilityRefused, ""},
		{"a session of an app outside the policy", policy([]string{"self"}, domain.ScopeSessionsReadAll), "ledger", map[string]any{"id": "s-stew"}, catalog.CodeCapabilityRefused, ""},
		{"a session of its own app", policy([]string{"self"}, domain.ScopeSessionsReadAll), "ledger", map[string]any{"id": "s-mine", "opts": map[string]any{"after": 3}}, "", "ledger s-mine 3"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			if c.what == "label" && c.arg == nil {
				c.arg = map[string]any{}
			}
			tr := f.once(c.policy, c.what, c.arg)
			s := stateOf(t, tr.out)
			if c.code == "" {
				require.Nil(t, s.Err, "%s", tr.out.State)
				assert.Equal(t, []string{c.called}, f.node.calls)
				assert.Len(t, tr.checkpoints, 1)
				return
			}
			require.NotNil(t, s.Err, "%s", tr.out.State)
			assert.Equal(t, c.code, s.Err.Code, s.Err.Reason+s.Err.Other)
			assert.Empty(t, f.node.calls, "a refused call reaches no use case")
			assert.Empty(t, tr.checkpoints, "and records nothing")
		})
	}
}

// The key is the method and a hash of the arguments in canonical JSON: the
// same whatever order the keys were written in, at any depth; different
// when a value differs.
func TestTheKeyIsDeterministic(t *testing.T) {
	a, err := nodemod.Key("sessions.find", map[string]any{"app": "x", "label": map[string]string{"b": "2", "a": "1"}, "limit": 5})
	require.NoError(t, err)
	b, err := nodemod.Key("sessions.find", map[string]any{"limit": 5, "label": map[string]string{"a": "1", "b": "2"}, "app": "x"})
	require.NoError(t, err)
	assert.Equal(t, a, b)
	raw := json.RawMessage(`{"z":1,"a":{"y":2,"b":3}}`)
	c1, _ := nodemod.Key("settings.put", map[string]any{"patch": raw})
	c2, _ := nodemod.Key("settings.put", map[string]any{"patch": json.RawMessage(`{"a":{"b":3,"y":2},"z":1}`)})
	assert.Equal(t, c1, c2, "a raw JSON argument is canonical too")
	d, _ := nodemod.Key("sessions.find", map[string]any{"app": "y", "label": map[string]string{"a": "1", "b": "2"}, "limit": 5})
	assert.NotEqual(t, a, d)
	e, _ := nodemod.Key("stats", map[string]any{"app": "x", "label": map[string]string{"a": "1", "b": "2"}, "limit": 5})
	assert.NotEqual(t, a, e, "the method is part of the key")
	assert.True(t, strings.HasPrefix(a, "sessions.find "))

	// in the sandbox: two calls with their options written in a different
	// order are the same call (occurrences 1 and 2 of one key)
	f := newFixture(t)
	tr := f.run(session(monitorPolicy), domain.Activation{Agent: ops(1), Batch: []domain.Message{
		do(1, "find", map[string]any{"app": "monitor", "status": "running"}),
		do(2, "find", map[string]any{"status": "running", "app": "monitor"}),
	}})
	require.NoError(t, tr.err)
	es := entriesOf(t, tr.checkpoints)
	require.Len(t, es, 2)
	assert.Equal(t, string(es[0]["key"]), string(es[1]["key"]))
	assert.JSONEq(t, `1`, string(es[0]["n"]))
	assert.JSONEq(t, `2`, string(es[1]["n"]))
}

// A settings write is recorded as the API shows a document: a literal
// credential redacted, a reference kept as a reference; the use case gets
// the patch as written.
func TestASettingsWritesRecordIsRedacted(t *testing.T) {
	f := newFixture(t)
	const literal = "sk-literal-0123456789abcdef"
	patch := map[string]any{
		"app":  map[string]any{"model": map[string]any{"model": "m", "api_key": literal}},
		"http": map[string]any{"crm": map[string]any{"credential": "secret:crm"}},
		"var":  map[string]any{"TONE": nil},
	}
	tr := f.once(policy([]string{"self"}, domain.ScopeSettingsWrite), "put", map[string]any{"patch": patch, "opts": map[string]any{"note": "drier"}})
	require.Nil(t, stateOf(t, tr.out).Err, "%s", tr.out.State)
	require.Len(t, f.node.puts, 1)
	put := f.node.puts[0]
	assert.Equal(t, catalog.SettingsOverrides, put.Kind, "overrides by default")
	assert.True(t, put.Publish, "a revision is published unless told not to")
	assert.Equal(t, "drier", put.Note)
	assert.Contains(t, string(put.Patch), literal, "the use case gets the patch as written")
	assert.Contains(t, string(put.Patch), `"TONE":null`, "null removes a key")

	all, _ := json.Marshal(tr.checkpoints)
	assert.NotContains(t, string(all), literal, "the credential never reaches the record")
	es := entriesOf(t, tr.checkpoints)
	require.Len(t, es, 1)
	var args struct {
		Patch struct {
			App struct {
				Model map[string]string `json:"model"`
			} `json:"app"`
			HTTP map[string]domain.HTTPEndpointSettings `json:"http"`
		} `json:"patch"`
	}
	require.NoError(t, json.Unmarshal(es[0]["args"], &args))
	assert.Equal(t, domain.Redacted, args.Patch.App.Model["api_key"])
	assert.Equal(t, "secret:crm", args.Patch.HTTP["crm"].Credential, "a reference is not a secret")

	// a defaults write, and a patch that is no object, are refused
	f = newFixture(t)
	tr = f.once(policy([]string{"self"}, domain.ScopeSettingsWrite), "put", map[string]any{"patch": patch, "opts": map[string]any{"kind": "defaults"}})
	assert.Equal(t, "req.invalid", codeRoot(stateOf(t, tr.out).Err.Code))
	tr = f.once(policy([]string{"self"}, domain.ScopeSettingsWrite), "put", map[string]any{"patch": "x"})
	assert.Equal(t, "req.invalid", codeRoot(stateOf(t, tr.out).Err.Code))
	assert.Empty(t, f.node.calls)
}

func codeRoot(code string) string {
	parts := strings.SplitN(code, ".", 3)
	if len(parts) < 2 {
		return code
	}
	return parts[0] + "." + parts[1]
}

// A draft staged for another app may not change its capabilities (an
// app's policy is its operator's); one that keeps them is staged, its
// settings' credentials redacted in the record.
func TestADraftKeepsTheCapabilities(t *testing.T) {
	f := newFixture(t)
	f.node.caps = map[string]domain.CapabilityPolicy{domain.NodeModule: {Scopes: []string{"admin:read"}, Apps: []string{"self"}}}
	steward := policy([]string{"assistant"}, domain.ScopeAdminRead, domain.ScopeSettingsWrite)
	widened := map[string]any{"app": "assistant", "draft": map[string]any{"settings": map[string]any{"capability": map[string]any{"arbor:node": map[string]any{"scopes": []string{"admin:write"}, "apps": []string{"*"}}}}}}
	tr := f.once(steward, "stage", widened)
	require.NotNil(t, stateOf(t, tr.out).Err)
	assert.Equal(t, catalog.CodeCapabilityRefused, stateOf(t, tr.out).Err.Code)
	assert.Zero(t, f.node.count("stage"))

	kept := map[string]any{"app": "assistant", "draft": map[string]any{"note": "shorter", "settings": map[string]any{
		"capability": map[string]any{"arbor:node": map[string]any{"apps": []string{"self"}, "scopes": []string{"admin:read"}}},
		"app":        map[string]any{"model": map[string]any{"model": "m", "api_key": "sk-literal-0123456789abcdef"}}}}}
	tr = f.once(steward, "stage", kept)
	require.Nil(t, stateOf(t, tr.out).Err, "%s", tr.out.State)
	assert.Equal(t, 1, f.node.count("stage assistant"))
	all, _ := json.Marshal(tr.checkpoints)
	assert.NotContains(t, string(all), "sk-literal-0123456789abcdef")
}

// apps.list shows the apps the policy reaches: every one with *, else
// those it names.
func TestAppsListIsTheAppsThePolicyReaches(t *testing.T) {
	f := newFixture(t)
	tr := f.once(policy([]string{"self", "assistant"}, domain.ScopeAdminRead), "apps", nil)
	assert.JSONEq(t, `{"apps":[{"app":"monitor"},{"app":"assistant"}]}`, string(stateOf(t, tr.out).Got))
	tr = f.once(policy([]string{"*"}, domain.ScopeAdminRead), "apps", nil)
	assert.JSONEq(t, `{"apps":[{"app":"monitor"},{"app":"assistant"},{"app":"steward"}]}`, string(stateOf(t, tr.out).Got))
}

// The replay: a resumed turn's call returns what the unfinished turn
// recorded, inline or from its artifact, without calling the use case,
// counting or committing anything.
func TestAResumedTurnReplaysTheRecordedCall(t *testing.T) {
	for _, big := range []bool{false, true} {
		t.Run(fmt.Sprintf("big=%v", big), func(t *testing.T) {
			f := newFixture(t)
			f.node.big = big
			find := do(7, "find", nil)
			first := f.run(session(monitorPolicy), domain.Activation{Agent: ops(1), Batch: []domain.Message{find}})
			require.NoError(t, first.err)
			require.Equal(t, 1, f.node.count("find"))
			require.Len(t, first.checkpoints, 1)
			es := entriesOf(t, first.checkpoints)
			if big {
				assert.NotEmpty(t, es[0]["resultRef"], "a large answer is an artifact")
				assert.Nil(t, es[0]["result"])
			}

			ledger := &sliceLedger{entries: []domain.ActorEntry{
				{Index: 1, Kind: domain.ActorReceived, Entry: "processed", Type: string(domain.KindUserMsg), Seq: 7, Body: find.Payload, At: t0, Epoch: 1, Step: 1},
				{Index: 2, Kind: domain.ActorRecorded, Entry: domain.EntryStep, Type: domain.EntryStep, Body: first.checkpoints[0].Recorded, At: t0, Epoch: 1, Step: 1},
			}}
			again := f.run(session(monitorPolicy), domain.Activation{Agent: ops(2), Ledger: ledger})
			require.NoError(t, again.err)
			assert.Equal(t, 1, f.node.count("find"), "the use case is not called again")
			assert.Empty(t, again.checkpoints, "nothing new is committed")
			assert.Zero(t, again.out.Meter.Get("node_calls"), "nothing is counted again")
			assert.JSONEq(t, string(stateOf(t, first.out).Got), string(stateOf(t, again.out).Got), "the same answer")

			spans := f.spans.GetSpans()
			require.Len(t, spans, 2)
			var marked bool
			for _, a := range spans[1].Attributes {
				marked = marked || (a.Key == "arbor.node.replayed" && a.Value.AsString() == "resume")
			}
			assert.True(t, marked)
		})
	}
}

// A cap on node_calls refuses a call before it runs.
func TestACapRefusesTheCall(t *testing.T) {
	f := newFixture(t)
	a := ops(1)
	a.Caps = []domain.Cap{{Counter: "node_calls.stats", Scope: domain.CapActor, Thresholds: []domain.Threshold{{At: 1, Action: domain.CapRefuse}}}}
	a.Meter = domain.Meter{"node_calls.stats": 1}
	tr := f.run(session(monitorPolicy), domain.Activation{Agent: a, Batch: []domain.Message{do(1, "stats", nil)}, Meter: domain.NewMeterView(a, nil, domain.Session{})})
	require.NoError(t, tr.err)
	require.NotNil(t, stateOf(t, tr.out).Err)
	assert.Equal(t, domain.CodeCapRefused, stateOf(t, tr.out).Err.Code)
	assert.Empty(t, f.node.calls)
	assert.Empty(t, tr.checkpoints)
}

// The methods' scopes name real coarse scopes.
func TestMethodsNameCoarseScopes(t *testing.T) {
	for name, m := range nodemod.Methods() {
		assert.Contains(t, domain.CoarseScopes(), m.Scope, name)
		assert.NotEmpty(t, m.Route, name)
	}
}
