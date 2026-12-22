package loop_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/store/memory"
)

// A tool's result may carry parts ({"parts": [...]}, text and images): the
// result's item holds them as its output, the image by its artifact's
// handle; the model is handed the image itself (a data URL from the
// artifact store) on every call, and the journal keeps only the handle.
func TestAToolResultMayCarryAnImage(t *testing.T) {
	arts := memory.NewArtifactStore()
	h := newHarness(t, func(c *loop.Config) { c.Artifacts = arts })
	ctx := context.Background()
	png := []byte("\x89PNG\r\nfake")
	art, err := arts.Put(ctx, "coding~app~outputs", "image/png", png, "coding", t0)
	require.NoError(t, err)
	shot := domain.LoopTool{Name: "shot", Description: "a screenshot", Parameters: json.RawMessage(`{"type":"object"}`),
		Call: func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
			return json.Marshal(map[string]any{"parts": []map[string]any{
				{"type": "input_text", "text": "the page"},
				{"type": "input_image", "image": map[string]any{"artifact": art.Ref, "scope": "coding~app~outputs", "mime": "image/png"}},
			}})
		}}
	h.gw.plan = []reply{{calls: []domain.Item{domain.FunctionCall("c1", "shot", `{}`)}}, {text: "I see it"}}
	h.run(h.toolReq([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"look"}`)}, shot))

	reqs := h.gw.requests()
	require.Len(t, reqs, 2)
	var result domain.Item
	for _, it := range reqs[1].Items {
		if it.Kind() == domain.ItemFunctionCallResult {
			result = it
		}
	}
	var parts []domain.Part
	require.NoError(t, json.Unmarshal(result.Output, &parts), string(result.Output))
	require.Len(t, parts, 2)
	assert.Equal(t, "the page", parts[0].Text)
	var url string
	require.NoError(t, json.Unmarshal(parts[1].Image, &url))
	assert.Equal(t, "data:image/png;base64,"+base64.StdEncoding.EncodeToString(png), url, "the model is handed the image")
	assert.Equal(t, "the page", result.OutputText())

	journal, _ := json.Marshal(h.journaled())
	assert.Contains(t, string(journal), art.Ref, "the journal keeps the handle")
	assert.NotContains(t, string(journal), "base64", "never the bytes")

	// a handle the store no longer has is said so, in the image's place
	missing, _ := json.Marshal(map[string]any{"parts": []map[string]any{{"type": "input_image", "image": map[string]any{"artifact": "art_gone", "scope": "x"}}}})
	parts, ok := domain.ToolResultParts(missing)
	require.True(t, ok)
	got := loop.InlineImages(ctx, arts, []domain.Item{domain.FunctionResultParts("c9", "shot", parts)})
	assert.Contains(t, got[0].OutputText(), "art_gone")
	assert.Contains(t, got[0].OutputText(), "unavailable")

	// anything else is a plain result
	for _, raw := range []string{`{"parts":[{"type":"input_text","text":"x"}],"more":1}`, `{"parts":"x"}`, `{"parts":[{"type":"audio"}]}`, `"text"`, `[1]`} {
		_, ok := domain.ToolResultParts(json.RawMessage(raw))
		assert.False(t, ok, raw)
	}
	assert.True(t, strings.HasPrefix(string(result.Output), "["))
}
