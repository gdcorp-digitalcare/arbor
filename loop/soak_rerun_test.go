package loop_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/tools"
)

// Found by the soak rerun (2026-10-02): the second fold of a session
// recorded `from_epoch: 20, through_epoch: 19`, keyed its span
// "span:e20-e19" and described it as "transcript of turns 20–19" in the
// working-memory index. compact takes from and through as the first and
// last covered item's epoch, but the covered items start with the old
// summary, which settleHistory stamps with the epoch of the activation that
// folded (20), ahead of the items that fold kept (epochs 14–19). The span
// the second summary stands for starts where the first one's did: it
// covers the old summary. (Here the cut reaches past the summary's own
// epoch, so from <= through holds by luck; the soak's cut ended inside the
// kept items, which inverted it. The root cause, from = the summary's
// stamp, shows either way.)
func TestSoakRerunTheNextFoldsSpanStartsWhereTheOldSummarysDid(t *testing.T) {
	arts := memory.NewArtifactStore()
	h := newHarness(t, func(c *loop.Config) { c.Window = 4; c.Artifacts = arts })
	h.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"compact_after":4}`)
	for i := 1; i <= 5; i++ {
		h.commit(turnRow(i), true)
	}
	h.gw.plan = []reply{{text: "first summary"}, {text: "a6"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(9, domain.KindUserMsg, `{"text":"q6"}`)})))
	first := h.lastCompaction()
	require.NotNil(t, first)
	h.commitCheckpoints()
	h.commit(turnRow(7), true)
	h.commit(turnRow(8), true)

	h.gw.plan = []reply{{text: "second summary"}, {text: "a9"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(10, domain.KindUserMsg, `{"text":"q9"}`)})))
	second := h.lastCompaction()
	require.NotNil(t, second)
	require.NotSame(t, first, second)

	assert.LessOrEqual(t, second.FromEpoch, second.ThroughEpoch, "a span runs forward")
	assert.Equal(t, first.FromEpoch, second.FromEpoch, "the new summary covers the old one, so its span starts where the old one's did")
	assert.Equal(t, fmt.Sprintf("span:e%d-e%d", second.FromEpoch, second.ThroughEpoch), second.Key)
}

// Found by the soak rerun (2026-10-02): 15 minutes after the fan-out the
// sweeper closed the 16 idle researchers (lifetime.idle, reason idle), and
// each `child_event {event: closed}` woke the front and ran the model on a
// batch that was nothing but that event: five unprompted customer-facing
// replies in 70 s (re-answering the last question, one repeating a
// hallucinated PIN hint), about $0.011. A child that already reported and
// was then closed has nothing for the model to hear; like a stale join
// wake, a batch of only such events ends the turn without a model call (the
// durable reported entry is still dropped, TestClosedChildEventDropsThe…).
func TestSoakRerunAnIdleCloseOfAReportedChildDoesNotRunTheModel(t *testing.T) {
	rows := agentList{{ID: "c1", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Status: domain.AgentClosed}}
	h := newHarness(t, func(c *loop.Config) { c.Agents = rows })
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher"}]}`)
	h.agent.State = reportedState("c1")
	payload, err := json.Marshal(domain.ChildEvent{Child: "c1", Template: "care:researcher:1", Event: domain.ChildEventClosed, Status: string(domain.AgentClosed)})
	require.NoError(t, err)
	closed := domain.Message{ID: "e", SessionID: "s1", ToAgent: "a1", FromAgent: "c1", Kind: domain.KindChildEvent, Seq: 9, Payload: payload}
	h.gw.plan = []reply{{text: "You need your site live by November 10."}}

	res := h.run(h.request(h.turn([]domain.Message{closed})))
	assert.Equal(t, 0, res.Calls, "nothing new for the model: the child had reported")
	assert.Empty(t, res.Reply, "no unprompted reply to the customer")
}

// Found by the soak rerun (2026-10-02): the care app's
// `.tools('dns.*', 'billing.lookup')` resolved to no tool on this node and
// nothing said so, so the front told the customer it "cannot look up DNS".
// A selector nothing matches is not an error (tools.Source), so the
// operator's only signal is a ledger audit row and a log line; the model is
// never told, since an unresolved selector is node config, not the
// bundle's business.
func TestSoakRerunAnUnresolvedToolSelectorIsAuditedAndWarned(t *testing.T) {
	var logs bytes.Buffer
	h := newHarness(t, func(c *loop.Config) {
		c.Sources = []loop.ToolSource{tools.Static{{Name: "billing.lookup", Parameters: json.RawMessage(`{"type":"object"}`),
			Annotations: domain.ToolAnnotations{ReadOnly: true},
			Call: func(_ context.Context, _ domain.ToolCall, _ json.RawMessage) (json.RawMessage, error) {
				return json.RawMessage(`{}`), nil
			}}}}
		c.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	})
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"hi"}`)}))
	req.ToolSelectors = []string{"dns.*", "billing.lookup"}
	h.gw.plan = []reply{{text: "ok"}}

	res := h.run(req)

	var audited string
	for _, a := range res.Audit {
		if bytes.Contains(a, []byte("tools.unresolved")) {
			audited = string(a)
		}
	}
	require.NotEmpty(t, audited, "an audit row for the unresolved selector: %v", res.Audit)
	assert.Contains(t, audited, `"dns.*"`)
	assert.NotContains(t, audited, "billing.lookup", "billing.lookup resolved: it is not unresolved")
	assert.Contains(t, logs.String(), "dns.*", "the operator's log carries the unresolved selector")
}
