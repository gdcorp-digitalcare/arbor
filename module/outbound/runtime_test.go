package outbound_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/outbound"
)

// formatOnly is a formatter that takes "status" entries, as {"s": payload},
// the one whose payload says done final.
func formatOnly(c outbound.Cursor, e domain.Entry) ([]byte, bool, bool) {
	if e.Fields[domain.StreamFieldKind] != "status" {
		return nil, false, false
	}
	p := e.Fields[domain.StreamFieldPayload]
	body, _ := json.Marshal(map[string]json.RawMessage{"s": json.RawMessage(p), "actor": json.RawMessage(`"` + c.Actor + `"`)})
	return body, true, p == `"done"`
}

// A run-time target (an edge's receiver of one actor's stream, registered
// while the session runs): delivered from where it was registered, its
// body the formatter's (an entry it skips is moved past), its values sent
// as literals and never resolved as references, its key the cursor's; it
// ends with the entry its formatter calls final, and it can be removed.
func TestARuntimeTarget(t *testing.T) {
	f := newFixture(t, func(d *outbound.Deps) { d.Formats = map[string]outbound.Formatter{"proto": formatOnly} })
	ctx := context.Background()
	c := outbound.Cursor{Session: ref.ID, Ingress: "agents#t1#c1", App: "support", Agent: "task", Actor: "t1", Runtime: true, Format: "proto", Position: 2,
		Target: domain.OutboundTarget{URL: "https://client.example/push", Headers: map[string]string{"Authorization": "Bearer secret:not-a-ref", "X-Token": "${HOME}"}}}
	require.NoError(t, f.m.AddTarget(ctx, c))
	f.emit(t, "t1", 2, "status", `"old"`)
	f.emit(t, "t1", 3, "reply", `{"text":"x"}`)
	f.emit(t, "t1", 4, "status", `"working"`)
	f.emit(t, "t1", 5, "status", `"done"`)
	f.emit(t, "t1", 6, "status", `"after"`)
	f.pass(t)

	got := f.tr.requests()
	require.Len(t, got, 2, "from where it was registered, the formatter's entries, to the final one")
	assert.JSONEq(t, `{"s":"working","actor":"t1"}`, got[0].body)
	assert.JSONEq(t, `{"s":"done","actor":"t1"}`, got[1].body)
	assert.Equal(t, "https://client.example/push", got[0].url)
	assert.Equal(t, "Bearer secret:not-a-ref", got[0].header.Get("Authorization"), "a client's value is a literal")
	assert.Equal(t, "${HOME}", got[0].header.Get("X-Token"))
	assert.Equal(t, "s1:agents#t1#c1:4", got[0].header.Get("Idempotency-Key"))
	assert.Empty(t, got[0].header.Get("X-Arbor-Signature"), "no credential, no signature")

	ts, err := f.m.Targets(ctx, ref.ID)
	require.NoError(t, err)
	require.Len(t, ts, 1)
	assert.True(t, ts[0].Done, "it ended with the final entry")
	f.pass(t)
	assert.Len(t, f.tr.requests(), 2)

	removed, err := f.m.RemoveTarget(ctx, ref.ID, "agents#t1#c1")
	require.NoError(t, err)
	assert.True(t, removed)
	ts, err = f.m.Targets(ctx, ref.ID)
	require.NoError(t, err)
	assert.Empty(t, ts)
	assert.Error(t, f.m.AddTarget(ctx, outbound.Cursor{Session: ref.ID, Ingress: "x"}), "a run-time target is marked so and names its actor and URL")
}
