package domain_test

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Overlay.With: a later overlay's key stands whole at its path. A key and a
// key inside it are two keys the map holds, and Unflatten merges the longer
// over the shorter, so before, the earlier overlay's deeper key beat the
// later overlay's whole object (K-41's class: a fork's overlay is
// originOverlay(origin).With(cmd.Overlay), and a candidate ran the
// origin's value). The earlier overlay's keys under it are dropped; its
// other keys, and the document under both, stay.
func TestALaterOverlaysObjectStandsWholeOverAnEarlierOverlaysDeeperKeys(t *testing.T) {
	var origin, later domain.Overlay
	require.NoError(t, json.Unmarshal([]byte(`{"actor.one.model.temperature": 0.1, "actor.one.model.max_tokens": 50, "actor.one.lifetime.max": "1h", "actor.one.models": "x"}`), &origin))
	require.NoError(t, json.Unmarshal([]byte(`{"actor.one.model": {"temperature": 0.9}}`), &later))

	with := origin.With(later)
	assert.Equal(t, []string{"actor.one.lifetime.max", "actor.one.model", "actor.one.models"}, sortedKeysOf(with), "the earlier keys under actor.one.model are dropped, a sibling path and a longer name kept")
	doc, err := with.Over(json.RawMessage(`{"actor": {"one": {"model": {"reasoning": "low"}}}}`))
	require.NoError(t, err)
	var got struct {
		Actor map[string]struct {
			Model struct {
				Temperature float64 `json:"temperature"`
				MaxTokens   int     `json:"max_tokens"`
				Reasoning   string  `json:"reasoning"`
			} `json:"model"`
		} `json:"actor"`
	}
	require.NoError(t, json.Unmarshal(doc, &got))
	assert.Equal(t, 0.9, got.Actor["one"].Model.Temperature, "the later overlay's value wins")
	assert.Zero(t, got.Actor["one"].Model.MaxTokens, "the earlier overlay's key under the later object is dropped with it")
	assert.Equal(t, "low", got.Actor["one"].Model.Reasoning, "the document's own key under it stays: the overlay goes over the document key by key")
}

func sortedKeysOf(o domain.Overlay) []string {
	out := make([]string, 0, len(o))
	for k := range o {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
