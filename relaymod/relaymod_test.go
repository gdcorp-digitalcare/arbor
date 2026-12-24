package relaymod_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/relaymod"
	"github.com/loaapp/arbor/script"
	"github.com/loaapp/arbor/script/build"
	"github.com/loaapp/arbor/script/build/buildtest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

var t0 = time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

const parentApp = `import { actor, bundle } from '@arbor/sdk';
import { relay } from 'arbor:relay';

const foreman = actor('foreman', {
  state: { got: null as unknown, err: null as unknown },
  async receive(ctx, batch) {
    for (const m of batch) {
      if (m.type !== 'user_msg') continue;
      try {
        const b = m.body as { do: string; arg: any };
        ctx.state.got = b.do === 'hold' ? await relay.hold(b.arg) : await relay.answer(b.arg);
      } catch (e) {
        const x = e as { code?: string; reason?: string };
        ctx.state.err = { code: x.code ?? null, reason: x.reason ?? String(e) };
      }
    }
  },
});

export default bundle({ app: 'relayed', roots: [foreman], session: { exposed: [foreman] } });
`

// fakeAnswerer records what the module hands the use case, and answers err.
type fakeAnswerer struct {
	mu    sync.Mutex
	in    []usecase.ChildHoldAnswer
	holds []usecase.ChildHoldRef
	err   error
}

func (f *fakeAnswerer) Do(_ context.Context, in usecase.ChildHoldAnswer) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.in = append(f.in, in)
	return f.err
}

func (f *fakeAnswerer) Hold(_ context.Context, ref usecase.ChildHoldRef) (usecase.ChildHoldView, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.holds = append(f.holds, ref)
	return usecase.ChildHoldView{CallID: ref.CallID, Tool: "ws_push", Prompt: "push b1", Arguments: json.RawMessage(`{"branch":"b1"}`)}, f.err
}

func (f *fakeAnswerer) calls() []usecase.ChildHoldAnswer {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]usecase.ChildHoldAnswer(nil), f.in...)
}

type fixture struct {
	t   *testing.T
	ans *fakeAnswerer
	app *script.App
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, ans: &fakeAnswerer{}}
	mods := script.NewModules()
	require.NoError(t, mods.Register(relaymod.Name, relaymod.New(relaymod.Config{Answer: f.ans}).Build))
	loader, err := script.NewLoader(script.Options{Clock: memory.NewClock(t0), IDs: memory.NewIDGen("id"), Modules: mods})
	require.NoError(t, err)
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.ts"), []byte(parentApp), 0o644))
	res, err := build.Build(context.Background(), loader, build.Options{Dir: dir, SDK: buildtest.SDK(t)})
	require.NoError(t, err, "%v", res.Diagnostics)
	f.app, err = loader.LoadCode(context.Background(), domain.Code{App: "relayed", Manifest: res.Manifest, Artifact: res.Bundle, SourceMap: res.SourceMap})
	require.NoError(t, err)
	assert.Contains(t, f.app.Manifest.Imports, relaymod.Name)
	return f
}

func session() domain.Session {
	params, _ := json.Marshal(domain.SessionParams{Imports: []string{relaymod.Name}})
	return domain.Session{ID: "s1", Definition: domain.Definition{App: "relayed", Release: "1.0.0", Params: params}, Status: domain.SessionRunning}
}

func foreman() domain.Agent {
	return domain.Agent{ID: "foreman-1", SessionID: "s1", DefinitionURN: "relayed:foreman:1", Status: domain.AgentRunning,
		State: json.RawMessage(`{"got":null,"err":null}`), Epoch: 1}
}

func say(arg any) domain.Message { return sayDo("answer", arg) }

func sayDo(what string, arg any) domain.Message {
	body, _ := json.Marshal(map[string]any{"do": what, "arg": arg})
	return domain.Message{Seq: 1, ID: "m1", SessionID: "s1", Kind: domain.KindUserMsg, Payload: body, DeliverAt: t0, CreatedAt: t0}
}

type turn struct {
	out         domain.Step
	checkpoints []domain.Step
}

func (f *fixture) run(batch domain.Message) turn {
	f.t.Helper()
	return f.runWith(domain.Activation{Session: session(), Agent: foreman(), Batch: []domain.Message{batch}})
}

func (f *fixture) runWith(tc domain.Activation) turn {
	f.t.Helper()
	var tr turn
	var mu sync.Mutex
	tc.Checkpoint = func(_ context.Context, s domain.Step, _ ...domain.CheckpointOpts) error {
		mu.Lock()
		defer mu.Unlock()
		tr.checkpoints = append(tr.checkpoints, s)
		return nil
	}
	tt, err := f.app.Receive(context.Background(), tc)
	require.NoError(f.t, err)
	tr.out, err = tt.Step(context.Background(), nil)
	require.NoError(f.t, err)
	return tr
}

type state struct {
	Got json.RawMessage `json:"got"`
	Err *struct {
		Code   string `json:"code"`
		Reason string `json:"reason"`
	} `json:"err"`
}

func stateOf(t *testing.T, out domain.Step) state {
	t.Helper()
	var s state
	require.NoError(t, json.Unmarshal(out.State, &s), "%s", out.State)
	return s
}

// The answerer and the session are the activation's: the actor whose code makes the call, in its own
// session. The call is a recorded host call.
func TestTheAnswererIsTheActivationsActor(t *testing.T) {
	f := newFixture(t)
	tr := f.run(say(map[string]any{"child": "kid-1", "callId": "c1", "approved": true, "note": "ship it", "decision": "m-7"}))
	s := stateOf(t, tr.out)
	require.Nil(t, s.Err, "%s", tr.out.State)
	assert.JSONEq(t, `{"answered":true}`, string(s.Got))
	assert.Equal(t, []usecase.ChildHoldAnswer{{Session: "s1", Parent: "foreman-1", Child: "kid-1", CallID: "c1", Approved: true, Note: "ship it", Decision: "m-7", Batch: []string{"m1"}}}, f.ans.calls())

	require.Len(t, tr.checkpoints, 1)
	var es []map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(tr.checkpoints[0].Recorded, &es))
	require.Len(t, es, 1)
	assert.JSONEq(t, `"host"`, string(es[0]["role"]))
	assert.JSONEq(t, `"arbor:relay"`, string(es[0]["module"]))
	assert.Equal(t, int64(1), tr.checkpoints[0].Meter.Get(domain.CounterRelayCalls))
}

// An argument naming another parent, or another session, is refused before anything runs: the answerer
// is not the call's to name.
func TestAnArgumentNamingAnotherParentOrSessionIsRefused(t *testing.T) {
	for name, arg := range map[string]map[string]any{
		"a parent":       {"child": "kid-1", "callId": "c1", "approved": true, "parent": "someone-else"},
		"a session":      {"child": "kid-1", "callId": "c1", "approved": true, "session": "s-elsewhere"},
		"no child":       {"callId": "c1", "approved": true},
		"no call":        {"child": "kid-1", "approved": true},
		"no decision":    {"child": "kid-1", "callId": "c1"},
		"a bad decision": {"child": "kid-1", "callId": "c1", "approved": "yes"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			tr := f.run(say(arg))
			s := stateOf(t, tr.out)
			require.NotNil(t, s.Err, "%s", tr.out.State)
			assert.Contains(t, s.Err.Code, "req.invalid")
			assert.Empty(t, f.ans.calls())
			assert.Empty(t, tr.checkpoints, "a refusal records nothing")
		})
	}
}

// The parent reads the call it is asked about through a recorded read, with the answerer and the session
// from the activation.
func TestTheParentReadsTheHoldThroughARecordedRead(t *testing.T) {
	f := newFixture(t)
	tr := f.run(sayDo("hold", map[string]any{"child": "kid-1", "callId": "c1"}))
	s := stateOf(t, tr.out)
	require.Nil(t, s.Err, "%s", tr.out.State)
	assert.JSONEq(t, `{"call_id":"c1","tool":"ws_push","prompt":"push b1","arguments":{"branch":"b1"},"expires_at":"0001-01-01T00:00:00Z"}`, string(s.Got))
	f.ans.mu.Lock()
	assert.Equal(t, []usecase.ChildHoldRef{{Session: "s1", Parent: "foreman-1", Child: "kid-1", CallID: "c1"}}, f.ans.holds)
	f.ans.mu.Unlock()
	require.Len(t, tr.checkpoints, 1, "a read is recorded too")
}

// The use case's refusal is the script's error, recorded; the same call made again in a resumed turn
// answers from the record and does not call the use case again.
func TestARefusalIsThrownAndReplayed(t *testing.T) {
	f := newFixture(t)
	f.ans.err = domain.Forbidden("actor \"kid-1\" is not a child of \"foreman-1\"")
	arg := map[string]any{"child": "kid-1", "callId": "c1", "approved": true}
	tr := f.run(say(arg))
	s := stateOf(t, tr.out)
	require.NotNil(t, s.Err)
	assert.Equal(t, "auth.forbidden", s.Err.Code)
	require.Len(t, f.ans.calls(), 1)
	require.Len(t, tr.checkpoints, 1)

	// the turn resumed after a crash: the unfinished turn's ledger is handed back
	m := say(arg)
	ledger := &sliceLedger{entries: []domain.ActorEntry{
		{Index: 1, Kind: domain.ActorReceived, Entry: "processed", Type: string(domain.KindUserMsg), Seq: 1, Body: m.Payload, At: t0, Epoch: 1, Step: 1},
		{Index: 2, Kind: domain.ActorRecorded, Entry: domain.EntryStep, Type: domain.EntryStep, Body: tr.checkpoints[0].Recorded, At: t0, Epoch: 1, Step: 1},
	}}
	f.ans.err = nil
	again := foreman()
	again.Epoch = 2
	tr2 := f.runWith(domain.Activation{Session: session(), Agent: again, Ledger: ledger})
	s2 := stateOf(t, tr2.out)
	require.NotNil(t, s2.Err, "the recorded refusal is thrown again: %s", tr2.out.State)
	assert.Equal(t, "auth.forbidden", s2.Err.Code)
	assert.Len(t, f.ans.calls(), 1, "the use case is not called again")
	assert.Empty(t, tr2.checkpoints, "nothing new is committed")
}

// sliceLedger is a LedgerReader over a slice, oldest first.
type sliceLedger struct{ entries []domain.ActorEntry }

func (l *sliceLedger) Head(context.Context) (int64, error) {
	if len(l.entries) == 0 {
		return 0, nil
	}
	return l.entries[len(l.entries)-1].Index, nil
}

func (l *sliceLedger) From(_ context.Context, index int64) domain.LedgerIterator {
	var out []domain.ActorEntry
	for _, e := range l.entries {
		if e.Index >= index {
			out = append(out, e)
		}
	}
	return &sliceIter{es: out}
}

func (l *sliceLedger) Back(_ context.Context, from int64) domain.LedgerIterator {
	var out []domain.ActorEntry
	for i := len(l.entries) - 1; i >= 0; i-- {
		if from <= 0 || l.entries[i].Index <= from {
			out = append(out, l.entries[i])
		}
	}
	return &sliceIter{es: out}
}

type sliceIter struct{ es []domain.ActorEntry }

func (it *sliceIter) Next(context.Context) (domain.ActorEntry, bool, error) {
	if len(it.es) == 0 {
		return domain.ActorEntry{}, false, nil
	}
	e := it.es[0]
	it.es = it.es[1:]
	return e, true, nil
}
