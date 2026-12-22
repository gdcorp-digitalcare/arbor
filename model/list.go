package model

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/loaapp/arbor/domain"
)

// CodeCannotList is a provider endpoint with no models route (a 404 on
// it): its models are the ones an operator names (docs/2026-10-08-design-providers.md
// §1).
const CodeCannotList = domain.CodeCannotListModels

// Lister lists the model ids an endpoint serves (each API package's
// ListModels).
type Lister func(ctx context.Context, ep Endpoint) ([]string, error)

// GetModelList GETs url from an endpoint with headers and decodes the JSON
// reply into out: the transport every API's ListModels shares. A 404 is
// CodeCannotList; 401 and 403 are auth.forbidden on the endpoint's
// credentials; any other failure is unavailable (retryable on a 5xx or a
// transport error).
func GetModelList(ctx context.Context, ep Endpoint, url string, headers map[string]string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return domain.Invalid("the endpoint URL is not usable", domain.FieldDetail("base_url", "format", err.Error()))
	}
	req.Header.Set("Accept", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	client := ep.HTTPClient
	if client == nil {
		client = &http.Client{}
	}
	resp, err := client.Do(req)
	if err != nil {
		return domain.Unavailable("the endpoint could not be reached to list its models", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return domain.Unavailable("the endpoint's model list could not be read", err)
	}
	switch {
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusNotImplemented:
		// No route, or a route that takes no GET (a gateway in front of
		// Workers AI answers 405): the endpoint cannot list its models.
		return domain.New(CodeCannotList, fmt.Sprintf("the endpoint has no models route (HTTP %d): it cannot list its models", resp.StatusCode))
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return domain.New(domain.CodeForbidden, fmt.Sprintf("the endpoint refused the provider's credentials (HTTP %d)", resp.StatusCode))
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		return domain.Unavailable(fmt.Sprintf("the endpoint answered HTTP %d to the model list", resp.StatusCode), nil).WithRetryable(resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return domain.New("internal.provider", "the endpoint's model list is not the shape its API names").WithCause(err)
	}
	return nil
}

// ListOpenAIModels is GET {base_url}/models in OpenAI's shape
// (data[].id), with the key as a bearer token and the endpoint's headers
// after it: what chat and responses endpoints, Workers AI and the AI
// gateways in front of them serve.
func ListOpenAIModels(ctx context.Context, ep Endpoint) ([]string, error) {
	headers := map[string]string{}
	if ep.APIKey != "" {
		headers["Authorization"] = "Bearer " + ep.APIKey
	}
	for k, v := range ep.Headers {
		headers[k] = v
	}
	var body struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	base := ep.BaseURL
	for len(base) > 0 && base[len(base)-1] == '/' {
		base = base[:len(base)-1]
	}
	if err := GetModelList(ctx, ep, base+"/models", headers, &body); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(body.Data))
	for _, m := range body.Data {
		if m.ID != "" {
			ids = append(ids, m.ID)
		}
	}
	return ids, nil
}
