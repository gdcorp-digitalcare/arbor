package httpmod_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The http cutpoint (model.md §2.12 "Intercepts"): a row naming a host
// answers the calls to it where the request would leave, nothing sent; the
// handler's parsing and error handling run over the answer, and the
// call's record is the answered response, marked.

func (f *fixture) sessionWith(intercepts string) domain.Session {
	ses := f.session()
	var params map[string]json.RawMessage
	require.NoError(f.t, json.Unmarshal(ses.Params, &params))
	params["intercepts"] = json.RawMessage(intercepts)
	ses.Params, _ = json.Marshal(params)
	return ses
}

func TestAnHTTPStubAnswersWhereTheCallWouldLeave(t *testing.T) {
	f := newFixture(t, nil)
	ses := f.sessionWith(`[{"cutpoint":"http:billing.example","mode":"stub","values":[{"status":404,"json":{"error":"none"}}]}]`)
	tr := f.run(domain.Activation{Session: ses, Agent: f.caller(1), Batch: []domain.Message{do(1, "get", nil)}})
	require.NoError(t, tr.err)
	assert.Zero(t, f.tr.calls(), "nothing was sent")
	var got map[string]any
	require.NoError(t, json.Unmarshal(stateOf(t, tr.out).Got, &got))
	assert.Equal(t, float64(404), got["status"])
	assert.Equal(t, false, got["ok"])
	assert.Equal(t, map[string]any{"error": "none"}, got["json"])
	// the record is the answered response, marked; the step notes the call
	entries := string(tr.checkpoints[0].Recorded)
	assert.Contains(t, entries, `"intercepted":"stub"`)
	assert.Contains(t, entries, `"status":404`)
	noted := false
	for _, s := range append(tr.checkpoints, tr.out) {
		for _, n := range s.Notes {
			noted = noted || n.Type == domain.LoopNoteType(domain.LedgerEventIntercepted) && strings.Contains(string(n.Body), `"cutpoint":"http:billing.example"`)
		}
	}
	assert.True(t, noted, "an intercepted note with the step")
}

func TestAnHTTPFaultRefusesOrTimesOutTheCall(t *testing.T) {
	for kind, code := range map[string]string{"refused": domain.CodeHTTPConnect, "timeout": domain.CodeHTTPTimeout} {
		f := newFixture(t, nil)
		ses := f.sessionWith(`[{"cutpoint":"http:*.example","mode":"fault","fault":{"kind":"` + kind + `"}}]`)
		tr := f.run(domain.Activation{Session: ses, Agent: f.caller(1), Batch: []domain.Message{do(1, "get", nil)}})
		require.NoError(t, tr.err)
		assert.Zero(t, f.tr.calls(), kind)
		st := stateOf(t, tr.out)
		require.NotNil(t, st.Err, kind)
		assert.Equal(t, code, st.Err.Code, kind)
		assert.True(t, st.Err.Retryable, kind)
	}
}

// A row for another host leaves the call alone; so does a fault that does
// not apply to it (after), which still counts it.
func TestAnHTTPRowAppliesToItsHostAndItsCalls(t *testing.T) {
	f := newFixture(t, nil)
	ses := f.sessionWith(`[{"cutpoint":"http:news.example","mode":"fault"}]`)
	tr := f.run(domain.Activation{Session: ses, Agent: f.caller(1), Batch: []domain.Message{do(1, "get", nil)}})
	require.NoError(t, tr.err)
	assert.Equal(t, 1, f.tr.calls(), "another host's row: live")

	f = newFixture(t, nil)
	ses = f.sessionWith(`[{"cutpoint":"http:billing.example","mode":"fault","after":2}]`)
	tr = f.run(domain.Activation{Session: ses, Agent: f.caller(1), Batch: []domain.Message{do(1, "two", nil)}})
	require.NoError(t, tr.err)
	assert.Equal(t, 1, f.tr.calls(), "the first call is before the fault, the second refused")
	require.NotNil(t, stateOf(t, tr.out).Err)
	assert.Equal(t, domain.CodeHTTPConnect, stateOf(t, tr.out).Err.Code)

	// every: the multiples only, the calls between reaching the host
	f = newFixture(t, nil)
	ses = f.sessionWith(`[{"cutpoint":"http:billing.example","mode":"fault","every":2}]`)
	tr = f.run(domain.Activation{Session: ses, Agent: f.caller(1), Batch: []domain.Message{do(1, "two", nil)}})
	require.NoError(t, tr.err)
	assert.Equal(t, 1, f.tr.calls(), "the first reaches the host, the second is refused")
	require.NotNil(t, stateOf(t, tr.out).Err)
	assert.Equal(t, domain.CodeHTTPConnect, stateOf(t, tr.out).Err.Code)
}
