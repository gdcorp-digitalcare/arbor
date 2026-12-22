package arbor_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// A session's log lines, read over the wire, carry the trace and span of
// the turn that wrote them: the runtime's "turn start" and the loop's own
// lines are logged with the turn's context, so the OTEL bridge stamps the
// turn's span on them (CLAUDE.md, Observability) and a reader joins a line
// to its trace.
func TestSessionLogLinesCarryTheTurnsTrace(t *testing.T) {
	n := arbortest.New(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
		if !scripted.CalledSinceUser(req, "no_such_tool") {
			return scripted.Calls(scripted.Call{Name: "no_such_tool", Args: map[string]any{}})
		}
		return scripted.Text("the shop opens at nine")
	}))
	app := n.PublishDir("examples/seed/03-labels")
	n.PutSettingsFile("examples/seed/03-labels/settings.yaml")
	cust := n.Identity("cust-1", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	front := n.Say(ses.Session.ID, "front", "when do you open?", cust)
	n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) > 0 })

	ops := n.Identity("ops", domain.AudienceEmployee)
	req, err := http.NewRequestWithContext(n.Ctx, http.MethodGet, n.URL()+"/v1/apps/"+ses.Session.App+"/sessions/"+ses.Session.ID+"/logs?limit=1000", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+ops.Token)
	res, err := n.Server().Client().Do(req)
	require.NoError(t, err)
	defer res.Body.Close()
	require.Equal(t, http.StatusOK, res.StatusCode)
	var body struct {
		Logs []struct {
			Msg     string `json:"msg"`
			AgentID string `json:"agent_id"`
			TraceID string `json:"trace_id"`
			SpanID  string `json:"span_id"`
		} `json:"logs"`
	}
	require.NoError(t, json.NewDecoder(res.Body).Decode(&body))

	var starts []string
	loopTrace := ""
	for _, l := range body.Logs {
		switch l.Msg {
		case "turn start":
			assert.NotEmpty(t, l.TraceID, "turn start carries a trace id")
			assert.NotEmpty(t, l.SpanID, "turn start carries a span id")
			starts = append(starts, l.TraceID)
		case "model called an unknown tool":
			assert.NotEmpty(t, l.SpanID, "the loop's line carries a span id")
			loopTrace = l.TraceID
		}
	}
	require.NotEmpty(t, starts, "the session's lines hold a turn start")
	require.NotEmpty(t, loopTrace, "the loop's line carries a trace id")
	assert.Contains(t, starts, loopTrace, "the loop's line is in the trace of the turn that started it")

	// A turn's span reaches the store when it ends, which is after the step
	// that carried the reply committed: the lines of a turn can be read
	// before its span. Wait for the spans of the turns the lines name.
	turns := func() map[string]bool { // the trace ids of the session's arbor.turn spans
		out := map[string]bool{}
		for _, sp := range n.App.Telemetry.Store().Spans(telemetry.Query{NamePrefix: "arbor.turn", Facet: telemetry.KeySessionID, Value: ses.Session.ID}) {
			if sp.Name == "arbor.turn" {
				out[sp.TraceID] = true
			}
		}
		return out
	}
	missing := func() []string {
		got := turns()
		var out []string
		for _, id := range starts {
			if !got[id] {
				out = append(out, id)
			}
		}
		return out
	}
	require.Eventually(t, func() bool { return len(missing()) == 0 }, 20*time.Second, 5*time.Millisecond,
		"every turn start's trace is a turn's trace")
	assert.True(t, turns()[loopTrace], "the loop's line is in a turn's trace")
}
