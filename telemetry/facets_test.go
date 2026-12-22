package telemetry_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"go.opentelemetry.io/otel/attribute"

	"github.com/loaapp/arbor/telemetry"
)

func TestLabelAttributes(t *testing.T) {
	attrs := telemetry.LabelAttributes(map[string]string{
		"channel":        "web",
		"correlation_id": "abc",
		"blank":          "",
		"aaa":            "first",
	})
	assert.Equal(t, []attribute.KeyValue{
		attribute.String("session.label.aaa", "first"),
		attribute.String("session.label.channel", "web"),
		attribute.String("session.label.correlation_id", "abc"),
	}, attrs, "sorted by key, empty values skipped, session.label.<k> keys")

	assert.Empty(t, telemetry.LabelAttributes(nil))
	assert.Empty(t, telemetry.LabelAttributes(map[string]string{"k": ""}))
}

// Facets travel in the context as baggage, so a layer that knows nothing of
// sessions still stamps the session on its spans.
func TestFacetsRoundTripThroughTheContext(t *testing.T) {
	f := telemetry.Facets{SessionID: "s1", AgentID: "a1", AgentParentID: "p1", DefinitionURN: "care:front:1", Phase: "triage",
		Epoch: 7, Step: 2, MessageKind: "user_msg", MessageSeq: 9, NodeID: "n1", BundleApp: "care", BundleRelease: "3.0.0", Identity: "cust-1",
		ParticipantRole: "staff", SessionKind: "replay"}
	ctx := telemetry.WithFacets(context.Background(), f)
	assert.Equal(t, f, telemetry.FacetsFrom(ctx))
	assert.Equal(t, telemetry.Facets{}, telemetry.FacetsFrom(context.Background()), "nothing set: zero facets, no attributes")
	assert.Empty(t, telemetry.FacetsFrom(context.Background()).Attributes())

	// A later, narrower set refines without erasing: the agent's facets on
	// top of the session's.
	inner := telemetry.WithFacets(ctx, telemetry.Facets{AgentID: "a2", Epoch: 8})
	got := telemetry.FacetsFrom(inner)
	assert.Equal(t, "a2", got.AgentID)
	assert.EqualValues(t, 8, got.Epoch)
	assert.Equal(t, "s1", got.SessionID)
	assert.Equal(t, "cust-1", got.Identity)
	assert.Equal(t, "replay", got.SessionKind)
	assert.Contains(t, f.Attributes(), telemetry.KeySessionKind.String("replay"))
	assert.Contains(t, telemetry.Dims{App: "care", Kind: "replay"}.Attributes(), telemetry.KeySessionKind.String("replay"), "a metric carries the kind: two values, bounded")
}
