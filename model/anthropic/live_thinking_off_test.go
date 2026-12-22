//go:build live

package anthropic_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/anthropic"
)

// How each model takes reasoning none: the provider's own shape for it, and
// thinking {type: between_tools} laid over the body, one short call each.
// It prints a row a model and asserts that every model the provider maps
// answers its own shape for none. Real spend (well under a cent a model), so
// it runs only under the live tag and fails, never skips, without its
// endpoint; the environment is the cache test's, the models
// ARBOR_LIVE_ANTHROPIC_MODELS (comma-separated).
//
//	go test -tags live -run '^TestLiveReasoningNoneIsAnsweredOnEveryModel$' -count=1 -v ./model/anthropic/
func TestLiveReasoningNoneIsAnsweredOnEveryModel(t *testing.T) {
	base, header := os.Getenv("ARBOR_LIVE_ANTHROPIC_BASE_URL"), os.Getenv("ARBOR_LIVE_ANTHROPIC_HEADER")
	ids := strings.Split(os.Getenv("ARBOR_LIVE_ANTHROPIC_MODELS"), ",")
	require.NotEmpty(t, base, "ARBOR_LIVE_ANTHROPIC_BASE_URL")
	require.NotEmpty(t, ids[0], "ARBOR_LIVE_ANTHROPIC_MODELS")
	ep := model.Endpoint{BaseURL: base, APIKey: os.Getenv("ARBOR_LIVE_ANTHROPIC_KEY")}
	if k, v, ok := strings.Cut(header, "="); ok {
		ep.Headers = map[string]string{k: v}
	}
	p, err := anthropic.New(ep)
	require.NoError(t, err)
	ask := func(id string, opts map[string]json.RawMessage) string {
		req := model.Request{Model: id, Items: []domain.Item{domain.UserText("Say ok.")}, MaxTokens: 32, Reasoning: "none", Options: opts}
		_, resp, err := model.Collect(p.Generate(context.Background(), req))
		if err != nil {
			s := err.Error()
			if len(s) > 160 {
				s = s[:160]
			}
			return "refused: " + s
		}
		liveCost(t, id, resp)
		return fmt.Sprintf("answered (%s, %q)", resp.Finish, resp.Text())
	}
	var failed []string
	for _, id := range ids {
		own := ask(id, nil)
		between := ask(id, map[string]json.RawMessage{"thinking": json.RawMessage(`{"type":"between_tools"}`)})
		fmt.Printf("LIVE | %s | none as the provider shapes it: %s | between_tools: %s |\n", id, own, between)
		if strings.HasPrefix(own, "refused") {
			failed = append(failed, id)
		}
	}
	require.Empty(t, failed, "reasoning none refused on these models")
}
