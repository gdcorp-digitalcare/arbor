package anthropic

import (
	"context"
	"net/url"
	"strings"

	"github.com/loaapp/arbor/model"
)

// listPages bounds how many pages of the model list ListModels follows.
const listPages = 20

// ListModels lists the model ids an Anthropic endpoint serves:
// GET {base_url}/v1/models (data[].id), page by page, with the key as
// x-api-key, the API's version header, and the endpoint's headers after
// them, as a request sends them (docs/2026-10-08-design-providers.md §1). A 404 is
// model.CodeCannotList.
func ListModels(ctx context.Context, ep model.Endpoint) ([]string, error) {
	headers := map[string]string{"anthropic-version": "2023-06-01"}
	if ep.APIKey != "" {
		headers["x-api-key"] = ep.APIKey
	}
	for k, v := range ep.Headers {
		headers[k] = v
	}
	base := strings.TrimRight(strings.TrimSpace(ep.BaseURL), "/")
	base = strings.TrimSuffix(base, "/v1")
	var ids []string
	after := ""
	for range listPages {
		u := base + "/v1/models?limit=1000"
		if after != "" {
			u += "&after_id=" + url.QueryEscape(after)
		}
		var page struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
			HasMore bool   `json:"has_more"`
			LastID  string `json:"last_id"`
		}
		if err := model.GetModelList(ctx, ep, u, headers, &page); err != nil {
			return nil, err
		}
		for _, m := range page.Data {
			if m.ID != "" {
				ids = append(ids, m.ID)
			}
		}
		if !page.HasMore || page.LastID == "" || page.LastID == after {
			break
		}
		after = page.LastID
	}
	return ids, nil
}
