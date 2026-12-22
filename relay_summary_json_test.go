package arbor_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/usecase"
)

// A relay's summary is what its author hands Arbor to encode, a JsonResult:
// the report carries it as JSON, which leaves an undefined object value out
// at any depth.
func TestARelaysSummaryDropsUndefinedKeys(t *testing.T) {
	src := strings.Replace(relayApp, `summary: (ctx) => ({ said: ctx.state['said'] }),`,
		`summary: (ctx) => ({ said: ctx.state['said'], note: undefined, nested: { gone: undefined, kept: 2 } }) as any,`, 1)
	require.NotEqual(t, relayApp, src)
	s := relayNodeOf(t, src)
	require.NoError(t, s.post(s.desk, map[string]any{"text": "/breakout"}, s.sam))
	r := s.n.WaitLedger(s.sid, func(r usecase.ReadLedgerResult) bool { return agentNamed(r, "breakout") != nil && arbortest.Quiet(r) })
	require.NotNil(t, agentNamed(r, "breakout"))
	require.NoError(t, s.post(s.desk, map[string]any{"text": "/done"}, s.sam))
	r = s.n.WaitLedger(s.sid, func(r usecase.ReadLedgerResult) bool {
		_, ok := agentState(t, r, s.desk)["report"]
		return ok && arbortest.Quiet(r)
	})
	assert.Equal(t, map[string]any{"said": float64(0), "nested": map[string]any{"kept": float64(2)}}, agentState(t, r, s.desk)["report"])
}

// The body a relay's present hook returns is what its author hands Arbor to
// encode, a JsonResult: the re-emitted entry carries it as JSON, which leaves
// an undefined object value out at any depth.
func TestARelaysPresentedBodyDropsUndefinedKeys(t *testing.T) {
	src := strings.Replace(relayApp, `present: (_ctx, m) => (String(m.body['text']).includes('secret') ? { ...m, body: { ...m.body, text: '[redacted]' } } : undefined),`,
		`present: (_ctx, m) => ({ ...m, body: { ...m.body, secret: undefined, nested: { gone: undefined, kept: 2 } } }),`, 1)
	require.NotEqual(t, relayApp, src)
	s := relayNodeOf(t, src)
	s.say(t, "text", "hello", s.ana)
	r := s.n.WaitQuiet(s.sid)
	var found bool
	for _, e := range r.Entries {
		if e.Entry == "outbox" && e.FromAgent == s.lobby {
			var p map[string]any
			require.NoError(t, json.Unmarshal(e.Payload, &p))
			assert.Equal(t, map[string]any{"kept": float64(2)}, p["nested"])
			assert.NotContains(t, p, "secret")
			assert.Equal(t, "hello", p["text"])
			found = true
		}
	}
	require.True(t, found)
}
