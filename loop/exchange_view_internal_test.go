package loop

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
)

// referenceRequestView is requestView as it measured its base: the whole
// document marshalled with its items in, less their size.
func referenceRequestView(req model.Request, limit int) json.RawMessage {
	v := exchangeRequest{Model: req.Model, Instructions: req.Instructions, Stream: req.Stream, Temperature: req.Temperature,
		TopP: req.TopP, MaxTokens: req.MaxTokens, Reasoning: req.Reasoning, Format: req.Format, Options: req.Options,
		Items: make([]json.RawMessage, 0, len(req.Items))}
	for _, t := range req.Tools {
		v.Tools = append(v.Tools, exchangeTool{Name: t.Name, WireName: model.WireName(t.Name), Description: t.Description, Parameters: t.Parameters})
	}
	size := 0
	for _, it := range req.Items {
		raw := mustJSON(it)
		v.Items = append(v.Items, raw)
		size += len(raw) + 1
	}
	if limit <= 0 {
		limit = DefaultMaxExchangeBytes
	}
	if base := len(mustJSON(v)) - size; base+size > limit {
		v.Truncated = true
		for len(v.Items) > 0 && base+size > limit {
			size -= len(v.Items[0]) + 1
			v.Items = v.Items[1:]
			v.DroppedItems++
		}
	}
	return mustJSON(v)
}

func TestRequestViewIsTheReferenceAtEveryLimit(t *testing.T) {
	items := []domain.Item{
		domain.SystemText("be <brief> & kind"),
		{Type: domain.ItemMessage, Role: domain.RoleUser, Content: domain.Content{IsString: true, Text: strings.Repeat("x", 40)}},
		{Type: domain.ItemFunctionCall, CallID: "c", Name: "t", Arguments: `{"a":1}`},
		{Type: "future", Extra: map[string]json.RawMessage{"k": json.RawMessage(`{ "a" : 1 }`)}},
	}
	for n := 0; n <= len(items); n++ {
		req := model.Request{Model: "m", Instructions: "i", Items: items[:n], Stream: true,
			Tools: []model.Tool{{Name: "a.b", Description: "d", Parameters: json.RawMessage(`{"type":"object"}`)}}}
		full := len(referenceRequestView(req, 1<<30))
		for limit := 1; limit <= full+2; limit++ {
			require.Equal(t, string(referenceRequestView(req, limit)), string(requestView(req, limit)), "%d items, limit %d", n, limit)
		}
	}
}
