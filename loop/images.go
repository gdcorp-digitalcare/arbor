package loop

import (
	"context"
	"encoding/base64"
	"encoding/json"

	"github.com/loaapp/arbor/domain"
)

// A tool's result may carry parts (domain.ToolResultParts, the coding
// module's browser screenshot): its item's output is the parts, an image
// by its artifact's handle, so the journal and the ledger keep only the
// handle; each model call is handed the image's bytes as a data URL read
// from the artifact store (inlineImages), as a user message's input_image
// is carried by every provider.

// resultItem is a call's result item: parts when the result is parts, its
// text otherwise.
func resultItem(callID, name string, raw json.RawMessage) domain.Item {
	if parts, ok := domain.ToolResultParts(raw); ok {
		return domain.FunctionResultParts(callID, name, parts)
	}
	return domain.FunctionResult(callID, name, resultText(raw))
}

// inlineImages are items with each result's artifact images replaced by
// their bytes (a data URL); one the store no longer has, or a node with no
// store, is a text part saying so. Items are copied, never changed in place.
func inlineImages(ctx context.Context, arts domain.ArtifactStore, items []domain.Item) []domain.Item {
	var out []domain.Item
	for i, it := range items {
		if it.Kind() != domain.ItemFunctionCallResult || len(it.Output) == 0 || it.Output[0] != '[' {
			continue
		}
		var parts []domain.Part
		if json.Unmarshal(it.Output, &parts) != nil {
			continue
		}
		changed := false
		for j, p := range parts {
			if p.Type != domain.PartInputImage {
				continue
			}
			var ref domain.ImageRef
			if json.Unmarshal(p.Image, &ref) != nil || ref.Artifact == "" {
				continue
			}
			changed = true
			var data []byte
			var mime string
			if arts != nil {
				if a, b, err := arts.Get(ctx, ref.Scope, ref.Artifact); err == nil {
					data, mime = b, a.Mime
				}
			}
			if data == nil {
				parts[j] = domain.Part{Type: domain.PartInputText, Text: "[image " + ref.Artifact + ": unavailable]"}
				continue
			}
			if ref.MIME != "" {
				mime = ref.MIME
			}
			url, _ := json.Marshal("data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data))
			parts[j] = domain.Part{Type: domain.PartInputImage, Image: url}
		}
		if !changed {
			continue
		}
		if out == nil {
			out = append([]domain.Item(nil), items...)
		}
		cp := it
		cp.Output, _ = json.Marshal(parts)
		out[i] = cp
	}
	if out == nil {
		return items
	}
	return out
}
