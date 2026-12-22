package chat

import (
	"context"

	"github.com/loaapp/arbor/model"
)

// ListModels lists the model ids a Chat Completions endpoint serves:
// GET {base_url}/models in OpenAI's shape (data[].id), with the key and the
// endpoint's headers as a request sends them (docs/2026-10-08-design-providers.md §1).
// A 404 is model.CodeCannotList.
func ListModels(ctx context.Context, ep model.Endpoint) ([]string, error) {
	return model.ListOpenAIModels(ctx, ep)
}
