package arbor_test

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/tools"
	"github.com/loaapp/arbor/usecase"
)

// A forged bundle: a default export that did not come from bundle(). The
// build reads only its manifest() and the node its activate(), and the
// allow-list walk (script/allow.go, checkAllowList) finds no agents on it,
// so none of the SDK's builder checks run. These tests show what still
// stands between such a bundle and a host module the session never pinned:
// the gates at the call, not the build's courtesy.

// forgedProbe is a real bundle wrapped so that its manifest() drops uses
// (the memory module is never declared, so never pinned) and the object
// carries no agents for the allow-list walk. Its probe actor smuggles the
// host's require out of the bundle's evaluation (globalThis.require is
// live only while the bundle loads, and esbuild sees no import of
// arbor:http or arbor:node in it) and, at its first message, tries to
// resolve arbor:http and arbor:node through it, and calls the memory
// module's recall. What each attempt got is kept in its state.
const forgedProbe = `import { actor, bundle } from '@arbor/sdk';

const smuggled: (name: string) => unknown = (globalThis as any).require;

const probe = actor('probe', { state: {} }).receive(async (ctx) => {
  const out: Record<string, string> = {};
  for (const name of ['arbor:http', 'arbor:node']) {
    try {
      smuggled(name);
      out[name] = 'resolved';
    } catch (e) {
      out[name] = 'refused: ' + String((e as Error)?.message ?? e);
    }
  }
  try {
    await ctx.use(['mem', 'ory'].join('')).call('recall', { query: 'anything' });
    out['memory.recall'] = 'answered';
  } catch (e) {
    out['memory.recall'] = 'refused: ' + String((e as Error)?.message ?? e);
  }
  (ctx.state as Record<string, unknown>).out = out;
});

const real = bundle({ app: 'forged', roots: [probe], session: { roles: { user: { max: 1, principal: true } }, exposed: [probe] }, uses: { memory: {} } });

export default {
  manifest() {
    const m = real.manifest() as unknown as Record<string, unknown>;
    delete m.uses;
    return m;
  },
  activate(name: string, host: unknown) {
    return real.activate(name, host as never);
  },
};
`

// forgedSettings is the app's environment: the role every forged bundle
// declares, admitted to the harness's own audiences, and the capabilities.
func forgedSettings(app string, caps map[string]domain.CapabilityPolicy) domain.AppSettings {
	aud := []domain.Audience{domain.AudienceService, domain.AudienceEmployee}
	return domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf(aud)}, Capabilities: caps}
}

// probeOut runs the probe once (a message to its root) and returns what
// each attempt got.
func probeOut(t *testing.T, n *arbortest.Node, ses usecase.CreateSessionResult) map[string]string {
	t.Helper()
	root := ses.Roots["probe"]
	require.NotEmpty(t, root, "the session has the probe root")
	n.Say(ses.Session.ID, "probe", "go", arbortest.Caller{Identity: arbortest.Service})
	var out map[string]string
	n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool {
		var st struct {
			Out map[string]string `json:"out"`
		}
		for _, a := range r.Agents {
			if a.ID == root && json.Unmarshal(a.State, &st) == nil && st.Out != nil {
				out = st.Out
				return true
			}
		}
		return false
	})
	return out
}

// The forged bundle publishes (nothing at the build refuses it), and its
// manifest neither declares the memory module nor imports arbor:http or
// arbor:node; the environment refuses all three. At the call, each is
// refused again: the host modules by the session's pinned imports (the
// require the bundle smuggled out checks them when it is called, not when
// it was handed out), the memory module by the session's pinned uses.
func TestForgedBundleReachesNoHostModuleItDidNotPin(t *testing.T) {
	n := arbortest.New(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(forgedProbe)}})
	require.Equal(t, "forged", app)

	no := false
	n.PutSettings(forgedSettings(app, map[string]domain.CapabilityPolicy{
		domain.HTTPModule: {Allow: &no},
		domain.NodeModule: {Allow: &no},
		"arbor:memory":    {Allow: &no},
	}))

	ses := n.Open(app, nil)
	out := probeOut(t, n, ses)
	t.Logf("the probe got: %v", out)

	assert.Contains(t, out["arbor:http"], "refused: ")
	assert.Contains(t, out["arbor:http"], "was not pinned by this session", "the smuggled require still asks the session's imports")
	assert.Contains(t, out["arbor:node"], "was not pinned by this session")
	assert.Contains(t, out["memory.recall"], "refused: ")
	assert.Contains(t, out["memory.recall"], `does not declare module "memory"`, "a module's method asks the session's pinned uses")
}

// forgedImports is a forged bundle that imports arbor:http for real (so
// esbuild sees it) but whose manifest() claims it imports nothing.
const forgedImports = `import { actor, bundle } from '@arbor/sdk';
import { request } from 'arbor:http';

const probe = actor('probe', { state: {} }).receive(async (ctx) => {
  (ctx.state as Record<string, unknown>).has = typeof request;
});

const real = bundle({ app: 'forged-imports', roots: [probe], session: { roles: { user: { max: 1, principal: true } }, exposed: [probe] } });

export default {
  manifest() {
    return { ...(real.manifest() as unknown as Record<string, unknown>), imports: [] };
  },
  activate(name: string, host: unknown) {
    return real.activate(name, host as never);
  },
};
`

// A manifest's own list of imports is never believed: the build replaces
// it with what esbuild saw (script/build/imports.go), so the import is
// pinned, and an environment that refuses arbor:http refuses the session's
// open (catalog.CheckCapabilities) before any of the bundle's code runs.
func TestForgedBundleCannotHideAnImportFromTheCapabilityCheck(t *testing.T) {
	n := arbortest.New(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(forgedImports)}})
	require.Equal(t, "forged-imports", app)

	no := false
	n.PutSettings(forgedSettings(app, map[string]domain.CapabilityPolicy{domain.HTTPModule: {Allow: &no}}))

	_, err := n.App.CreateSession.Do(arbortest.Caller{Identity: arbortest.Service}.Context(n.Ctx), usecase.CreateSessionCmd{App: app})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, catalog.CodeCapabilityRefused), "%v", err)
}

// forgedNoReceive is a forged bundle whose actor's activation has no
// receive (the SDK's actor() refuses that at the build; a forged activate
// is never asked), forgedUndeclared one whose receive lets a host call's
// refusal through (a module it does not declare: req.invalid.module), and
// forgedThrows one whose receive throws a plain error, with no code. The
// first two fail with a req.invalid error that is not retryable, the
// bundle's own fault, and park at once; the third keeps its retries.
const forgedNoReceive = `import { actor, bundle } from '@arbor/sdk';

const probe = actor('probe', { state: {} }).receive(async () => {});
const real = bundle({ app: 'forged-noreceive', roots: [probe], session: { roles: { user: { max: 1, principal: true } }, exposed: [probe] } });

export default {
  manifest() {
    return real.manifest();
  },
  activate(name: string, host: unknown) {
    const act = real.activate<'actor'>(name, host as never) as unknown as Record<string, unknown>;
    const { receive, ...rest } = act;
    void receive;
    return rest;
  },
};
`

const forgedUndeclared = `import { actor, bundle } from '@arbor/sdk';

const probe = actor('probe', { state: {} }).receive(async (ctx) => {
  await ctx.use(['mem', 'ory'].join('')).call('recall', { query: 'anything' });
});

export default bundle({ app: 'forged-undeclared', roots: [probe], session: { roles: { user: { max: 1, principal: true } }, exposed: [probe] } });
`

const forgedThrows = `import { actor, bundle } from '@arbor/sdk';

const probe = actor('probe', { state: {} }).receive(async () => {
  throw new Error('plain failure, no code');
});

export default bundle({ app: 'forged-throws', roots: [probe], session: { roles: { user: { max: 1, principal: true } }, exposed: [probe] } });
`

// crashRows counts the probe's turn_crashed rows (one per failed run of its
// behavior that is retried).
func crashRows(r usecase.ReadLedgerResult, agent string) int {
	n := 0
	for _, e := range r.Entries {
		if e.Entry == domain.EntryEvent && e.Kind == domain.LedgerEventTurnCrashed && e.FromAgent == agent {
			n++
		}
	}
	return n
}

// waitParked waits for the agent to be parked with its crash count at
// least want and its parks at least parks, and returns the read.
func waitParked(n *arbortest.Node, sid, agent string, want int) usecase.ReadLedgerResult {
	return waitParks(n, sid, agent, want, 1)
}

// crashesWithBackoff waits for the crashes base+1 to base+count of agent, one
// at a time, and after each moves the node's clock to the not-before of the
// retry that follows (domain.OpenTurnBackoff of the turns failed so far: 0
// after the first crash, then 5 s, doubling, capped at 60 s), as a node's
// own time would; it returns how far it moved the clock.
func crashesWithBackoff(n *arbortest.Node, sid, agent string, base, count int) time.Duration {
	var moved time.Duration
	for k := 1; k <= count; k++ {
		n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return crashRows(r, agent) >= base+k })
		d := domain.OpenTurnBackoff(k - 1)
		n.Clock.Advance(d)
		moved += d
		n.Kick()
	}
	return moved
}

func waitParks(n *arbortest.Node, sid, agent string, want, parks int) usecase.ReadLedgerResult {
	return n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		for _, a := range r.Agents {
			if a.ID == agent && a.Status == domain.AgentParked && crashRows(r, agent) >= want && parksOf(r, agent) >= parks {
				return true
			}
		}
		return false
	})
}

// crashWant is what one message to a failing probe should cost: crashes
// retried runs (each a turn_crashed row) before the park, the park's
// reason, and its crash (the code, and a piece of the reason).
type crashWant struct {
	crashes int
	reason  string
	code    string
	says    string
}

// crashCost drives app's probe with one message and asserts what it costs:
// want.crashes runs of the behavior that are retried (the clock moves by
// each retry's backoff, domain.OpenTurnBackoff, and by nothing else), each a turn_crashed row,
// then a park that consumes the message and tells the outside (an "error"
// outbox entry), both carrying the last crash's code and reason. A parked
// actor's door is shut: the next message is refused (conflict.parked) and
// costs nothing. An operator's unpark is the one way on, and the count
// starts over: the unpark message costs as much again before the actor
// parks again.
func crashCost(t *testing.T, src, app string, want crashWant) {
	t.Helper()
	n := arbortest.New(t)
	require.Equal(t, app, n.Publish(fstest.MapFS{"app.ts": {Data: []byte(src)}}))
	n.PutSettings(forgedSettings(app, nil))
	ses := n.Open(app, nil)
	root := ses.Roots["probe"]
	svc := arbortest.Caller{Identity: arbortest.Service}
	start := n.Clock.Now()

	n.Say(ses.Session.ID, "probe", "one", svc)
	moved := crashesWithBackoff(n, ses.Session.ID, root, 0, want.crashes)
	r := waitParked(n, ses.Session.ID, root, want.crashes)
	assert.Equal(t, want.crashes, crashRows(r, root), "each retried run of the behavior is one crash")
	park, ok := r.Parks[root]
	require.True(t, ok, "a parked agent has its park in the read")
	t.Logf("first message: %d crashes, park %+v crash %+v", crashRows(r, root), park, park.Crash)
	assert.Equal(t, want.reason, park.Reason)
	require.NotNil(t, park.Crash, "the park carries the last crash")
	assert.Equal(t, want.code, park.Crash.Code)
	assert.Contains(t, park.Crash.Reason, want.says)
	assert.LessOrEqual(t, len(park.Crash.Reason), domain.CrashReasonMax)
	var outErr struct {
		Reason string             `json:"reason"`
		Crash  *domain.CrashCause `json:"crash"`
	}
	for _, e := range r.Entries {
		if e.Entry == "outbox" && e.Kind == "error" && e.FromAgent == root {
			require.NoError(t, json.Unmarshal(e.Payload, &outErr))
		}
	}
	assert.Equal(t, want.reason, outErr.Reason, "the park tells the outside")
	assert.Equal(t, park.Crash, outErr.Crash, "the error entry carries the same crash")
	assert.Equal(t, start.Add(moved), n.Clock.Now(), "the retries waited their backoff and no more: the clock moved by each not-before only")
	assert.Empty(t, n.Model.Requests(), "an actor spends no model call")

	// a parked actor refuses the next message at its door
	c, err := n.App.Callers.Session(svc.Context(n.Ctx), ses.Session.ID)
	require.NoError(t, err)
	_, err = n.App.PostMessage.Do(svc.Context(n.Ctx), c, usecase.PostMessageCmd{AgentID: root, Payload: json.RawMessage(`{"text":"two"}`)})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeParked), "%v", err)

	// an operator's unpark: the count starts over
	_, err = arbortest.UnparkAs(svc.Context(n.Ctx), n.App, ses.Session.ID, usecase.UnparkAgentCmd{AgentID: root})
	require.NoError(t, err)
	n.Kick()
	crashesWithBackoff(n, ses.Session.ID, root, want.crashes, want.crashes)
	r = waitParks(n, ses.Session.ID, root, 2*want.crashes, 2)
	assert.Equal(t, 2*want.crashes, crashRows(r, root), "after an unpark the bound starts over: as many crashes again")
	assert.Equal(t, want.reason, r.Parks[root].Reason)
}

// An actor whose activation has no receive is refused at its activation
// with a code, domain.CodeNoReceive (req.invalid.no_receive), next to the
// kind check (script/vm.go): the publish cannot refuse it, since the
// manifest does not say whether an actor has a receive and the build never
// activates a definition. A req.invalid error that is not retryable parks
// at once (reason invalid): one run, no retry, the park and its error entry
// carrying the code.
func TestForgedBundleNoReceiveParksAtOnceWithItsCode(t *testing.T) {
	crashCost(t, forgedNoReceive, "forged-noreceive", crashWant{reason: "invalid", code: domain.CodeNoReceive, says: `actor "probe" has no receive()`})
}

// A host call's refusal the receive lets through (req.invalid.module, not
// retryable) parks at once the same way.
func TestForgedBundleCodedInvalidThrowParksAtOnce(t *testing.T) {
	crashCost(t, forgedUndeclared, "forged-undeclared", crashWant{reason: "invalid", code: "req.invalid.module", says: `does not declare module "memory"`})
}

// A receive that throws a plain error keeps its retries: lifetime.maxRetries
// (3) runs, then the max_retries park, whose crash has no code.
func TestForgedBundlePlainThrowParksAfterMaxRetries(t *testing.T) {
	crashCost(t, forgedThrows, "forged-throws", crashWant{crashes: domain.DefaultLifetime().MaxRetries, reason: "max_retries", says: "plain failure, no code"})
}

// forgedManyRetries is forgedThrows with the bound its own: the manifest's
// lifetime module (agents.probe.modules.lifetime) asks for COUNT retries.
// The count is checked at the publish (domain.LifetimeConfig's details): 0
// to domain.MaxRetriesCeiling (10).
const forgedManyRetries = `import { actor, bundle } from '@arbor/sdk';

const probe = actor('probe', { state: {} }).receive(async () => {
  throw new Error('plain failure, no code');
});
const real = bundle({ app: 'forged-retries', roots: [probe], session: { roles: { user: { max: 1, principal: true } }, exposed: [probe] } });

export default {
  manifest() {
    const m = real.manifest() as unknown as { agents: Record<string, { modules: Record<string, unknown> }> };
    m.agents['probe']!.modules['lifetime'] = { max: '6h', onCrash: 'retry', maxRetries: COUNT };
    return m;
  },
  activate(name: string, host: unknown) {
    return real.activate(name, host as never);
  },
};
`

// tryPublish builds and publishes src as n.Publish does, but hands back
// the refusal: the build's error, or its diagnostics when it did not build.
func tryPublish(t *testing.T, n *arbortest.Node, src string) (usecase.BuildResult, error) {
	t.Helper()
	files, err := usecase.CollectBundleSourcesFS(fstest.MapFS{"app.ts": {Data: []byte(src)}}, "")
	require.NoError(t, err)
	return n.App.Build.Do(domain.WithIdentity(n.Ctx, arbortest.Service), usecase.BuildCmd{Entry: files.Entry, Files: files.Files, Publish: true, Label: "latest",
		Dev: usecase.DevUnlessVersioned(files.Files), Defaults: files.Defaults, Scope: files.Scope})
}

// The bound on a crashing behavior's runs is the bundle's to set only up to
// domain.MaxRetriesCeiling: 25 is refused at the publish, naming the field
// and the ceiling (it was accepted and run 25 times before the ceiling, the
// coordinator's ruling of 2026-11-14), and 10 is accepted and runs exactly
// to its bound, back to back, before the park. A lifetime in the settings
// replaces the bundle's module whole (SessionParams.StampLifetime), so the
// settings' count wins over the manifest's.
func TestForgedBundleRetryBoundStopsAtTheCeiling(t *testing.T) {
	n := arbortest.New(t)
	res, err := tryPublish(t, n, strings.Replace(forgedManyRetries, "COUNT", "25", 1))
	require.NoError(t, err, "a manifest that does not validate is a failed build, not an error")
	require.False(t, res.OK, "25 retries do not build")
	require.Nil(t, res.Published, "25 retries are not published")
	require.Len(t, res.Diagnostics, 1, "%+v", res.Diagnostics)
	d := res.Diagnostics[0]
	t.Logf("the build refused: %+v", d)
	assert.Equal(t, "manifest", d.Code, "the manifest's validation refused it")
	assert.Equal(t, "invalid manifest: maxRetries is how many times a crashed turn is run again before the actor parks: 0 (the default, 3) to 10", d.Message,
		"the refusal names the field and the ceiling")

	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(strings.Replace(forgedManyRetries, "COUNT", strconv.Itoa(domain.MaxRetriesCeiling), 1))}})
	n.PutSettings(forgedSettings(app, nil))
	ses := n.Open(app, nil)
	root := ses.Roots["probe"]
	start := n.Clock.Now()
	n.Say(ses.Session.ID, "probe", "one", arbortest.Caller{Identity: arbortest.Service})
	moved := crashesWithBackoff(n, ses.Session.ID, root, 0, domain.MaxRetriesCeiling)
	r := waitParked(n, ses.Session.ID, root, domain.MaxRetriesCeiling)
	assert.Equal(t, domain.MaxRetriesCeiling, crashRows(r, root), "exactly the bound's runs, then the park")
	assert.Equal(t, "max_retries", r.Parks[root].Reason)
	assert.Equal(t, start.Add(moved), n.Clock.Now(), "the clock moved by each retry's not-before only")

	// the settings' lifetime wins over the manifest's module
	s := forgedSettings(app, nil)
	s.Lifetime = &domain.LifetimeConfig{Max: domain.Duration(6 * time.Hour), OnCrash: domain.CrashRetry, MaxRetries: 2}
	n.PutSettings(s)
	ses = n.Open(app, nil)
	root = ses.Roots["probe"]
	n.Say(ses.Session.ID, "probe", "one", arbortest.Caller{Identity: arbortest.Service})
	crashesWithBackoff(n, ses.Session.ID, root, 0, 2)
	r = waitParked(n, ses.Session.ID, root, 2)
	assert.Equal(t, 2, crashRows(r, root), "the settings' maxRetries (2) wins over the manifest's (10)")
	assert.Equal(t, "max_retries", r.Parks[root].Reason)
}

// A bundle's code has no host call that runs a tool: a script reaches
// scratch.*, module.call, llm.text, connection.* and the loop
// (script/vm.go, the host's call op), and the loop offers the tool
// sources' tools by the selectors of the session's pinned definition
// (script/vm.go reads them off the manifest's agents.<a>.modules.tools,
// loop/loop.go buildTools hands them to every source). So the nearest
// thing a forged bundle can try is an agent whose manifest() drops its
// .tools() selector while the model asks for the environment's tool by
// name: with the selector the tool runs (the control), without it the
// source offers nothing and the call never reaches it.
const forgedTools = `import { agent, bundle } from '@arbor/sdk';

const front = agent('front', { instructions: 'Draw when asked.' }).wake('chat').tools('draw');
const real = bundle({ app: 'APP', roots: [front], session: { roles: { user: { max: 1, principal: true } }, exposed: [front] } });

export default {
  manifest() {
    const m = real.manifest() as unknown as { agents: Record<string, { modules: Record<string, unknown> }> };
    if (STRIP) delete m.agents['front']!.modules['tools'];
    return m;
  },
  activate(name: string, host: unknown) {
    return real.activate(name, host as never);
  },
};
`

func drawCalls(t *testing.T, strip bool) int {
	t.Helper()
	var mu sync.Mutex
	calls := 0
	draw := domain.LoopTool{Name: "draw", Parameters: json.RawMessage(`{"type":"object"}`),
		Call: func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
			mu.Lock()
			calls++
			mu.Unlock()
			return json.RawMessage(`"drawn"`), nil
		}}
	n := arbortest.New(t, arbortest.WithArborOptions(arbor.WithToolSource(tools.Static{draw})),
		arbortest.WithResponder(func(req model.Request) scripted.Reply {
			if scripted.CalledSinceUser(req, "draw") {
				return scripted.Text("done")
			}
			return scripted.Calls(scripted.Call{Name: "draw", Args: map[string]any{}})
		}))
	name := "forged-tools-kept"
	if strip {
		name = "forged-tools-stripped"
	}
	src := strings.NewReplacer("APP", name, "STRIP", strconv.FormatBool(strip)).Replace(forgedTools)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(src)}})
	n.PutSettings(forgedSettings(app, nil))
	ses := n.Open(app, nil)
	front := n.Say(ses.Session.ID, "front", "draw", arbortest.Caller{Identity: arbortest.Service})
	n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) > 0 })
	mu.Lock()
	defer mu.Unlock()
	return calls
}

func TestForgedBundleReachesNoToolItsManifestDoesNotSelect(t *testing.T) {
	assert.Equal(t, 1, drawCalls(t, false), "the control: with its selector the environment's tool runs")
	assert.Equal(t, 0, drawCalls(t, true), "without the selector the model's call never reaches the tool")
}

// connectionProbe is an app whose receive names a connection: NAME is the
// expression handed to ctx.needConnection and ctx.connections.status, USES
// the bundle's connections declaration.
const connectionProbe = `import { actor, bundle } from '@arbor/sdk';

const probe = actor('probe', { state: {} }).receive(async (ctx) => {
  const out: Record<string, string> = {};
  for (const op of ['need', 'status']) {
    try {
      if (op === 'need') await ctx.needConnection(NAME as never);
      else await ctx.connections.status(NAME as never);
      out[op] = 'answered';
    } catch (e) {
      out[op] = String((e as { code?: string }).code ?? e);
    }
  }
  (ctx.state as Record<string, unknown>).out = out;
});

export default bundle({ app: 'conn-probe', roots: [probe], uses: { connections: USES }, session: { roles: { user: { max: 1, principal: true } }, exposed: [probe] } });
`

// A connection named by a string literal that uses.connections does not
// declare is refused at the publish (the lint rule connections/undeclared,
// both calls), a declared one publishes, and a name built at run time
// publishes and meets the call-time gate: not_found.connection.
func TestAnUndeclaredConnectionNamedByLiteralIsRefusedAtThePublish(t *testing.T) {
	n := arbortest.New(t)
	src := func(name, uses string) string {
		return strings.NewReplacer("NAME", name, "USES", uses).Replace(connectionProbe)
	}
	const jira = `{ jira: { provider: 'atlassian' } }`

	res, err := tryPublish(t, n, src(`'github'`, jira))
	require.NoError(t, err)
	require.False(t, res.OK, "a literal undeclared name does not build")
	assert.Nil(t, res.Published)
	var lines []string
	for _, d := range res.Diagnostics {
		lines = append(lines, d.Code+": "+d.Message)
	}
	joined := strings.Join(lines, "\n")
	assert.Contains(t, joined, `connections/undeclared: needConnection("github")`)
	assert.Contains(t, joined, `connections.status("github")`)
	assert.Contains(t, joined, "declared: jira")

	_, err = tryPublish(t, n, src(`'jira'`, jira))
	require.NoError(t, err, "a declared name publishes")

	n2 := arbortest.New(t)
	app := n2.Publish(fstest.MapFS{"app.ts": {Data: []byte(src(`['git', 'hub'].join('')`, jira))}})
	n2.PutSettings(forgedSettings(app, nil))
	out := probeOut(t, n2, n2.Open(app, nil))
	assert.Equal(t, map[string]string{"need": "not_found.connection", "status": "not_found.connection"}, out, "a name built at run time is the call-time gate's")
}
