package chat_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/chat"
)

// Workers AI's answer to a reasoning effort a model lacks, as recorded.
const cfEffortRefusal = `{"name":"AiError","internalCode":8007,"httpCode":400,"message":"AiError: AiError: {\"error\":{\"message\":\"Unexpected reasoning effort none. Supported types are xhigh (default), medium, and low.\",\"type\":\"BadRequestError\",\"param\":null,\"code\":400}} (c23948cc-34d1-475b-8624-4357d67dcba3)","description":"{\"error\":{\"message\":\"Unexpected reasoning effort none. Supported types are xhigh (default), medium, and low.\",\"type\":\"BadRequestError\",\"param\":null,\"code\":400}}","requestId":"c23948cc-34d1-475b-8624-4357d67dcba3"}`

// effortServer refuses, as Workers AI does, any reasoning_effort that is not
// low, medium or xhigh, and records what it was sent.
func effortServer(t *testing.T) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var body struct {
			Effort string `json:"reasoning_effort"`
		}
		_ = json.Unmarshal(b, &body)
		mu.Lock()
		seen = append(seen, body.Effort)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if body.Effort != "" && !slices.Contains([]string{"low", "medium", "xhigh"}, body.Effort) {
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, cfEffortRefusal)
			return
		}
		io.WriteString(w, text("ok"))
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string { mu.Lock(); defer mu.Unlock(); return slices.Clone(seen) }
}

// A level the model's profile does not list is sent as the nearest listed
// one below it (the lowest when none is below), never above, and the
// response says so.
func TestAnEffortTheModelLacksIsRoundedDown(t *testing.T) {
	srv, sent := effortServer(t)
	p, err := chat.New(model.Endpoint{BaseURL: srv.URL, HTTPClient: srv.Client()})
	require.NoError(t, err)
	profile := []string{"low", "medium", "xhigh"}
	for _, tc := range []struct{ asked, sent string }{
		{"none", "low"}, {"low", "low"}, {"medium", "medium"}, {"high", "medium"}, {"xhigh", "xhigh"}, {"max", "xhigh"},
	} {
		req := ask()
		req.Model = "@cf/qwen/qwen3.8-27b"
		req.Reasoning, req.Efforts = tc.asked, profile
		_, resp, err := model.Collect(p.Generate(context.Background(), req))
		require.NoError(t, err, tc.asked)
		got := sent()
		assert.Equal(t, tc.sent, got[len(got)-1], "asked %s", tc.asked)
		if tc.asked == tc.sent {
			assert.Empty(t, resp.Adjusted, tc.asked)
			continue
		}
		require.Len(t, resp.Adjusted, 1, tc.asked)
		assert.Equal(t, "reasoning "+tc.asked+" sent as "+tc.sent+": @cf/qwen/qwen3.8-27b accepts low, medium, xhigh", resp.Adjusted[0])
	}
}

// Without a profile the level goes out as asked, and the model's refusal
// is the provider's own.
func TestAnEffortWithNoProfilePassesThrough(t *testing.T) {
	srv, sent := effortServer(t)
	p, err := chat.New(model.Endpoint{BaseURL: srv.URL, HTTPClient: srv.Client()})
	require.NoError(t, err)
	req := ask()
	req.Reasoning = "none"
	_, _, err = model.Collect(p.Generate(context.Background(), req))
	require.Error(t, err)
	assert.Equal(t, model.ClassInvalid, model.ClassOf(err))
	assert.Equal(t, []string{"none"}, sent())
}
