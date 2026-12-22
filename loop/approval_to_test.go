package loop_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// heldTo is the addressee of the first held call in state.
func heldTo(t *testing.T, state json.RawMessage) *domain.CallAddressee {
	t.Helper()
	hs, ok := domain.HeldOf(state)
	require.True(t, ok, "a call is held")
	return hs.Calls[0].To
}

// Approvals are addressed (tasks 26): the addressee is declared where the
// approval is (the tool, the guardrail rule, the tool's run-time ask), and
// one that names none takes the request's default (LoopRequest.ApprovalTo:
// the operators in an app that declares participants). It is on the held
// call, the call_waiting signal, and the approval's ledger events.
func TestAnApprovalCarriesItsAddressee(t *testing.T) {
	operators := &domain.CallAddressee{Operators: true}
	gm := &domain.CallAddressee{Role: "gm"}
	for name, c := range map[string]struct {
		ann      domain.ToolAnnotations
		params   string
		dflt     *domain.CallAddressee
		dynamic  error
		wantTo   *domain.CallAddressee
		wantJSON string
	}{
		"unaddressed, no default: anyone who may post": {ann: domain.ToolAnnotations{NeedsApproval: true}, wantTo: nil},
		"unaddressed in a participants app":            {ann: domain.ToolAnnotations{NeedsApproval: true}, dflt: operators, wantTo: operators, wantJSON: `{"operators":true}`},
		"the tool names the gm":                        {ann: domain.ToolAnnotations{NeedsApproval: true, ApprovalTo: gm}, dflt: operators, wantTo: gm, wantJSON: `{"role":"gm"}`},
		"the guardrail names the gm": {ann: domain.ToolAnnotations{}, dflt: operators, wantTo: gm, wantJSON: `{"role":"gm"}`,
			params: `{"guardrails":{"front":{"rules":[{"match":"wipe","action":"approve","to":{"role":"gm"}}]}}}`},
		"the guardrail's addressee wins over the tool's": {ann: domain.ToolAnnotations{NeedsApproval: true, ApprovalTo: operators}, wantTo: gm, wantJSON: `{"role":"gm"}`,
			params: `{"guardrails":{"front":{"rules":[{"match":"wipe","action":"approve","to":{"role":"gm"}}]}}}`},
		"the tool asks the gm at run time":       {dynamic: domain.ApprovalFrom(domain.CallAddressee{Role: "gm"}, "show the map?"), dflt: operators, wantTo: gm, wantJSON: `{"role":"gm"}`},
		"the tool asks at run time, unaddressed": {dynamic: &domain.Hold{Reason: domain.HoldApproval, Prompt: "ok?"}, dflt: operators, wantTo: operators, wantJSON: `{"operators":true}`},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			if c.params != "" {
				h.ses.Params = json.RawMessage(c.params)
			}
			tool := domain.LoopTool{Name: "wipe", Annotations: c.ann, Parameters: json.RawMessage(`{"type":"object"}`),
				Call: func(_ context.Context, call domain.ToolCall, _ json.RawMessage) (json.RawMessage, error) {
					if ok, _, _ := call.Approved(); c.dynamic != nil && !ok {
						return nil, c.dynamic
					}
					return json.RawMessage(`{"wiped":true}`), nil
				}}
			h.gw.plan = []reply{{calls: []domain.Item{call("c1", "wipe", `{"disk":"d1"}`)}}, {text: "never asked"}}
			req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"wipe d1"}`)}))
			req.Tools = []domain.LoopTool{tool}
			req.ApprovalTo = c.dflt
			res := h.run(req)

			assert.Equal(t, c.wantTo, heldTo(t, res.State))
			out := outboxOf(res, domain.OutboxCallWaiting)
			require.Len(t, out, 1)
			var signal map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(out[0].Payload, &signal))
			ev := eventsOf(res, h, domain.LedgerEventApprovalRequested)
			require.Len(t, ev, 1)
			if c.wantJSON == "" {
				assert.NotContains(t, signal, "to")
				assert.NotContains(t, ev[0], "to")
				return
			}
			assert.JSONEq(t, c.wantJSON, string(signal["to"]))
			to, _ := json.Marshal(ev[0]["to"])
			assert.JSONEq(t, c.wantJSON, string(to), "the request names whom it waits on")

			// the answer's event says whom it waited on too
			h.settle(res)
			h.gw.plan = []reply{{text: "done"}}
			res = h.run(h.request(h.turn([]domain.Message{answer(h, 2, "c1", true, "ok")})))
			granted := eventsOf(res, h, domain.LedgerEventApprovalGranted)
			require.Len(t, granted, 1)
			to, _ = json.Marshal(granted[0]["to"])
			assert.JSONEq(t, c.wantJSON, string(to))
		})
	}
}
