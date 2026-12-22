package arbor_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// The run tool (model.md §3.3 "The run tool"): the model answers with a
// program that calls the agent's tools; every call is a step of its own,
// and a resumed turn runs the program again from the top, each call it
// already made handing back its record.

// runApp is an agent with three script tools and the run tool. Each tool
// posts to a service under its call's idempotency key, so the test counts
// what ran; __ANNOT__ is the tools' annotations, __RUN__ the run options,
// __EXTRA__ more of the agent's chain.
const runAppSource = `import { agent, bundle, clientTool, fromPrompt, skill, type ToolDef } from '@arbor/sdk';
import { endpoint } from 'arbor:http';

const svc = endpoint('svc');

const step = (name: string): ToolDef => ({
  name,
  description: 'Step ' + name + ': records n and returns it.',
  params: { type: 'object', properties: { n: { type: 'number' } } },
  output: { type: 'object', properties: { step: { type: 'string' }, n: { type: 'number' }, key: { type: 'string' } } },
  __ANNOT__
  handler: async (args, ctx) => {
    await svc.post('/' + name, { headers: { 'Idempotency-Key': ctx.idempotencyKey ?? 'none' }, json: args });
    return { step: name, n: args.n ?? 0, key: ctx.idempotencyKey };
  },
});

const desk = agent('desk', { instructions: 'You run programs.' }).wake('chat')
  .tool(step('step_a')).tool(step('step_b')).tool(step('step_c'))__EXTRA__
  .run(__RUN__);

export default bundle({
  app: 'runs',
  roots: [desk],
  session: { exposed: [desk] },
  http: { svc: { url: 'https://svc.example/api' } },
});
`

type runAppOpts struct {
	annotations string            // the tools' annotations, e.g. "annotations: { idempotent: true },"
	run         string            // the run options, e.g. "{ maxCalls: 2 }"
	extra       string            // more of the agent's chain, e.g. ".tool(...)"
	files       map[string]string // more of the bundle's files, by path
	settings    func(*domain.AppSettings)
}

func runAppWith(o runAppOpts) string {
	s := strings.Replace(runAppSource, "__ANNOT__", o.annotations, 1)
	s = strings.Replace(s, "__RUN__", o.run, 1)
	return strings.Replace(s, "__EXTRA__", o.extra, 1)
}

// runModel runs the user's message as a program, then answers with what it
// returned.
func runModel(req model.Request) scripted.Reply {
	if scripted.CalledSinceUser(req, domain.RunToolName) {
		return scripted.Text("ran: " + scripted.Last(req).OutputText())
	}
	return scripted.Calls(scripted.Call{Name: domain.RunToolName, Args: map[string]any{"code": scripted.LastUserText(req)}})
}

type runFixture struct {
	n     *arbortest.Node
	coord *memory.CoordinationStore
	tr    *httpTransport
	app   string
	sid   string
	desk  string
}

func newRunFixture(t *testing.T, o runAppOpts, opts ...arbortest.Option) *runFixture {
	t.Helper()
	f := &runFixture{coord: memory.NewCoordinationStore(), tr: &httpTransport{}}
	f.n = arbortest.New(t, append([]arbortest.Option{arbortest.WithResponder(runModel), arbortest.WithArborOptions(
		arbor.WithStores(f.coord, memory.NewEphemeralStore(), memory.NewArtifactStore(), nil),
		arbor.WithHTTPTransport(f.tr),
		arbor.WithHTTPResolver(publicDNS{}),
	)}, opts...)...)
	fsys := fstest.MapFS{"app.ts": {Data: []byte(runAppWith(o))}}
	for p, src := range o.files {
		fsys[p] = &fstest.MapFile{Data: []byte(src)}
	}
	f.app = f.n.Publish(fsys)
	settings := domain.AppSettings{App: f.app,
		Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf([]domain.Audience{domain.AudienceService, domain.AudienceEmployee})},
	}
	if o.settings != nil {
		o.settings(&settings)
	}
	f.n.PutSettings(settings)
	ses := f.n.Open(f.app, nil)
	f.sid, f.desk = ses.Session.ID, ses.Roots["desk"]
	f.n.WaitLedger(f.sid, func(r usecase.ReadLedgerResult) bool { return len(r.Steps) >= 1 })
	return f
}

// say runs code as the desk's program and waits for its reply.
func (f *runFixture) say(t *testing.T, code string) string {
	t.Helper()
	f.n.Say(f.sid, "desk", code, arbortest.ServiceCaller)
	r := f.n.WaitLedger(f.sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, f.desk)) == 1 })
	return arbortest.Replies(r, f.desk)[0]
}

// paths is the path of every request the service got, in order.
func (f *runFixture) paths() []string {
	var out []string
	for _, r := range f.tr.requests() {
		out = append(out, strings.TrimPrefix(r.URL.Path, "/api"))
	}
	return out
}

// keys is the Idempotency-Key of every request the service got.
func (f *runFixture) keys() []string {
	var out []string
	for _, r := range f.tr.requests() {
		out = append(out, r.Header.Get("Idempotency-Key"))
	}
	return out
}

// runEntry is a program's step entry as the test reads it.
type runEntry struct {
	Role, Run, ID, Kind, Phase, Name string
	Output                           *string
	Error                            *struct{ Code, Reason string }
	Value                            json.RawMessage
}

// journal is the desk's journaled items and program entries, in order.
func (f *runFixture) journal() (items []domain.Item, entries []runEntry) {
	for _, st := range f.n.Ledger(f.sid).Steps {
		if st.AgentID != f.desk {
			continue
		}
		var raws []json.RawMessage
		_ = json.Unmarshal(st.Entries, &raws)
		for _, raw := range raws {
			var e runEntry
			if json.Unmarshal(raw, &e) == nil && e.Role == "run" {
				entries = append(entries, e)
				continue
			}
			var it domain.Item
			if json.Unmarshal(raw, &it) == nil && it.Check() == nil {
				items = append(items, it)
			}
		}
	}
	return items, entries
}

func doneCalls(entries []runEntry) []runEntry {
	var out []runEntry
	for _, e := range entries {
		if e.Kind == "call" && e.Phase == "done" {
			out = append(out, e)
		}
	}
	return out
}

const threeSteps = `const a = await tools.step_a({ n: 1 });
const b = await tools.step_b({ n: a.n + 1 });
const c = await tools.step_c({ n: b.n + 1 });
return [a.n, b.n, c.n];`

// Test 1: a program that calls three tools returns its value; the journal
// holds one run call, its result and three inner entries; the model's next
// request holds the run call and its result, never the inner calls.
func TestRunAProgramCallsThreeToolsAndReturnsItsValue(t *testing.T) {
	f := newRunFixture(t, runAppOpts{})
	reply := f.say(t, threeSteps)
	assert.Equal(t, `ran: {"result":[1,2,3]}`, reply)
	assert.Equal(t, []string{"/step_a", "/step_b", "/step_c"}, f.paths())

	items, entries := f.journal()
	var runCalls, runResults int
	for _, it := range items {
		switch {
		case it.Kind() == domain.ItemFunctionCall && it.Name == domain.RunToolName:
			runCalls++
		case it.Kind() == domain.ItemFunctionCallResult && it.Name == domain.RunToolName:
			runResults++
		case it.Kind() == domain.ItemFunctionCall || it.Kind() == domain.ItemFunctionCallResult:
			t.Fatalf("an inner call is a conversation item: %+v", it)
		}
	}
	assert.Equal(t, 1, runCalls)
	assert.Equal(t, 1, runResults)
	done := doneCalls(entries)
	require.Len(t, done, 3, "%+v", entries)
	for i, name := range []string{"step_a", "step_b", "step_c"} {
		assert.Equal(t, name, done[i].Name)
		assert.Contains(t, *done[i].Output, `"step":"`+name+`"`)
	}
	assert.Equal(t, f.keys(), []string{done[0].ID, done[1].ID, done[2].ID}, "each call ran under its entry's id, its idempotency key")

	reqs := f.n.Model.Requests()
	last := reqs[len(reqs)-1]
	for _, it := range last.Items {
		if it.Kind() == domain.ItemFunctionCall || it.Kind() == domain.ItemFunctionCallResult {
			assert.Equal(t, domain.RunToolName, it.Name, "the model reads the run call and its result only")
		}
		assert.NotContains(t, string(mustJSONOf(t, it)), `"step":"step_b"`, "no inner result enters the window")
	}
}

func mustJSONOf(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	return raw
}

// failInner fails the desk's first commit that carries a program entry
// matching both needles: the node died there.
func (f *runFixture) failInner(phase, tool string) {
	failed := false
	f.coord.FailCommitWhen(func(c domain.StepCommit) bool {
		if failed || c.AgentID != f.desk || !bytes.Contains(c.Out.Recorded, []byte(`"phase":"`+phase+`"`)) || !bytes.Contains(c.Out.Recorded, []byte(`"name":"`+tool+`"`)) {
			return false
		}
		failed = true
		return true
	}, errors.New("the node died here"))
}

// Test 2, the test the feature exists for: the node dies between the
// second and the third inner call (the third's begun entry is lost, so it
// never ran). On resume the program runs again from the top: the first two
// calls hand back their records and send nothing, the third runs, and the
// result is the uninterrupted run's.
func TestRunTheNodeDiesBetweenTheSecondAndThirdCall(t *testing.T) {
	f := newRunFixture(t, runAppOpts{})
	f.failInner("begun", "step_c")
	reply := f.say(t, threeSteps)
	assert.Equal(t, `ran: {"result":[1,2,3]}`, reply)
	assert.Equal(t, []string{"/step_a", "/step_b", "/step_c"}, f.paths(), "each call ran once")
	_, entries := f.journal()
	assert.Len(t, doneCalls(entries), 3)
}

// Test 3: two inner calls under Promise.all with the same tool and the same
// arguments are told apart on a resume: each has its own record (its
// occurrence), and neither runs again.
func TestRunTwoIdenticalCallsUnderPromiseAllAreToldApartOnAResume(t *testing.T) {
	f := newRunFixture(t, runAppOpts{})
	f.failInner("begun", "step_b")
	reply := f.say(t, `const [x, y] = await Promise.all([tools.step_a({ n: 7 }), tools.step_a({ n: 7 })]);
const z = await tools.step_b({ n: x.n + y.n });
return [x.key === y.key, z.n];`)
	assert.Equal(t, `ran: {"result":[false,14]}`, reply)
	assert.Equal(t, []string{"/step_a", "/step_a", "/step_b"}, f.paths())
	keys := f.keys()
	assert.NotEqual(t, keys[0], keys[1], "two calls, two keys")
	assert.Len(t, doneCalls(func() []runEntry { _, e := f.journal(); return e }()), 3)
}

// Test 7: the inner call in flight at the crash (its outcome lost) follows
// the resume rule for its own tool.
func TestRunAnInnerCallInFlightAtTheCrash(t *testing.T) {
	t.Run("idempotent runs again under the same key", func(t *testing.T) {
		f := newRunFixture(t, runAppOpts{annotations: "annotations: { idempotent: true },"})
		f.failInner("done", "step_b")
		reply := f.say(t, threeSteps)
		assert.Equal(t, `ran: {"result":[1,2,3]}`, reply)
		assert.Equal(t, []string{"/step_a", "/step_b", "/step_b", "/step_c"}, f.paths())
		keys := f.keys()
		assert.Equal(t, keys[1], keys[2], "the rerun carries the same key")
	})
	t.Run("destructive and idempotent runs again", func(t *testing.T) {
		f := newRunFixture(t, runAppOpts{annotations: "annotations: { destructive: true, idempotent: true },"})
		f.failInner("done", "step_b")
		assert.Equal(t, `ran: {"result":[1,2,3]}`, f.say(t, threeSteps))
		assert.Equal(t, []string{"/step_a", "/step_b", "/step_b", "/step_c"}, f.paths())
		keys := f.keys()
		assert.Equal(t, keys[1], keys[2], "the rerun carries the same key")
	})
	t.Run("destructive, no setting, throws outcome unknown into the program", func(t *testing.T) {
		f := newRunFixture(t, runAppOpts{annotations: "annotations: { destructive: true },"})
		f.failInner("done", "step_b")
		reply := f.say(t, `const a = await tools.step_a({ n: 1 });
let b;
try { b = await tools.step_b({ n: 2 }); } catch (e) { b = { n: -1, code: e.code }; }
return [a.n, b];`)
		assert.Contains(t, reply, `"code":"tool.outcome_unknown"`)
		assert.Equal(t, []string{"/step_a", "/step_b"}, f.paths(), "not run again")
	})
	t.Run("ask holds it, and approved it runs again under the same key", func(t *testing.T) {
		f := newRunFixture(t, runAppOpts{annotations: "annotations: { interrupted: 'ask' },"})
		f.failInner("done", "step_b")
		f.n.Say(f.sid, "desk", threeSteps, arbortest.ServiceCaller)
		held := f.waiting(t)
		assert.Equal(t, "step_b", held.Tool)
		assert.Equal(t, domain.HoldApproval, held.Reason)
		assert.True(t, held.Interrupted)
		assert.Equal(t, []string{"/step_a", "/step_b"}, f.paths(), "not run again before the answer")
		f.answer(t, map[string]any{"call_id": held.CallID, "approved": true})
		r := f.n.WaitLedger(f.sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, f.desk)) == 1 })
		assert.Equal(t, `ran: {"result":[1,2,3]}`, arbortest.Replies(r, f.desk)[0])
		assert.Equal(t, []string{"/step_a", "/step_b", "/step_b", "/step_c"}, f.paths())
		keys := f.keys()
		assert.Equal(t, keys[1], keys[2], "the rerun carries the same key")
		assert.Equal(t, held.CallID, keys[2])
	})
	t.Run("park chosen parks", func(t *testing.T) {
		f := newRunFixture(t, runAppOpts{annotations: "annotations: { destructive: true, interrupted: 'park' },"})
		f.failInner("done", "step_b")
		f.n.Say(f.sid, "desk", threeSteps, arbortest.ServiceCaller)
		f.n.WaitLedger(f.sid, func(r usecase.ReadLedgerResult) bool {
			return arbortest.AgentOf(t, r, f.desk).Status == domain.AgentParked
		})
		assert.Equal(t, []string{"/step_a", "/step_b"}, f.paths(), "never run again")
	})
	t.Run("unannotated throws outcome unknown into the program", func(t *testing.T) {
		f := newRunFixture(t, runAppOpts{})
		f.failInner("done", "step_b")
		reply := f.say(t, `const a = await tools.step_a({ n: 1 });
let b;
try { b = await tools.step_b({ n: 2 }); } catch (e) { b = { n: -1, code: e.code, reason: e.reason }; }
return [a.n, b];`)
		assert.Contains(t, reply, `"code":"tool.outcome_unknown"`)
		assert.Contains(t, reply, "outcome unknown")
		assert.Equal(t, []string{"/step_a", "/step_b"}, f.paths(), "not run again")
		_, entries := f.journal()
		done := doneCalls(entries)
		require.Len(t, done, 2)
		require.NotNil(t, done[1].Error, "recorded, so a second resume takes the same branch")
		assert.Equal(t, domain.CodeRunOutcomeUnknown, done[1].Error.Code)
	})
}
