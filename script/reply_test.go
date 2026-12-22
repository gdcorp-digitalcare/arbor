package script_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script"
	"github.com/loaapp/arbor/script/build"
	"github.com/loaapp/arbor/script/build/buildtest"
	"github.com/loaapp/arbor/store/memory"
)

// A typed final reply through the real SDK: the build records the
// declaration, the host hands it to the loop, and the one enforcement
// point is the emit: no final reply leaves a typed agent without a value
// that passes its schema, whoever wrote it.

const replyApp = `import { agent, bundle } from '@arbor/sdk';

const triage = { type: 'object', properties: { category: { enum: ['billing', 'bug', 'other'] }, urgency: { type: 'integer' } }, required: ['category', 'urgency'] };

const desk = agent('desk', { instructions: 'Triage.' }).reply(triage, { retries: 1 }).hooks({
  beforeTurn: (ctx) => {
    const text = ctx.messages[0]?.payload?.text ?? '';
    if (text === 'answer') return ctx.answer({ category: 'other', urgency: 1 });
    if (text === 'answer badly') return ctx.answer({ category: 'refund', urgency: 1 });
    if (text === 'emit text') ctx.emit('reply', { text: 'just words' });
  },
  afterTurn: (ctx, result) => {
    if (ctx.messages[0]?.payload?.text === 'raise') result.value = { ...result.value, urgency: 3 };
    if (ctx.messages[0]?.payload?.text === 'break') result.value = { ...result.value, category: 'refund' };
  },
});

const helper = agent('helper', { instructions: 'Classify.' }).reply(triage);
const lead = agent('lead', { instructions: 'Lead.' }).subagents(helper);

export default bundle({ app: 'desk', roots: [desk, lead], session: { exposed: [desk, lead] } });
`

type deltaSink struct{ texts []string }

func (d *deltaSink) Delta(_ context.Context, text string)              { d.texts = append(d.texts, text) }
func (d *deltaSink) ToolProgress(context.Context, domain.ToolProgress) {}

func buildReplyApp(t *testing.T, loop *fakeLoop) (*script.App, domain.Manifest) {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.ts"), []byte(replyApp), 0o644))
	sdk := buildtest.SDK(t)
	loader, err := script.NewLoader(script.Options{Clock: memory.NewClock(t0), IDs: memory.NewIDGen("id"), Loop: loop})
	require.NoError(t, err)
	res, err := build.Build(context.Background(), loader, build.Options{Dir: dir, SDK: sdk})
	require.NoError(t, err)
	app, err := loader.LoadCode(context.Background(), domain.Code{App: "desk", Manifest: res.Manifest, Artifact: res.Bundle})
	require.NoError(t, err)
	m, err := domain.ParseManifest(res.Manifest)
	require.NoError(t, err)
	return app, m
}

func replyTurn(t *testing.T, app *script.App, def, parent, text string, deltas *deltaSink) (domain.Step, error) {
	t.Helper()
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "desk", Release: "1.0.0"}, Status: domain.SessionRunning}
	row := domain.Agent{ID: def + "-1", SessionID: "s1", ParentID: parent, DefinitionURN: "desk:" + def + ":1", Status: domain.AgentRunning, State: json.RawMessage(`{}`), Epoch: 2}
	tc := domain.Activation{Session: ses, Agent: row, Batch: []domain.Message{msg(1, domain.KindUserMsg, `{"text":"`+text+`"}`)}}
	if deltas != nil {
		tc.Deltas = deltas
	}
	turn, err := app.Receive(context.Background(), tc)
	require.NoError(t, err)
	return turn.Step(context.Background(), nil)
}

func replyBodies(st domain.Step) []string {
	var out []string
	for _, s := range st.Send {
		if s.Type == "reply" || s.To == domain.ToOutside && s.Type == "reply" {
			out = append(out, string(s.Body))
		}
	}
	return out
}

func reportBodies(st domain.Step) []string {
	var out []string
	for _, s := range st.Send {
		if s.Type == string(domain.KindChildReport) {
			out = append(out, string(s.Body))
		}
	}
	return out
}

const good = `{"category":"bug","urgency":2}`

func TestTypedReplyReachesTheLoopAndLeavesAsTextAndValue(t *testing.T) {
	loop := &fakeLoop{result: script.LoopResult{Reply: good, ReplyValue: json.RawMessage(good)}}
	app, m := buildReplyApp(t, loop)
	require.NotNil(t, m.Agents["desk"].Reply)
	assert.Equal(t, 1, m.Agents["desk"].Reply.RetriesOrDefault())

	d := &deltaSink{}
	st, err := replyTurn(t, app, "desk", "", "it crashed", d)
	require.NoError(t, err)
	require.NotNil(t, loop.req.Reply, "the declaration reaches the loop")
	assert.JSONEq(t, string(m.Agents["desk"].Reply.Schema), string(loop.req.Reply.Schema))
	bodies := replyBodies(st)
	require.Len(t, bodies, 1)
	assert.JSONEq(t, `{"text":`+jsonString(good)+`,"value":`+good+`}`, bodies[0])
	assert.Empty(t, d.texts, "a typed reply is never a delta: the client gets it whole with the step")
}

func TestAfterTurnReplacesTheValueAndBreakingItFailsTheEmit(t *testing.T) {
	loop := &fakeLoop{result: script.LoopResult{Reply: good, ReplyValue: json.RawMessage(good)}}
	app, _ := buildReplyApp(t, loop)
	st, err := replyTurn(t, app, "desk", "", "raise", nil)
	require.NoError(t, err)
	assert.JSONEq(t, `{"text":"{\"category\":\"bug\",\"urgency\":3}","value":{"category":"bug","urgency":3}}`, replyBodies(st)[0])

	_, err = replyTurn(t, app, "desk", "", "break", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "category must be one of")
}

func TestHooksAnswerATypedAgentWithAValueThatPasses(t *testing.T) {
	loop := &fakeLoop{result: script.LoopResult{Reply: good, ReplyValue: json.RawMessage(good)}}
	app, _ := buildReplyApp(t, loop)
	st, err := replyTurn(t, app, "desk", "", "answer", nil)
	require.NoError(t, err)
	assert.Equal(t, 0, loop.calls, "answered: no loop")
	assert.JSONEq(t, `{"text":"{\"category\":\"other\",\"urgency\":1}","value":{"category":"other","urgency":1}}`, replyBodies(st)[0])

	_, err = replyTurn(t, app, "desk", "", "answer badly", nil)
	require.Error(t, err, "a hook's value is held to the schema too")
	assert.Contains(t, err.Error(), "category must be one of")

	_, err = replyTurn(t, app, "desk", "", "emit text", nil)
	require.Error(t, err, "a typed agent's reply without a value is refused")
	assert.Contains(t, err.Error(), "value")
}

func TestATypedChildsReportCarriesTheValue(t *testing.T) {
	loop := &fakeLoop{result: script.LoopResult{Reply: good, ReplyValue: json.RawMessage(good)}}
	app, _ := buildReplyApp(t, loop)
	st, err := replyTurn(t, app, "helper", "lead-1", "classify this", nil)
	require.NoError(t, err)
	reports := reportBodies(st)
	require.Len(t, reports, 1)
	assert.JSONEq(t, `{"text":`+jsonString(good)+`,"value":`+good+`}`, reports[0])
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
