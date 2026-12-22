//go:build live

package anthropic_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
)

// The loop's re-ask of a completion the output limit cut while the model was
// thinking (the market-day soak of 2026-11-23): the same request again with
// the cut response's items (a thinking block, nothing else) journaled after
// the user's message, as the loop's window carries them. The API refuses an
// assistant message whose final block is thinking; the provider leaves one
// that is thinking alone out, and the re-ask is answered. The cut is made
// here (a question that invites thinking, a high effort, a small output
// limit, asked until a call is cut before any text), or replayed from a
// recorded exchange (ARBOR_LIVE_EXCHANGE, its artifact). Real spend, a cent
// or two; `make live` runs it.
func TestLiveALengthCutsReAskIsAnswered(t *testing.T) {
	p, id := liveProvider(t)
	var req model.Request
	var cut *model.Response
	if path := os.Getenv("ARBOR_LIVE_EXCHANGE"); path != "" {
		raw, err := os.ReadFile(path)
		require.NoError(t, err)
		var ex struct {
			Request  model.Request `json:"request"`
			Response struct {
				Items  []domain.Item `json:"items"`
				Finish model.Finish  `json:"finish"`
			} `json:"response"`
		}
		require.NoError(t, json.Unmarshal(raw, &ex))
		require.Equal(t, model.FinishLength, ex.Response.Finish, "the exchange is a cut call")
		req = ex.Request
		req.Model, req.MaxTokens, req.Reasoning, req.Stream = id, 120, "low", false
		cut = &model.Response{Output: ex.Response.Items, Finish: ex.Response.Finish}
	} else {
		req = model.Request{Model: id, MaxTokens: 64, Reasoning: "high", Items: []domain.Item{domain.UserText(
			"A market sells mugs at $12, tote bags at $18 and aprons at $22. Find every way to spend exactly $100 " +
				"on at least one of each, and say which uses the fewest items. Think it through before you answer.")}}
		for attempt := 1; attempt <= 6 && cut == nil; attempt++ {
			_, resp, err := model.Collect(p.Generate(context.Background(), req))
			require.NoError(t, err)
			liveCost(t, id, resp)
			fmt.Printf("LIVE first call %d: finish=%s text=%q output items=%d\n", attempt, resp.Finish, resp.Text(), len(resp.Output))
			if resp.Finish == model.FinishLength && resp.Text() == "" && len(resp.Calls()) == 0 {
				cut = resp
			}
		}
		require.NotNil(t, cut, "no call of six was cut before any text: the case did not arise")
	}
	req.Items = append(append([]domain.Item(nil), req.Items...), cut.Output...)
	req.MaxTokens = 256
	fmt.Printf("LIVE re-ask of %d items, the last a %s\n", len(req.Items), req.Items[len(req.Items)-1].Kind())
	_, again, err := model.Collect(p.Generate(context.Background(), req))
	require.NoError(t, err, "the re-ask, with the cut thinking journaled, is answered")
	liveCost(t, id, again)
	fmt.Printf("LIVE re-ask: finish=%s text=%.80q\n", again.Finish, again.Text())
}
