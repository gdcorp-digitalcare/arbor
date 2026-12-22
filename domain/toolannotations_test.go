package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A script tool's annotations are declared beside the tool and recorded on
// its agent's definition (tool_annotations, by tool name), as its retry is.
func TestParseManifest_ToolAnnotations(t *testing.T) {
	m, err := domain.ParseManifest(retryManifest(`{"modules": {}, "tool_annotations": {
	  "lookup": {"readOnly": true},
	  "book": {"idempotent": true},
	  "wipe": {"destructive": true}
	}}`))
	require.NoError(t, err)
	got := m.Agents["a"].ToolAnnotations
	assert.Equal(t, map[string]domain.ToolAnnotations{"lookup": {ReadOnly: true}, "book": {Idempotent: true}, "wipe": {Destructive: true}}, got)
}

// What cannot be true together is refused at definition time, and the
// annotations a turn sets from other surfaces (endsTurn; needsApproval and
// its addressee, ToolDef.needsApproval) are not the author's to set here.
func TestParseManifest_ToolAnnotationsRefuseWhatCannotHold(t *testing.T) {
	_, err := domain.ParseManifest(retryManifest(`{"modules": {}, "tool_annotations": {
	  "a": {"readOnly": true, "destructive": true},
	  "b": {"endsTurn": true},
	  "c": {"needsApproval": true},
	  "d": {"approvalTo": {"role": "ops"}},
	  "bad name": {"readOnly": true}
	}}`))
	assert.Equal(t, map[string]string{
		"agents.a.tool_annotations.a":        "conflict",
		"agents.a.tool_annotations.b":        "not_declarable",
		"agents.a.tool_annotations.c":        "not_declarable",
		"agents.a.tool_annotations.d":        "not_declarable",
		"agents.a.tool_annotations.bad name": "format.tool_name",
	}, detailCodes(t, err))
}

// An actor has no loop, so it has no tools to annotate.
func TestParseManifest_ActorHasNoToolAnnotations(t *testing.T) {
	_, err := domain.ParseManifest(retryManifest(`{"kind": "actor", "modules": {}, "tool_annotations": {"x": {"readOnly": true}}}`))
	assert.Equal(t, map[string]string{"agents.a.tool_annotations": "not_applicable"}, detailCodes(t, err))
}

// A tool's interrupted setting (what the resume rule does with a call of
// it found in flight after a crash) is declared beside its annotations,
// recorded in the manifest, and refused when it is none of the four.
func TestParseManifest_ToolInterrupted(t *testing.T) {
	m, err := domain.ParseManifest(retryManifest(`{"modules": {}, "tool_annotations": {
	  "charge": {"interrupted": "ask"},
	  "wipe": {"destructive": true, "interrupted": "park"}
	}}`))
	require.NoError(t, err)
	assert.Equal(t, map[string]domain.ToolAnnotations{
		"charge": {Interrupted: domain.InterruptAsk},
		"wipe":   {Destructive: true, Interrupted: domain.InterruptPark},
	}, m.Agents["a"].ToolAnnotations)

	_, err = domain.ParseManifest(retryManifest(`{"modules": {}, "tool_annotations": {"charge": {"interrupted": "retry"}}}`))
	assert.Equal(t, map[string]string{"agents.a.tool_annotations.charge": "enum"}, detailCodes(t, err))
}

// The defaults come from what the author declared: a read-only or
// idempotent tool replays, destructive or not; anything else reads
// "unknown"; a client tool is held for its client again. An explicit
// setting always wins.
func TestAToolsInterruptedDefault(t *testing.T) {
	cases := []struct {
		name string
		tool domain.LoopTool
		want domain.InterruptPolicy
	}{
		{"no annotations", domain.LoopTool{}, domain.InterruptUnknown},
		{"read-only", domain.LoopTool{Annotations: domain.ToolAnnotations{ReadOnly: true}}, domain.InterruptReplay},
		{"idempotent", domain.LoopTool{Annotations: domain.ToolAnnotations{Idempotent: true}}, domain.InterruptReplay},
		{"destructive and idempotent", domain.LoopTool{Annotations: domain.ToolAnnotations{Destructive: true, Idempotent: true}}, domain.InterruptReplay},
		{"destructive", domain.LoopTool{Annotations: domain.ToolAnnotations{Destructive: true}}, domain.InterruptUnknown},
		{"a client tool", domain.LoopTool{RunsOnClient: true}, domain.InterruptReplay},
		{"explicit unknown on an idempotent tool", domain.LoopTool{Annotations: domain.ToolAnnotations{Idempotent: true, Interrupted: domain.InterruptUnknown}}, domain.InterruptUnknown},
		{"explicit park", domain.LoopTool{Annotations: domain.ToolAnnotations{Interrupted: domain.InterruptPark}}, domain.InterruptPark},
		{"explicit ask on a client tool", domain.LoopTool{RunsOnClient: true, Annotations: domain.ToolAnnotations{Interrupted: domain.InterruptAsk}}, domain.InterruptAsk},
		{"a value that is none of the four", domain.LoopTool{Annotations: domain.ToolAnnotations{ReadOnly: true, Interrupted: "retry"}}, domain.InterruptUnknown},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, c.tool.OnInterrupt(), c.name)
	}
}
