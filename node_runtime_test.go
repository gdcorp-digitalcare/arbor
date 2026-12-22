package arbor_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
	"github.com/loaapp/arbor/nodemod"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// arbor:node through the whole node (docs/2026-10-11-design-node.md): the module the
// root wires over the App's use cases, a bundle that imports it, the
// environment's policy that grants it, the session that pins it. The three
// wants of the scenario (docs/scenarios/arborclaw.md): a health monitor
// reading its own stats and sessions, an assistant tuning its own settings
// and prompts, a steward reading another app's sessions and staging a
// draft for it.

// nodeApp is an app whose one root runs the command a user message carries
// (JSON) through arbor:node and replies with the answer, or the error's
// code.
func nodeApp(name string) string {
	return strings.ReplaceAll(`import { actor, bundle, isMessage } from '@arbor/sdk';
import { node, isNodeError } from 'arbor:node';

const ops = actor('ops', { state: {} }).wake('chat').receive(async (ctx, batch) => {
  for (const m of batch) {
    if (!isMessage(m, 'user_msg')) continue;
    const c = JSON.parse(m.body.text);
    try {
      let out: unknown = null;
      switch (c.do) {
        case 'watch': out = { stats: await node.stats(), sessions: await node.sessions.find({ status: 'running' }) }; break;
        case 'find': out = await node.sessions.find({ app: c.app }); break;
        case 'ledger': out = await node.sessions.ledger(c.id, { limit: 5 }); break;
        case 'tune':
          out = {
            put: await node.settings.put(c.app, { app: { loop: { interim_text: 'drop' } } }, { note: 'drier' }),
            prompt: await node.prompts.put(c.app, 'greeting', 'Say hi, drily.'),
          };
          break;
        case 'stage': out = await node.drafts.stage(c.app, c.draft); break;
      }
      ctx.emit('reply', { text: JSON.stringify(out) });
    } catch (e) {
      ctx.emit('reply', { text: JSON.stringify({ err: isNodeError(e) ? e.code : String(e) }) });
    }
  }
});

export default bundle({ app: 'APP', roots: [ops], session: { exposed: [ops] } });
`, "APP", name)
}

// nodeCalls counts the calls that reach the use cases.
type nodeCalls struct {
	nodemod.Node
	mu sync.Mutex
	n  map[string]int
}

func (c *nodeCalls) count(m string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n[m]++
}

func (c *nodeCalls) calls(m string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n[m]
}

func (c *nodeCalls) Stats(ctx context.Context, q usecase.StatsQuery) (any, error) {
	c.count("stats")
	return c.Node.Stats(ctx, q)
}

func (c *nodeCalls) FindSessions(ctx context.Context, f domain.SessionFilter) (any, error) {
	c.count("sessions.find")
	return c.Node.FindSessions(ctx, f)
}

func (c *nodeCalls) PutSettings(ctx context.Context, cmd nodemod.SettingsPut) (any, error) {
	c.count("settings.put")
	return c.Node.PutSettings(ctx, cmd)
}

type nodeFixture struct {
	n     *arbortest.Node
	coord *memory.CoordinationStore
	calls *nodeCalls
}

func newNodeFixture(t *testing.T) *nodeFixture {
	t.Helper()
	f := &nodeFixture{coord: memory.NewCoordinationStore(), calls: &nodeCalls{n: map[string]int{}}}
	f.n = arbortest.New(t, arbortest.WithArborOptions(
		arbor.WithStores(f.coord, memory.NewEphemeralStore(), memory.NewArtifactStore(), nil),
		arbor.WithNodeAPI(func(n nodemod.Node) nodemod.Node { f.calls.Node = n; return f.calls }),
	))
	return f
}

// publish publishes the app and puts its environment with the policy (nil:
// none).
func (f *nodeFixture) publish(name string, p *domain.CapabilityPolicy) {
	app := f.n.Publish(fstest.MapFS{"app.ts": {Data: []byte(nodeApp(name))}})
	require.Equal(f.n.T, name, app)
	aud := []domain.Audience{domain.AudienceService, domain.AudienceEmployee}
	s := domain.AppSettings{App: name, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf(aud)}}
	if p != nil {
		s.Capabilities = map[string]domain.CapabilityPolicy{domain.NodeModule: *p}
	}
	f.n.PutSettings(s)
}

// ask sends the command to the session's root and returns the reply it
// made to it (the answer, decoded).
func (f *nodeFixture) ask(ses usecase.CreateSessionResult, cmd map[string]any) map[string]json.RawMessage {
	f.n.T.Helper()
	ops := ses.Roots["ops"]
	before := len(arbortest.Replies(f.n.Ledger(ses.Session.ID), ops))
	raw, _ := json.Marshal(cmd)
	f.n.Say(ses.Session.ID, "ops", string(raw), arbortest.Caller{Identity: arbortest.Service})
	r := f.n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, ops)) > before })
	replies := arbortest.Replies(r, ops)
	var out map[string]json.RawMessage
	require.NoError(f.n.T, json.Unmarshal([]byte(replies[before]), &out), replies[before])
	return out
}

func nodePolicy(apps []string, scopes ...string) *domain.CapabilityPolicy {
	return &domain.CapabilityPolicy{Scopes: scopes, Apps: apps}
}

// nodeEntries is the arbor:node host entries of the session's steps.
func nodeEntries(r usecase.ReadLedgerResult) []map[string]json.RawMessage {
	var out []map[string]json.RawMessage
	for _, e := range hostEntries(r) {
		if string(e["module"]) == `"arbor:node"` {
			out = append(out, e)
		}
	}
	return out
}

// (a) The monitor reads its own stats and sessions from a receive: two
// host entries on its ledger; after a crash between the calls' checkpoints
// and the turn's commit, the resumed turn answers both from the record and
// each use case ran once in all.
func TestAMonitorReadsItsOwnStatsAndSessions(t *testing.T) {
	f := newNodeFixture(t)
	f.publish("monitor", nodePolicy([]string{"self"}, domain.ScopeAdminRead))
	ses := f.n.Open("monitor", nil)
	ops := ses.Roots["ops"]
	f.n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(r.Steps) >= 1 }) // the boot step, not the one to fail
	f.coord.FailCommitWhen(func(c domain.StepCommit) bool { return c.AgentID == ops && c.Out.Done }, errors.New("the node died here"))

	out := f.ask(ses, map[string]any{"do": "watch"})
	require.NotContains(t, out, "err", "%v", out)
	var stats struct {
		By   string            `json:"by"`
		Rows []json.RawMessage `json:"rows"`
	}
	require.NoError(t, json.Unmarshal(out["stats"], &stats))
	assert.Equal(t, "revision", stats.By, "the API's own body: %s", out["stats"])
	var found struct {
		Sessions []struct {
			SessionID string `json:"id"`
			App       string `json:"app"`
		} `json:"sessions"`
	}
	require.NoError(t, json.Unmarshal(out["sessions"], &found))
	require.Len(t, found.Sessions, 1, "%s", out["sessions"])
	assert.Equal(t, ses.Session.ID, found.Sessions[0].SessionID, "its own session, running")

	r := f.n.Ledger(ses.Session.ID)
	es := nodeEntries(r)
	require.Len(t, es, 2, arbortest.Dump(r))
	assert.JSONEq(t, `"stats"`, string(es[0]["method"]))
	assert.JSONEq(t, `"sessions.find"`, string(es[1]["method"]))
	assert.JSONEq(t, `"monitor"`, string(es[1]["app"]))
	assert.Equal(t, 1, f.calls.calls("stats"), "the replay called nothing:\n%s", arbortest.Dump(r))
	assert.Equal(t, 1, f.calls.calls("sessions.find"))
	var counted int64
	for _, s := range r.Steps {
		counted += s.Meter.Get("node_calls")
	}
	assert.Equal(t, int64(2), counted, "the replay counts nothing")
}

// (b) The assistant tunes itself: an override and a prompt from a receive,
// and a revision published with the note; the override is what the
// console reads. With apps [] the same call is auth.forbidden.capability.
func TestAnAssistantTunesItself(t *testing.T) {
	f := newNodeFixture(t)
	f.publish("assistant", nodePolicy([]string{"self"}, domain.ScopeAdminRead, domain.ScopeSettingsWrite))
	before, err := f.n.App.ListRevisions.Do(f.n.Ctx, "assistant")
	require.NoError(t, err)
	ses := f.n.Open("assistant", nil)

	out := f.ask(ses, map[string]any{"do": "tune"})
	require.NotContains(t, out, "err", "%v", out)
	var put struct {
		Settings struct {
			Kind string `json:"kind"`
		} `json:"settings"`
		Revision struct {
			Revision struct {
				Revision int    `json:"number"`
				Note     string `json:"note"`
			} `json:"revision"`
		} `json:"revision"`
	}
	require.NoError(t, json.Unmarshal(out["put"], &put), "%s", out["put"])
	assert.Equal(t, "overrides", put.Settings.Kind)

	ctx := domain.WithIdentity(f.n.Ctx, arbortest.Service)
	doc, err := f.n.App.GetAppSettingsDoc.Do(ctx, "assistant", catalog.SettingsOverrides)
	require.NoError(t, err)
	assert.JSONEq(t, `{"app":{"loop":{"interim_text":"drop"}}}`, string(doc.Doc), "the override the console shows")
	assert.Equal(t, "app:assistant", doc.UpdatedBy, "the write says which app made it")
	after, err := f.n.App.ListRevisions.Do(f.n.Ctx, "assistant")
	require.NoError(t, err)
	require.Len(t, after, len(before)+1, "a revision was published")
	assert.Equal(t, "drier", after[0].Note)
	assert.Equal(t, "app:assistant", after[0].CreatedBy)
	assert.Equal(t, after[0].Number, put.Revision.Revision.Revision, "%s", out["put"])
	prompt, err := f.n.App.GetPrompt.Do(ctx, "assistant", "greeting")
	require.NoError(t, err)
	assert.Equal(t, "Say hi, drily.", prompt.Versions[0].Text)
	assert.Equal(t, 1, f.calls.calls("settings.put"))

	// no apps: refused before anything runs
	g := newNodeFixture(t)
	g.publish("assistant", nodePolicy([]string{}, domain.ScopeAdminRead, domain.ScopeSettingsWrite))
	ses = g.n.Open("assistant", nil)
	out = g.ask(ses, map[string]any{"do": "tune"})
	assert.JSONEq(t, `"auth.forbidden.capability"`, string(out["err"]))
	assert.Zero(t, g.calls.calls("settings.put"))
}

// (c) The steward reads another app's sessions and ledgers and stages a
// draft for it; the assistant, whose policy names only itself, may not
// reach the steward.
func TestAStewardActsOnAnotherApp(t *testing.T) {
	f := newNodeFixture(t)
	f.publish("assistant", nodePolicy([]string{"self"}, domain.ScopeAdminRead))
	f.publish("steward", nodePolicy([]string{"assistant"}, domain.ScopeAdminRead, domain.ScopeSessionsReadAll, domain.ScopeSettingsWrite))
	asst := f.n.Open("assistant", nil)
	stew := f.n.Open("steward", nil)

	out := f.ask(stew, map[string]any{"do": "find", "app": "assistant"})
	var found struct {
		Sessions []struct {
			SessionID string `json:"id"`
		} `json:"sessions"`
	}
	raw, _ := json.Marshal(out)
	require.NoError(t, json.Unmarshal(raw, &found))
	require.Len(t, found.Sessions, 1, "%s", raw)
	assert.Equal(t, asst.Session.ID, found.Sessions[0].SessionID)

	out = f.ask(stew, map[string]any{"do": "ledger", "id": asst.Session.ID})
	require.NotContains(t, out, "err", "%v", out)
	var session struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal(out["session"], &session))
	assert.Equal(t, asst.Session.ID, session.ID)
	assert.Contains(t, out, "steps")

	// the draft: the assistant's configuration with one change, its
	// capabilities as they are
	ctx := domain.WithIdentity(f.n.Ctx, arbortest.Service)
	live, err := f.n.App.GetAppSettings.Do(ctx, "assistant")
	require.NoError(t, err)
	revs, err := f.n.App.ListRevisions.Do(ctx, "assistant")
	require.NoError(t, err)
	live.Loop = &domain.LoopSettings{InterimText: domain.InterimDrop}
	draft := map[string]any{"base_settings": live.Version, "base_revision": revs[0].Number, "settings": live, "note": "drop interim text"}
	out = f.ask(stew, map[string]any{"do": "stage", "app": "assistant", "draft": draft})
	require.NotContains(t, out, "err", "%v", out)
	staged, err := f.n.App.GetDraft.Do(ctx, "assistant")
	require.NoError(t, err)
	assert.Equal(t, "drop interim text", staged.Note)
	assert.Equal(t, "app:steward", staged.UpdatedBy)

	// the steward's own ledger is out of its reach (apps names only the
	// assistant); the assistant may not reach the steward
	out = f.ask(stew, map[string]any{"do": "ledger", "id": stew.Session.ID})
	assert.JSONEq(t, `"auth.forbidden.capability"`, string(out["err"]))
	out = f.ask(asst, map[string]any{"do": "find", "app": "steward"})
	assert.JSONEq(t, `"auth.forbidden.capability"`, string(out["err"]))
}

// (d) A bundle importing arbor:node with no policy is refused at session
// creation (auth.forbidden.capability), the requirements' detail naming
// the policy it needs.
func TestANodeImportWithoutAPolicyIsRefused(t *testing.T) {
	f := newNodeFixture(t)
	f.publish("loose", nil)
	ctx := domain.WithIdentity(f.n.Ctx, arbortest.Service)
	_, err := f.n.App.CreateSession.Do(ctx, usecase.CreateSessionCmd{App: "loose", Root: "ops"})
	require.Error(t, err)
	assert.Equal(t, catalog.CodeCapabilityRefused, domain.CodeOf(err))
	require.Len(t, domain.As(err).Details, 1)
	assert.Equal(t, "capability.arbor:node", domain.As(err).Details[0].Field)
	assert.Contains(t, domain.As(err).Details[0].Message, "needs an environment policy: capability.arbor:node with scopes and apps")
}

// Each method's scope is its route's, as the edge's table declares it: the
// module refuses what the API would.
func TestNodeMethodsNeedTheirRoutesScopes(t *testing.T) {
	routes := map[string]httpapi.Access{}
	for _, r := range httpapi.Routes() {
		routes[r.Name] = r.Access
	}
	for name, m := range nodemod.Methods() {
		a, ok := routes[m.Route]
		require.True(t, ok, "%s names route %s, which the edge does not serve", name, m.Route)
		assert.Equal(t, a.Scope, m.Scope, "%s: route %s needs %s", name, m.Route, a.Scope)
	}
}
